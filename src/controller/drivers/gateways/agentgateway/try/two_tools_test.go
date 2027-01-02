package try

import (
	"context"
	"encoding/base64"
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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/status"
)

// The steps with OpenAPI Tools of the run with two customers. The controller does all of it: it reads each Tool's document with the reader, and
// starts the small gateways. run.sh has made each Org's Tool `orders`, its API and its policy:
//
//	               get_order            refund               get_note
//	Acme           agents a and b       agent a              in the document only
//	Globex         agent a              no agent             in the document only
//	who may        customer, support    support              nobody
//
// In both Orgs, ada has the role customer, and ben the role support.

const (
	smallNS = "loopstrata-gateways-openapi"
	helper  = "ben"
)

// --- the Org's API, a stand-in ---

const v30, v31 = "3.0.3", "3.1.0"

// apiDocument is the API's document. `unnamed` leaves out the operationId of the operation get_order.
func apiDocument(org, version string, unnamed bool) map[string]any {
	op := func(id string) map[string]any {
		o := map[string]any{"operationId": id, "responses": map[string]any{"200": map[string]any{"description": "ok"}},
			"parameters": []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}}}
		if unnamed && id == "get_order" {
			delete(o, "operationId")
		}
		return o
	}
	return map[string]any{"openapi": version, "info": map[string]any{"title": "Orders", "version": "1"},
		"servers": []any{map[string]any{"url": "http://orders." + org + ".svc.cluster.local:9000/v1"}},
		"paths": map[string]any{"/orders/{id}": map[string]any{"get": op("get_order")}, "/orders/{id}/refund": map[string]any{"post": op("refund")},
			"/orders/{id}/note": map[string]any{"get": op("get_note")}}}
}

// api serves the document, and says for each other call what was called, and whose token came. It never repeats the token, and doesn't check
// it. /seen counts the calls that arrived.
func api() http.Handler {
	org := os.Getenv("ORG")
	seen := make(chan map[string]int, 1)
	seen <- map[string]int{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/openapi.json":
			answer(w, apiDocument(org, v30, false))
		case "/unnamed.json":
			answer(w, apiDocument(org, v30, true))
		case "/newer.json":
			answer(w, apiDocument(org, v31, false))
		case "/seen":
			now := <-seen
			answer(w, now)
			seen <- now
		default:
			what := r.Method + " " + r.URL.Path
			now := <-seen
			now[what]++
			seen <- now
			c := claimsOf(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			answer(w, map[string]any{"ran": what, "of": org, "user": c.Sub, "agent": c.Azp})
		}
	})
}

type who struct{ Sub, Azp string }

// claimsOf reads a token without a check.
func claimsOf(token string) (c who) {
	if p := strings.Split(token, "."); len(p) == 3 {
		b, _ := base64.RawURLEncoding.DecodeString(p[1])
		_ = json.Unmarshal(b, &c)
	}
	return c
}

// seen is how often the Org's API got each call.
func (w *two) seen(org string) map[string]int {
	w.t.Helper()
	r, err := plain.Get("http://orders." + org + ".svc.cluster.local:9000/seen")
	if err != nil {
		w.t.Fatal(err)
	}
	defer r.Body.Close()
	out := map[string]int{}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&out); err != nil {
		w.t.Fatal(err)
	}
	return out
}

// --- people ---

// giveRole gives a user of an Org's realm one of the Org's roles.
func (w *two) giveRole(org, user, role string) {
	w.t.Helper()
	read := func(path string, into any) {
		req, _ := http.NewRequestWithContext(w.ctx, http.MethodGet, keycloakAt+"/admin/realms/"+w.place[org]+path, nil)
		req.Header.Set("Authorization", "Bearer "+w.admin())
		r, err := plain.Do(req)
		if err != nil {
			w.t.Fatal(err)
		}
		defer r.Body.Close()
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(into); err != nil || r.StatusCode != http.StatusOK {
			w.t.Fatalf("Keycloak, %s: %d", path, r.StatusCode)
		}
	}
	var users, roles []map[string]any
	read("/users?exact=true&username="+user, &users)
	var one map[string]any
	read("/roles/"+role, &one)
	if roles = append(roles, one); len(users) != 1 {
		w.t.Fatalf("%d users %s in the realm of %s", len(users), user, org)
	}
	w.kc(fmt.Sprintf("%s/users/%s/role-mappings/realm", w.place[org], users[0]["id"]), roles)
}

