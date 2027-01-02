// Package try runs the driver against a real agentgateway, on a cluster. tests/agentgateway/run.sh makes the cluster, installs agentgateway
// and the stand-ins, and starts this test in a pod, as the controller's own service account, once for each step. Without it, the test is
// skipped.
//
// Real: agentgateway, Kubernetes, the controller's rights and the admission policies. Stand-ins: the issuer of tokens, the model service and
// the MCP servers (standin_test.go).
package try

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/config"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/gateways/agentgateway"
	"loopstrata.org/controller/testcluster"
)

var (
	// role is a stand-in's role, or the step of the run: rights, remove, move, cut, heal, external or first. scale.sh has drain, scale, sizes and memory. limits.sh has limits and limits-loops, and tool-keys.sh has tool-keys.
	role = os.Getenv("AGENTGATEWAY_TRY")
	orgs = []string{"acme", "globex"}
)

// The namespaces have other names in limits.sh, which runs beside another installation.
var (
	gatewayNS = cmp.Or(os.Getenv("GATEWAY_NAMESPACE"), "loopstrata-gateways")
	modelHost = "model." + cmp.Or(os.Getenv("RUN_NAMESPACE"), "lt-run") + ".svc.cluster.local"
	issuerAt  = "http://issuer." + cmp.Or(os.Getenv("RUN_NAMESPACE"), "lt-run") + ".svc.cluster.local:9000/"
	modelAt   = "http://" + modelHost + ":9000/v1"
	gwHost    = "gateway." + gatewayNS + ".svc.cluster.local"
)

func TestMain(m *testing.M) {
	if role == "" {
		fmt.Println("AGENTGATEWAY_TRY isn't set, so nothing is tested with a real agentgateway: run tests/agentgateway/run.sh")
		os.Exit(0)
	}
	if role == loopsStep || role == keysStep {
		testcluster.Requests = 50
		testcluster.Main(m, &private)
	}
	os.Exit(m.Run())
}

func provider() drivers.Provider {
	return drivers.Provider{Name: "agw", URL: "http://" + gwHost,
		Config: map[string]any{"namespace": gatewayNS, "gateway": "gateway", "port": int64(80),
			"openapi": map[string]any{"namespace": smallNS, "image": os.Getenv("SMALL_IMAGE"), "toolsPerOrg": int64(5)}}}
}

// accepted is what each step gives the driver. Step 1 grants both Orgs' agent a the model and both operations. Step 2 takes the model and
// refund away from Acme's agent. Step 3 takes refund away from Globex's agent. Step 4 is step 2 with a new document for
// Acme's Tool books. Step 3 has that document too, since it comes after step 4 in a run.
//
// Globex has one Tool. Acme has four, at one address, each with an operation get_order:
//
//	           orders               stock        books (an API)   slow (never answers)
//	agent a    get_order, refund    get_order
//	agent c                         get_order    get_order
//	agent d    get_order                                          get_order
func accepted(part string, step int) drivers.Accepted {
	key := drivers.NewCredential(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "in-house",
		Annotations: map[string]string{drivers.HostsAnnotation: gwHost + "," + modelHost}},
		Data: map[string][]byte{"api-key": []byte(os.Getenv("MODEL_KEY"))}})
	in := drivers.Accepted{Part: part, Models: []drivers.Model{{Name: "m1", UID: "uid-of-m1", Upstream: "made-up-model-1", API: "openai-chat",
		Service: drivers.Service{Name: "in-house", Driver: "openai-compatible", URL: modelAt, Auth: "api-key", Credential: key, Version: "1"}}}}
	for _, org := range orgs {
		a := drivers.Rights{Name: "a", UID: types.UID("uid-of-" + org + "-a"), Client: "agent-" + org + "--a",
			Models: []string{"m1"}, Operations: []string{"orders.get_order", "orders.refund"}}
		if (step >= 2 && org == "acme") || (step == 3 && org == "globex") {
			a.Operations = []string{"orders.get_order"}
		}
		if step >= 2 && org == "acme" {
			a.Models = nil
		}
		agents := []drivers.Rights{a, {Name: "b", UID: types.UID("uid-of-" + org + "-b"), Client: "agent-" + org + "--b"}}
		roles := map[string][]string{"orders.get_order": {"support"}, "orders.refund": {"support"}}
		tools := []drivers.Tool{mcpTool(org, "orders")}
		if org == "acme" && part == "tools" {
			agents[0].Operations = append(agents[0].Operations, "stock.get_order")
			agents = append(agents, drivers.Rights{Name: "c", UID: "uid-of-acme-c", Client: "agent-acme--c", Operations: []string{"stock.get_order", "books.get_order"}},
				drivers.Rights{Name: "d", UID: "uid-of-acme-d", Client: "agent-acme--d", Operations: []string{"orders.get_order", "slow.get_order"}})
			for _, n := range []string{"stock", "books", "slow"} {
				roles[n+".get_order"] = []string{"support"}
			}
			books, document := booksTool(step)
			in.Documents = map[string][]byte{books.API.Hash: document}
			tools = append(tools, mcpTool(org, "stock"), mcpTool(org, "slow"), books)
		}
		in.Orgs = append(in.Orgs, drivers.Rules{
			Org:    drivers.Org{Name: org, UID: types.UID("uid-of-" + org)},
			Token:  drivers.Token{Issuer: issuerAt + org, Keys: issuerAt + org + "/jwks", Audience: part + "-gateway", Agent: "azp", Roles: "realm_access.roles"},
			Agents: agents, Roles: roles, Tools: tools,
		})
	}
	return in
}

