package agentgateway

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/routes"
)

const acmes = "gateway.tools.acme.all"

// more gives an Org another Tool with an mcp backend, with these operations, which the Org's agent of this index may all use.
func more(in *drivers.Accepted, org, agent int, name string, operations ...string) {
	o := &in.Orgs[org]
	t := drivers.Tool{Name: name, UID: types.UID("uid-of-" + name), Backend: "mcp", URL: "http://" + name + "." + o.Org.Name + ".svc:8080/mcp", ActsAs: "user", Operations: map[string]string{}}
	for _, op := range operations {
		t.Operations[op] = op
		o.Agents[agent].Operations = append(o.Agents[agent].Operations, name+"."+op)
		o.Roles[name+"."+op] = []string{"customer"}
	}
	o.Tools = append(o.Tools, t)
}

func serverOf(t *testing.T, backend *unstructured.Unstructured, tool string) map[string]any {
	t.Helper()
	servers, _, _ := unstructured.NestedSlice(backend.Object, targetsAt...)
	for _, s := range servers {
		if s := s.(map[string]any); s["name"] == tool {
			return s
		}
	}
	return nil
}

// All Tools of an Org are at one address. An agent is led only to the Tools that it was granted, and each rule names its Tool.
func TestAllToolsOfAnOrgHaveOneAddress(t *testing.T) {
	in := orgs("tools")
	more(&in, 0, 0, "stock", "get", "count")
	r := render(t, in)
	objects := objectsOf(t, r)
	if len(r.Left) > 0 {
		t.Errorf("left out %+v", r.Left)
	}
	n := 0
	for _, o := range objects {
		if o.GetKind() == "HTTPRoute" && o.GetLabels()[ownerLabel] == "uid-of-acme" && o.GetLabels()[probeLabel] == "" {
			n++
		}
	}
	b := find(objects, "AgentgatewayBackend", acmes)
	mcp, _, _ := unstructured.NestedMap(b.Object, "spec", "mcp")
	if n != 1 || mcp["prefixMode"] != "Always" || mcp["failureMode"] != "FailOpen" || mcp["sessionRouting"] != "Stateless" || len(serversOf(b)) != 2 {
		t.Errorf("%d routes, and the backend %v", n, mcp)
	}
	// Only the service agent has stock. A rule names the Tool: two Tools can have an operation with the same name.
	const service = `jwt.iss == "https://login.example.net/realms/acme" && jwt.azp in ["agent-acme--service-agent"]`
	if c := serverOf(t, b, "stock")["condition"]; c != service {
		t.Errorf("stock is asked if %v", c)
	}
	if c := serverOf(t, b, "orders")["condition"]; !strings.Contains(fmt.Sprint(c), `"agent-acme--reader", "agent-acme--service-agent"`) {
		t.Errorf("orders is asked if %v", c)
	}
	if e := expressions(b); len(e) != 3 || e[2] != `mcp.tool.target == "stock" && mcp.tool.name in ["count", "get"] && `+service+` && jwt.realm_access.roles.exists(r, r in ["customer"])` {
		t.Errorf("the rules are\n%s", strings.Join(e, "\n"))
	}
	// agentgateway refuses a condition where there's one server only.
	if s := serverOf(t, find(objects, "AgentgatewayBackend", "gateway.tools.globex.all"), "orders"); s == nil || s["condition"] != nil {
		t.Errorf("globex's one Tool is %v", s)
	}
}

// A model API refuses a whole request if one tool's name is too long, or has a dot. The agent sees the backend's name.
func TestAnOperationWithANameThatModelsRefuseIsLeftOut(t *testing.T) {
	for name, there := range map[string]bool{strings.Repeat("x", 57): true, strings.Repeat("x", 58): false, "get.order": false, "get order": false, "get-Order_1": true} {
		in := orgs("tools")
		in.Orgs[0].Tools[0].Operations["issue_refund"] = name
		r := render(t, in)
		e := strings.Join(expressions(find(objectsOf(t, r), "AgentgatewayBackend", acmes)), "\n")
		if strings.Contains(e, `"`+name+`"`) != there || !strings.Contains(e, `"get_order_status"`) || (len(r.Left) == 0) != there {
			t.Errorf("%s: the rules are\n%s\nleft out %+v", name, e, r.Left)
		}
		if !there && (r.Left[0].What != "Tool acme/orders" || r.Left[0].Reason != "NotSupported") {
			t.Errorf("%s: left out %+v", name, r.Left)
		}
	}
}

