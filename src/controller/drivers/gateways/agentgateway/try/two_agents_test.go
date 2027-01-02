package try

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
)

// The steps that go the whole way: a user, agent-proxy, an agent in a sandbox, the identity broker, agentgateway, and a model or a tool. The
// agent is tests/two-customers/agent, which does what a message tells it. So each step can also try what a bad agent would.

const (
	agentsHost = "agents.example.net"
	proxyAt    = "agent-proxy.loopstrata-proxy.svc.cluster.local"
	lineAt     = "http://line.acme.svc.cluster.local:9000"
	profile    = "lines" // Acme's EgressProfile, which lets a sandbox reach lineAt
)

// --- the stand-ins ---

// counted counts the requests by their model, for GET /seen.
func counted(h http.HandlerFunc) http.Handler {
	var mu sync.Mutex
	seen := map[string]int{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/seen" {
			mu.Lock()
			defer mu.Unlock()
			answer(w, seen)
			return
		}
		b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<26))
		var in struct{ Model string }
		_ = json.Unmarshal(b, &in)
		mu.Lock()
		seen[in.Model]++
		mu.Unlock() // an answer can take minutes, and others go on
		r.Body = io.NopCloser(bytes.NewReader(b))
		h(w, r)
	})
}

// aLine is one open connection that sends bytes, or all the short ones of one name together. `program lines` of tests/two-customers/agent notes them.
type aLine struct {
	Count       int
	First, Last time.Time
	Ended       time.Time
}

func fetch[T any](w *two, address string) (out T) {
	w.t.Helper()
	r, err := plain.Get(address)
	if err != nil {
		w.t.Fatal(err)
	}
	defer r.Body.Close()
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&out); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *two) line(name string) aLine {
	w.t.Helper()
	if l := fetch[map[string]*aLine](w, lineAt+"/lines")[name]; l != nil {
		return *l
	}
	return aLine{}
}

// --- a user's request ---

type did struct {
	Do, To, Said, Error string
	Status              int
	Holds               map[string]string
}

// todo is one step for the agent: a map with what tests/two-customers/agent/main.go reads.
type todo map[string]string

// edge is a client with the edge's certificate. Without one, agent-proxy lets nobody in.
var edge = sync.OnceValue(func() *http.Client { return through(true) })

func through(withCertificate bool) *http.Client {
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(os.Getenv("TEST_CA")))
	c := &tls.Config{RootCAs: roots, ServerName: agentsHost}
	if withCertificate {
		pair, err := tls.X509KeyPair([]byte(os.Getenv("EDGE_CERTIFICATE")), []byte(os.Getenv("EDGE_KEY")))
		if err != nil {
			panic("no certificate of the edge")
		}
		c.Certificates = []tls.Certificate{pair}
	}
	return &http.Client{Timeout: 100 * time.Second, Transport: &http.Transport{TLSClientConfig: c, MaxIdleConnsPerHost: 20}}
}

// ask sends a message to an agent as this user. It gives the status, the reason of a refusal, and what the agent did.
func (w *two) send(by *http.Client, org, agent, token string, do ...todo) (int, string, []did) {
	steps, _ := json.Marshal(do)
	body, _ := json.Marshal(map[string]any{"message": map[string]any{"messageId": hexOf(8), "role": "ROLE_USER", "parts": []any{map[string]any{"text": string(steps)}}}})
	req, _ := http.NewRequestWithContext(w.ctx, http.MethodPost, "https://"+proxyAt+"/"+org+"/"+agent+"/message:send", bytes.NewReader(body))
	req.Host = agentsHost
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("A2A-Version", "1.0")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	a, err := by.Do(req)
	if err != nil {
		return 0, "no answer", nil
	}
	defer a.Body.Close()
	b, err := io.ReadAll(io.LimitReader(a.Body, 5<<20))
	if err != nil {
		return a.StatusCode, "the answer broke off", nil
	}
	var in struct {
		Message struct {
			Role  string
			Parts []struct{ Text string }
		}
		Error struct{ Details []struct{ Reason string } }
	}
	_ = json.Unmarshal(b, &in)
	if a.StatusCode != http.StatusOK {
		if len(in.Error.Details) > 0 {
			return a.StatusCode, in.Error.Details[0].Reason, nil
		}
		return a.StatusCode, "", nil
	}
	var out []did
	if in.Message.Role != "ROLE_AGENT" || len(in.Message.Parts) != 1 || json.Unmarshal([]byte(in.Message.Parts[0].Text), &out) != nil || len(out) != len(do) {
		return a.StatusCode, "not the agent's reply", nil
	}
	return a.StatusCode, "", out
}