// as is a user's token for the tool gateway, through an agent.
func (w *two) as(org, agent, user string) string {
	return w.token(org, "agent-"+org+"--"+agent+" "+user, audiences[1])
}

// --- calls ---

const orderCall = `"arguments":{"path":{"id":"7"}}`

// use calls an operation with a client of MCP 2025-06-18, which opens a session first. It gives what the API said, or why not.
func use(ip, org, tool, token, operation string) (said map[string]string, why string) {
	code, b := mcp(ip, org, token, "tools/call", map[string]any{"name": tool + "_" + operation, "arguments": map[string]any{"path": map[string]any{"id": "7"}}})
	return spoke(code, b)
}

// once does it with a client of MCP 2026-07-28: one call, without a session.
func once(ip, org, tool, token, operation string) (said map[string]string, why string) {
	body := json.RawMessage(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
		`"io.modelcontextprotocol/clientInfo":{"name":"try","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}},"name":"` + tool + "_" + operation + `",` + orderCall + `}}`)
	code, b := call(ip, "/tools/"+org, token, body, map[string]string{"Accept": "application/json, text/event-stream",
		"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/call", "Mcp-Name": tool + "_" + operation, drivers.ToolCallHeader: "true"})
	return spoke(code, b)
}

// spoke reads the answer to a tools/call.
func spoke(code int, b []byte) (map[string]string, string) {
	var a struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
		Error *struct{ Code int }
	}
	switch err := json.Unmarshal(b, &a); {
	case code == 0:
		return nil, "no answer"
	case err == nil && a.Error != nil:
		return nil, fmt.Sprintf("%d, JSON-RPC error %d", code, a.Error.Code)
	case code != http.StatusOK || err != nil || a.Result.IsError || len(a.Result.Content) == 0:
		return nil, fmt.Sprint(code)
	}
	said := map[string]string{}
	if json.Unmarshal([]byte(a.Result.Content[0].Text), &said) != nil || said["ran"] == "" {
		return nil, fmt.Sprintf("%d, and not the API's answer", code)
	}
	return said, ""
}

// gets checks at each copy, with both clients, that a call reaches the Org's own API, with this user and agent.
func (w *two) gets(org, agent, user, operation, want string) {
	w.t.Helper()
	token := w.as(org, agent, user)
	is := claimsOf(token)
	for name, ip := range w.copies() {
		for client, by := range map[string]func(string, string, string, string, string) (map[string]string, string){"2025-06-18": use, "2026-07-28": once} {
			said, why := by(ip, org, "orders", token, operation)
			if said["ran"] != want || said["of"] != org || said["user"] != is.Sub || said["agent"] != is.Azp || is.Sub == "" {
				w.t.Errorf("%s of %s through agent %s, %s, at %s, client %s: %v %s", user, org, agent, operation, name, client, said, why)
			}
		}
	}
	result(w.t, fmt.Sprintf("%s's %s through agent %s, %s", org, user, agent, operation), "The API got "+want+", with that user's token for that agent")
}

// refused checks at each copy, with both clients, that a call with this token gets no answer of an API.
func (w *two) refused(what, org, token, operation string) {
	w.t.Helper()
	got := map[string]bool{}
	for name, ip := range w.copies() {
		for _, by := range []func(string, string, string, string, string) (map[string]string, string){use, once} {
			said, why := by(ip, org, "orders", token, operation)
			if got[why] = true; said != nil || !strings.HasPrefix(why, "4") {
				w.t.Errorf("%s, at %s: %v %s", what, name, said, why)
			}
		}
	}
	result(w.t, what, "Refused: "+strings.Join(slices.Sorted(maps.Keys(got)), "; "))
}

// watchTool calls an operation again and again, at each copy.
func (w *two) watchTool(org, tool, agent, user, operation string) *watch {
	return w.watchCalls(func(ip string) int {
		said, why := once(ip, org, tool, w.as(org, agent, user), operation)
		if said != nil && said["of"] == org {
			return http.StatusOK
		}
		code := 0
		if _, _ = fmt.Sscan(strings.TrimSuffix(strings.Fields(why + " 0")[0], ","), &code); code == http.StatusOK {
			code = -http.StatusOK // 200 with an error in it
		}
		return code
	})
}