// An Org with more Tools or rules than agentgateway takes loses only what's too many. The other Org keeps its own.
func TestAnOrgHasAtMostSoManyToolsAndRules(t *testing.T) {
	left := func(in drivers.Accepted, says string) (out []string, b *unstructured.Unstructured) {
		r := render(t, in)
		for _, l := range r.Left {
			if l.Reason != "NotSupported" || !strings.Contains(l.Message, says) {
				t.Errorf("%+v", l)
			}
			out = append(out, l.What)
		}
		if find(objectsOf(t, r), "AgentgatewayBackend", "gateway.tools.globex.all") == nil {
			t.Error("the other Org lost its Tool")
		}
		return out, find(objectsOf(t, r), "AgentgatewayBackend", acmes)
	}
	in := orgs("tools")
	for i := range 129 {
		more(&in, 0, 0, fmt.Sprintf("a-%03d", i), "get")
	}
	out, b := left(in, "at most 128 Tools")
	if !slices.Equal(out, []string{"Tool acme/a-128", "Tool acme/orders"}) || len(serversOf(b)) != 128 {
		t.Errorf("%d servers, and left out %v", len(serversOf(b)), out)
	}

	// 300 operations that the same agents and roles may use are one rule. With a role of its own, each needs one.
	many := make([]string, 300)
	for i := range many {
		many[i] = fmt.Sprintf("op-%03d", i)
	}
	in = orgs("tools")
	more(&in, 0, 0, "big", many...)
	if out, b = left(in, "-"); len(out) > 0 || len(expressions(b)) != 3 {
		t.Errorf("%d rules, and left out %v", len(expressions(b)), out)
	}
	two := orgs("tools") // each Tool alone has few enough
	for _, tool := range []string{"big-1", "big-2"} {
		more(&two, 0, 0, tool, many[:150]...)
		for _, op := range many[:150] {
			two.Orgs[0].Roles[tool+"."+op] = []string{"role-" + op}
		}
	}
	if out, b = left(two, "more than the 256 rules"); !slices.Equal(out, []string{"Tool acme/big-2"}) || len(expressions(b)) != 152 {
		t.Errorf("%d rules, and left out %v", len(expressions(b)), out)
	}
	for _, op := range many {
		in.Orgs[0].Roles["big."+op] = []string{"role-" + op}
	}
	if out, b = left(in, "more than the 256 rules"); !slices.Equal(out, []string{"Tool acme/big"}) || len(expressions(b)) != 2 {
		t.Errorf("%d rules, and left out %v", len(expressions(b)), out)
	}
}

// Rules that would be too long become more of them, for the operations of one Tool and for the agents of all Tools.
func TestALongRuleIsSplit(t *testing.T) {
	in := orgs("tools")
	many := make([]string, 400)
	for i := range many {
		many[i] = fmt.Sprintf("op-%03d-%s", i, strings.Repeat("x", 50))
	}
	more(&in, 0, 0, "big", many...)
	for i := range 300 { // two Tools, each with 300 agents of its own
		for _, tool := range []string{"orders.get_order_status", "big." + many[0]} {
			in.Orgs[0].Agents = append(in.Orgs[0].Agents, drivers.Rights{Name: "a", UID: "u", Client: fmt.Sprintf("agent-%s-%03d-%s", tool[:3], i, strings.Repeat("y", 30)), Operations: []string{tool}})
		}
	}
	r := render(t, in)
	b, p := find(objectsOf(t, r), "AgentgatewayBackend", acmes), find(objectsOf(t, r), "AgentgatewayPolicy", acmes)
	if len(r.Left) > 0 || len(expressions(p)) < 2 {
		t.Fatalf("%d rules on the route, and left out %+v", len(expressions(p)), r.Left)
	}
	clients, names := map[string]bool{}, map[string]bool{}
	for _, e := range append(expressions(b), expressions(p)...) {
		if len(e) > mostExpression {
			t.Errorf("a rule of %d characters", len(e))
		}
	}
	for _, e := range expressions(p) {
		if !strings.HasPrefix(e, `jwt.iss == "https://login.example.net/realms/acme" && jwt.azp in [`) {
			t.Errorf("a rule without the issuer: %.100s", e)
		}
		for _, c := range quotedForm.FindAllString(e, -1)[1:] {
			clients[c] = true
		}
	}
	rights, all := rightsOf(b)
	for _, r := range rights {
		names[r.tool+r.name] = true
	}
	if len(clients) != 602 || !all || len(names) != 402 {
		t.Errorf("%d agents and %d operations", len(clients), len(names))
	}
	// What Deploy reads and writes again is the same.
	again := b.DeepCopy()
	setRights(again, rights)
	if !slices.Equal(expressions(again), expressions(b)) {
		t.Error("the rules aren't the same after they're read")
	}
}

