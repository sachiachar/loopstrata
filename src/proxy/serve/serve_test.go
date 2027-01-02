package serve

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/status"
	"loopstrata.org/proxy/message"
	"loopstrata.org/proxy/metrics"
	"loopstrata.org/proxy/sandboxes"
	"loopstrata.org/proxy/tokens"
	"loopstrata.org/proxy/view"
)

const controllers = "loopstrata-system"

var (
	admin   client.Client
	cluster *view.View // one for all tests: each has Orgs of its own
	checker *tokens.Checker
	issuer  string
	key     *ecdsa.PrivateKey
)

// Without KUBEBUILDER_ASSETS, the tests are skipped, but not in CI.
func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CI") != "" {
			fmt.Println("KUBEBUILDER_ASSETS isn't set")
			os.Exit(1)
		}
		os.Exit(m.Run())
	}
	ctrl.SetLogger(logr.Discard())
	env := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join("..", "..", "..", "crds")}, ErrorIfCRDPathMissing: true}
	code := 1
	ctx, cancel := context.WithCancel(context.Background())
	if config, err := env.Start(); err != nil {
		fmt.Println("the API server doesn't start:", err)
	} else if err := prepare(ctx, config); err != nil {
		fmt.Println("the API server can't be prepared:", err)
	} else {
		code = m.Run()
	}
	cancel()
	if err := env.Stop(); err != nil {
		fmt.Println("the API server doesn't stop:", err)
		code = 1
	}
	os.Exit(code)
}

func prepare(ctx context.Context, config *rest.Config) (err error) {
	if err = v1alpha1.AddToScheme(clientscheme.Scheme); err != nil {
		return err
	}
	config.QPS = -1
	if admin, err = client.New(config, client.Options{Scheme: clientscheme.Scheme}); err != nil {
		return err
	}
	if err = admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: controllers}}); err != nil {
		return err
	}
	quiet := slog.New(slog.DiscardHandler)
	if cluster, err = view.New(config, controllers, quiet); err != nil {
		return err
	}
	if key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		return err
	}
	keys := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "one", Use: "sig"}}})
	}))
	issuer = keys.URL
	if checker, err = tokens.New(tokens.Settings{Authorities: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: keys.Certificate().Raw})}, quiet); err != nil {
		return err
	}
	go cluster.Run(ctx)
	go checker.Run(ctx, cluster.SignIns)
	return nil
}

func eventually(t *testing.T, what string, so func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if so() {
			return
		}
	}
	t.Fatal("this never came: ", what)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// output is a log. Requests write to it at the same time.
type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) { o.mu.Lock(); defer o.mu.Unlock(); return o.b.Write(p) }
func (o *output) String() string              { o.mu.Lock(); defer o.mu.Unlock(); return o.b.String() }

// place is an Org with an Agent, and a server for users.
type place struct {
	*testing.T
	name           string
	org            *v1alpha1.Org
	agent          *v1alpha1.Agent
	server         *Server
	http           *httptest.Server
	log, decisions *output
	old            atomic.Bool
	sent           atomic.Int64
	asked          chan Asks // for each id that's made
	last           atomic.Pointer[sandboxes.Request]
}

var places atomic.Int64

var contexts, _ = message.NewContexts([]byte(strings.Repeat("0a", 32)))

// newPlace has a Send that gives a reply at once.
func newPlace(t *testing.T, change func(*v1alpha1.Org, *v1alpha1.Agent)) *place {
	t.Helper()
	if admin == nil {
		t.Skip("KUBEBUILDER_ASSETS isn't set")
	}
	p := &place{T: t, name: fmt.Sprint("org-", places.Add(1)), log: &output{}, decisions: &output{}, asked: make(chan Asks, 100)}
	p.org = &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: p.name}, Spec: v1alpha1.OrgSpec{Roles: []string{"support", "other"}}}
	about, what := "It helps.", "It refunds."
	p.agent = &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: "helper"}, Spec: v1alpha1.AgentSpec{Archetype: "service",
		Image: "registry.example.net/helper@sha256:" + strings.Repeat("a", 64), Port: 8080,
		Card: &v1alpha1.AgentCard{Description: &about, Skills: []v1alpha1.AgentCardSkill{{Name: "refunds", Description: &what}, {Name: "talk"}}}}}
	if change != nil {
		change(p.org, p.agent)
	}
	must(t, admin.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: p.name}}))
	must(t, admin.Create(t.Context(), p.org))
	p.org.Status.Conditions = []status.Condition{{Type: "AuditReady", Status: "True", Reason: "Ready", LastTransitionTime: "2026-12-25T00:00:00Z"}}
	p.org.Status.Scopes = map[string]string{"sandboxes": p.name + "-space"}
	must(t, admin.Status().Update(t.Context(), p.org))
	must(t, admin.Create(t.Context(), p.agent))
	three := int64(3)
	p.agent.Status.Audience = p.name + "-helper"
	p.agent.Status.Revisions = &v1alpha1.AgentStatusRevisions{Current: &v1alpha1.AgentStatusRevisionsCurrent{Number: &three, Template: "v3", Port: 8080, Sandboxes: []string{"one"}}}
	must(t, admin.Status().Update(t.Context(), p.agent))
	p.record("signin-", map[string]any{"format": 1, "orgUid": p.org.UID, "issuer": issuer, "keys": issuer, "algorithms": []string{"ES256"},
		"org": map[string]any{"from": "claims.org", "is": p.name}, "user": "claims.sub", "roles": "claims.roles", "person": "!claims.sub.startsWith('service-')"})
	p.record("policy-", map[string]any{"format": 1, "orgUid": p.org.UID, "hash": "hash-1", "agents": map[string]any{"helper": p.agent.UID},
		"spec": map[string]any{"agents": map[string]any{"helper": map[string]any{"roles": []string{"support"}}}}})

	p.server = &Server{Settings: Settings{Host: "agents.example.net", Longest: 20 * time.Second, PerUser: 10, PerMinute: 1000, PerReplica: 200},
		Look: func(f func(view.Now) error) error {
			if p.old.Load() {
				return view.ErrOld
			}
			return cluster.Look(f)
		},
		Check: checker.Check, Log: slog.New(slog.NewTextHandler(p.log, nil)), Decisions: p.decisions,
		Send: func(ctx context.Context, r sandboxes.Request) ([]byte, error) {
			p.sent.Add(1)
			p.last.Store(&r)
			if _, err := r.Headers("space", "one"); err != nil {
				return nil, &sandboxes.Refused{Answer: view.NotReady, Why: "headers"}
			}
			return []byte(`{"message":{"messageId":"m1","role":"ROLE_AGENT","parts":[{"text":"hi"}]}}`), nil
		},
		ID: func(a Asks) (string, error) { p.asked <- a; return "the-id", nil }, Context: contexts.For}
	p.http = httptest.NewServer(p.server)
	t.Cleanup(p.http.Close)
	eventually(t, "the records and the issuer's key", func() bool {
		var how *view.SignIn
		cluster.Look(func(n view.Now) error {
			if a := n.Agent(p.name, "helper"); a != nil && a.Status.Audience != "" && n.Denied(p.name, "helper", []string{"support"}) == nil {
				how = n.SignIn(p.name)
			}
			return nil
		})
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Authorization", "Bearer "+p.token(nil))
		_, err := checker.Check(r, how, p.agent.Status.Audience)
		return err == nil
	})
	return p
}