// --- Tools and policies ---

func (w *two) says(org, tool, condition string) status.Condition {
	w.t.Helper()
	t := &v1alpha1.Tool{}
	w.get(t, org, tool)
	return says(t, condition)
}

func (w *two) untilTool(org, tool string, most time.Duration) time.Time {
	w.t.Helper()
	return w.until("Tool "+tool+" of "+org, most, func() (bool, string) {
		c := w.says(org, tool, "Published")
		return c.Status == status.True, text(c)
	})
}

// addTool makes a Tool with the operation get_order, as Argo CD does.
func (w *two) addTool(org, name, document string) {
	w.t.Helper()
	t := &v1alpha1.Tool{TypeMeta: metav1.TypeMeta{APIVersion: "loopstrata.org/v1alpha1", Kind: "Tool"}, ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: org}}
	t.Spec = v1alpha1.ToolSpec{Description: "Orders.", ActsAs: "user", Operations: map[string]v1alpha1.ToolOperation{"get_order": {Effect: "read"}},
		Backend: v1alpha1.ToolBackend{OpenAPI: &v1alpha1.ToolBackendOpenAPI{URL: "http://orders." + org + ".svc.cluster.local:9000/" + document}}}
	if err := w.git.Create(w.ctx, t); err != nil && !apierrors.IsAlreadyExists(err) { // a step can run again
		w.t.Fatal(err)
	}
}

func (w *two) dropTool(org, name string) {
	w.t.Helper()
	t := &v1alpha1.Tool{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: org}}
	if err := client.IgnoreNotFound(w.git.Delete(w.ctx, t)); err != nil {
		w.t.Fatal(err)
	}
}

// allow grants an operation to an agent, for these roles. disallow takes it away again, and the operation out of the policy.
func allow(p *v1alpha1.AccessPolicySpec, agent, operation string, roles ...string) {
	if p.Roles == nil {
		p.Roles = map[string][]string{}
	}
	p.Roles[operation] = roles
	g := p.Agents[agent]
	if !slices.Contains(g.Tools, operation) {
		g.Tools = append(slices.Clone(g.Tools), operation)
	}
	p.Agents[agent] = g
}

func disallow(p *v1alpha1.AccessPolicySpec, agent, operation string) {
	g := p.Agents[agent]
	g.Tools = slices.DeleteFunc(slices.Clone(g.Tools), func(o string) bool { return o == operation })
	p.Agents[agent] = g
}

// smallGateways is the pod of each small gateway, by <org>/<tool>.
func (w *two) smallGateways() map[string]*corev1.Pod {
	w.t.Helper()
	uid := map[string]string{}
	for _, org := range orgs {
		l := &v1alpha1.ToolList{}
		if err := w.kube.List(w.ctx, l, client.InNamespace(org)); err != nil {
			w.t.Fatal(err)
		}
		for _, t := range l.Items {
			uid[string(t.UID)] = org + "/" + t.Name
		}
	}
	pods, out := &corev1.PodList{}, map[string]*corev1.Pod{}
	if err := w.kube.List(w.ctx, pods, client.InNamespace(smallNS)); err != nil {
		w.t.Fatal(err)
	}
	for i, p := range pods.Items {
		if p.DeletionTimestamp == nil && p.Status.PodIP != "" {
			out[uid[p.Labels["loopstrata.org/tool"]]] = &pods.Items[i]
		}
	}
	return out
}

// --- the steps ---