// The addresses that the driver gives for Models and Tools are those where the routes are. A name or an address that could lead
// elsewhere is refused.
func TestItSaysWhereModelsAndToolsAre(t *testing.T) {
	p := gateway
	p.URL = "https://gateway.example.net:8443/"
	d := New(nil)
	at, err := d.ToolsAt(p, "acme")
	if at != "https://gateway.example.net:8443/tools/acme" || err != nil {
		t.Errorf("%s, %v", at, err)
	}
	if _, err := routes.Address(at); err != nil {
		t.Error(err)
	}
	for api, want := range map[string][2]string{
		"openai-chat":        {"chat/completions", "https://gateway.example.net:8443/models/acme/m1/v1/chat/completions"},
		"anthropic-messages": {"messages", "https://gateway.example.net:8443/models/acme/m1/v1/messages"},
	} {
		call, at, err := d.ModelAt(p, "acme", drivers.Model{Name: "m1", API: api})
		if call != want[0] || at != want[1] || err != nil {
			t.Errorf("%s: %s, %s, %v", api, call, at, err)
		}
	}
	if _, _, err := d.ModelAt(p, "acme", drivers.Model{Name: "m1", API: "openai-responses"}); err == nil {
		t.Error("it gives an address for a format that it doesn't serve")
	}
	for _, bad := range []string{"", "https://", "https://a@gateway.example.net", "https://gateway.example.net/x", "https://gateway.example.net?x=1", "gateway.example.net"} {
		p.URL = bad
		if at, err := d.ToolsAt(p, "acme"); err == nil {
			t.Errorf("%q gives %s", bad, at)
		}
	}
	p.URL = "https://gateway.example.net"
	if at, err := d.ToolsAt(p, "acme/../globex"); err == nil {
		t.Errorf("it gives %s", at)
	}
	// The addresses are where the routes are.
	at, _ = d.ToolsAt(p, "acme")
	rules, _, _ := unstructured.NestedSlice(find(objectsOf(t, render(t, orgs("tools"))), "HTTPRoute", acmes).Object, "spec", "rules")
	if !strings.Contains(fmt.Sprint(rules), "value:"+strings.TrimPrefix(at, p.URL)+"]") {
		t.Errorf("no route at %s: %v", at, rules)
	}
}

// both is acme with an openapi Tool, orders, and an mcp one, stock.
func both(change func(string) string) drivers.Accepted {
	in := openapiOrgs(change)
	more(&in, 0, 0, "stock", "get", "count")
	return in
}

// One Tool moves to a new small gateway, and another loses a right. The right goes before any small gateway is written, and the first Tool never
// stops: it stays at the old small gateway until the new one has started.
func TestOneToolLosesARightWhileAnotherMoves(t *testing.T) {
	c := newSmallCluster(t)
	before := renderSmall(t, both(nil))
	c.deploy(t, before)
	in := both(anotherText)
	delete(in.Orgs[0].Roles, "stock.count")
	after := renderSmall(t, in)
	was, is := smallNameOf(t, before, "acme"), smallNameOf(t, after, "acme")
	had, _ := rightsOf(c.backend(t, "acme"))
	looks := func() {
		rights, all := rightsOf(c.backend(t, "acme"))
		if c.sendsTo(t) != was || !all || len(rights) != len(had)-1 || slices.ContainsFunc(rights, func(r right) bool { return r.name == `"count"` }) {
			t.Errorf("while it waits, orders goes to %s, and the rights are %v", c.sendsTo(t), rights)
		}
	}
	var looked atomic.Int32 // Deploy writes and reads some at the same time
	c.fail = func(verb string, o client.Object) error {
		if verb == "create" && o.GetName() == is {
			looked.Add(1)
			looks()
		}
		return nil
	}
	c.kube.ready = func(name string) bool {
		if name == is {
			looked.Add(1)
			looks()
		}
		return looked.Load() > 6
	}
	c.deploy(t, after)
	if looked.Load() < 7 || c.sendsTo(t) != is || probeHash(t, c.kube, "acme") != after.Hash {
		t.Errorf("looked %d times, and orders goes to %s", looked.Load(), c.sendsTo(t))
	}
}