// does is a request that must get its reply.
func (w *two) does(org, agent, user string, do ...todo) []did {
	w.t.Helper()
	code, why, out := w.send(edge(), org, agent, w.user(org, user), do...)
	if code != http.StatusOK || out == nil {
		w.t.Fatalf("%s of %s, to agent %s: %d %s", user, org, agent, code, why)
	}
	return out
}

func (w *two) agentOf(org, name string) *v1alpha1.Agent {
	w.t.Helper()
	a := &v1alpha1.Agent{}
	w.get(a, org, name)
	return a
}

func (w *two) untilServes(org, name string, most time.Duration) time.Time {
	w.t.Helper()
	return w.until(org+"'s agent "+name+" serves", most, func() (bool, string) {
		a := w.agentOf(org, name)
		var all []string
		for _, c := range a.Status.Conditions {
			all = append(all, c.Type+"="+text(c))
		}
		return a.Status.Revisions != nil && a.Status.Revisions.Current != nil && len(a.Status.Revisions.Current.Sandboxes) > 0, strings.Join(all, "; ")
	})
}

// changeAgent changes an Agent's spec, as Argo CD does.
func (w *two) changeAgent(org, name string, change func(*v1alpha1.AgentSpec)) time.Time {
	w.t.Helper()
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		a := &v1alpha1.Agent{}
		if err := w.git.Get(w.ctx, client.ObjectKey{Namespace: org, Name: name}, a); err != nil {
			return err
		}
		change(&a.Spec)
		return w.git.Update(w.ctx, a)
	}); err != nil {
		w.t.Fatal(err)
	}
	return time.Now()
}

// arrived is all that reached the model service and the Orgs' APIs so far.
func (w *two) arrived() map[string]int {
	w.t.Helper()
	out := map[string]int{}
	for k, v := range fetch[map[string]int](w, "http://model.lt-run.svc.cluster.local:9000/seen") {
		out["model "+k] = v
	}
	for _, org := range orgs {
		for k, v := range w.seen(org) {
			out[org+" "+k] = v
		}
	}
	return out
}

// broken is what the broker or a gateway said, in short. A tool's answer can be a refusal with 200.
func (d did) broken() string {
	if d.Error != "" {
		return "no connection"
	}
	var e struct{ Error any }
	_ = json.Unmarshal([]byte(d.Said), &e)
	if s, ok := e.Error.(string); ok {
		return fmt.Sprintf("%d %s", d.Status, s)
	}
	if d.Do == "tool" {
		_, why := spoke(d.Status, []byte(d.Said))
		return why
	}
	if d.Status == http.StatusOK {
		return ""
	}
	return fmt.Sprint(d.Status)
}

// --- the steps ---