func (p *place) record(prefix string, v any) {
	p.Helper()
	b, _ := json.Marshal(v)
	must(p.T, admin.Create(p.Context(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: controllers, Name: prefix + p.name}, Data: map[string]string{"record": string(b)}}))
}

// token is ada's, who has the role, with these claims changed.
func (p *place) token(change map[string]any) string {
	p.Helper()
	now := time.Now().Unix()
	claims := map[string]any{"iss": issuer, "aud": p.name + "-helper", "sub": "ada-id", "roles": []string{"support"}, "org": p.name, "iat": now, "exp": now + 600}
	maps.Copy(claims, change)
	b, _ := json.Marshal(claims)
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: key, KeyID: "one"}}, nil)
	must(p.T, err)
	signed, err := s.Sign(b)
	must(p.T, err)
	out, err := signed.CompactSerialize()
	must(p.T, err)
	return out
}

const said = `{"message":{"messageId":"m1","role":"ROLE_USER","parts":[{"text":"a-private-question"}]}}`

type answer struct {
	status int
	body   string
	header http.Header
}

// reason is what an error in A2A's form names, as domain/reason. It's empty for any other text.
func (a answer) reason() string {
	var e struct {
		Error struct {
			Code    int
			Details []struct {
				Type           string `json:"@type"`
				Reason, Domain string
			}
		}
	}
	if json.Unmarshal([]byte(a.body), &e) != nil || e.Error.Code != a.status || len(e.Error.Details) != 1 || e.Error.Details[0].Type != "type.googleapis.com/google.rpc.ErrorInfo" {
		return ""
	}
	return e.Error.Details[0].Domain + "/" + e.Error.Details[0].Reason
}

// ask sends a request below the agent's address. The headers are pairs, and an empty value takes one away.
func (p *place) ask(method, path, token, body string, headers ...string) answer {
	p.Helper()
	r, err := http.NewRequestWithContext(p.Context(), method, p.http.URL+path, strings.NewReader(body))
	must(p.T, err)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("A2A-Version", "1.0")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i < len(headers); i += 2 {
		if r.Header.Add(headers[i], headers[i+1]); headers[i+1] == "" {
			r.Header.Del(headers[i])
		}
	}
	a, err := http.DefaultTransport.RoundTrip(r) // it follows no redirect
	must(p.T, err)
	defer a.Body.Close()
	b, err := io.ReadAll(a.Body)
	must(p.T, err)
	return answer{a.StatusCode, string(b), a.Header}
}

func (p *place) send(token string) answer {
	p.Helper()
	return p.ask("POST", "/"+p.name+"/helper/message:send", token, said)
}

func (p *place) is(a answer, status int, reason string) {
	p.Helper()
	if a.status != status || a.reason() != reason {
		p.Errorf("%d %s %s, and not %d %s", a.status, a.reason(), a.body, status, reason)
	}
}

func (p *place) sees(what string, so func(view.Now) bool) {
	p.Helper()
	eventually(p.T, what, func() (is bool) {
		cluster.Look(func(n view.Now) error { is = so(n); return nil })
		return is
	})
}

// router plays Substrate's, with one sandbox.
type router struct {
	mu       sync.Mutex
	requests []*http.Request
	bodies   []string
	reply    func(net.Conn)
	settings sandboxes.Settings
}

func newRouter(t *testing.T) *router {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "all"}, DNSNames: []string{"localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, c, c, k.Public(), k)
	must(t, err)
	secret, err := x509.MarshalPKCS8PrivateKey(k)
	must(t, err)
	both := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret})...)
	file := filepath.Join(t.TempDir(), "pair.pem")
	must(t, os.WriteFile(file, both, 0o600))
	pair, err := tls.X509KeyPair(both, both)
	must(t, err)
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{pair}})
	must(t, err)
	t.Cleanup(func() { l.Close() })
	_, port, _ := net.SplitHostPort(l.Addr().String())
	r := &router{settings: sandboxes.Settings{Router: "localhost:" + port, Certificate: file, Authorities: file}}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go r.serve(c)
		}
	}()
	return r
}