// stock.count changes who may use it, while orders moves to a new small gateway. Whoever may use it before and after goes on. Who is new waits, and
// who isn't there any more is out at once.
func TestARightThatChangesStaysForThoseWhomBothAllow(t *testing.T) {
	c := newSmallCluster(t)
	before := both(nil)
	before.Orgs[0].Roles["stock.count"] = []string{"customer", "clerk"}
	c.deploy(t, renderSmall(t, before))
	mayCount := func() (out []string) {
		rights, _ := rightsOf(c.backend(t, "acme"))
		for _, r := range rights {
			if r.tool == "stock" && r.name == `"count"` {
				out = append(out, r.may)
			}
		}
		return out
	}
	was := mayCount()
	in := both(anotherText)
	in.Orgs[0].Roles["stock.count"] = []string{"customer", "auditor"}
	after := renderSmall(t, in)
	is := smallNameOf(t, after, "acme")
	var want string
	for _, r := range rightsIn(find(objectsOf(t, after), "AgentgatewayBackend", acmes)) {
		if r.tool == "stock" && r.name == `"count"` {
			want = r.may
		}
	}
	looked := 0
	c.kube.ready = func(name string) bool {
		if name == is {
			looked++
			if got := mayCount(); len(was) != 1 || !slices.Equal(got, []string{"(" + was[0] + ") && (" + want + ")"}) {
				t.Errorf("while it waits, stock.count is for %q", got)
			}
		}
		return looked > 1
	}
	c.deploy(t, after)
	if got := mayCount(); looked < 2 || !slices.Equal(got, []string{want}) {
		t.Errorf("looked %d times, and at the end stock.count is for %q", looked, got)
	}
}

func rightsIn(b *unstructured.Unstructured) []right { rights, _ := rightsOf(b); return rights }

// While a right changes, the rule allows only what both the old and the new one allow. A repeated deploy doesn't make it longer, and one
// that's too long gives nothing.
func TestBothRights(t *testing.T) {
	a, b := right{"orders", `"get"`, `x == "a"`}, right{"orders", `"get"`, `x == "b"`}
	both, ok := a.and(b)
	if !ok || both.may != `(x == "a") && (x == "b")` {
		t.Errorf("%v, %t", both, ok)
	}
	if again, ok := both.and(b); !ok || again != both {
		t.Errorf("a deploy that's tried again makes it longer: %v", again)
	}
	if same, ok := a.and(a); !ok || same != a {
		t.Errorf("%v", same)
	}
	// If agentgateway wouldn't take the rule, the right goes.
	long := right{"orders", `"get"`, strings.Repeat("y", mostExpression-100)}
	if _, ok := a.and(long); !ok {
		t.Error("a rule that fits is refused")
	}
	long.may = strings.Repeat("y", mostExpression-20)
	if _, ok := a.and(long); ok {
		t.Error("a rule that's too long is written")
	}
	b2 := &unstructured.Unstructured{Object: map[string]any{}}
	setRights(b2, []right{both})
	if rights, all := rightsOf(b2); !all || !slices.Equal(rights, []right{both}) {
		t.Errorf("read again: %v", rights)
	}
}

// If nothing waits for a small gateway, one write takes the right away and gives the new ones, before the small gateways are looked at.
func TestARightGoesInOneWrite(t *testing.T) {
	c := newSmallCluster(t)
	c.deploy(t, renderSmall(t, both(nil)))
	in := both(nil)
	delete(in.Orgs[0].Roles, "stock.count")
	more(&in, 0, 0, "new", "get")
	c.deploy(t, renderSmall(t, in))
	n := 0
	for _, w := range *c.log {
		if w == "update AgentgatewayBackend/"+acmes {
			n++
		}
	}
	if n != 1 || (*c.log)[0] != "update AgentgatewayBackend/"+acmes {
		t.Errorf("it wrote %v", *c.log)
	}
}

// The address of an mcp server changes. Nobody approves the old one any more.
func TestAnMCPServerThatMovesLosesItsOldPlaceFirst(t *testing.T) {
	c := newSmallCluster(t)
	c.deploy(t, renderSmall(t, both(nil)))
	in := both(anotherText) // with a new small gateway, so that the backend waits
	in.Orgs[0].Tools[1].URL = "http://stock.acme.svc:8080/another"
	after := renderSmall(t, in)
	is := smallNameOf(t, after, "acme")
	c.kube.ready = func(name string) bool {
		if name == is {
			if rights, _ := rightsOf(c.backend(t, "acme")); slices.ContainsFunc(rights, func(r right) bool { return r.tool == "stock" }) {
				t.Error("the old place still gets calls")
			}
		}
		return true
	}
	c.deploy(t, after)
	if rights, _ := rightsOf(c.backend(t, "acme")); !slices.ContainsFunc(rights, func(r right) bool { return r.tool == "stock" }) {
		t.Error("the new place gets no calls")
	}
}