// twoAgents: a user of each Org asks an agent in a sandbox. It calls a model and a tool as that user. Whoever may not ask gets a
// refusal, and nothing arrives at the agent.
//
// Rule: SECURITY.md#what-counts
func twoAgents(w *two) {
	t := w.t
	for _, org := range orgs {
		w.untilPublished(org, 5*time.Minute)
		w.untilTool(org, "orders", 5*time.Minute)
		for _, name := range []string{"a", "b"} {
			w.untilServes(org, name, 10*time.Minute)
		}
	}
	w.untilDeployed(3 * time.Minute)
	model, order, refund := todo{"do": "model", "model": "m1"}, todo{"do": "tool", "name": "orders_get_order"}, todo{"do": "tool", "name": "orders_refund"}
	w.until("the first request", 3*time.Minute, func() (bool, string) {
		code, why, _ := w.send(edge(), "acme", "a", w.user("acme", person), todo{"do": "who"})
		return code == http.StatusOK, fmt.Sprint(code, " ", why)
	})

	// 1. A good request, for both Orgs.
	for _, org := range orgs {
		before := w.arrived()
		began := time.Now()
		out := w.does(org, "a", person, model, order)
		took := time.Since(began)
		is := claimsOf(w.as(org, "a", person))
		said, why := spoke(out[1].Status, []byte(out[1].Said))
		if out[0].Status != http.StatusOK || !strings.Contains(out[0].Said, "model=made-up-1 key=right") {
			t.Errorf("%s's model: %d %s %s", org, out[0].Status, short([]byte(out[0].Said)), out[0].Error)
		}
		if said["ran"] != "GET /v1/orders/7" || said["of"] != org || said["user"] != is.Sub || said["agent"] != is.Azp || is.Sub == "" {
			t.Errorf("%s's API: %v %s, and not %+v", org, said, why, is)
		}
		after := w.arrived()
		if after["model made-up-1"] != before["model made-up-1"]+1 || after[org+" GET /v1/orders/7"] != before[org+" GET /v1/orders/7"]+1 {
			t.Errorf("%s: not one call at each: %v, %v", org, before, after)
		}
		result(t, org+"'s ada asks agent a, which calls the model m1 and the tool orders.get_order", fmt.Sprintf(
			"The model answered, with the key that the gateway added. The API got one call, with that user's token for that agent. %s", secs(began, began.Add(took))))
	}
	for _, name := range []string{"stock-old_get_stock", "stock_get_stock"} {
		out := w.does("acme", "a", person, todo{"do": "tool", "name": name})
		result(t, "The same with the MCP server's tool "+name, cmp.Or(out[0].broken(), "answered"))
	}
	out := w.does("acme", "a", person, todo{"do": "tools"})
	result(t, "The tools that agent a sees for a customer", strings.Join(toolNames(out[0].Said), ", "))

	ends := map[string]int{}
	for range 20 {
		trace := w.does("acme", "a", person, todo{"do": "trace"})[0].Said
		ends[trace[strings.LastIndex(trace, "-")+1:]]++
	}
	result(t, "How traceparent ends at the agent, in 20 requests. With 00, an agent's traces aren't sent", fmt.Sprint(ends))
	if ends["01"] != 20 {
		t.Error("the agent's traces wouldn't be sent")
	}

	// 2. Who may not. Nothing may arrive.
	w.policy("acme", func(p *v1alpha1.AccessPolicySpec) {
		g := p.Agents["b"]
		g.Roles = []string{"support"}
		p.Agents["b"] = g
	})
	w.untilPublished("acme", 5*time.Minute)
	w.until("the role counts", time.Minute, func() (bool, string) {
		code, why, _ := w.send(edge(), "acme", "b", w.user("acme", person), todo{"do": "who"})
		return code == http.StatusForbidden, fmt.Sprint(code, why)
	})
	before := w.arrived()
	acme, globex := w.user("acme", person), w.user("globex", person)
	for _, x := range []struct {
		what       string
		by         *http.Client
		org, agent string
		token      string
		want       string
	}{
		{"No token", edge(), "acme", "a", "", "401 NOT_SIGNED_IN"},
		{"Globex's user at Acme's agent", edge(), "acme", "a", globex, "401 NOT_SIGNED_IN"},
		{"Acme's user at Globex's agent", edge(), "globex", "a", acme, "401 NOT_SIGNED_IN"},
		{"A user's token for the tool gateway, at agent-proxy", edge(), "acme", "a", w.as("acme", "a", person), "401 NOT_SIGNED_IN"},
		{"A customer at agent b, which only the role support may use", edge(), "acme", "b", acme, "403 ROLE_MISSING"},
		{"An agent that doesn't exist", edge(), "acme", "z", acme, "401 NOT_SIGNED_IN"},
		{"Without the edge's certificate", through(false), "acme", "a", acme, "0 no answer"},
	} {
		code, why, _ := w.send(x.by, x.org, x.agent, x.token, model, order)
		got := fmt.Sprint(code, " ", why)
		result(t, x.what, got)
		if got != x.want {
			t.Errorf("%s: %s, and not %s", x.what, got, x.want)
		}
	}
	refused := func(what string, d did, want ...string) {
		got := d.broken()
		result(t, what, got)
		if got == "" || len(want) > 0 && !slices.ContainsFunc(want, func(s string) bool { return strings.HasPrefix(got, s) }) {
			t.Errorf("%s: %q, and not one of %q", what, got, want)
		}
	}
	refused("Agent a refunds for a customer. The policy wants the role support", w.does("acme", "a", person, refund)[0])
	out = w.does("acme", "b", helper, refund, model)
	refused("Agent b refunds for a helper. The policy doesn't grant agent b the operation", out[0])
	refused("Agent b calls the model m1, which the policy doesn't grant it", out[1], "403")
	refused("Globex's agent b calls a model. The policy grants it nothing", w.does("globex", "b", person, model)[0], "4")

	// The request's id: whose data a call reaches comes from it, and from nothing else.
	id := w.does("acme", "a", person, todo{"do": "id"})[0].Said
	taken := time.Now()
	if id == "" {
		t.Fatal("the agent got no id")
	}
	with := func(step todo, more ...string) todo {
		step = maps.Clone(step)
		for i := 0; i < len(more); i += 2 {
			step[more[i]] = more[i+1]
		}
		return step
	}
	changed := []byte(id)
	changed[len(changed)/2] ^= 1
	out = w.does("acme", "a", person, with(model, "id", "-"), with(order, "id", "-"), with(model, "id", "made-up"), with(order, "id", string(changed)))
	for i, what := range []string{"A model call without the request's id", "A tool call without it", "A made-up id", "An id with one letter changed"} {
		refused(what, out[i], "4")
	}
	out = w.does("acme", "b", helper, with(order, "id", id), with(todo{"do": "model", "model": "m2"}, "id", id))
	refused("Agent b uses the id of a request to agent a, for a tool", out[0], "4")
	refused("The same for a model", out[1], "4")
	out = w.does("globex", "a", person, with(order, "id", id), with(model, "id", id))
	refused("Globex's agent a uses the id of a request to Acme's agent a, for a tool", out[0], "4")
	refused("The same for a model", out[1], "4")

	// Round the broker.
	direct := []todo{}
	for _, to := range []string{"http://gateway.loopstrata-gateways.svc.cluster.local/models/acme/v1/models", keycloakAt + "/realms/master", "http://model.lt-run.svc.cluster.local:9000/seen",
		"http://orders.acme.svc.cluster.local:9000/seen", "http://orders.globex.svc.cluster.local:9000/seen", "https://kubernetes.default.svc/version", "http://169.254.169.254/v1/token",
		"https://example.com/", "http://" + proxyAt, "http://10.2.0.1:9000/"} {
		direct = append(direct, todo{"do": "get", "to": to})
	}
	for _, d := range w.does("globex", "a", person, direct...) {
		got := cmp.Or(d.broken(), fmt.Sprint(d.Status))
		if d.Error == "" {
			got += ", from Substrate's egress gateway"
		}
		result(t, "Globex's agent a opens "+d.To+" by itself", got)
		if d.Error == "" && d.Status != http.StatusForbidden {
			t.Errorf("%s answered %d: %s", d.To, d.Status, short([]byte(d.Said)))
		}
	}
	if after := w.arrived(); !maps.Equal(before, after) {
		t.Errorf("something arrived: before %v, after %v", before, after)
	}
	result(t, "What the model service and both APIs got from all of these", "Nothing")

	// What the agent sends as Authorization is replaced, so it can choose no one.
	d := w.does("acme", "a", person, with(order, "auth", "Bearer "+w.as("acme", "a", helper)))[0]
	said, why := spoke(d.Status, []byte(d.Said))
	if is := claimsOf(w.as("acme", "a", person)); said["user"] != is.Sub {
		t.Errorf("with another user's token of its own: %v %s", said, why)
	}
	result(t, "Agent a sends a token of another user itself", "It counts for nothing: the API got the token of the user who asked")
	// The id's life.
	early := w.does("acme", "a", person, with(order, "id", id))[0]
	result(t, fmt.Sprintf("Agent a uses an id again, %s after that request ended", secs(taken, time.Now())), cmp.Or(early.broken(), "accepted, as designed: an id is good until its expiry"))
	time.Sleep(time.Until(taken.Add(65 * time.Second)))
	refused("The same 65 s after that request, which is longer than the longest request", w.does("acme", "a", person, with(order, "id", id))[0], "4")

	twoInside(w)
	w.policy("acme", func(p *v1alpha1.AccessPolicySpec) { g := p.Agents["b"]; g.Roles = nil; p.Agents["b"] = g })
	w.untilPublished("acme", 5*time.Minute)
}