func mcpTool(org, name string) drivers.Tool {
	return drivers.Tool{Name: name, UID: types.UID("uid-of-" + org + "-" + name), Backend: "mcp", ActsAs: "user",
		URL: "http://" + name + "." + org + ".svc.cluster.local:9000/mcp", Operations: map[string]string{"get_order": "get_order", "refund": "refund"}}
}

// booksTool is Acme's Tool with an API, and its document. Step 4 has another title there, so it needs a new small gateway. So does step 3.
func booksTool(step int) (drivers.Tool, []byte) {
	d := apiDocument("acme", v30, false)
	server := "http://books.acme.svc.cluster.local:9000/v1"
	d["servers"] = []any{map[string]any{"url": server}}
	if step >= 3 {
		d["info"] = map[string]any{"title": "Books", "version": "2"}
	}
	document, _ := json.Marshal(d)
	sum := sha256.Sum256(document)
	return drivers.Tool{Name: "books", UID: "uid-of-acme-books", Backend: "openapi", ActsAs: "user", URL: "http://books.acme.svc.cluster.local:9000/openapi.json",
		Operations: map[string]string{"get_order": "get_order"},
		API:        &drivers.API{Hash: hex.EncodeToString(sum[:]), Server: server, Calls: map[string]drivers.Call{"get_order": {Method: "GET", Path: "/orders/{id}"}}}}, document
}

// --- tokens ---

// token is signed by the issuer of `by`, with these claims.
func token(t *testing.T, by string, claims map[string]any) string {
	t.Helper()
	b, _ := json.Marshal(claims)
	r, err := http.Post(issuerAt+by+"/sign", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	s, _ := io.ReadAll(r.Body)
	return string(s)
}

// claims is a token of an Org's issuer for an agent, acting for a user with these roles.
func claims(org, part, client string, roles ...string) map[string]any {
	now := time.Now().Unix()
	return map[string]any{"iss": issuerAt + org, "aud": part + "-gateway", "azp": client, "sub": "made-up-user", "iat": now, "exp": now + 3600,
		"realm_access": map[string]any{"roles": append([]string{}, roles...)}}
}

func agentToken(t *testing.T, org, part, client string, roles ...string) string {
	return token(t, org, claims(org, part, client, roles...))
}

// --- calls, at one copy of the gateway ---

var (
	plain = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, Proxy: nil}}
	// patient is for a call that takes long at the tool.
	patient = &http.Client{Timeout: 30 * time.Second, Transport: plain.Transport}
)

func call(copyIP, path, tok string, body any, header map[string]string) (int, []byte) {
	return callWith(plain, copyIP, path, tok, body, header)
}

func callWith(c *http.Client, copyIP, path, tok string, body any, header map[string]string) (int, []byte) {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, "http://"+net.JoinHostPort(copyIP, "80")+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	r, err := c.Do(req)
	if err != nil {
		return 0, []byte(err.Error())
	}
	defer r.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if strings.Contains(r.Header.Get("Content-Type"), "event-stream") {
		var last []byte
		for l := range strings.SplitSeq(string(out), "\n") {
			if d, ok := strings.CutPrefix(l, "data:"); ok && strings.TrimSpace(d) != "" {
				last = []byte(strings.TrimSpace(d))
			}
		}
		out = last
	}
	return r.StatusCode, out
}

// chat asks for a model. It gives the status and what the stand-in said.
func chat(copyIP, org, model, tok, asked string) (int, string) {
	code, b := call(copyIP, "/models/"+org+"/"+model+"/v1/chat/completions", tok,
		map[string]any{"model": asked, "messages": []any{map[string]any{"role": "user", "content": "hi"}}}, nil)
	var a struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(b, &a) == nil && len(a.Choices) > 0 {
		return code, a.Choices[0].Message.Content
	}
	return code, short(b)
}