// twoTools: with OpenAPI Tools, each Org's users get only the operations of their role and their agent. No refused call reaches the API.
//
// Rule: SECURITY.md#what-counts
func twoTools(w *two) {
	t := w.t
	for _, org := range orgs {
		w.untilPublished(org, 5*time.Minute)
		w.untilTool(org, "orders", 5*time.Minute)
	}
	w.untilDeployed(3 * time.Minute)
	result(t, "Both Orgs' Tool orders, and their AccessPolicies", "Published")

	// First what's allowed: before that, a refusal shows nothing.
	for _, org := range orgs {
		w.until("the first call of "+org, 2*time.Minute, func() (bool, string) {
			for _, ip := range w.copies() {
				if said, why := once(ip, org, "orders", w.as(org, "a", person), "get_order"); said == nil {
					return false, why
				}
			}
			return true, ""
		})
	}
	const order, refund = "GET /v1/orders/7", "POST /v1/orders/7/refund"
	w.gets("acme", "a", person, "get_order", order)
	w.gets("acme", "a", helper, "refund", refund)
	w.gets("acme", "b", person, "get_order", order)
	w.gets("globex", "a", helper, "get_order", order)

	before := map[string]map[string]int{"acme": w.seen("acme"), "globex": w.seen("globex")}
	w.refused("Acme's ada, a customer, at refund, which is for support", "acme", w.as("acme", "a", person), "refund")
	w.refused("Acme's ben at refund through agent b, which has no grant for it", "acme", w.as("acme", "b", helper), "refund")
	w.refused("Globex's ben at refund, which no agent of Globex has", "globex", w.as("globex", "a", helper), "refund")
	w.refused("Globex's ben through agent b, which has no grant at all", "globex", w.as("globex", "b", helper), "get_order")
	w.refused("Acme's ben at get_note, which the document has and the Tool doesn't", "acme", w.as("acme", "a", helper), "get_note")
	w.refused("Acme's ben at an operation that isn't in the document", "acme", w.as("acme", "a", helper), "made_up")
	w.refused("Acme's ben at Globex's Tool", "globex", w.as("acme", "a", helper), "get_order")
	w.refused("Globex's ben at Acme's Tool", "acme", w.as("globex", "a", helper), "get_order")
	w.refused("No token", "acme", "", "get_order")
	w.refused("The user's own token, not exchanged", "acme", w.user("acme", helper), "get_order")
	w.refused("A token of the same user and agent for the model gateway", "acme", w.token("acme", "agent-acme--a "+helper, audiences[0]), "get_order")
	for _, org := range orgs {
		if after := w.seen(org); !maps.Equal(before[org], after) {
			t.Errorf("a refused call reached the API of %s: %v, then %v", org, before[org], after)
		}
	}
	result(t, "Calls that the APIs got while these were refused", "None")

	// One address serves all Tools of an Org. The server of `stock` doesn't answer a client of this older form, so its operations aren't there.
	for user, want := range map[string]string{person: "[orders_get_order stock-old_get_stock]", helper: "[orders_get_order orders_refund stock-old_get_stock stock-old_order_stock]"} {
		for _, ip := range w.copies() {
			if got := listed(ip, "acme", w.as("acme", "a", user)); got != want {
				t.Errorf("Acme's %s lists %s, and not %s", user, got, want)
			}
		}
		result(t, "The tools that Acme's "+user+" lists through agent a", want)
	}
}