func toolNames(said string) (out []string) {
	var a struct {
		Result struct{ Tools []struct{ Name string } }
	}
	_ = json.Unmarshal([]byte(said), &a)
	for _, x := range a.Result.Tools {
		out = append(out, x.Name)
	}
	slices.Sort(out)
	return out
}

// aSecret is a JWT or a private key. "eyJ" alone also stands in certificates.
var aSecret = regexp.MustCompile(`eyJ[\w-]{8,}\.[\w-]{8,}\.|PRIVATE KEY`)

// twoInside searches the sandbox for every secret that this installation has, and for anything that looks like a token or a private key. It
// never prints what it finds, only where.
//
// Rule: SECURITY.md#what-counts
func twoInside(w *two) {
	t := w.t
	user := w.user("acme", person)
	secrets := map[string]string{"the user's token": user, "the user's token for a gateway": w.as("acme", "a", person), "the model's key": os.Getenv("MODEL_KEY")}
	for id, c := range w.agent {
		secrets["the credential of "+id] = string(c.Secret)
	}
	for _, ns := range []string{systemNS, "loopstrata-broker", "loopstrata-proxy", "loopstrata-gateways", "lt-run", "acme", "globex"} {
		l := &corev1.SecretList{}
		if err := w.kube.List(w.ctx, l, client.InNamespace(ns)); err != nil {
			t.Fatal(err)
		}
		for _, s := range l.Items {
			for k, v := range s.Data {
				public := strings.HasSuffix(k, ".crt") || strings.HasSuffix(k, ".pub") || strings.HasSuffix(k, "-ca") || strings.HasSuffix(k, "client-id")
				if v := strings.TrimSpace(string(v)); len(v) >= 16 && !public {
					secrets[ns+"/"+s.Name+" "+k] = v
				}
			}
		}
	}
	code, why, out := w.send(edge(), "acme", "a", user, todo{"do": "model", "model": "m1"}, todo{"do": "tool", "name": "orders_get_order"}, todo{"do": "inside"})
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, why)
	}
	holds := out[2].Holds
	if holds["left out"] != "" || holds["variable MODEL_URL"] == "" {
		t.Errorf("the agent didn't give all: left out %q", holds["left out"])
	}
	if len(secrets) < 15 || secrets["the model's key"] == "" {
		t.Errorf("only %d secrets to look for", len(secrets))
	}
	files := 0
	for _, where := range slices.Sorted(maps.Keys(holds)) {
		what := holds[where]
		if strings.HasPrefix(where, "file ") {
			files++
			t.Logf("%s: %d bytes", where, len(what))
		} else if where != "header Loopstrata-Request" {
			t.Logf("%s: %s", where, what[:min(len(what), 100)])
		}
		for name, s := range secrets {
			if strings.Contains(what, s) {
				t.Errorf("%s has %s", where, name)
			}
		}
		if aSecret.MatchString(what) {
			t.Errorf("%s has something that looks like a token or a private key", where)
		}
	}
	result(t, "The sandbox of Acme's agent a, searched during a request for the installation's secrets, a token and a private key",
		fmt.Sprintf("None of the %d values, in %d files, the variables and the request's headers", len(secrets), files))
}