func (r *router) serve(c net.Conn) {
	defer c.Close()
	in := bufio.NewReader(c)
	for {
		q, err := http.ReadRequest(in)
		if err != nil {
			return
		}
		body, _ := io.ReadAll(q.Body)
		switch {
		case q.Method == http.MethodConnect:
			io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
		case q.URL.Path == "/healthz":
			io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
		default:
			r.mu.Lock()
			r.requests, r.bodies = append(r.requests, q), append(r.bodies, string(body))
			reply := r.reply
			r.mu.Unlock()
			if reply != nil {
				reply(c)
				return
			}
			io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nSet-Cookie: a=b\r\nX-Agent: yes\r\nContent-Length: 74\r\n\r\n"+`{"message":{"messageId":"m1","role":"ROLE_AGENT","parts":[{"text":"hi"}]}}`)
		}
	}
}

// through gives the place real sandboxes behind a router.
func (p *place) through() *router {
	p.Helper()
	r := newRouter(p.T)
	b, err := sandboxes.New(r.settings, cluster, slog.New(slog.DiscardHandler))
	must(p.T, err)
	p.server.Send = b.Send
	return r
}

// The whole path: the real view, the real checks and the real way to a sandbox.
func TestAMessageGoesThrough(t *testing.T) {
	p := newPlace(t, nil)
	r := p.through()
	token := p.token(nil)
	bad := []string{"Cookie", "a=b", "X-Forwarded-For", "10.0.0.1", "X-Envoy-Retry-On", "5xx", "Traceparent", "00-1-1-00", "Loopstrata-Request", "mine", "Loopstrata-Eval-Revision", "candidate", "X-New", "x"}
	before := time.Now()
	a := p.ask("POST", "/"+p.name+"/helper/message:send?x=y", token, strings.Replace(said, `{"message":{`, `{"tenant":"other","message":{"contextId":"c1",`, 1), append(bad, "Accept-Language", "de")...)
	if a.status != 200 || a.body != `{"message":{"messageId":"m1","role":"ROLE_AGENT","parts":[{"text":"hi"}],"contextId":"c1"}}` {
		t.Fatal(a, p.log)
	}
	conversation := contexts.For(string(p.org.UID), string(p.agent.UID), "ada-id", "c1")
	if len(r.requests) != 1 || r.bodies[0] != strings.Replace(said, `{"message":{`, `{"message":{"contextId":"`+conversation+`",`, 1) || r.requests[0].URL.String() != "/message:send" {
		t.Fatal("the agent got", r.requests, r.bodies)
	}
	got, trace := r.requests[0].Header, a.header.Get("Loopstrata-Trace")
	want := []string{"A2a-Version", "Accept", "Accept-Language", "Content-Length", "Content-Type", "Loopstrata-Request", "Traceparent", "X-Client-Trace-Id"}
	if names := slices.Sorted(maps.Keys(got)); !slices.Equal(names, want) {
		t.Error("the agent gets the headers", names)
	}
	if got.Get("Loopstrata-Request") != "the-id" || got.Get("Accept-Language") != "de" || got.Get("A2a-Version") != "1.0" {
		t.Error("the agent gets", got)
	}
	if got.Get("X-Client-Trace-Id") != trace { // Envoy then leaves 01 at the end of the next one
		t.Errorf("X-Client-Trace-Id is %q, and not the trace's id", got.Get("X-Client-Trace-Id"))
	}
	if s := strings.Split(got.Get("Traceparent"), "-"); len(s) != 4 || s[0] != "00" || s[1] != trace || len(trace) != 32 || len(s[2]) != 16 || s[3] != "01" {
		t.Error("the trace is", s, "and the user's", trace)
	}
	if id := <-p.asked; id.Sandbox != p.name+"-space/one" || id.Token != token || id.Trace != trace || id.Org != string(p.org.UID) || id.Agent != string(p.agent.UID) || id.Policy != "hash-1" || id.Expires.Before(before.Add(p.server.Longest)) || id.Expires.After(time.Now().Add(p.server.Longest)) {
		t.Error("the id is for", id)
	}
	want = []string{"Cache-Control", "Content-Length", "Content-Type", "Date", "Loopstrata-Trace", "X-Content-Type-Options"}
	if names := slices.Sorted(maps.Keys(a.header)); !slices.Equal(names, want) {
		t.Error("the user gets the headers", names)
	}
	if a.header.Get("Cache-Control") != "no-store" || a.header.Get("X-Content-Type-Options") != "nosniff" || a.header.Get("Content-Type") != "application/json" {
		t.Error("the user gets", a.header)
	}
	p.ask("POST", "/"+p.name+"/helper/message:send", token, said, "Accept-Language", strings.Repeat("de,", 100))
	if long := r.requests[1].Header; long.Get("Accept-Language") != "" {
		t.Error("the agent gets a long header", long)
	}
	eventually(t, "the log", func() bool { return strings.Contains(p.log.String(), trace) })
	for _, private := range []string{token, "a-private-question", "ada-id", "the-id", "ROLE_AGENT"} {
		if strings.Contains(p.log.String(), private) {
			t.Error("the log has", private)
		}
	}
	if l := p.log.String(); !strings.Contains(l, "sandbox=one") || !strings.Contains(l, "status=200") || p.decisions.String() != "" {
		t.Error("the logs are", l, p.decisions)
	}
}

