package agentgateway

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"loopstrata.org/controller/drivers"
)

// TestTwoCopiesCountTogether runs two copies of agentgateway, `ratelimit` and Valkey as programs on this computer, with the limits that Render writes.
// The two that count have the settings of counter.yaml, but for addresses and folders. COUNTER_PROGRAMS is the folder that has the programs agentgateway, ratelimit and valkey-server. tests/agentgateway/README.md says how to get them.
//
// agentgateway reads the limits from a file here, and not from Kubernetes: so this doesn't try the Kubernetes objects.
//
// Runs with: agentgateway, `ratelimit` and Valkey (tests/agentgateway/README.md#limits-over-two-copies)
func TestTwoCopiesCountTogether(t *testing.T) {
	programs := os.Getenv("COUNTER_PROGRAMS")
	if programs == "" {
		t.Skip("COUNTER_PROGRAMS isn't set")
	}
	w := newCounterWorld(t, programs)
	const asked, over = 200, 429

	t.Run("requests for each user", func(t *testing.T) {
		w.earlyInAMinute()
		var ok, refused int
		for i := range 30 {
			switch s := w.call(t, i, "acme", "service-agent", "ann", ""); s {
			case asked:
				ok++
			case over:
				refused++
			default:
				t.Fatalf("call %d: %d", i, s)
			}
		}
		if ok != 20 || refused != 10 {
			t.Errorf("%d passed and %d were refused, over two copies with a limit of 20", ok, refused)
		}
		for name, s := range map[string]int{"another user": w.call(t, 0, "acme", "service-agent", "ben", ""), "another agent": w.call(t, 0, "acme", "reader", "ann", ""),
			"another Org": w.call(t, 0, "globex", "service-agent", "ann", "")} {
			if s != asked {
				t.Errorf("%s gets %d", name, s)
			}
		}
		// Without a user in the token, all such calls are one user's. They aren't uncounted.
		last := 0
		for i := range 21 {
			last = w.call(t, i, "acme", "service-agent", "", "")
		}
		if last != over {
			t.Errorf("without a user, call 21 gets %d", last)
		}
	})

	// Each answer has 30 tokens, and a user may use 100 a day. So the fourth call passes at 90, and the fifth is refused at 120.
	for _, kind := range []string{"tokens", "stream"} {
		t.Run("tokens for each user, "+kind, func(t *testing.T) {
			for i, want := range []int{asked, asked, asked, asked, over, over} {
				if s := w.call(t, i, "acme", "service-agent", "carl-"+kind, kind); s != want {
					t.Errorf("call %d gets %d, and not %d", i+1, s, want)
				}
				time.Sleep(300 * time.Millisecond) // the tokens are counted after the answer
			}
		})
	}

	t.Run("what isn't counted", func(t *testing.T) {
		if n := w.tokens(t, "carl-stream"); n != 120 {
			t.Fatalf("the store has %d tokens for four answers of 30", n)
		}
		// These are gaps, and not what we want. If one closes in a new version, change the skill driver-agentgateway.
		for _, kind := range []string{"no usage", "stop early"} {
			if s := w.call(t, 0, "acme", "service-agent", "dora", kind); s != asked {
				t.Fatal(s)
			}
			time.Sleep(time.Second)
			if n := w.tokens(t, "dora"); n != 0 {
				t.Errorf("%s: it counts %d tokens now", kind, n)
			}
		}
	})

	t.Run("an agent's budget, all users together", func(t *testing.T) {
		// The limit is 100000. One answer of 100000 tokens spends it, for each user of this agent, and not for the other agent.
		if s := w.call(t, 0, "acme", "service-agent", "eve", "huge"); s != asked {
			t.Fatal(s)
		}
		time.Sleep(300 * time.Millisecond)
		if s := w.call(t, 1, "acme", "service-agent", "someone-else", "tokens"); s != over {
			t.Errorf("another user gets %d", s)
		}
		if s := w.call(t, 1, "acme", "reader", "eve", "tokens"); s != asked {
			t.Errorf("the other agent gets %d", s)
		}
	})

	t.Run("the Org's budget, all agents together", func(t *testing.T) {
		if s := w.call(t, 0, "acme", "reader", "eve", "huge"); s != asked {
			t.Fatal(s)
		}
		time.Sleep(300 * time.Millisecond)
		if s := w.call(t, 1, "acme", "reader", "fay", "tokens"); s != over {
			t.Errorf("the Org's other calls get %d", s)
		}
		if s := w.call(t, 1, "globex", "reader", "fay", "tokens"); s != asked {
			t.Errorf("the other Org gets %d", s)
		}
	})

	check := func(want string) {
		t.Helper()
		err := reaching(t, w.counterAt).checkCounter(t.Context(), theCounter)
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("Check says %v", err)
		}
	}
	t.Run("the store stops", func(t *testing.T) {
		check("")
		time.Sleep(1500 * time.Millisecond) // it writes to the disk each second
		w.stop("valkey-server")
		check("the store of the counter")
		for i := range 2 {
			if s := w.call(t, i, "globex", "service-agent", "gus", ""); s != 500 {
				t.Errorf("copy %d answers %d", i, s)
			}
		}
		w.start("valkey-server")
		eventually(t, func() bool { return w.call(t, 0, "globex", "service-agent", "gus", "") == asked })
		// It was killed, and didn't end by itself. The counts are still there.
		if n := w.tokens(t, "carl-stream"); n != 120 {
			t.Errorf("after a restart, the store has %d tokens, and not 120", n)
		}
		check("")
	})
	t.Run("the counter stops", func(t *testing.T) {
		w.stop("ratelimit")
		check("the counter ratelimit")
		for i := range 2 {
			if s := w.call(t, i, "globex", "service-agent", "hal", ""); s != 500 {
				t.Errorf("copy %d answers %d", i, s)
			}
		}
	})
	t.Run("the counter has another domain", func(t *testing.T) {
		w.domain("another")
		w.start("ratelimit")
		w.listens(w.counterAt)
		check("doesn't know the domain")
		last := 0
		for i := range 25 {
			last = w.call(t, i, "globex", "service-agent", "ida", "")
		}
		if last != asked { // that's why Check asks
			t.Errorf("call 25 gets %d: agentgateway or ratelimit has changed", last)
		}
	})
}