func short(b []byte) string { return string(b[:min(len(b), 120)]) }

// mcp opens a session at the Org's Tools, and sends one request. The first refusal is the answer. It says which request is a tool call, as the
// identity broker does.
func mcp(copyIP, org, tok, method string, params any) (int, []byte) {
	path := "/tools/" + org
	h := map[string]string{"Accept": "application/json, text/event-stream"}
	code, b := callWith(patient, copyIP, path, tok, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "try", "version": "1"}}}, h)
	if code != http.StatusOK {
		return code, b
	}
	h["MCP-Protocol-Version"] = "2025-06-18"
	callWith(patient, copyIP, path, tok, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, h)
	if method == "tools/call" {
		h[drivers.ToolCallHeader] = "true"
	}
	return callWith(patient, copyIP, path, tok, map[string]any{"jsonrpc": "2.0", "id": 2, "method": method, "params": params}, h)
}

// listed is the tools that a session lists, or the status.
func listed(copyIP, org, tok string) string {
	code, b := mcp(copyIP, org, tok, "tools/list", map[string]any{})
	var a struct {
		Result struct{ Tools []struct{ Name string } } `json:"result"`
	}
	if code != http.StatusOK || json.Unmarshal(b, &a) != nil {
		return fmt.Sprint(code)
	}
	var names []string
	for _, x := range a.Result.Tools {
		names = append(names, x.Name)
	}
	slices.Sort(names)
	return "[" + strings.Join(names, " ") + "]"
}

// ran says whether a tool ran, and what came back.
func ran(copyIP, org, tool, tok, name string) (bool, string) {
	return ranFor(copyIP, org, tool, tok, name, 0)
}

// ranFor is ran, with a call that takes some seconds at the tool.
func ranFor(copyIP, org, tool, tok, name string, seconds int) (bool, string) {
	code, b := mcp(copyIP, org, tok, "tools/call", map[string]any{"name": tool + "_" + name, "arguments": map[string]any{"seconds": seconds}})
	var a struct {
		Result struct{ Content []struct{ Text string } } `json:"result"`
		Error  *struct{ Code int }                       `json:"error"`
	}
	parsed := json.Unmarshal(b, &a) == nil
	if code == http.StatusOK && parsed && a.Error == nil && len(a.Result.Content) > 0 {
		return true, a.Result.Content[0].Text
	}
	if a.Error != nil {
		return false, fmt.Sprintf("%d, JSON-RPC error %d", code, a.Error.Code)
	}
	return false, fmt.Sprint(code, " ", short(b))
}

// --- the driver, the cluster ---

type run struct {
	t    *testing.T
	ctx  context.Context
	kube client.Client
	d    *agentgateway.Driver
}

func start(t *testing.T) *run {
	cfg, err := config.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	kube, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	r := &run{t: t, ctx: t.Context(), kube: kube, d: agentgateway.New(kube)}
	if err := r.d.Check(r.ctx, provider()); err != nil {
		t.Fatalf("Check: %v", err)
	}
	return r
}

func result(t *testing.T, what, got string) { t.Logf("RESULT | %s | %s |", what, got) }

// deploy renders both parts of a step and deploys them. Nothing may be left out.
func (r *run) deploy(step int) map[string]drivers.Rendered {
	out := map[string]drivers.Rendered{}
	for _, part := range []string{"models", "tools"} {
		x, err := r.d.Render(provider(), accepted(part, step))
		if err != nil || len(x.Left) > 0 {
			r.t.Fatalf("Render %s: %v %+v", part, err, x.Left)
		}
		if err := r.d.Deploy(r.ctx, provider(), x); err != nil {
			r.t.Fatalf("Deploy %s: %v", part, err)
		}
		out[part] = x
	}
	return out
}

func (r *run) live(want map[string]drivers.Rendered) (string, []drivers.Copy) {
	has, copies := "all", []drivers.Copy(nil)
	for _, part := range []string{"models", "tools"} {
		l, err := r.d.Live(r.ctx, provider(), want[part])
		if err != nil {
			r.t.Fatalf("Live %s: %v", part, err)
		}
		if len(l.Left) > 0 {
			l.Has = fmt.Sprintf("all, without %+v", l.Left)
		}
		if l.Has != "all" {
			has = l.Has
		} else if len(l.Left) > 0 { // a small gateway that hasn't started
			has = fmt.Sprintf("all but %v", l.Left)
		}
		copies = append(copies, l.Copies...)
	}
	return has, copies
}