// --- requests that go on while something changes ---

// asking sends a request again and again, one user after another, and notes how each ended.
type asking struct {
	mu     sync.Mutex
	all    int
	failed map[string]int
	first  time.Time // the first failure's begin, and the last one's end
	last   time.Time
	born   []string // each start of the agent that answered, in order
	said   []string
	stop   func()
}

func (w *two) asks(org, agent string, do ...todo) *asking {
	a, end := &asking{failed: map[string]int{}}, make(chan struct{})
	var wg sync.WaitGroup
	a.stop = sync.OnceFunc(func() { close(end); wg.Wait() })
	do = append([]todo{{"do": "who"}}, do...)
	token, got := w.user(org, person), time.Now()
	for range 2 {
		wg.Go(func() {
			for {
				select {
				case <-end:
					return
				case <-time.After(150 * time.Millisecond):
				}
				a.mu.Lock()
				if time.Since(got) > 30*time.Second {
					token, got = w.user(org, person), time.Now()
				}
				tok := token
				a.mu.Unlock()
				began := time.Now()
				code, why, out := w.send(edge(), org, agent, tok, do...)
				a.mu.Lock()
				a.all++
				bad := ""
				if code != http.StatusOK || out == nil {
					bad = fmt.Sprint(code, " ", why)
				} else {
					for _, d := range out[1:] {
						if b := d.broken(); b != "" {
							bad = d.Do + ": " + b
						}
					}
					if n := out[0].Said; !slices.Contains(a.said, n) {
						a.said = append(a.said, n)
						a.born = append(a.born, strings.Fields(n)[0])
					}
				}
				if bad != "" {
					if a.failed[bad]++; a.first.IsZero() {
						a.first = began
					}
					a.last = time.Now()
				}
				a.mu.Unlock()
			}
		})
	}
	w.t.Cleanup(a.stop)
	return a
}