type counterWorld struct {
	t          *testing.T
	programs   string
	dir        string
	running    map[string]*exec.Cmd
	opens      string // the store. Random for each run
	script     string // starts Valkey
	counterEnv []string
	counterAt  string
	storeAt    string
	copies     []string
	key        *rsa.PrivateKey
}

func newCounterWorld(t *testing.T, programs string) *counterWorld {
	w := &counterWorld{t: t, programs: programs, dir: t.TempDir(), opens: rand.Text(), running: map[string]*exec.Cmd{}, counterAt: free(t), storeAt: free(t), copies: []string{free(t), free(t)}}
	var err error
	if w.key, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	w.installed()
	w.start("valkey-server")
	w.listens(w.storeAt)
	w.domain(counterDomain)
	w.start("ratelimit")
	w.listens(w.counterAt)

	upstream := httptest.NewServer(http.HandlerFunc(model))
	t.Cleanup(upstream.Close)
	in := limited()
	acme, globex := &in.Orgs[0], &in.Orgs[1]
	acme.TokensPerDay = 150000
	acme.Agents[0].Limits = drivers.Limits{UserRequestsPerMinute: 20, UserTokensPerDay: 100, TokensPerDay: 100000}
	// The same limits, but for tokens: the uids of the two Orgs keep their counts apart.
	globex.Needs, globex.Agents[1].Models = acme.Needs, acme.Agents[1].Models
	globex.Agents[0].Limits = drivers.Limits{UserRequestsPerMinute: 20}
	r, err := New(nil).Render(counting, in)
	if err != nil || len(r.Left) > 0 {
		t.Fatal(err, r.Left)
	}
	jwks := filepath.Join(w.dir, "jwks.json")
	w.write(jwks, map[string]any{"keys": []any{map[string]any{"kty": "RSA", "kid": "k", "alg": "RS256", "use": "sig",
		"n": base64.RawURLEncoding.EncodeToString(w.key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(w.key.E)).Bytes())}}})
	var routes []any
	for _, o := range in.Orgs {
		p := find(objectsOf(t, r), "AgentgatewayPolicy", "gateway.models."+o.Org.Name+".qwen3-14b-awq")
		limits, _, _ := unstructured.NestedMap(p.Object, "spec", "traffic", "rateLimit", "global")
		routes = append(routes, map[string]any{
			"matches": []any{map[string]any{"path": map[string]any{"pathPrefix": "/" + o.Org.Name}}},
			"policies": map[string]any{
				"jwtAuth":         map[string]any{"mode": "strict", "issuer": o.Token.Issuer, "audiences": []any{o.Token.Audience}, "jwks": map[string]any{"file": jwks}},
				"authorization":   map[string]any{"rules": []any{map[string]any{"allow": expressions(p)[0]}}},
				"remoteRateLimit": inAFile(limits, w.counterAt),
				"ai":              map[string]any{"routes": map[string]any{"/chat/completions": "completions"}},
			},
			"backends": []any{map[string]any{"ai": map[string]any{"name": "m", "provider": map[string]any{"openAI": map[string]any{}},
				"hostOverride": upstream.Listener.Addr().String(), "pathOverride": "/v1/chat/completions"}}},
		})
	}
	for i, at := range w.copies {
		_, port, _ := net.SplitHostPort(at)
		f := filepath.Join(w.dir, fmt.Sprintf("copy-%d.json", i))
		w.write(f, map[string]any{"config": map[string]any{"adminAddr": free(t), "statsAddr": free(t), "readinessAddr": free(t)},
			"binds": []any{map[string]any{"port": json.Number(port), "listeners": []any{map[string]any{"routes": routes}}}}})
		w.start("agentgateway", "-f", f)
		w.running[fmt.Sprintf("agentgateway-%d", i)] = w.running["agentgateway"]
		w.listens(at)
	}
	return w
}