// untilLive asks Live until it says all. It gives the time when the question that said so began.
func (r *run) untilLive(want map[string]drivers.Rendered, most time.Duration) (time.Time, bool) {
	end := time.Now().Add(most)
	for time.Now().Before(end) {
		asked := time.Now()
		if has, _ := r.live(want); has == "all" {
			return asked, true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return time.Time{}, false
}

// copies is the address of each running copy, by its name.
func (r *run) copies() map[string]string {
	pods := &corev1.PodList{}
	if err := r.kube.List(r.ctx, pods, client.InNamespace(gatewayNS), client.MatchingLabels{"gateway.networking.k8s.io/gateway-name": "gateway"}); err != nil {
		r.t.Fatal(err)
	}
	out := map[string]string{}
	for _, p := range pods.Items {
		if p.Status.Phase == corev1.PodRunning && p.Status.PodIP != "" {
			out[p.Name] = p.Status.PodIP
		}
	}
	if len(out) != 2 {
		r.t.Fatalf("want two copies of the gateway, got %v", out)
	}
	return out
}

// versions is each object's resourceVersion, to see whether a second deploy changed one.
func (r *run) versions() map[string]string {
	out := map[string]string{}
	for _, k := range []string{"gateway.networking.k8s.io/v1/HTTPRoute", "agentgateway.dev/v1alpha1/AgentgatewayPolicy", "agentgateway.dev/v1alpha1/AgentgatewayBackend"} {
		i := strings.LastIndex(k, "/")
		l := &unstructured.UnstructuredList{}
		l.SetAPIVersion(k[:i])
		l.SetKind(k[i+1:] + "List")
		if err := r.kube.List(r.ctx, l, client.InNamespace(gatewayNS), client.MatchingLabels{"loopstrata.org/gateway": "agw"}); err != nil {
			r.t.Fatal(err)
		}
		for _, o := range l.Items {
			out[k[i+1:]+"/"+o.GetName()] = o.GetResourceVersion()
		}
	}
	return out
}

// --- the steps ---

// One step of a run against a real agentgateway. The scripts name the step in `AGENTGATEWAY_TRY`.
func TestWithARealAgentgateway(t *testing.T) {
	switch role {
	case "rights":
		rights(t)
	case "remove":
		remove(t)
	case "move":
		move(t)
	case "cut":
		cut(t)
	case "first":
		first(t)
	case "heal":
		heal(t)
	case "external":
		external(t)
	case "drain":
		drain(t)
	case "scale":
		scale(t)
	case "sizes":
		sizes(t)
	case "memory":
		memory(t)
	case "limits":
		limits(t)
	case loopsStep:
		limitsLoops(t)
	case keysStep:
		toolKeys(t)
	default:
		t.Skip("a stand-in")
	}
}

// rights: two Orgs on one gateway, each reaches only what it grants, and forged tokens are refused.
//
// Rule: SECURITY.md#what-counts
func rights(t *testing.T) {
	r := start(t)
	result(t, "Check, with the Gateway, the policy loopstrata-deny and the controller's own rights", "passed")
	began := time.Now()
	want := r.deploy(1)
	at, ok := r.untilLive(want, 2*time.Minute)
	if !ok {
		_, copies := r.live(want)
		t.Fatalf("Live never said all: %+v", copies)
	}
	_, copies := r.live(want)
	result(t, "First deploy, two Orgs, both parts", fmt.Sprintf("Live said `all` after %.1f s. Versions: %s", at.Sub(began).Seconds(), copyVersions(copies)))
	before := r.versions()
	r.deploy(1)
	if after := r.versions(); !maps.Equal(before, after) {
		t.Errorf("a second deploy of the same configuration changed objects: %v, then %v", before, after)
		result(t, "The same deploy again", "objects changed")
	} else {
		result(t, "The same deploy again", fmt.Sprintf("no object changed (%d objects)", len(after)))
	}

	type check struct {
		what string
		got  func(ip string) string
		want string
	}
	m := func(org, client string, roles ...string) string {
		return agentToken(t, org, "models", client, roles...)
	}
	tl := func(org, client string, roles ...string) string { return agentToken(t, org, "tools", client, roles...) }
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	acmeA := m("acme", "agent-acme--a")
	tamper := func(tok string, change map[string]any) string {
		p := strings.Split(tok, ".")
		c := map[string]any{}
		b, _ := base64.RawURLEncoding.DecodeString(p[1])
		_ = json.Unmarshal(b, &c)
		for k, v := range change {
			c[k] = v
		}
		nb, _ := json.Marshal(c)
		return p[0] + "." + base64.RawURLEncoding.EncodeToString(nb) + "." + p[2]
	}
	code := func(c int, _ string) string { return fmt.Sprint(c) }
	checks := []check{
		{"Acme's agent a calls its model", func(ip string) string {
			c, s := chat(ip, "acme", "m1", acmeA, "made-up-model-1")
			return fmt.Sprint(c, " ", s)
		},
			"200 model=made-up-model-1 key=right path=/v1/chat/completions"},
		{"Acme's agent a asks the same service for another model", func(ip string) string {
			c, s := chat(ip, "acme", "m1", acmeA, "another-model")
			return fmt.Sprint(c, " ", strings.Fields(s + " x")[0])
		}, "200 model=made-up-model-1"},
		{"Globex's agent a calls its model", func(ip string) string { return code(chat(ip, "globex", "m1", m("globex", "agent-globex--a"), "m")) }, "200"},
		{"Acme's agent a calls Globex's model route", func(ip string) string { return code(chat(ip, "globex", "m1", acmeA, "m")) }, "401"},
		{"Globex's agent a calls Acme's model route", func(ip string) string { return code(chat(ip, "acme", "m1", m("globex", "agent-globex--a"), "m")) }, "401"},
		{"A client named agent-globex--a in Acme's issuer, at Globex's route", func(ip string) string { return code(chat(ip, "globex", "m1", m("acme", "agent-globex--a"), "m")) }, "401"},
		{"The same client at Acme's route", func(ip string) string { return code(chat(ip, "acme", "m1", m("acme", "agent-globex--a"), "m")) }, "403"},
		{"Acme's agent b, granted nothing", func(ip string) string { return code(chat(ip, "acme", "m1", m("acme", "agent-acme--b"), "m")) }, "403"},
		{"No token", func(ip string) string { return code(chat(ip, "acme", "m1", "", "m")) }, "401"},
		{"Acme's token with the agent changed to b, signature kept", func(ip string) string {
			return code(chat(ip, "acme", "m1", tamper(acmeA, map[string]any{"azp": "agent-acme--b"}), "m"))
		}, "401"},
		{"Globex's issuer named in a token that Acme's key signed", func(ip string) string {
			c := claims("globex", "models", "agent-globex--a")
			return code(chat(ip, "globex", "m1", token(t, "acme", c), "m"))
		}, "401"},
		{"Acme's claims, signed with another key under Acme's key id", func(ip string) string {
			return code(chat(ip, "acme", "m1", sign("acme-1", other, claims("acme", "models", "agent-acme--a")), "m"))
		}, "401"},
		{"Acme's claims with `alg: none`", func(ip string) string {
			return code(chat(ip, "acme", "m1", sign("", nil, claims("acme", "models", "agent-acme--a")), "m"))
		}, "401"},
		{"A token for the tool gateway, at the model gateway", func(ip string) string {
			return code(chat(ip, "acme", "m1", tl("acme", "agent-acme--a", "support"), "m"))
		}, "401"},
		{"An expired token", func(ip string) string {
			c := claims("acme", "models", "agent-acme--a")
			c["exp"] = time.Now().Add(-time.Hour).Unix()
			return code(chat(ip, "acme", "m1", token(t, "acme", c), "m"))
		}, "401"},
		{"A token without the claim azp", func(ip string) string {
			c := claims("acme", "models", "agent-acme--a")
			delete(c, "azp")
			return code(chat(ip, "acme", "m1", token(t, "acme", c), "m"))
		}, "403"},
		{"A path that no route has", func(ip string) string { return code(chat(ip, "acme", "m2", acmeA, "m")) }, "404"},
		{"The route with the hash, without a token", func(ip string) string {
			req, _ := http.NewRequest(http.MethodGet, "http://"+ip+"/.loopstrata/models/uid-of-acme", nil)
			a, err := plain.Do(req)
			if err != nil {
				return err.Error()
			}
			defer a.Body.Close()
			b, _ := io.ReadAll(a.Body)
			return fmt.Sprint(a.StatusCode, " ", string(b) == want["models"].Hash)
		}, "200 true"},
		{"Acme's agent a with the role support lists Acme's tools", func(ip string) string { return listed(ip, "acme", tl("acme", "agent-acme--a", "support")) }, "[orders_get_order orders_refund stock_get_order]"},
		{"It calls refund", func(ip string) string {
			_, s := ran(ip, "acme", "orders", tl("acme", "agent-acme--a", "support"), "refund")
			return s
		}, "refund ran at orders of acme, token bearer"},
		{"It calls refund, which takes 14 s", func(ip string) string { // agentgateway's own limit is 10 s
			_, s := ranFor(ip, "acme", "orders", tl("acme", "agent-acme--a", "support"), "refund", 14)
			return s
		}, "refund ran at orders of acme, token bearer"},
		{"It calls get_order of the Tool stock", func(ip string) string {
			_, s := ran(ip, "acme", "stock", tl("acme", "agent-acme--a", "support"), "get_order")
			return s
		}, "get_order ran at stock of acme, token bearer"},
		{"It calls refund of the Tool stock, and is granted refund of orders only", func(ip string) string {
			ok, s := ran(ip, "acme", "stock", tl("acme", "agent-acme--a", "support"), "refund")
			return fmt.Sprint(ok, " ", s)
		}, "false 400, JSON-RPC error -32602"},
		{"Acme's agent c lists the tools", func(ip string) string { return listed(ip, "acme", tl("acme", "agent-acme--c", "support")) }, "[books_get_order stock_get_order]"},
		{"It calls get_order of the Tool books, an API behind a small gateway", func(ip string) string {
			said, why := once(ip, "acme", "books", tl("acme", "agent-acme--c", "support"), "get_order")
			return fmt.Sprint(said["ran"], " ", said["agent"], why)
		}, "GET /v1/orders/7 agent-acme--c"},
		// The condition of orders leaves it out for this agent. A client with a session then gets 500, and one without gets 400.
		{"It calls get_order of orders, which it isn't granted", func(ip string) string {
			ok, s := ran(ip, "acme", "orders", tl("acme", "agent-acme--c", "support"), "get_order")
			return fmt.Sprint(ok, " ", s)
		}, "false 500, JSON-RPC error -32603"},
		{"Acme's agent a calls get_order of books, which it isn't granted", func(ip string) string {
			said, why := once(ip, "acme", "books", tl("acme", "agent-acme--a", "support"), "get_order")
			return fmt.Sprint(len(said), " ", why)
		}, "0 400, JSON-RPC error -32602"},
		{"Acme's agent d lists the tools, and the server of slow never answers", func(ip string) string {
			began := time.Now()
			got := listed(ip, "acme", tl("acme", "agent-acme--d", "support"))
			took := time.Since(began)
			t.Logf("a session and a list with a server that hangs took %.1f s", took.Seconds())
			if took > 25*time.Second {
				return "too late: " + got
			}
			return got
		}, "[orders_get_order]"},
		{"Acme's agent a lists the tools in less than 1 s: it isn't granted slow", func(ip string) string {
			began := time.Now()
			listed(ip, "acme", tl("acme", "agent-acme--a", "support"))
			return fmt.Sprint(time.Since(began) < time.Second)
		}, "true"},
		{"Globex's agent a lists the tools of its one Tool", func(ip string) string { return listed(ip, "globex", tl("globex", "agent-globex--a", "support")) }, "[orders_get_order orders_refund]"},
		{"A path below the Org's address", func(ip string) string {
			c, _ := call(ip, "/tools/acme/orders", tl("acme", "agent-acme--a", "support"), map[string]any{}, nil)
			return fmt.Sprint(c)
		}, "404"},
		{"A user without the role lists Acme's tools", func(ip string) string { return listed(ip, "acme", tl("acme", "agent-acme--a")) }, "[]"},
		{"A user without the role calls get_order", func(ip string) string {
			ok, s := ran(ip, "acme", "orders", tl("acme", "agent-acme--a"), "get_order")
			return fmt.Sprint(ok, " ", s)
		}, "false 400, JSON-RPC error -32602"},
		{"Acme's agent b, granted nothing, lists the tools", func(ip string) string { return listed(ip, "acme", tl("acme", "agent-acme--b", "support")) }, "403"},
		{"Acme's agent a at Globex's tools", func(ip string) string { return listed(ip, "globex", tl("acme", "agent-acme--a", "support")) }, "401"},
		{"Acme's client agent-globex--a at Globex's tools", func(ip string) string {
			return listed(ip, "globex", tl("acme", "agent-globex--a", "support"))
		}, "401"},
		{"Globex's agent a calls refund at Globex", func(ip string) string {
			_, s := ran(ip, "globex", "orders", tl("globex", "agent-globex--a", "support"), "refund")
			return s
		}, "refund ran at orders of globex, token bearer"},
	}
	ips := r.copies()
	for _, c := range checks {
		var got []string
		for _, name := range slices.Sorted(maps.Keys(ips)) {
			g := c.got(ips[name])
			got = append(got, g)
			if g != c.want {
				t.Errorf("%s, at %s: got %q, want %q", c.what, name, g, c.want)
			}
		}
		slices.Sort(got)
		result(t, c.what, strings.Join(slices.Compact(got), "; "))
	}
}

// remove: a right is taken away. Every copy must refuse it before Live says all.
//
// Rule: SECURITY.md#what-counts
func remove(t *testing.T) {
	r := start(t)
	for round := 1; round <= 5; round++ {
		if _, ok := r.untilLive(r.deploy(1), time.Minute); !ok {
			t.Fatal("Live never said all for step 1")
		}
		removeOnce(t, r, round)
	}
	tok := agentToken(t, "acme", "tools", "agent-acme--a", "support")
	ips := r.copies()
	for name, ip := range ips {
		if ok, s := ran(ip, "globex", "orders", agentToken(t, "globex", "tools", "agent-globex--a", "support"), "refund"); !ok {
			t.Errorf("at %s, Globex lost refund: %s", name, s)
		}
	}
	result(t, "Globex's rights after Acme's change", "unchanged: refund still runs at each copy")
	result(t, "Acme's agent a lists the tools after the change", listed(ips[slices.Sorted(maps.Keys(ips))[0]], "acme", tok))
}

func removeOnce(t *testing.T, r *run, round int) {
	ips := r.copies()
	tok, mt := agentToken(t, "acme", "tools", "agent-acme--a", "support"), agentToken(t, "acme", "models", "agent-acme--a")
	type seen struct {
		mu                  sync.Mutex
		lastTool, lastModel time.Time // when the last call that was allowed began
		firstRefused        time.Time
		calls               int
	}
	watch := map[string]*seen{}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for name, ip := range ips {
		s := &seen{}
		watch[name] = s
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				began := time.Now()
				tool, _ := ran(ip, "acme", "orders", tok, "refund")
				mbegan := time.Now()
				c, _ := chat(ip, "acme", "m1", mt, "m")
				s.mu.Lock()
				s.calls++
				if tool {
					s.lastTool = began
				}
				if c == http.StatusOK {
					s.lastModel = mbegan
				}
				if !tool && c != http.StatusOK && s.firstRefused.IsZero() {
					s.firstRefused = began
				}
				s.mu.Unlock()
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
	time.Sleep(2 * time.Second)
	for name, s := range watch {
		if s.lastTool.IsZero() || s.lastModel.IsZero() {
			t.Fatalf("before the change, %s refused what step 1 grants", name)
		}
	}
	began := time.Now()
	want := r.deploy(2)
	deployed := time.Now()
	at, ok := r.untilLive(want, 2*time.Minute)
	if !ok {
		t.Fatal("Live never said all")
	}
	// Each copy must refuse now, and must not have allowed a call that began after Live's question.
	for name, ip := range ips {
		if ok, s := ran(ip, "acme", "orders", tok, "refund"); ok {
			t.Errorf("%s still allows refund after Live said all: %s", name, s)
		}
		if c, _ := chat(ip, "acme", "m1", mt, "m"); c == http.StatusOK {
			t.Errorf("%s still allows the model after Live said all", name)
		}
	}
	time.Sleep(3 * time.Second)
	close(stop)
	wg.Wait()
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(watch)) {
		s := watch[name]
		last := s.lastTool
		if s.lastModel.After(last) {
			last = s.lastModel
		}
		if !last.Before(at) {
			t.Errorf("%s allowed a call that began %.3f s after Live's question that said all", name, last.Sub(at).Seconds())
		}
		lines = append(lines, fmt.Sprintf("%s: last call allowed began %.2f s after the deploy began, %.2f s before Live's question that said all (%d calls)",
			name[len(name)-5:], last.Sub(began).Seconds(), at.Sub(last).Seconds(), s.calls))
	}
	result(t, fmt.Sprintf("Refund and the model taken away from Acme's agent a, round %d", round), fmt.Sprintf("Deploy took %.2f s. Live said `all` %.2f s after the deploy began. %s",
		deployed.Sub(began).Seconds(), at.Sub(began).Seconds(), strings.Join(lines, "; ")))
}

// move: Acme's Tool books gets a new document, so a new small gateway, and at the same time agent a loses refund. No call that's allowed before and
// after may fail, at any copy.
func move(t *testing.T) {
	r := start(t)
	if _, ok := r.untilLive(r.deploy(1), time.Minute); !ok {
		t.Fatal("Live never said all for step 1")
	}
	a, c := agentToken(t, "acme", "tools", "agent-acme--a", "support"), agentToken(t, "acme", "tools", "agent-acme--c", "support")
	calls := map[string]func(ip string) (bool, string){
		"books, which moves": func(ip string) (bool, string) {
			said, why := once(ip, "acme", "books", c, "get_order")
			return said != nil, why
		},
		"stock, which stays": func(ip string) (bool, string) { return ran(ip, "acme", "stock", a, "get_order") },
	}
	for name, ip := range r.copies() { // the small gateway's first start
		for end := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
			if ok, why := calls["books, which moves"](ip); ok {
				break
			} else if time.Now().After(end) {
				t.Fatalf("at %s, books never answered: %s", name, why)
			}
		}
	}
	time.Sleep(10 * time.Second) // a first start can fail calls for some seconds (the skill driver-agentgateway)
	var mu sync.Mutex
	made, failed := map[string]int{}, map[string][]string{}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for what, do := range calls {
		for _, ip := range r.copies() {
			wg.Go(func() {
				for {
					select {
					case <-stop:
						return
					default:
					}
					ok, why := do(ip)
					mu.Lock()
					if made[what]++; !ok {
						failed[what] = append(failed[what], why)
					}
					mu.Unlock()
					time.Sleep(20 * time.Millisecond)
				}
			})
		}
	}
	time.Sleep(2 * time.Second)
	began := time.Now()
	want := r.deploy(4)
	deployed := time.Since(began)
	if _, ok := r.untilLive(want, 2*time.Minute); !ok {
		t.Fatal("Live never said all")
	}
	for name, ip := range r.copies() {
		if ok, s := ran(ip, "acme", "orders", a, "refund"); ok {
			t.Errorf("%s still allows refund: %s", name, s)
		}
	}
	time.Sleep(3 * time.Second)
	close(stop)
	wg.Wait()
	for what := range calls {
		if made[what] < 50 || len(failed[what]) > 0 {
			t.Errorf("%s: %d of %d calls failed: %v", what, len(failed[what]), made[what], slices.Compact(failed[what]))
		}
		result(t, "Calls of "+what+", while books gets a new document and agent a loses refund", fmt.Sprintf("%d of %d failed. Deploy took %.1f s", len(failed[what]), made[what], deployed.Seconds()))
	}
}

// cut: run.sh has cut the copy CUT_POD off from agentgateway's controller. A right is taken away: Live must never say all.
//
// Rule: SECURITY.md#what-counts
func cut(t *testing.T) {
	r := start(t)
	ips := r.copies()
	victim := os.Getenv("CUT_POD")
	if ips[victim] == "" {
		t.Fatalf("no copy %s", victim)
	}
	tok := agentToken(t, "globex", "tools", "agent-globex--a", "support")
	began := time.Now()
	want := r.deploy(3)
	var healthy time.Duration
	stale, tries := 0, 0
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		has, copies := r.live(want)
		if has == "all" {
			t.Fatalf("Live said all while %s was cut off", victim)
		}
		for _, c := range copies {
			if c.Name != victim && c.Hash == want["tools"].Hash && healthy == 0 {
				healthy = time.Since(began)
			}
			if c.Name == victim && c.Hash == want["tools"].Hash {
				t.Logf("the copy that's cut off has the new hash: %+v", c)
			}
		}
		tries++
		if ok, _ := ran(ips[victim], "globex", "orders", tok, "refund"); ok {
			stale++
		}
	}
	_, copies := r.live(want)
	var says []string
	for _, c := range copies {
		says = append(says, fmt.Sprintf("%s hash=%q problem=%q", c.Name[len(c.Name)-5:], c.Hash, c.Problem))
	}
	slices.Sort(says)
	result(t, "Refund taken away from Globex's agent a, one copy cut off", fmt.Sprintf("Live said `some` for 60 s. The healthy copy had the new hash after %.1f s. The cut-off copy still ran refund in %d of %d tries. Live's copies: %s",
		healthy.Seconds(), stale, tries, strings.Join(slices.Compact(says), "; ")))
	if healthy == 0 {
		t.Error("the healthy copy never got the new hash")
	}
	if stale == 0 {
		t.Error("the copy that's cut off never ran refund, so this shows nothing")
	}
}