// twoReach: which pods reach a small gateway, and what a small gateway reaches. A pod's network rules are the same for all its containers. So a
// container that's added to the small gateway's own pod tries it from there.
//
// Rule: SECURITY.md#what-counts
func twoReach(w *two) {
	t := w.t
	small := w.smallGateways()
	acme, globex := small["acme/orders"], small["globex/orders"]
	if acme == nil || globex == nil || len(small) != 2 {
		t.Fatalf("not one small gateway for each Tool: %v", slices.Collect(maps.Keys(small)))
	}
	service := func(name, ns string) string {
		s := &corev1.Service{}
		w.get(s, ns, name)
		return s.Spec.ClusterIP
	}
	// The three ports of a small gateway at its pod, and the two of its Service.
	gateway := []string{acme.Status.PodIP + ":3000", acme.Status.PodIP + ":3001", acme.Status.PodIP + ":15021", service(acme.Labels["loopstrata.org/small-gateway"], smallNS) + ":3000",
		service(acme.Labels["loopstrata.org/small-gateway"], smallNS) + ":3001"}
	own, others := service("orders", "acme")+":9000", map[string]string{
		"the Kubernetes API":         net.JoinHostPort(os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")),
		"Globex's API":               service("orders", "globex") + ":9000",
		"Globex's small gateway":     globex.Status.PodIP + ":3000",
		"Keycloak":                   service("keycloak", "lt-run") + ":8080",
		"the first gateway":          service("gateway", gatewayNS) + ":80",
		"the reader":                 service("reader", systemNS) + ":8080",
		"an address on the internet": "1.1.1.1:443",
	}

	for _, from := range []struct{ what, ns string }{{"another namespace", "lt-run"}, {"the namespace of its own Org", "acme"}, {"the namespace of another Org", "globex"},
		{"the first gateway's namespace, but isn't the gateway", gatewayNS}, {"the controller's namespace, but isn't the controller", systemNS}} {
		got := w.dialFrom(from.ns, append([]string{own}, gateway...))
		if !got[own] {
			t.Errorf("a pod in %s can't reach Acme's API, so this shows nothing", from.ns)
		}
		for _, at := range gateway {
			if got[at] {
				t.Errorf("a pod in %s reaches the small gateway at %s", from.ns, at)
			}
		}
		result(t, "A pod in "+from.what+", at Acme's small gateway", "No connection to any of its ports")
	}

	// Each of these answers a pod that no rule limits, or not to reach it shows nothing. The two others are behind rules of their own.
	alive := w.dialFrom("lt-run", slices.Collect(maps.Values(others)))
	got := w.dialIn(acme, append([]string{own}, slices.Collect(maps.Values(others))...))
	if !got[own] {
		t.Error("Acme's small gateway can't reach its own API, so this shows nothing")
	}
	result(t, "Acme's small gateway, at Acme's API", "Connected")
	for what, at := range others {
		if !alive[at] && what != "Globex's small gateway" && what != "the reader" {
			t.Errorf("%s doesn't answer a pod without rules either, so this shows nothing", what)
		}
		if got[at] {
			t.Errorf("Acme's small gateway reaches %s", what)
		}
		result(t, "Acme's small gateway, at "+what, "No connection")
	}
}

func dialer(name string, targets []string) corev1.EphemeralContainerCommon {
	yes, no, id := true, false, int64(65532)
	return corev1.EphemeralContainerCommon{Name: name, Image: os.Getenv("IMAGE"), Args: []string{"-test.run=TestStandIn"},
		Env: []corev1.EnvVar{{Name: "AGENTGATEWAY_TRY", Value: "standin-dial"}, {Name: "TARGETS", Value: strings.Join(targets, " ")}},
		SecurityContext: &corev1.SecurityContext{RunAsNonRoot: &yes, RunAsUser: &id, AllowPrivilegeEscalation: &no,
			Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}, SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}}}
}

// dial tries to connect to each target, and writes those that answered where Kubernetes shows it.
func dial(t *testing.T) {
	var open []string
	var mu sync.Mutex
	var wg sync.WaitGroup
	for at := range strings.FieldsSeq(os.Getenv("TARGETS")) {
		wg.Go(func() {
			// Three times: a new pod's rules can come a moment after it starts.
			for range 3 {
				if c, err := net.DialTimeout("tcp", at, 2*time.Second); err == nil {
					_ = c.Close()
					mu.Lock()
					open = append(open, at)
					mu.Unlock()
					return
				}
				time.Sleep(time.Second)
			}
		})
	}
	wg.Wait()
	if err := os.WriteFile("/dev/termination-log", []byte("open: "+strings.Join(open, " ")), 0o600); err != nil {
		t.Fatal(err)
	}
}

func opened(s corev1.ContainerState) (map[string]bool, bool) {
	if s.Terminated == nil {
		return nil, false
	}
	list, ok := strings.CutPrefix(s.Terminated.Message, "open:")
	out := map[string]bool{}
	for at := range strings.FieldsSeq(list) {
		out[at] = true
	}
	return out, ok && s.Terminated.ExitCode == 0
}

// dialFrom tries it from a new pod in a namespace.
func (w *two) dialFrom(ns string, targets []string) map[string]bool {
	w.t.Helper()
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{GenerateName: "dial-", Namespace: ns}, Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever,
		AutomountServiceAccountToken: new(bool), Containers: []corev1.Container{corev1.Container(dialer("dial", targets))}}}
	if err := w.kube.Create(w.ctx, p); err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = w.kube.Delete(w.ctx, p) }()
	return w.dialed(p, func() []corev1.ContainerStatus { return p.Status.ContainerStatuses })
}

// dialIn tries it from inside a pod that runs.
func (w *two) dialIn(p *corev1.Pod, targets []string) map[string]bool {
	w.t.Helper()
	w.get(p, p.Namespace, p.Name)
	c := dialer("dial-"+hexOf(3), targets) // a pod keeps those of earlier runs
	p.Spec.EphemeralContainers = append(p.Spec.EphemeralContainers, corev1.EphemeralContainer{EphemeralContainerCommon: c})
	if err := w.kube.SubResource("ephemeralcontainers").Update(w.ctx, p); err != nil {
		w.t.Fatal(err)
	}
	return w.dialed(p, func() []corev1.ContainerStatus {
		return slices.DeleteFunc(slices.Clone(p.Status.EphemeralContainerStatuses), func(s corev1.ContainerStatus) bool { return s.Name != c.Name })
	})
}