// Ben can't get into Ada's conversation with its id: his agent gets another one.
func TestTwoUsersWithOneContextId(t *testing.T) {
	p := newPlace(t, nil)
	ask := func(user, context string) string {
		body := strings.Replace(said, `{"messageId"`, `{"contextId":"`+context+`","taskId":"adas-task","messageId"`, 1)
		if a := p.ask("POST", "/"+p.name+"/helper/message:send", p.token(map[string]any{"sub": user}), body); a.status != 200 {
			t.Fatal(a)
		}
		r := p.last.Load()
		if r.Context != context {
			t.Errorf("%s gets %q back", user, r.Context)
		}
		var m struct {
			Message struct{ ContextID, TaskID string }
		}
		must(t, json.Unmarshal(r.Message, &m))
		if m.Message.TaskID != "" {
			t.Error("the agent gets a task's id")
		}
		return m.Message.ContextID
	}
	ada, ben := ask("ada-id", "order-42"), ask("ben-id", "order-42")
	if ada == "" || ada == "order-42" || ada == ben {
		t.Errorf("the agent gets %q for Ada and %q for Ben", ada, ben)
	}
	if again := ask("ada-id", "order-42"); again != ada {
		t.Errorf("Ada's conversation isn't the same one: %q", again)
	}
	if stolen := ask("ben-id", ada); stolen == ada {
		t.Error("Ben gets into it with the id that the agent has")
	}
	if want := contexts.For(string(p.org.UID), string(p.agent.UID), "ada-id", "order-42"); ada != want {
		t.Errorf("%q isn't made of the uids: %q", ada, want)
	}
	if all := p.log.String() + p.decisions.String(); strings.Contains(all, "order-42") || strings.Contains(all, ada) {
		t.Error("a log has the conversation's id")
	}
}

func TestWhoGetsIn(t *testing.T) {
	p, other := newPlace(t, nil), newPlace(t, nil)
	first := ""
	for name, a := range map[string]answer{
		"nobody":              p.send(""),
		"another Org's user":  p.send(other.token(nil)),
		"for another agent":   p.send(p.token(map[string]any{"aud": p.name + "-second"})),
		"an agent itself":     p.send(p.token(map[string]any{"sub": "service-helper"})),
		"no such agent":       p.ask("POST", "/"+p.name+"/nobody/message:send", p.token(nil), said),
		"no such Org":         p.ask("POST", "/nowhere/helper/message:send", p.token(nil), said),
		"a 404 without token": p.ask("GET", "/"+p.name+"/helper/trigger", "", ""),
		"the card":            p.ask("GET", "/"+p.name+"/helper/.well-known/agent-card.json", "", ""),
		"the root":            p.ask("GET", "/", p.token(nil), ""),
		"two slashes":         p.ask("POST", "//"+p.name+"/helper/message:send", p.token(nil), said),
		"up and down":         p.ask("POST", "/"+other.name+"/../"+p.name+"/helper/message:send", p.token(nil), said),
		"an encoded slash":    p.ask("POST", "/"+p.name+"%2Fhelper/message:send", p.token(nil), said),
		"an encoded letter":   p.ask("POST", "/"+p.name+"/%68elper/message:send", p.token(nil), said),
		"upper case":          p.ask("POST", "/"+p.name+"/Helper/message:send", p.token(nil), said),
		"token in the query":  p.ask("POST", "/"+p.name+"/helper/message:send?access_token=x", p.token(nil), said),
	} {
		if p.is(a, 401, "loopstrata.org/NOT_SIGNED_IN"); a.header.Get("WWW-Authenticate") != "Bearer" {
			t.Error(name, "gets", a.header)
		}
		if first == "" {
			first = a.body
		}
		if a.body != first {
			t.Error(name, "can be told apart:", a.body)
		}
	}
	p.is(p.send(p.token(map[string]any{"roles": []string{"other"}})), 403, "loopstrata.org/ROLE_MISSING")
	p.is(p.send(p.token(map[string]any{"roles": []string{}})), 403, "loopstrata.org/ROLE_MISSING")
	if n := p.sent.Load() + other.sent.Load(); n != 0 {
		t.Error(n, "messages were sent")
	}

	lines := strings.Split(strings.TrimSpace(p.decisions.String()), "\n")
	if len(lines) != 17 {
		t.Error("the decision log has", len(lines), "entries")
	}
	for _, line := range lines {
		var e map[string]any
		must(t, json.Unmarshal([]byte(line), &e))
		if e["log"] != "decision" || e["decision"] != "refused" || e["count"] != 1.0 || len(e["trace"].(string)) != 32 || e["time"] == nil {
			t.Error("an entry is", line)
		}
		switch e["reason"] {
		case "NotSignedIn":
			if e["user"] != nil || e["agent"] != nil || e["policy"] != nil || e["org"] != nil && e["org"] != p.name {
				t.Error("an entry is", line)
			}
		case "RoleMissing":
			if e["user"] != "ada-id" || e["agent"] != "helper" || e["org"] != p.name || e["policy"] != "hash-1" || e["operation"] != "message:send" {
				t.Error("an entry is", line)
			}
		default:
			t.Error("an entry is", line)
		}
	}
	if strings.Contains(p.log.String(), "nowhere") || strings.Contains(p.log.String(), "nobody") {
		t.Error("the log names what doesn't exist:", p.log)
	}
	if s := p.decisions.String(); strings.Contains(s, "nowhere") || !strings.Contains(s, `"operation":"card"`) {
		t.Error("the decision log has", s)
	}
}