// heal: run.sh has given the copy its network back. Once Live says all, each copy refuses what was taken away. It writes down how long
// that took, and doesn't fail if Live never says so.
func heal(t *testing.T) {
	r := start(t)
	want := map[string]drivers.Rendered{}
	for _, part := range []string{"models", "tools"} {
		x, err := r.d.Render(provider(), accepted(part, 3))
		if err != nil {
			t.Fatal(err)
		}
		want[part] = x
	}
	began := time.Now()
	at, ok := r.untilLive(want, 17*time.Minute)
	if !ok {
		result(t, "The copy's network given back", "Live still said `some` after 17 minutes")
		return
	}
	tok := agentToken(t, "globex", "tools", "agent-globex--a", "support")
	for name, ip := range r.copies() {
		if ok, _ := ran(ip, "globex", "orders", tok, "refund"); ok {
			t.Errorf("%s allows refund after Live said all", name)
		}
	}
	result(t, "The copy's network given back", fmt.Sprintf("Live said `all` %.0f s later. Then each copy refused refund", at.Sub(began).Seconds()))
}

func copyVersions(copies []drivers.Copy) string {
	var v []string
	for _, c := range copies {
		v = append(v, c.Version)
	}
	slices.Sort(v)
	return strings.Join(slices.Compact(v), ", ")
}