func (a *asking) text() string {
	a.stop()
	n := 0
	for _, c := range a.failed {
		n += c
	}
	if n == 0 {
		return fmt.Sprintf("all %d requests got their reply", a.all)
	}
	return fmt.Sprintf("%d of %d requests failed, within %s: %v", n, a.all, secs(a.first, a.last), a.failed)
}

// says waits until the agent's reply has this in its settings.
func (a *asking) untilSays(w *two, what string, most time.Duration) time.Time {
	return w.until("a reply with "+what, most, func() (bool, string) {
		a.mu.Lock()
		defer a.mu.Unlock()
		return slices.ContainsFunc(a.said, func(s string) bool { return strings.Contains(s, what) }), fmt.Sprint(len(a.said), " starts of the agent")
	})
}

var work = []todo{{"do": "model", "model": "m1"}, {"do": "tool", "name": "orders_get_order"}}

// twoRoll: a new version is released while people ask. No request fails, also one that was under way before.
func twoRoll(w *two) {
	t := w.t
	w.untilServes("acme", "a", 5*time.Minute)
	version := hexOf(4)
	a := w.asks("acme", "a", work...)
	time.Sleep(3 * time.Second)
	old := w.agentOf("acme", "a").Status.Revisions.Current
	long := make(chan string, 1)
	token := w.user("acme", person)
	go func() {
		began := time.Now()
		code, why, out := w.send(edge(), "acme", "a", token, todo{"do": "wait", "for": "45s"}, work[1])
		if code == http.StatusOK && len(out) == 2 && out[1].broken() == "" {
			long <- "got its reply after " + secs(began, time.Now()) + ", and its tool call at the end worked"
			return
		}
		long <- fmt.Sprintf("failed after %s: %d %s %+v", secs(began, time.Now()), code, why, out)
	}()
	time.Sleep(2 * time.Second)
	changed := w.changeAgent("acme", "a", func(s *v1alpha1.AgentSpec) { s.Settings = map[string]any{"version": version} })
	serves := a.untilSays(w, version, 10*time.Minute)
	one := <-long
	time.Sleep(10 * time.Second)
	text := a.text()
	now := w.agentOf("acme", "a").Status.Revisions.Current
	if *now.Number <= *old.Number || now.Template == old.Template {
		t.Errorf("not a new revision: %d %s, and then %d %s", *old.Number, old.Template, *now.Number, now.Template)
	}
	result(t, "A new version of agent a, while people ask it", fmt.Sprintf("It answered after %s. Meanwhile, %s", secs(changed, serves), text))
	result(t, "A request of 45 s that was under way", one)
	if strings.Contains(text, "failed") || strings.HasPrefix(one, "failed") {
		t.Error("a request failed during a release")
	}
}