func TestWhatIsAtAnAddress(t *testing.T) {
	p := newPlace(t, nil)
	token := p.token(nil)
	for _, x := range []struct {
		method, path string
		status       int
		reason       string
	}{
		{"POST", "message:stream", 400, "a2a-protocol.org/UNSUPPORTED_OPERATION"},
		{"GET", "extendedAgentCard", 400, "a2a-protocol.org/UNSUPPORTED_OPERATION"},
		{"GET", "tasks", 400, "a2a-protocol.org/UNSUPPORTED_OPERATION"},
		{"GET", "tasks/1", 404, "a2a-protocol.org/TASK_NOT_FOUND"},
		{"POST", "tasks/1:cancel", 404, "a2a-protocol.org/TASK_NOT_FOUND"},
		{"GET", "tasks/1/pushNotificationConfigs", 404, "a2a-protocol.org/TASK_NOT_FOUND"},
		{"GET", "tasks/", 404, "loopstrata.org/NOT_FOUND"},
		{"GET", "message:send", 404, "loopstrata.org/NOT_FOUND"},
		{"POST", "message:send/", 404, "loopstrata.org/NOT_FOUND"},
		{"POST", "Message:send", 404, "loopstrata.org/NOT_FOUND"},
		{"POST", "message%3Asend", 404, "loopstrata.org/NOT_FOUND"},
		{"POST", "trigger", 404, "loopstrata.org/NOT_FOUND"},
		{"GET", "healthz", 404, "loopstrata.org/NOT_FOUND"},
		{"GET", "", 404, "loopstrata.org/NOT_FOUND"},
		{"POST", ".well-known/agent-card.json", 404, "loopstrata.org/NOT_FOUND"},
	} {
		t.Log(x.method, x.path)
		p.is(p.ask(x.method, "/"+p.name+"/helper/"+x.path, token, ""), x.status, x.reason)
	}
	const wrong = "a2a-protocol.org/VERSION_NOT_SUPPORTED"
	send := "/" + p.name + "/helper/message:send"
	p.is(p.ask("POST", send, token, said, "A2A-Version", ""), 400, wrong)
	p.is(p.ask("POST", send, token, said, "A2A-Version", "", "A2A-Version", "0.3"), 400, wrong)
	p.is(p.ask("POST", send, token, said, "A2A-Version", "1.0"), 400, wrong) // twice
	p.is(p.ask("POST", send+"?A2A-Version=0.3", token, said, "A2A-Version", ""), 400, wrong)
	if p.sent.Load() != 0 {
		t.Error("a message was sent")
	}
	if a := p.ask("POST", send+"?A2A-Version=1.0", token, said, "A2A-Version", ""); a.status != 200 {
		t.Error("the version in the address:", a)
	}
}

func TestTheCard(t *testing.T) {
	p := newPlace(t, nil)
	card := "/" + p.name + "/helper/.well-known/agent-card.json"
	a := p.ask("GET", card, p.token(nil), "", "A2A-Version", "") // who reads the card doesn't know the version yet
	want := `{"name":"helper","description":"It helps.","supportedInterfaces":[{"url":"https://agents.example.net/ORG/helper","protocolBinding":"HTTP+JSON","protocolVersion":"1.0"}],` +
		`"version":"3","capabilities":{"pushNotifications":false,"streaming":false},` +
		`"securitySchemes":{"user":{"httpAuthSecurityScheme":{"description":"A user's token for this agent, from ISSUER","scheme":"Bearer"}}},"securityRequirements":[{"schemes":{"user":{"list":[]}}}],` +
		`"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"],` +
		`"skills":[{"description":"It refunds.","id":"refunds","name":"refunds","tags":[]},{"description":"","id":"talk","name":"talk","tags":[]}]}`
	if got := strings.NewReplacer(p.name, "ORG", issuer, "ISSUER").Replace(a.body); a.status != 200 || got != want {
		t.Errorf("the card is %d\n%s, and not\n%s", a.status, got, want)
	}
	p.is(p.ask("GET", card, p.token(map[string]any{"roles": []string{"other"}}), ""), 403, "loopstrata.org/ROLE_MISSING")

	none := newPlace(t, func(_ *v1alpha1.Org, a *v1alpha1.Agent) { a.Spec.Card = nil })
	if a := none.ask("GET", "/"+none.name+"/helper/.well-known/agent-card.json", none.token(nil), ""); a.status != 200 || !strings.Contains(a.body, `"description":"","supp`) || !strings.Contains(a.body, `"skills":[]`) {
		t.Error("without a card in the Agent:", a)
	}
}

// The API server refuses such a card. One from before it did must not reach a model either.
func TestACardWithHiddenText(t *testing.T) {
	a := &v1alpha1.Agent{}
	for _, c := range []*v1alpha1.AgentCard{{Description: new("It helps.\U000E0041")}, {Skills: []v1alpha1.AgentCardSkill{{Name: "talk\U000E0041"}}}} {
		a.Spec.Card = c
		if b, err := cardText(a, "", ""); err != errHidden || b != nil {
			t.Errorf("%+q, %v", b, err)
		}
	}
}