// A small gateway that can't be written takes only its own Tool away. The Org's other Tool stays, alone, so without a condition.
func TestABrokenSmallGatewayTakesOnlyItsTool(t *testing.T) {
	c := newSmallCluster(t)
	c.deploy(t, renderSmall(t, both(nil)))
	after := renderSmall(t, both(anotherText))
	is := smallNameOf(t, after, "acme")
	c.fail = func(verb string, o client.Object) error {
		if o.GetName() == is {
			return apierrors.NewForbidden(schema.GroupResource{}, is, errors.New("over quota"))
		}
		return nil
	}
	c.deploy(t, after)
	b := c.backend(t, "acme")
	rights, all := rightsOf(b)
	if stock := serverOf(t, b, "stock"); len(serversOf(b)) != 1 || stock == nil || stock["condition"] != nil || !all || len(rights) != 2 {
		t.Errorf("the servers are %v, and the rights %v", serversOf(b), rights)
	}
	if !c.has(t, gwAPI, "HTTPRoute", "loopstrata-gateways", acmes) || probeHash(t, c.kube, "acme") != after.Hash {
		t.Error("the other Tool is held up")
	}
	for _, k := range ownKinds {
		if c.has(t, k.apiVersion, k.kind, "loopstrata-gateways", "gateway.tools.acme.orders.live") {
			t.Errorf("the %s with which Live asks its small gateway is there", k.kind)
		}
	}
	// Live names it, since the backend leads nowhere for it.
	policies, err := c.policies(t.Context(), mustSettings(t), "gateway", "tools")
	if err != nil {
		t.Fatal(err)
	}
	left, err := c.silent(t.Context(), mustSettings(t), "gateway", objectsOf(t, after), policies, nil)
	if err != nil || !slices.ContainsFunc(left, func(l drivers.Left) bool {
		return l.What == "Tool acme/orders" && strings.Contains(l.Message, "no way")
	}) {
		t.Errorf("%+v, %v", left, err)
	}
}

func mustSettings(t *testing.T) settings {
	s, err := settingsOf(gatewayWithSmall)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A right can't be taken away: the API server doesn't answer. Then nothing new is given, the hash stays, and the old small gateway too.
func TestARightThatCannotBeTakenAwayStopsTheDeploy(t *testing.T) {
	c := newSmallCluster(t)
	c.waits.ready, c.waits.settle = time.Millisecond, 0
	before := renderSmall(t, both(nil))
	c.deploy(t, before)
	in := both(anotherText)
	delete(in.Orgs[0].Roles, "stock.count")
	after := renderSmall(t, in)
	c.fail = func(verb string, o client.Object) error {
		if o.GetName() == acmes {
			return apierrors.NewTimeoutError("made up", 1)
		}
		return nil
	}
	if err := c.Deploy(t.Context(), gatewayWithSmall, after); err == nil || probeHash(t, c.kube, "acme") != before.Hash ||
		!c.has(t, "apps/v1", "Deployment", smallNamespace, smallNameOf(t, before, "acme")) {
		t.Errorf("it says %v, and the hash is %s", err, probeHash(t, c.kube, "acme"))
	}
	c.fail = nil
	c.deploy(t, after)
	if probeHash(t, c.kube, "acme") != after.Hash {
		t.Error("the next deploy doesn't finish the work")
	}
}

// A rule that the driver doesn't know gives nothing in the meantime.
func TestARuleThatSomebodyAddedGoesFirst(t *testing.T) {
	c := newSmallCluster(t)
	c.deploy(t, renderSmall(t, both(nil)))
	b := c.backend(t, "acme")
	rules, _, _ := unstructured.NestedStringSlice(b.Object, rulesAt...)
	if err := unstructured.SetNestedStringSlice(b.Object, append(rules, "true"), rulesAt...); err != nil {
		t.Fatal(err)
	}
	if err := c.kube.Update(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	after := renderSmall(t, both(anotherText))
	is := smallNameOf(t, after, "acme")
	c.fail = func(verb string, o client.Object) error {
		if verb == "create" && o.GetName() == is && slices.Contains(expressions(c.backend(t, "acme")), "true") {
			t.Error("the rule is still there")
		}
		return nil
	}
	c.deploy(t, after)
	if n := maps.Keys(serversOf(c.backend(t, "acme"))); len(slices.Collect(n)) != 2 {
		t.Error("a Tool is gone")
	}
}