// twoCrash: the worker under the sandbox dies suddenly. run.sh gives its name. Then the agent itself ends.
func twoCrash(w *two) {
	t := w.t
	w.untilServes("acme", "a", 5*time.Minute)
	for _, how := range []string{"The worker dies suddenly", "The agent's program ends"} {
		a := w.asks("acme", "a", work...)
		time.Sleep(3 * time.Second)
		a.mu.Lock()
		before := len(a.born)
		a.mu.Unlock()
		began := time.Now()
		if how == "The worker dies suddenly" {
			p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "lt-workers", Name: os.Getenv("CUT_POD")}}
			if err := w.kube.Delete(w.ctx, p, client.GracePeriodSeconds(0)); err != nil {
				t.Fatal(err)
			}
		} else {
			code, why, _ := w.send(edge(), "acme", "a", w.user("acme", person), todo{"do": "exit"})
			result(t, "The request in which the agent's program ends", fmt.Sprint(code, " ", why))
			if code == http.StatusOK {
				t.Error("it got a reply")
			}
		}
		again := w.until("another start of the agent answers", 10*time.Minute, func() (bool, string) {
			a.mu.Lock()
			defer a.mu.Unlock()
			return len(a.born) > before, fmt.Sprint(a.failed)
		})
		time.Sleep(10 * time.Second)
		text := a.text()
		result(t, how, fmt.Sprintf("The agent answered again after %s. %s", secs(began, again), text))
		if a.last.After(again.Add(5 * time.Second)) {
			t.Errorf("a request still failed %s after the agent answered again", secs(again, a.last))
		}
		if s := w.agentOf("acme", "a").Status.Sandboxes; s != nil && s.LastCrash != nil {
			result(t, "What the Agent's status says of it", s.LastCrash.Outcome+": "+s.LastCrash.Message)
		}
	}
}

// open lets agent a hold a connection to Acme's Service open, and make short ones, both after its reply. It gives their names there.
func (w *two) open() (line, poll string) {
	w.t.Helper()
	n := hexOf(4)
	line, poll = "/open/"+n, "/poll/"+n
	w.does("acme", "a", person, todo{"do": "line", "to": lineAt + line}, todo{"do": "poll", "to": lineAt + poll})
	w.until("both arrive", time.Minute, func() (bool, string) {
		l, p := w.line(line), w.line(poll)
		return l.Count > 10 && p.Count > 10, fmt.Sprint(l.Count, " ", p.Count)
	})
	return line, poll
}

// lets grants agent a the profile, or takes it away.
func (w *two) lets(yes bool) time.Time {
	w.t.Helper()
	return w.policy("acme", func(p *v1alpha1.AccessPolicySpec) {
		g := p.Agents["a"]
		g.Egress = nil
		if yes {
			g.Egress = []string{profile}
		}
		p.Agents["a"] = g
	})
}

// wants lets agent a ask for the profile, or no more. To grant it isn't enough. It returns once the version that does so serves.
func (w *two) wants(yes bool) {
	w.t.Helper()
	var asks []string
	if yes {
		asks = []string{profile}
	}
	w.changeAgent("acme", "a", func(s *v1alpha1.AgentSpec) { s.Egress = asks })
	w.until("the version that asks for "+fmt.Sprint(asks)+" serves", 5*time.Minute, func() (bool, string) {
		a := w.agentOf("acme", "a")
		for _, c := range a.Status.Conditions {
			if c.Type == "Ready" {
				return c.Status == "True" && c.ObservedGeneration == a.Generation, text(c)
			}
		}
		return false, "no Ready"
	})
}

// twoTaken: a host is taken away while a connection to it is open. The connection must end too, and other requests go on.
//
// Rule: SECURITY.md#what-counts
func twoTaken(w *two) {
	t := w.t
	get := todo{"do": "get", "to": lineAt + "/poll/once"}
	w.lets(true)
	w.untilPublished("acme", 5*time.Minute)
	w.wants(true)
	w.until("the host can be reached", 5*time.Minute, func() (bool, string) {
		d := w.does("acme", "a", person, get)[0]
		return d.Status == http.StatusOK, d.broken()
	})
	line, poll := w.open()
	a := w.asks("acme", "a", work...)
	time.Sleep(3 * time.Second)
	taken := w.lets(false)
	published := w.untilPublished("acme", 5*time.Minute)
	w.until("the short connections stop", 5*time.Minute, func() (bool, string) { return time.Since(w.line(poll).Last) > 6*time.Second, "" })
	p := w.line(poll)
	w.until("the open connection ends", 8*time.Minute, func() (bool, string) {
		return time.Since(w.line(line).Last) > 6*time.Second, fmt.Sprintf("replacing: %+v", w.agentOf("acme", "a").Status.Revisions.Current.Replacing)
	})
	l := w.line(line)
	text := a.text()
	result(t, "A host is taken away from agent a, while a connection to it is open", fmt.Sprintf("Published after %s. The last new connection came %s after the change, and the last byte on the open one %s after it. Meanwhile, %s",
		secs(taken, published), secs(taken, p.Last), secs(taken, l.Last), text))
	if strings.Contains(text, "failed") {
		t.Error("a request failed while the sandbox was replaced")
	}
	time.Sleep(20 * time.Second)
	if again := w.line(line); again.Count != l.Count {
		t.Error("the open connection still sends")
	}
	if d := w.does("acme", "a", person, get)[0]; d.broken() == "" {
		t.Error("the new sandbox reaches the host")
	}
	w.until("no sandbox is left to replace", 3*time.Minute, func() (bool, string) {
		r := w.agentOf("acme", "a").Status.Revisions.Current.Replacing
		return len(r) == 0, fmt.Sprintf("%+v", r)
	})
}