func TestWhatStopsAMessage(t *testing.T) {
	const notReady = "loopstrata.org/NOT_READY"
	refuses := func(p *place, status int, reason, why string) answer {
		p.Helper()
		a := p.send(p.token(nil))
		p.is(a, status, reason)
		if p.sent.Load() != 0 {
			p.Error("a message was sent")
		}
		eventually(p.T, "the log has "+why, func() bool { return strings.Contains(p.log.String(), why) })
		return a
	}
	t.Run("a Hold", func(t *testing.T) {
		p := newPlace(t, nil)
		must(t, admin.Create(t.Context(), &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: "stop"}, Spec: v1alpha1.HoldSpec{Agent: "helper", Reason: "It refunds too much.", By: "boris"}}))
		p.sees("the Hold", func(n view.Now) bool { return n.Stopped(p.name, "helper") != nil })
		if a := refuses(p, 403, "loopstrata.org/HELD", "stopped"); !strings.Contains(a.body, "It refunds too much.") || strings.Contains(a.body, "boris") {
			t.Error("it says", a.body)
		}
		if a := p.send(p.token(map[string]any{"roles": []string{"other"}})); a.reason() != "loopstrata.org/ROLE_MISSING" || strings.Contains(a.body, "refunds") {
			t.Error("without the role, it says", a.body)
		}
		if l := p.log.String(); strings.Contains(l, "refunds") {
			t.Error("the log has the reason:", l)
		}
	})
	t.Run("an old view", func(t *testing.T) {
		p := newPlace(t, nil)
		p.old.Store(true)
		refuses(p, 503, notReady, "old view")
		p.is(p.send(""), 503, notReady)
	})
	t.Run("a view that gets old after the token's check", func(t *testing.T) {
		p := newPlace(t, nil)
		check := p.server.Check
		p.server.Check = func(r *http.Request, how *view.SignIn, audience string) (*tokens.User, error) {
			defer p.old.Store(true)
			return check(r, how, audience)
		}
		refuses(p, 503, notReady, "old view")
	})
	t.Run("an Agent that's made again after the token's check", func(t *testing.T) {
		p := newPlace(t, nil)
		check := p.server.Check
		p.server.Check = func(r *http.Request, how *view.SignIn, audience string) (*tokens.User, error) {
			must(t, admin.Delete(t.Context(), p.agent))
			p.sees("that it's gone", func(n view.Now) bool { return n.Agent(p.name, "helper") == nil })
			return check(r, how, audience)
		}
		refuses(p, 503, notReady, "deleted")
	})
	t.Run("another Agent of that name after the token's check", func(t *testing.T) {
		p := newPlace(t, nil)
		check := p.server.Check
		p.server.Check = func(r *http.Request, how *view.SignIn, audience string) (*tokens.User, error) {
			again := &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: "helper"}, Spec: p.agent.Spec}
			must(t, admin.Delete(t.Context(), p.agent))
			must(t, admin.Create(t.Context(), again))
			p.sees("the new one", func(n view.Now) bool { a := n.Agent(p.name, "helper"); return a != nil && a.UID == again.UID })
			return check(r, how, audience)
		}
		refuses(p, 503, notReady, "deleted")
	})
	t.Run("a view that gets old while a connection is open", func(t *testing.T) {
		p := newPlace(t, nil)
		c, err := net.Dial("tcp", p.http.Listener.Addr().String())
		must(t, err)
		defer c.Close()
		in := bufio.NewReader(c)
		for _, want := range []int{200, 503} {
			fmt.Fprintf(c, "GET /%s/helper/.well-known/agent-card.json HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\n\r\n", p.name, p.token(nil))
			a, err := http.ReadResponse(in, nil)
			must(t, err)
			if io.Copy(io.Discard, a.Body); a.StatusCode != want {
				t.Error("it says", a.Status)
			}
			p.old.Store(true)
		}
	})
	t.Run("an audit", func(t *testing.T) {
		p := newPlace(t, func(o *v1alpha1.Org, _ *v1alpha1.Agent) {
			o.Spec.Audit = &v1alpha1.OrgAudit{Record: "calls", Retain: "720h", Readers: []string{"other"}}
		})
		refuses(p, 503, notReady, "audit")
		if a := p.ask("GET", "/"+p.name+"/helper/.well-known/agent-card.json", p.token(nil), ""); a.status != 200 {
			t.Error("the card:", a)
		}
	})
	// The agents don't need the trace store, and a user's token is checked with the keys that the proxy has. docs/CONTROLLER.md#when-something-is-down
	for _, down := range []string{"TracesReady", "IdentityReady"} {
		t.Run("an Org that isn't "+down, func(t *testing.T) {
			p := newPlace(t, nil)
			p.org.Status.Conditions = []status.Condition{{Type: down, Status: "False", Reason: "NoAnswer", LastTransitionTime: "2026-12-25T00:00:00Z"},
				{Type: "AuditReady", Status: "Unknown", Reason: "Waiting", LastTransitionTime: "2026-12-25T00:00:00Z"}}
			must(t, admin.Status().Update(t.Context(), p.org))
			p.sees("the conditions", func(n view.Now) bool { return n.Org(p.name).Status.Conditions[0].Type == down })
			if a := p.send(p.token(nil)); a.status != 200 {
				t.Error("it refuses:", a)
			}
		})
	}
	t.Run("another archetype", func(t *testing.T) {
		refuses(newPlace(t, func(_ *v1alpha1.Org, a *v1alpha1.Agent) { a.Spec.Archetype = "session" }), 503, notReady, "archetype")
	})
	t.Run("no revision", func(t *testing.T) {
		p := newPlace(t, nil)
		p.agent.Status.Revisions = nil
		must(t, admin.Status().Update(t.Context(), p.agent))
		p.sees("no revision", func(n view.Now) bool { return n.Agent(p.name, "helper").Status.Revisions == nil })
		refuses(p, 503, notReady, "no revision")
	})
	t.Run("an id that can't be made", func(t *testing.T) {
		p := newPlace(t, nil)
		r := p.through()
		p.server.ID = func(Asks) (string, error) { return "", errors.New("no") }
		p.is(p.send(p.token(nil)), 503, notReady)
		if len(r.requests) != 0 {
			t.Error("the agent got the message")
		}
	})
	t.Run("a bad message", func(t *testing.T) {
		p := newPlace(t, nil)
		at := "/" + p.name + "/helper/message:send"
		p.is(p.ask("POST", at, p.token(nil), "{}"), 400, "loopstrata.org/BAD_MESSAGE")
		p.is(p.ask("POST", at, p.token(nil), strings.Repeat(" ", 1<<20+1)), 413, "loopstrata.org/TOO_LARGE")
		if p.sent.Load() != 0 || p.decisions.String() != "" {
			t.Error("a message was sent, or it's in the decision log")
		}
	})
	t.Run("a slow message", func(t *testing.T) {
		p := newPlace(t, nil)
		p.server.receive = 300 * time.Millisecond
		c, err := net.Dial("tcp", p.http.Listener.Addr().String())
		must(t, err)
		defer c.Close()
		fmt.Fprintf(c, "POST /%s/helper/message:send HTTP/1.1\r\nHost: x\r\nA2A-Version: 1.0\r\nContent-Type: application/json\r\nAuthorization: Bearer %s\r\nContent-Length: 100\r\n\r\n{", p.name, p.token(nil))
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		a, err := http.ReadResponse(bufio.NewReader(c), nil)
		must(t, err)
		if a.StatusCode != 400 || p.sent.Load() != 0 {
			t.Error("it says", a.Status)
		}
	})
}