// inAFile is a Kubernetes `rateLimit.global` as agentgateway's own file has it.
func inAFile(global map[string]any, host string) map[string]any {
	var descriptors []any
	for _, d := range global["descriptors"].([]any) {
		m := d.(map[string]any)
		var entries []any
		for _, e := range m["entries"].([]any) {
			entries = append(entries, map[string]any{"key": e.(map[string]any)["name"], "value": e.(map[string]any)["expression"]})
		}
		descriptors = append(descriptors, map[string]any{"entries": entries, "type": strings.ToLower(m["unit"].(string)), "limitOverride": m["limitOverride"]})
	}
	mode := global["failureMode"].(string)
	return map[string]any{"domain": global["domain"], "host": host, "failureMode": strings.ToLower(mode[:1]) + mode[1:], "descriptors": descriptors}
}

// model is a stand-in for a model service. The last message says what it answers.
func model(rw http.ResponseWriter, q *http.Request) {
	var in struct {
		Messages []struct{ Content string }
	}
	_ = json.NewDecoder(q.Body).Decode(&in)
	kind := in.Messages[len(in.Messages)-1].Content
	usage := `"usage": {"prompt_tokens": 10, "completion_tokens": 20, "total_tokens": 30}`
	switch kind {
	case "": // it counts requests: no tokens
		usage = `"usage": {"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0}`
	case "huge":
		usage = `"usage": {"prompt_tokens": 50000, "completion_tokens": 50000, "total_tokens": 100000}`
	case "no usage":
		usage = `"system_fingerprint": "f"`
	case "stream", "stop early":
		rw.Header().Set("Content-Type", "text/event-stream")
		for range 5 {
			fmt.Fprint(rw, `data: {"id":"1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"word "}}]}`+"\n\n")
			rw.(http.Flusher).Flush()
			if kind == "stop early" {
				time.Sleep(100 * time.Millisecond)
			}
		}
		fmt.Fprintf(rw, "data: {\"id\":\"1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[],%s}\n\ndata: [DONE]\n\n", usage)
		return
	}
	rw.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(rw, `{"id":"1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],%s}`, usage)
}

// call asks a copy, 0 or 1 in turn, for a user of an agent, and gives the status.
func (w *counterWorld) call(t *testing.T, i int, org, agent, user, kind string) int {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"model": "m", "stream": kind == "stream" || kind == "stop early", "messages": []any{map[string]any{"role": "user", "content": kind}}})
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	q, _ := http.NewRequestWithContext(ctx, "POST", "http://"+w.copies[i%2]+"/"+org+"/chat/completions", bytes.NewReader(body))
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("Authorization", "Bearer "+w.token(org, agent, user))
	a, err := http.DefaultClient.Do(q)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	if kind == "stop early" {
		_, _ = a.Body.Read(make([]byte, 1))
		return a.StatusCode
	}
	_, _ = io.Copy(io.Discard, a.Body)
	return a.StatusCode
}

func (w *counterWorld) token(org, agent, user string) string {
	tk := token(org, "model-gateway")
	claims := map[string]any{"iss": tk.Issuer, "aud": tk.Audience, "azp": "agent-" + org + "--" + agent, "exp": time.Now().Add(time.Hour).Unix()}
	if user != "" {
		claims["sub"] = user
	}
	part := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	signed := part(map[string]any{"alg": "RS256", "kid": "k", "typ": "JWT"}) + "." + part(claims)
	sum := sha256.Sum256([]byte(signed))
	s, err := rsa.SignPKCS1v15(rand.Reader, w.key, crypto.SHA256, sum[:])
	if err != nil {
		w.t.Fatal(err)
	}
	return signed + "." + base64.RawURLEncoding.EncodeToString(s)
}

// tokens is what the store has for a user of acme's service-agent today.
func (w *counterWorld) tokens(t *testing.T, user string) int {
	t.Helper()
	c, err := net.Dial("tcp", w.storeAt)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	key := fmt.Sprintf("loopstrata_limit_user-tokens_org_uid-of-acme_agent_agent-uid_user_%s_%d", user, time.Now().Unix()/86400*86400)
	fmt.Fprintf(c, "AUTH %s\r\nGET %s\r\nQUIT\r\n", w.opens, key)
	b, _ := io.ReadAll(c)
	answer, ok := strings.CutPrefix(string(b), "+OK\r\n")
	if !ok {
		t.Fatalf("the store answers %q", b)
	}
	var size, found int
	fmt.Sscanf(answer, "$%d\r\n%d", &size, &found)
	return found
}