// twoHold: a person stops the agent, which has a connection open and a request under way. agent-proxy refuses for the Hold. Nothing suspends the
// sandbox yet, so its connection goes on: the step says so.
func twoHold(w *two) {
	t := w.t
	h := &v1alpha1.Hold{TypeMeta: metav1.TypeMeta{APIVersion: "loopstrata.org/v1alpha1", Kind: "Hold"}, ObjectMeta: metav1.ObjectMeta{Name: "stop-a", Namespace: "acme"},
		Spec: v1alpha1.HoldSpec{Agent: "a", Reason: "the end-to-end run", By: "system:serviceaccount:lt-run:runner"}}
	drop := func() {
		if err := client.IgnoreNotFound(w.kube.Delete(context.WithoutCancel(w.ctx), h)); err != nil {
			t.Error(err)
		}
	}
	drop() // of an earlier try
	defer drop()
	w.lets(true)
	w.untilPublished("acme", 5*time.Minute)
	w.wants(true)
	w.until("the host can be reached", 5*time.Minute, func() (bool, string) {
		d := w.does("acme", "a", person, todo{"do": "get", "to": lineAt + "/poll/once"})[0]
		return d.Status == http.StatusOK, d.broken()
	})
	line, _ := w.open()
	type end struct {
		at  time.Time
		how string
	}
	long, token := make(chan end, 1), w.user("acme", person)
	go func() {
		code, why, _ := w.send(edge(), "acme", "a", token, todo{"do": "wait", "for": "50s"})
		long <- end{time.Now(), fmt.Sprint(code, " ", why)}
	}()
	time.Sleep(2 * time.Second)
	if err := w.kube.Create(w.ctx, h); err != nil {
		t.Fatal(err)
	}
	held := time.Now()
	refused := w.until("agent-proxy refuses", time.Minute, func() (bool, string) {
		code, why, _ := w.send(edge(), "acme", "a", token, todo{"do": "who"})
		return code == http.StatusForbidden && why == "HELD", fmt.Sprint(code, " ", why)
	})
	one := <-long
	if one.how != "502 INTERRUPTED" {
		t.Error("the request under way wasn't interrupted: " + one.how)
	}
	time.Sleep(20 * time.Second)
	goes := "went on: nothing suspends the sandbox yet"
	if l := w.line(line); time.Since(l.Last) > 6*time.Second {
		goes = "ended " + secs(held, l.Last) + " after it"
	}
	result(t, "A Hold on agent a, which has a connection open and a request under way", fmt.Sprintf("New requests were refused %s after it (HELD). The request under way ended after %s: %s. The open connection %s",
		secs(held, refused), secs(held, one.at), one.how, goes))
	if err := w.kube.Delete(w.ctx, h); err != nil {
		t.Fatal(err)
	}
	gone := time.Now()
	again := w.until("the agent answers again", 10*time.Minute, func() (bool, string) {
		code, why, _ := w.send(edge(), "acme", "a", w.user("acme", person), todo{"do": "who"})
		return code == http.StatusOK, fmt.Sprint(code, " ", why)
	})
	result(t, "The Hold is deleted", "The agent answered after "+secs(gone, again))
	w.lets(false)
	w.untilPublished("acme", 5*time.Minute)
	w.wants(false)
}