func TestEachAnswerOfASandbox(t *testing.T) {
	p := newPlace(t, nil)
	hold := &v1alpha1.Hold{Spec: v1alpha1.HoldSpec{Reason: "It refunds too much."}}
	for _, x := range []struct {
		no       *sandboxes.Refused
		status   int
		reason   string
		has      string
		acted    bool
		decision bool
	}{
		{&sandboxes.Refused{Answer: view.NotReady}, 503, "NOT_READY", "", false, false},
		{&sandboxes.Refused{Answer: view.Held, Hold: hold}, 403, "HELD", `"holdReason":"It refunds too much."`, false, true},
		{&sandboxes.Refused{Answer: view.NotGranted}, 403, "NOT_GRANTED", "", false, true},
		{&sandboxes.Refused{Answer: view.RoleMissing}, 403, "ROLE_MISSING", "", false, true},
		{&sandboxes.Refused{Answer: sandboxes.LimitReached}, 429, "LIMIT_REACHED", "", false, true},
		{&sandboxes.Refused{Answer: sandboxes.Interrupted, Hold: hold}, 502, "INTERRUPTED", `"holdReason":"It refunds too much."`, true, false},
		{&sandboxes.Refused{Answer: sandboxes.TooSlow}, 504, "TOO_SLOW", "", true, false},
		{&sandboxes.Refused{Answer: sandboxes.AgentFailed, Word: "NoSuchOrder"}, 502, "AGENT_FAILED", `"agentError":"NoSuchOrder"`, true, false},
	} {
		p.server.Send = func(context.Context, sandboxes.Request) ([]byte, error) { return nil, x.no }
		before := p.decisions.String()
		a := p.send(p.token(nil))
		p.is(a, x.status, "loopstrata.org/"+x.reason)
		if !strings.Contains(a.body, x.has) || strings.Contains(a.body, "may have acted") != x.acted {
			t.Error(x.no.Answer, "says", a.body)
		}
		if entry := strings.TrimPrefix(p.decisions.String(), before); (entry != "") != x.decision || x.decision && !strings.Contains(entry, `"reason":"`+x.no.Answer+`"`) {
			t.Error(x.no.Answer, "is in the decision log as", entry)
		}
		if (a.header.Get("Retry-After") == "1") != (x.status == 429) {
			t.Error(x.no.Answer, "has Retry-After", a.header.Get("Retry-After"))
		}
	}
}

func TestWhenARequestTakesLong(t *testing.T) {
	p := newPlace(t, nil)
	r := p.through()
	hangs := make(chan struct{}, 2)
	r.reply = func(c net.Conn) { hangs <- struct{}{}; io.Copy(io.Discard, c) } // until the proxy closes it
	p.server.Longest = time.Second
	began := time.Now()
	p.is(p.send(p.token(nil)), 504, "loopstrata.org/TOO_SLOW")
	if took := time.Since(began); took < time.Second || took > 5*time.Second {
		t.Error("it took", took)
	}
	<-hangs

	// The client leaves, longer after its message than the message may take.
	p.server.Longest, p.server.receive = 20*time.Second, 300*time.Millisecond
	ctx, leave := context.WithCancel(t.Context())
	q, _ := http.NewRequestWithContext(ctx, "POST", p.http.URL+"/"+p.name+"/helper/message:send", strings.NewReader(said))
	q.Header = http.Header{"Authorization": {"Bearer " + p.token(nil)}, "A2a-Version": {"1.0"}, "Content-Type": {"application/json"}}
	left := make(chan error, 1)
	go func() { _, err := http.DefaultTransport.RoundTrip(q); left <- err }()
	<-hangs
	time.Sleep(600 * time.Millisecond)
	if strings.Contains(p.log.String(), "client left") {
		t.Error("it takes the end of the message's time for a client that left")
	}
	leave()
	<-left
	eventually(t, "the request ends", func() bool { return strings.Contains(p.log.String(), "client left") })
}

func TestTheLimits(t *testing.T) {
	p := newPlace(t, nil)
	p.server.PerUser, p.server.PerMinute = 2, 4
	in, out := make(chan struct{}, 10), make(chan struct{})
	p.server.Send = func(context.Context, sandboxes.Request) ([]byte, error) {
		in <- struct{}{}
		<-out
		return []byte("{}"), nil
	}
	var all sync.WaitGroup
	for range 2 {
		all.Go(func() { p.send(p.token(nil)) })
	}
	<-in
	<-in
	const full = "loopstrata.org/LIMIT_REACHED"
	p.is(p.send(p.token(nil)), 429, full)
	// Another user isn't affected.
	all.Go(func() { p.send(p.token(map[string]any{"sub": "ben-id"})) })
	<-in
	close(out)
	all.Wait()
	// One that's refused for its role counts too.
	p.is(p.send(p.token(map[string]any{"roles": []string{}})), 403, "loopstrata.org/ROLE_MISSING")
	if a := p.send(p.token(nil)); a.status != 200 {
		t.Error("the fourth:", a)
	}
	a := p.send(p.token(nil))
	p.is(a, 429, full)
	if s := a.header.Get("Retry-After"); len(s) != 2 {
		t.Error("ask again in", s)
	}
	if !strings.Contains(p.decisions.String(), `"user":"ada-id","operation":"message:send","decision":"refused","reason":"LimitReached"`) {
		t.Error("the decision log has", p.decisions)
	}
}