// installed takes the settings of the two programs from counter.yaml.
func (w *counterWorld) installed() {
	b, err := os.ReadFile("counter.yaml")
	if err != nil {
		w.t.Fatal(err)
	}
	password := filepath.Join(w.dir, "password")
	if err := os.WriteFile(password, []byte(w.opens+"\n"), 0o600); err != nil {
		w.t.Fatal(err)
	}
	_, storePort, _ := net.SplitHostPort(w.storeAt)
	_, port, _ := net.SplitHostPort(w.counterAt)
	here := map[string]string{"RUNTIME_ROOT": w.dir, "RUNTIME_SUBDIRECTORY": "counter", "REDIS_URL": w.storeAt, "REDIS_AUTH_FILE": password}
	for _, doc := range strings.Split(string(b), "\n---\n") {
		var o struct {
			Kind string
			Spec struct {
				Template struct {
					Spec struct {
						Containers []struct {
							Args []string
							Env  []struct{ Name, Value string }
						}
					}
				}
			}
		}
		if err := yaml.Unmarshal([]byte(doc), &o); err != nil {
			w.t.Fatal(err)
		}
		switch o.Kind {
		case "StatefulSet":
			w.script = strings.NewReplacer("exec valkey-server", "exec "+filepath.Join(w.programs, "valkey-server"), "dir /data", "dir "+w.dir+"\nbind 127.0.0.1\nport "+storePort,
				"/run/store/password", password).Replace(o.Spec.Template.Spec.Containers[0].Args[0])
		case "Deployment":
			for _, e := range o.Spec.Template.Spec.Containers[0].Env {
				if v, ok := here[e.Name]; ok {
					e.Value = v
					delete(here, e.Name)
				}
				w.counterEnv = append(w.counterEnv, e.Name+"="+e.Value)
			}
		}
	}
	if len(here) > 0 || !strings.Contains(w.script, storePort) || !strings.Contains(w.script, password) {
		w.t.Fatal("counter.yaml has changed: this test can't use its settings", here, w.script)
	}
	w.counterEnv = append(w.counterEnv, "HOST=127.0.0.1", "GRPC_HOST=127.0.0.1", "DEBUG_HOST=127.0.0.1", "GRPC_PORT="+port, "PORT="+portOf(free(w.t)), "DEBUG_PORT="+portOf(free(w.t)))
}

func (w *counterWorld) start(program string, args ...string) {
	c := exec.Command(filepath.Join(w.programs, program), args...)
	if program == "valkey-server" {
		c = exec.Command("/bin/sh", "-c", w.script)
	}
	log, err := os.Create(filepath.Join(w.dir, fmt.Sprintf("%s-%d.log", program, time.Now().UnixNano())))
	if err != nil {
		w.t.Fatal(err)
	}
	c.Stdout, c.Stderr, c.Dir = log, log, w.dir
	if program == "ratelimit" {
		c.Env = w.counterEnv
	}
	if err := c.Start(); err != nil {
		w.t.Fatal(err)
	}
	w.running[program] = c
	w.t.Cleanup(func() {
		_ = c.Process.Kill()
		_ = c.Wait()
		if b, _ := os.ReadFile(log.Name()); w.t.Failed() {
			w.t.Logf("%s:\n%s", program, b[max(0, len(b)-1500):])
		}
	})
}

func (w *counterWorld) stop(program string) {
	_ = w.running[program].Process.Kill()
	_ = w.running[program].Wait()
}

// domain writes the counter's own configuration.
func (w *counterWorld) domain(name string) {
	if err := os.MkdirAll(filepath.Join(w.dir, "counter", "config"), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.dir, "counter", "config", "config.yaml"), []byte("domain: "+name+"\ndescriptors: []\n"), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *counterWorld) write(file string, v any) {
	b, err := json.Marshal(v)
	if err == nil {
		err = os.WriteFile(file, b, 0o600)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *counterWorld) listens(at string) {
	w.t.Helper()
	eventually(w.t, func() bool {
		c, err := net.DialTimeout("tcp", at, time.Second)
		if err == nil {
			c.Close()
		}
		return err == nil
	})
}

// earlyInAMinute waits until a minute has enough time left for the calls: `ratelimit` counts for each minute of the clock.
func (w *counterWorld) earlyInAMinute() {
	if s := time.Now().Second(); s > 40 {
		time.Sleep(time.Duration(61-s) * time.Second)
	}
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	for range 100 {
		if ok() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("it didn't happen in 10 s")
}

func free(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func portOf(address string) string {
	_, port, _ := net.SplitHostPort(address)
	return port
}