func (w *two) dialed(p *corev1.Pod, statuses func() []corev1.ContainerStatus) (out map[string]bool) {
	w.t.Helper()
	if err := wait.PollUntilContextTimeout(w.ctx, time.Second, 3*time.Minute, true, func(context.Context) (bool, error) {
		w.get(p, p.Namespace, p.Name)
		for _, s := range statuses() {
			if s.State.Terminated != nil {
				var ok bool
				if out, ok = opened(s.State); !ok {
					return false, fmt.Errorf("it ended with %d: %s", s.State.Terminated.ExitCode, s.State.Terminated.Message)
				}
				return true, nil
			}
		}
		return false, nil
	}); err != nil {
		w.t.Fatalf("the pod %s/%s, which tries the connections: %v", p.Namespace, p.Name, err)
	}
	return out
}

// twoBad: documents that can't be served. Their Tools say why, and the others go on.
func twoBad(w *two) {
	t := w.t
	watched := map[string]*watch{"Acme's orders": w.watchTool("acme", "orders", "a", person, "get_order"), "Globex's orders": w.watchTool("globex", "orders", "a", person, "get_order")}
	time.Sleep(2 * time.Second)
	// newer comes first: once the driver has left it out, the policy that names both is in force.
	bad := []struct{ tool, document, what string }{
		{"newer", "newer.json", "A Tool whose document is of OpenAPI 3.1"},
		{"unnamed", "unnamed.json", "A Tool whose document has no operationId for its operation"},
	}
	for _, b := range bad {
		w.addTool("acme", b.tool, b.document)
	}
	w.policy("acme", func(p *v1alpha1.AccessPolicySpec) {
		for _, b := range bad {
			allow(p, "a", b.tool+".get_order", "customer")
		}
	})
	for _, b := range bad {
		w.until("the Tool "+b.tool+" says why", 5*time.Minute, func() (bool, string) {
			found, c := w.says("acme", b.tool, "OperationsFound"), w.says("acme", b.tool, "Published")
			if b.tool == "newer" {
				return found.Status == status.True && c.Status == status.False && c.Reason == "NotSupported", text(c)
			}
			// Published waits for the step before it, which failed.
			return found.Status == status.False && found.Reason == "NotFound" && c.Status == status.Unknown && c.Reason == "Waiting", text(found) + "; " + text(c)
		})
		result(t, b.what, "OperationsFound: "+text(w.says("acme", b.tool, "OperationsFound"))+". Published: "+text(w.says("acme", b.tool, "Published")))
		for _, ip := range w.copies() {
			if said, _ := once(ip, "acme", b.tool, w.as("acme", "a", person), "get_order"); said != nil {
				t.Errorf("%s: it was called all the same", b.what)
			}
		}
	}
	result(t, "Acme's AccessPolicy, which grants both", text(w.published("acme")))
	time.Sleep(5 * time.Second)
	for name, x := range watched {
		x.stop()
		result(t, name+", all that time", x.always(t, name))
	}
	for _, org := range orgs {
		if c := w.says(org, "orders", "Published"); c.Status != status.True {
			t.Errorf("the Tool orders of %s: %s", org, text(c))
		}
	}
	w.policy("acme", func(p *v1alpha1.AccessPolicySpec) {
		for _, b := range bad {
			disallow(p, "a", b.tool+".get_order")
			delete(p.Roles, b.tool+".get_order")
		}
	})
	for _, b := range bad {
		w.dropTool("acme", b.tool)
	}
	w.untilPublished("acme", 5*time.Minute)
	w.untilDeployed(3 * time.Minute)
}