func TestPlaces(t *testing.T) {
	now := time.Now()
	l := newLimits(Settings{PerUser: 100, PerMinute: 100, PerReplica: 4})
	take := func(org string, several bool) func() {
		done, wait := l.take(caller{org, "helper", "ada"}, several, now)
		if (done == nil) != (wait > 0) {
			t.Error("no place, and to wait", wait)
		}
		return done
	}
	one, two := take("a", true), take("a", true)
	if one == nil || two == nil || take("a", true) != nil {
		t.Error("an Org gets half of the places, and no more")
	}
	three, four := take("b", true), take("b", true)
	if three == nil || four == nil || take("c", true) != nil {
		t.Error("the replica has 4 places")
	}
	one()
	one() // a place is given back once
	if take("c", true) == nil || take("c", true) != nil {
		t.Error("one place got free")
	}
	l = newLimits(Settings{PerUser: 100, PerMinute: 100, PerReplica: 4})
	for range 4 {
		if take("a", false) == nil {
			t.Error("the only Org gets all places")
		}
	}

	// A minute later, a user has all again. Who left is forgotten.
	l = newLimits(Settings{PerUser: 100, PerMinute: 2, PerReplica: 100})
	a, b := take("a", true), take("a", true)
	if _, wait := l.take(caller{"a", "helper", "ada"}, true, now.Add(20*time.Second)); wait != 40*time.Second {
		t.Error("to wait", wait)
	}
	a()
	b()
	now = now.Add(time.Minute)
	if take("b", true); len(l.users) != 2 {
		t.Error("it knows", l.users)
	}
	now = now.Add(time.Minute + 1)
	if take("a", true) == nil || len(l.users) != 2 { // b's is under way
		t.Error("it knows", l.users)
	}
	take("d", true)()
	now = now.Add(2 * time.Minute)
	if take("c", true); len(l.users) != 3 || l.all != 3 || len(l.orgs) != 3 {
		t.Error("what's under way is forgotten:", l.users, l.orgs)
	}
}

func TestSettings(t *testing.T) {
	good := Settings{Host: "agents.example.net:8443", Longest: MaxLongest, PerUser: 1, PerMinute: 1, PerReplica: 1}
	must(t, good.Good())
	for name, change := range map[string]func(*Settings){
		"no host":       func(s *Settings) { s.Host = "" },
		"an address":    func(s *Settings) { s.Host = "https://agents.example.net" },
		"more than 5 m": func(s *Settings) { s.Longest += time.Second },
		"no time":       func(s *Settings) { s.Longest = 0 },
		"no user":       func(s *Settings) { s.PerUser = 0 },
		"no minute":     func(s *Settings) { s.PerMinute = 0 },
		"no place":      func(s *Settings) { s.PerReplica = 0 },
	} {
		s := good
		if change(&s); s.Good() == nil {
			t.Error(name, "is taken")
		}
	}
}

// The metrics count each answer, and name only an Org and an agent that exist. Nobody can make a label with an address or a token.
func TestTheMetrics(t *testing.T) {
	p := newPlace(t, nil)
	p.server.Metrics = metrics.New(metrics.Now{Age: func() time.Duration { return 7 * time.Second }, Unread: func() int { return 2 }, Limit: 200})
	in, out := make(chan struct{}, 1), make(chan struct{})
	at := p.server.Send
	p.server.Send = func(ctx context.Context, r sandboxes.Request) ([]byte, error) {
		in <- struct{}{}
		<-out
		return at(ctx, r)
	}
	text := func() string {
		w := httptest.NewRecorder()
		p.server.Metrics.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
		return w.Body.String()
	}
	has := func(lines ...string) {
		t.Helper()
		for _, line := range lines {
			eventually(t, line, func() bool { return strings.Contains(text(), "\n"+line+"\n") })
		}
	}
	good := p.token(nil)
	var all sync.WaitGroup
	all.Go(func() { p.send(good) })
	<-in
	has(`loopstrata_proxy_requests_under_way{org="`+p.name+`"} 1`, "loopstrata_proxy_requests_under_way_limit 200", "loopstrata_proxy_view_age_seconds 7", "loopstrata_proxy_issuers_unread 2")
	close(out)
	all.Wait()

	const body = `{"message":{"messageId":"1","role":"ROLE_USER","parts":[{"text":"private"}]}}`
	p.is(p.send(p.token(map[string]any{"roles": []string{"made-up-role"}, "sub": "ben-id"})), 403, "loopstrata.org/ROLE_MISSING")
	p.is(p.send("made-up-token"), 401, "loopstrata.org/NOT_SIGNED_IN")
	for _, path := range []string{"/" + p.name + "/made-up-agent/message:send", "/made-up-org/helper/message:send", "/made-up-path", "/" + p.name + "/helper/made-up-operation"} {
		p.ask("POST", path, good, body)
	}
	requests := func(org, agent, answer string, n int) string {
		return fmt.Sprintf("loopstrata_proxy_requests_total{agent=%q,answer=%q,org=%q} %d", agent, answer, org, n)
	}
	has(requests(p.name, "helper", metrics.Answered, 1), requests(p.name, "helper", view.RoleMissing, 1), requests(p.name, "helper", notFound, 1),
		requests(p.name, "", notSignedIn, 2), requests("", "", notSignedIn, 2),
		`loopstrata_proxy_request_duration_seconds_count{operation="message:send"} 5`, `loopstrata_proxy_request_duration_seconds_count{operation=""} 2`,
		"loopstrata_proxy_added_seconds_count 1", `loopstrata_proxy_requests_under_way{org="`+p.name+`"} 0`)
	for _, secret := range []string{"made-up", "ada-id", "ben-id", "private", good, "the-id"} {
		if strings.Contains(text(), secret) {
			t.Error("the metrics have", secret)
		}
	}
}