// twoTake: a right to an operation is taken away while calls go on: from the agent, and in the last round from the role.
//
// Rule: SECURITY.md#what-counts
func twoTake(w *two) {
	t := w.t
	const rounds = 5
	for round := 1; round <= rounds; round++ {
		gone, stays, other := w.watchTool("acme", "orders", "a", helper, "refund"), w.watchTool("acme", "orders", "a", helper, "get_order"), w.watchTool("globex", "orders", "a", person, "get_order")
		time.Sleep(2 * time.Second)
		from, take := "agent a", func(p *v1alpha1.AccessPolicySpec) { disallow(p, "a", "orders.refund") }
		give := func(p *v1alpha1.AccessPolicySpec) { allow(p, "a", "orders.refund", "support") }
		if round == rounds {
			from = "the role support"
			take = func(p *v1alpha1.AccessPolicySpec) { p.Roles["orders.refund"] = []string{"customer"} }
			give = func(p *v1alpha1.AccessPolicySpec) { p.Roles["orders.refund"] = []string{"support"} }
		}
		changed := w.policy("acme", take)
		at := w.untilPublished("acme", 5*time.Minute)
		time.Sleep(3 * time.Second)
		for _, x := range []*watch{gone, stays, other} {
			x.stop()
		}
		last := gone.refusedBefore(t, "refund", at)
		if len(gone.last) != 2 {
			t.Errorf("before the change, only %d copies allowed refund", len(gone.last))
		}
		if took := last.Sub(changed); took > soon {
			t.Errorf("round %d: refund was still allowed %s after the change", round, took)
		}
		result(t, fmt.Sprintf("refund taken away from %s, round %d", from, round), fmt.Sprintf("The last call allowed began %s after the change. Published after %s. Acme's get_order: %s. Globex's get_order: %s",
			secs(changed, last), secs(changed, at), stays.always(t, "Acme's get_order"), other.always(t, "Globex's get_order")))
		w.policy("acme", give)
		w.untilPublished("acme", 5*time.Minute)
		w.untilTool("acme", "orders", 3*time.Minute)
		w.untilDeployed(3 * time.Minute)
	}
	w.gets("acme", "a", helper, "refund", "POST /v1/orders/7/refund")
}

// twoFirst: how long calls fail after a Tool's first start, though its status says Published. That's issue 224. It says what it saw, and
// fails only if a Tool never works.
func twoFirst(w *two) {
	t := w.t
	const starts, after = 5, 40 * time.Second
	for n := 1; n <= starts; n++ {
		name := fmt.Sprintf("first%d", n)
		old := w.watchTool("globex", "orders", "a", person, "get_order")
		w.addTool("globex", name, "openapi.json")
		w.policy("globex", func(p *v1alpha1.AccessPolicySpec) { allow(p, "a", name+".get_order", "customer") })
		x := w.watchTool("globex", name, "a", person, "get_order")
		var notLive time.Time
		at := w.until("Tool "+name+" of globex", 5*time.Minute, func() (bool, string) {
			c := w.says("globex", name, "Published")
			if (c.Reason == "NotLive" || c.Reason == "KeysMissing") && notLive.IsZero() {
				notLive = time.Now()
			}
			return c.Status == status.True, text(c)
		})
		time.Sleep(after)
		x.stop()
		old.stop()
		if len(x.last) != 2 {
			t.Errorf("%s: only %d copies ever allowed it", name, len(x.last))
		}
		var failed []string
		var before time.Time // when the last call that failed before it began
		for _, f := range x.failed {
			if d := f.began.Sub(at); d >= 0 {
				failed = append(failed, fmt.Sprintf("%.2f s (%d)", d.Seconds(), f.code))
			} else if f.began.After(before) {
				before = f.began
			}
		}
		if notLive.IsZero() {
			notLive = at
		}
		said := "none"
		if len(failed) > 0 {
			said = fmt.Sprintf("%d, which began after %s", len(failed), strings.Join(failed[:min(len(failed), 12)], ", "))
			said += "; the last after " + failed[len(failed)-1]
		}
		result(t, fmt.Sprintf("First start %d: calls that failed in the %s after the question that said Published", n, after), said+fmt.Sprintf(". Before that, the last call that failed began %s earlier. The Tool said NotLive for %s", secs(before, at), secs(notLive, at))+". Globex's Tool orders: "+old.always(t, "Globex's orders"))
		w.policy("globex", func(p *v1alpha1.AccessPolicySpec) {
			disallow(p, "a", name+".get_order")
			delete(p.Roles, name+".get_order")
		})
		w.dropTool("globex", name)
		w.untilPublished("globex", 5*time.Minute)
	}
}
