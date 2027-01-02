package loops_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/loops"
	readerpkg "loopstrata.org/controller/reader"
	"loopstrata.org/controller/status"
	"loopstrata.org/controller/testcluster"
)

// --- what these tests use ---

// policyWorld is an Org with the agents helper and rogue and the Tool orders, and no policy. What the loop writes for it goes when the test
// ends. Call it before the test starts a controller.
func policyWorld(t *testing.T, name string, use *v1alpha1.OrgUse) world {
	t.Helper()
	t.Cleanup(func() {
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "policy-" + name, Namespace: testcluster.Namespace}}
		if err := client.IgnoreNotFound(cluster.Admin.Delete(context.Background(), cm)); err != nil {
			t.Error(err)
		}
	})
	o := gatewayOrg(t, name, use)
	return world{org: o, tool: gatewayTool(t, o), agents: []*v1alpha1.Agent{gatewayAgent(t, o, "helper"), gatewayAgent(t, o, "rogue")}}
}

// granting is a policy that gives each agent these operations. The role customer may use each.
func granting(given map[string][]string) v1alpha1.AccessPolicySpec {
	s := v1alpha1.AccessPolicySpec{Agents: map[string]v1alpha1.AgentGrant{}, Roles: map[string][]string{}}
	for agent, ops := range given {
		s.Agents[agent] = v1alpha1.AgentGrant{Tools: ops}
		for _, op := range ops {
			s.Roles[op] = []string{"customer"}
		}
	}
	return s
}

var (
	getOnly = map[string][]string{"helper": {"orders.get_order"}}
	both    = map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}}
)

// newPolicy is the Org's AccessPolicy, until the test ends.
func newPolicy(t *testing.T, w world, spec v1alpha1.AccessPolicySpec) *v1alpha1.AccessPolicy {
	t.Helper()
	p := &v1alpha1.AccessPolicy{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: w.org.Name}, Spec: spec}
	put(t, cluster.Git, p)
	return p
}

func changePolicy(t *testing.T, p *v1alpha1.AccessPolicy, spec v1alpha1.AccessPolicySpec) {
	t.Helper()
	edit(t, p, func(p *v1alpha1.AccessPolicy) { p.Spec = spec })
}

func isPublished(t *testing.T, p *v1alpha1.AccessPolicy) {
	t.Helper()
	becomes(t, p, "Published", "True", "Published")
	if c := conditionOf(p, "Ready"); c.Status != status.True {
		t.Errorf("it's Published, and Ready is %+v", c)
	}
}

// policyMap is policy-<org> as it's stored.
func policyMap(t *testing.T, org string) *corev1.ConfigMap {
	t.Helper()
	cm := &corev1.ConfigMap{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: testcluster.Namespace, Name: "policy-" + org}, cm); err != nil {
		t.Fatal(err)
	}
	return cm
}

// unchanged fails the test if policy-<org> was written since.
func unchanged(t *testing.T, before *corev1.ConfigMap) {
	t.Helper()
	now := &corev1.ConfigMap{}
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(before), now); err != nil {
		t.Fatal(err)
	}
	if now.ResourceVersion != before.ResourceVersion || now.UID != before.UID {
		t.Errorf("%s was written: it's\n%s\nand it was\n%s", before.Name, now.Data["record"], before.Data["record"])
	}
}

func remove(t *testing.T, o client.Object) {
	t.Helper()
	if err := cluster.Git.Delete(t.Context(), o); err != nil {
		t.Fatal(err)
	}
}

// --- the tests ---

// A new policy is in force at once, and Published only when each copy of the gateway has it. Its record has the uids and the operations
// that were accepted. A set gives nothing that can't be undone, and the status says what it withheld.
//
// Rule: docs/CONTROLLER.md#accesspolicy
func TestAPolicyIsAcceptedAndPublished(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	g.lag = true
	w := policyWorld(t, "ap-new", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	spec := granting(getOnly)
	spec.Sets = map[string]v1alpha1.RightsSet{"shared": {Tools: []string{"orders.get_order", "orders.issue_refund"}, Egress: []string{"nowhere"}}}
	spec.Agents["rogue"] = v1alpha1.AgentGrant{Sets: []string{"shared"}}
	p := newPolicy(t, w, spec)

	// It's in force at once, and Published only when each copy has it.
	becomes(t, p, "Enforceable", "True", "Enforceable")
	becomes(t, p, "Published", "Unknown", "Deploying")
	g.set(func(g *gate) { g.lag = false })
	isPublished(t, p)
	liveIs(t, g, map[string][]string{"ap-new": {"helper:orders.get_order", "rogue:orders.get_order"}})

	// The record is as docs/AGENT-PROXY.md has it.
	r, labels := recordOf(t, "policy-ap-new")
	keysAre(t, "the record", r, "format", "orgUid", "hash", "agents", "tools", "spec")
	if fmt.Sprint(r["format"]) != "1" || r["orgUid"] != string(w.org.UID) || labels[engine.OwnerLabel] != string(w.org.UID) {
		t.Errorf("whose record is it? %v %v", r, labels)
	}
	if want := map[string]any{"helper": string(w.agents[0].UID), "rogue": string(w.agents[1].UID)}; !maps.Equal(r["agents"].(map[string]any), want) {
		t.Errorf("its agents: %v", r["agents"])
	}
	if got, _ := json.Marshal(r["tools"]); string(got) != fmt.Sprintf(`{"orders":{"actsAs":"user","backend":"openapi","host":"orders.example.net","operations":{"get_order":{"backendName":"get_order","effect":"read","method":"GET","path":"/get_order"},"issue_refund":{"backendName":"refunds.issue","effect":"irreversible","method":"GET","path":"/refunds.issue"}},"server":"https://api.example.net/v1","uid":%q}}`, w.tool.UID) {
		t.Errorf("its tools: %s", got)
	}
	kept, _ := json.Marshal(r["spec"])
	var asked any
	b, _ := json.Marshal(p.Spec)
	_ = json.Unmarshal(b, &asked)
	if want, _ := json.Marshal(asked); string(kept) != string(want) {
		t.Errorf("its spec is\n%s\nand not\n%s", kept, want)
	}

	// The status has the rights in full. A set gives nothing that can't be undone.
	if p.Status.Hash == "" || p.Status.Hash != r["hash"] {
		t.Errorf("the status has the hash %q, and the record %v", p.Status.Hash, r["hash"])
	}
	if got := p.Status.Agents["rogue"]; !slices.Equal(got.Tools, []string{"orders.get_order"}) || !slices.Equal(got.Egress, []string{"nowhere"}) || len(p.Status.Agents) != 2 {
		t.Errorf("the rights: %+v", p.Status.Agents)
	}
	if !slices.Equal(p.Status.Withheld, []string{"shared: orders.issue_refund"}) {
		t.Errorf("withheld: %v", p.Status.Withheld)
	}
	if len(p.Status.Unknown) != 1 || !strings.Contains(p.Status.Unknown[0], "nowhere") || len(p.Status.Unenforceable) > 0 {
		t.Errorf("unknown: %v, unenforceable: %v", p.Status.Unknown, p.Status.Unenforceable)
	}

	// To look again writes nothing.
	before, version := policyMap(t, "ap-new"), p.ResourceVersion
	wakeThroughOrg(t, "ap-new")
	looksAgain(t, g, 10)
	unchanged(t, before)
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil || p.ResourceVersion != version {
		t.Errorf("the policy's status was written again: %v", err)
	}
}

// An Agent or a Tool that's deleted and made again gets no right of the first one: neither in the record nor at the gateway. The security owner
// grants it by changing the policy.
//
// Rule: docs/CONTROLLER.md#accesspolicy
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAnAgentOrAToolMadeAgainGetsNothing(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := policyWorld(t, "ap-again", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	p := newPolicy(t, w, granting(getOnly))
	isPublished(t, p)
	liveIs(t, g, map[string][]string{"ap-again": {"helper:orders.get_order"}})
	tools := func(want ...types.UID) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			r, _ := g.rulesOf("tools", "ap-again")
			var got []types.UID
			for _, tl := range r.Tools {
				got = append(got, tl.UID)
			}
			if !slices.Equal(got, want) {
				return fmt.Errorf("the gateway has the Tools %v, and not %v", got, want)
			}
			return nil
		})
	}
	tools(w.tool.UID)
	before := policyMap(t, "ap-again")

	remove(t, w.agents[0])
	liveIs(t, g, map[string][]string{"ap-again": nil})
	again := gatewayAgent(t, w.org, "helper")
	if again.UID == w.agents[0].UID {
		t.Fatal("it has the same uid")
	}
	// The status says so, and doesn't list rights that the new one doesn't have.
	testcluster.Eventually(t, func() error {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil {
			return err
		}
		if m := conditionOf(p, "Enforceable").Message; !strings.Contains(m, "get nothing until it changes: helper") || len(p.Status.Agents) > 0 {
			return fmt.Errorf("the status says %q, and has %v", m, p.Status.Agents)
		}
		return nil
	})
	looksAgain(t, g, 10)
	liveIs(t, g, map[string][]string{"ap-again": nil})
	unchanged(t, before)

	remove(t, w.tool)
	tools()
	tool := gatewayTool(t, w.org)
	looksAgain(t, g, 10)
	tools()
	unchanged(t, before)

	// A change of the policy grants both.
	changePolicy(t, p, granting(both))
	liveIs(t, g, map[string][]string{"ap-again": {"helper:orders.get_order,orders.issue_refund"}})
	tools(tool.UID)
	isPublished(t, p)
	r, _ := recordOf(t, "policy-ap-again")
	if field(r, "agents", "helper") != string(again.UID) || field(r, "tools", "orders", "uid") != string(tool.UID) {
		t.Errorf("the record has other uids: %v", r)
	}
	if m := conditionOf(p, "Enforceable").Message; m != "" {
		t.Errorf("it still says %q", m)
	}
}

// A name that leads nowhere when the policy is accepted gets nothing when somebody uses it later.
//
// Rule: docs/CONTROLLER.md#accesspolicy
func TestANameThatAppearsLaterGetsNothing(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := policyWorld(t, "ap-later", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	p := newPolicy(t, w, granting(map[string][]string{"late": {"orders.get_order", "refunds.list"}}))
	isPublished(t, p)
	if u := strings.Join(p.Status.Unknown, "; "); !strings.Contains(u, "agents.late is not an Agent") || !strings.Contains(u, "refunds.list") {
		t.Errorf("unknown: %v", p.Status.Unknown)
	}
	const missing = "these Agents weren't there when the policy was accepted, and get nothing until it changes: late; " +
		"these Tools weren't there when the policy was accepted, and nobody gets them until it changes: refunds; " +
		"these operations weren't there when the policy was accepted, and nobody gets them until it changes: refunds.list"
	if m := conditionOf(p, "Enforceable").Message; m != missing {
		t.Errorf("it says %q", m)
	}
	before := policyMap(t, "ap-later")
	late := gatewayAgent(t, w.org, "late")
	refunds := newTool("ap-later", "refunds", "https://refunds.example.net/openapi.json")
	refunds.Spec.Operations = map[string]v1alpha1.ToolOperation{"list": {Effect: "read"}}
	put(t, cluster.Git, refunds)
	toolStatus(t, refunds, []string{"list"}, true)
	testcluster.Eventually(t, func() error { // it saw both
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil || len(p.Status.Unknown) > 0 {
			return fmt.Errorf("unknown: %v, %v", p.Status.Unknown, err)
		}
		return nil
	})
	looksAgain(t, g, 10)
	unchanged(t, before)
	if m := becomes(t, p, "Enforceable", "True", "Enforceable"); m != missing {
		t.Errorf("they're there now, and it doesn't say that they get nothing: %q", m)
	}
	liveIs(t, g, map[string][]string{"ap-later": nil})
	if r, _ := g.rulesOf("tools", "ap-later"); len(r.Tools) != 1 || r.Tools[0].Name != "orders" {
		t.Errorf("the gateway has the Tools %+v", r.Tools)
	}

	changePolicy(t, p, granting(map[string][]string{"late": {"refunds.list"}}))
	liveIs(t, g, map[string][]string{"ap-later": {"late:refunds.list"}})
	r, _ := recordOf(t, "policy-ap-later")
	if field(r, "agents", "late") != string(late.UID) || field(r, "tools", "refunds", "uid") != string(refunds.UID) || field(r, "tools", "orders") != nil {
		t.Errorf("the record: %v", r)
	}
}

// freezer holds back what the API server tells the controller's copy in memory about Agents and Tools, while it's frozen. A name that's
// missing there is only a moment old: an Agent or a Tool can be at the API server already.
type freezer struct {
	mu     sync.Mutex
	frozen bool
	thaw   chan struct{}
}

func (f *freezer) freeze() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frozen, f.thaw = true, make(chan struct{})
}

func (f *freezer) unfreeze() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.frozen {
		f.frozen = false
		close(f.thaw)
	}
}

// through gives each watch of Agents and Tools a body that keeps what it reads while frozen.
func (f *freezer) through(r *http.Request, next http.RoundTripper) (*http.Response, error) {
	answer, err := next.RoundTrip(r)
	if err != nil || !(strings.HasSuffix(r.URL.Path, "/agents") || strings.HasSuffix(r.URL.Path, "/tools")) || r.URL.Query().Get("watch") != "true" {
		return answer, err
	}
	answer.Body = &heldBody{ReadCloser: answer.Body, f: f, ctx: r.Context()}
	return answer, nil
}

type heldBody struct {
	io.ReadCloser
	f   *freezer
	ctx context.Context
}

func (b *heldBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.f.mu.Lock()
	frozen, thaw := b.f.frozen, b.f.thaw
	b.f.mu.Unlock()
	if frozen {
		select {
		case <-thaw:
		case <-b.ctx.Done():
		}
	}
	return n, err
}

// The copy in memory can be a moment old. A version that names an Agent or a Tool which is at the API server, and not yet in that copy, still
// records it: the loop asks the API server. Otherwise it would get nothing until the policy changes, as Argo CD's waves have it.
//
// Rule: docs/CONTROLLER.md#accesspolicy
func TestANameThatTheCopyInMemoryLacksIsRecorded(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := policyWorld(t, "ap-stale", nil)
	f := &freezer{}
	via(f.through).Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	t.Cleanup(f.unfreeze) // before the controller stops
	p := newPolicy(t, w, granting(getOnly))
	isPublished(t, p)
	if _, there := p.Status.Agents["helper"]; !there { // the copy in memory has the Agents that were there first
		t.Fatalf("the status has %+v", p.Status.Agents)
	}

	f.freeze()
	late := gatewayAgent(t, w.org, "late")
	shipping := newTool(w.org.Name, "shipping", "https://shipping.example.net/openapi.json")
	shipping.Spec.Operations = map[string]v1alpha1.ToolOperation{"track": {Effect: "read"}}
	put(t, cluster.Git, shipping)
	toolStatus(t, shipping, []string{"track"}, true)
	changePolicy(t, p, granting(map[string][]string{"helper": {"orders.get_order"}, "late": {"orders.get_order", "shipping.track"}}))
	becomes(t, p, "Enforceable", "True", "Enforceable")
	if u := strings.Join(p.Status.Unknown, "; "); !strings.Contains(u, "agents.late is not an Agent") || !strings.Contains(u, "shipping.track") {
		t.Fatalf("the copy in memory has the Agent or the Tool already, so this tests nothing: unknown is %q", u)
	}
	r, _ := recordOf(t, "policy-ap-stale")
	if field(r, "agents", "late") != string(late.UID) {
		t.Errorf("the record doesn't have the Agent that the API server has: %v", r["agents"])
	}
	if field(r, "tools", "shipping", "uid") != string(shipping.UID) || field(r, "tools", "shipping", "actsAs") != "user" ||
		field(r, "tools", "shipping", "operations", "track", "effect") != "read" {
		t.Errorf("the record doesn't have the Tool that the API server has: %v", r["tools"])
	}
	if m := conditionOf(p, "Enforceable").Message; m != "" {
		t.Errorf("it says %q", m)
	}
	before := policyMap(t, "ap-stale")

	f.unfreeze()
	liveIs(t, g, map[string][]string{"ap-stale": {"helper:orders.get_order", "late:orders.get_order,shipping.track"}})
	testcluster.Eventually(t, func() error {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil {
			return err
		}
		if _, there := p.Status.Agents["late"]; !there || len(p.Status.Unknown) > 0 {
			return fmt.Errorf("the status has %+v, and unknown %v", p.Status.Agents, p.Status.Unknown)
		}
		return nil
	})
	unchanged(t, before)
}

// effect gives a Tool's operation this effect, and makes the operation if there's none.
func effect(tl *v1alpha1.Tool, op, is string) {
	about := tl.Spec.Operations[op]
	about.Effect = is
	tl.Spec.Operations[op] = about
}

// A Tool's owner writes the effect of each operation, and a set grants by it. So a grant holds only for the effect that was accepted: a change
// of it, or a new operation, gives nobody anything until the security owner changes the policy.
//
// Rule: docs/CONTROLLER.md#accesspolicy
func TestAnEffectIsAsThePolicyAcceptedIt(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := policyWorld(t, "ap-effect", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	spec := func(shared ...string) v1alpha1.AccessPolicySpec {
		s := granting(both)
		s.Sets = map[string]v1alpha1.RightsSet{"shared": {Tools: shared}}
		s.Agents["rogue"] = v1alpha1.AgentGrant{Sets: []string{"shared"}}
		return s
	}
	p := newPolicy(t, w, spec("orders.get_order", "orders.issue_refund", "orders.list_orders"))
	isPublished(t, p)
	before := policyMap(t, "ap-effect")

	// is waits until the gateway and the status say the same: what each agent has, what the sets withhold, and the last words of Enforceable.
	is := func(t *testing.T, helper, rogue []string, withheld []string, says string) {
		t.Helper()
		looksAgain(t, g, 3)
		liveIs(t, g, map[string][]string{"ap-effect": {"helper:" + strings.Join(helper, ","), "rogue:" + strings.Join(rogue, ",")}})
		testcluster.Eventually(t, func() error {
			fresh := &v1alpha1.AccessPolicy{}
			if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), fresh); err != nil {
				return err
			}
			*p = *fresh
			sorted := func(agent string) []string { return slices.Sorted(slices.Values(p.Status.Agents[agent].Tools)) }
			a, m := p.Status.Agents, conditionOf(p, "Enforceable").Message
			if !slices.Equal(sorted("helper"), helper) || !slices.Equal(sorted("rogue"), rogue) || !slices.Equal(p.Status.Withheld, withheld) || !strings.HasSuffix(m, says) || (says == "" && m != "") {
				return fmt.Errorf("the status has %+v, withholds %v, and says %q", a, p.Status.Withheld, m)
			}
			return nil
		})
	}
	change := func(found []string, change func(*v1alpha1.Tool)) {
		t.Helper()
		edit(t, w.tool, change)
		toolStatus(t, w.tool, found, true)
	}
	const get, refund, list = "orders.get_order", "orders.issue_refund", "orders.list_orders"
	const missing = "these operations weren't there when the policy was accepted, and nobody gets them until it changes: " + list
	const other = missing + "; these operations have another effect than the policy was accepted with, and nobody gets them until it changes: "
	found := []string{"get_order", "issue_refund"}
	is(t, []string{get, refund}, []string{get}, []string{"shared: " + refund}, missing)

	t.Run("irreversible to read", func(t *testing.T) {
		change(found, func(tl *v1alpha1.Tool) { effect(tl, "issue_refund", "read") })
		is(t, []string{get}, []string{get}, []string{"shared: " + refund}, other+refund+" (was irreversible, is read)")
		if r, _ := g.rulesOf("tools", "ap-effect"); len(r.Tools) != 1 || len(r.Tools[0].Operations) != 1 {
			t.Errorf("the gateway has the Tools %+v", r.Tools)
		}
		unchanged(t, before)
	})
	t.Run("read to irreversible", func(t *testing.T) {
		change(found, func(tl *v1alpha1.Tool) {
			effect(tl, "issue_refund", "irreversible")
			effect(tl, "get_order", "irreversible")
		})
		is(t, []string{refund}, nil, []string{"shared: " + get, "shared: " + refund}, other+get+" (was read, is irreversible)")
		unchanged(t, before)
	})
	t.Run("a new operation", func(t *testing.T) {
		found = append(found, "list_orders")
		change(found, func(tl *v1alpha1.Tool) { effect(tl, "get_order", "read"); effect(tl, "list_orders", "read") })
		is(t, []string{get, refund}, []string{get}, []string{"shared: " + refund}, missing)
		if len(p.Status.Unknown) > 0 {
			t.Errorf("it's there now, and unknown has %v", p.Status.Unknown)
		}
		unchanged(t, before)
	})
	t.Run("another name at the backend", func(t *testing.T) {
		// The effect stays `read`, and the operation would refund.
		renamed := func(to string) {
			t.Helper()
			change(found, func(tl *v1alpha1.Tool) {
				about := tl.Spec.Operations["get_order"]
				about.BackendName = to
				tl.Spec.Operations["get_order"] = about
			})
		}
		renamed("refunds.issue")
		is(t, []string{refund}, nil, []string{"shared: " + refund},
			missing+"; these operations have another name at the backend than the policy was accepted with, and nobody gets them until it changes: "+get+" (was get_order, is refunds.issue)")
		if r, _ := g.rulesOf("tools", "ap-effect"); len(r.Tools) != 1 || len(r.Tools[0].Operations) != 1 || r.Tools[0].Operations["issue_refund"] != "refunds.issue" {
			t.Errorf("the gateway has the Tools %+v", r.Tools)
		}
		unchanged(t, before)
		renamed("get_order") // the name that it has anyway, written out
		is(t, []string{get, refund}, []string{get}, []string{"shared: " + refund}, missing)
	})
	t.Run("the policy changes", func(t *testing.T) {
		change(found, func(tl *v1alpha1.Tool) { effect(tl, "issue_refund", "read"); effect(tl, "get_order", "irreversible") })
		is(t, nil, nil, []string{"shared: " + get, "shared: " + refund}, other+get+" (was read, is irreversible), "+refund+" (was irreversible, is read)")
		changePolicy(t, p, spec(list, refund, get)) // the same names in another order
		is(t, []string{get, refund}, []string{refund, list}, []string{"shared: " + get}, "")
		r, _ := recordOf(t, "policy-ap-effect")
		if got, _ := json.Marshal(field(r, "tools", "orders", "operations")); string(got) != `{"get_order":{"backendName":"get_order","effect":"irreversible","method":"GET","path":"/get_order"},"issue_refund":{"backendName":"refunds.issue","effect":"read","method":"GET","path":"/refunds.issue"},"list_orders":{"backendName":"list_orders","effect":"read","method":"GET","path":"/list_orders"}}` {
			t.Errorf("the record has the operations %s", got)
		}
	})
	t.Run("a record without operations", func(t *testing.T) {
		cm := policyMap(t, "ap-effect")
		r, _ := recordOf(t, cm.Name)
		delete(field(r, "tools", "orders").(map[string]any), "operations")
		b, _ := json.Marshal(r)
		cm.Data["record"] = string(b)
		if err := cluster.Admin.Update(t.Context(), cm); err != nil {
			t.Fatal(err)
		}
		wakeThroughOrg(t, "ap-effect")
		is(t, nil, nil, []string{"shared: " + get}, "nobody gets them until it changes: "+get+", "+refund+", "+list)
		if r, _ := g.rulesOf("tools", "ap-effect"); len(r.Tools) > 0 {
			t.Errorf("the gateway has the Tools %+v", r.Tools)
		}
		unchanged(t, cm)
	})
}

// A Tool's actsAs decides whose data a call reaches: the user's, or what one key reaches for every user. So a grant holds only for the actsAs
// that was accepted. If its owner changes it, nobody gets any of the Tool's operations until the security owner changes the policy.
//
// Rule: docs/CONTROLLER.md#accesspolicy
func TestAToolActsAsThePolicyAcceptedIt(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	g := newGate()
	w := policyWorld(t, "ap-acts", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Tool, loops.AccessPolicy, loops.Gateways)
	p := newPolicy(t, w, granting(both))
	isPublished(t, p)
	becomes(t, w.tool, "Published", "True", "Published")
	liveIs(t, g, map[string][]string{"ap-acts": {"helper:orders.get_order,orders.issue_refund"}})
	if record, _ := recordOf(t, "policy-ap-acts"); field(record, "tools", "orders", "actsAs") != "user" {
		t.Errorf("the record: %v", record)
	}
	before := policyMap(t, "ap-acts")

	// is waits until the gateway has the Tool or not, the policy's status has these rights, and its message ends so.
	is := func(t *testing.T, tool bool, helper []string, says string) {
		t.Helper()
		looksAgain(t, g, 3)
		liveIs(t, g, map[string][]string{"ap-acts": {"helper:" + strings.Join(helper, ",")}})
		testcluster.Eventually(t, func() error {
			if rules, _ := g.rulesOf("tools", "ap-acts"); (len(rules.Tools) > 0) != tool {
				return fmt.Errorf("the gateway has the Tools %+v", rules.Tools)
			}
			if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil {
				return err
			}
			got, m := slices.Sorted(slices.Values(p.Status.Agents["helper"].Tools)), conditionOf(p, "Enforceable").Message
			if !slices.Equal(got, helper) || !strings.HasSuffix(m, says) || (says == "" && m != "") {
				return fmt.Errorf("the status has %v, and says %q", got, m)
			}
			return nil
		})
	}

	t.Run("user to agent", func(t *testing.T) {
		edit(t, w.tool, func(tl *v1alpha1.Tool) { tl.Spec.ActsAs = "agent" })
		if m := becomes(t, w.tool, "Published", "False", "NotApproved"); !strings.Contains(m, "actsAs user, and it has actsAs agent") {
			t.Errorf("it doesn't name both: %q", m)
		}
		is(t, false, nil, "these Tools have another actsAs than the policy was accepted with, and nobody gets them until it changes: orders (was user, is agent)")
		unchanged(t, before)
	})
	t.Run("back to user", func(t *testing.T) {
		edit(t, w.tool, func(tl *v1alpha1.Tool) { tl.Spec.ActsAs = "user" })
		becomes(t, w.tool, "Published", "True", "Published")
		is(t, true, []string{"orders.get_order", "orders.issue_refund"}, "")
		unchanged(t, before)
	})
	t.Run("another host and actsAs", func(t *testing.T) {
		const moved = "these Tools have another host than the policy was accepted with, and nobody gets them until it changes: orders"
		edit(t, w.tool, func(tl *v1alpha1.Tool) {
			tl.Spec.ActsAs = "agent"
			tl.Spec.Backend.OpenAPI.URL = "https://new.example.net/openapi.json"
		})
		if m := becomes(t, w.tool, "Published", "False", "NotApproved"); !strings.Contains(m, `approved the host "orders.example.net"`) || !strings.Contains(m, "actsAs user, and it has actsAs agent") {
			t.Errorf("it doesn't name both causes: %q", m)
		}
		is(t, false, nil, moved+"; these Tools have another actsAs than the policy was accepted with, and nobody gets them until it changes: orders (was user, is agent)")
		// A backend of another kind is held to the host too, and the message names both.
		edit(t, w.tool, func(tl *v1alpha1.Tool) {
			tl.Spec.ActsAs = "user"
			tl.Spec.Backend = v1alpha1.ToolBackend{MCP: &v1alpha1.ToolBackendMCP{URL: "https://new.example.net/mcp"}}
		})
		is(t, false, nil, "these Tools have another kind of backend than the policy was accepted with, and nobody gets them until it changes: orders (was openapi, and is mcp); "+moved)
		edit(t, w.tool, func(tl *v1alpha1.Tool) {
			tl.Spec.Backend = v1alpha1.ToolBackend{OpenAPI: &v1alpha1.ToolBackendOpenAPI{URL: "https://orders.example.net/openapi.json"}}
		})
		becomes(t, w.tool, "Published", "True", "Published")
		is(t, true, []string{"orders.get_order", "orders.issue_refund"}, "")
		unchanged(t, before)
	})
	t.Run("the policy changes", func(t *testing.T) {
		edit(t, w.tool, func(tl *v1alpha1.Tool) { tl.Spec.ActsAs = "agent" })
		becomes(t, w.tool, "Published", "False", "NotApproved")
		changePolicy(t, p, granting(getOnly))
		becomes(t, w.tool, "Published", "True", "Published")
		is(t, true, []string{"orders.get_order"}, "")
		if record, _ := recordOf(t, "policy-ap-acts"); field(record, "tools", "orders", "actsAs") != "agent" {
			t.Errorf("the record: %v", record)
		}
	})
	t.Run("a new credential", func(t *testing.T) {
		// Only the key that the gateway sends changes, and that needs no approval: docs/CONTROLLER.md#tool.
		before := policyMap(t, "ap-acts")
		edit(t, w.tool, func(tl *v1alpha1.Tool) {
			tl.Spec.Backend.OpenAPI.Credential = &v1alpha1.BackendCredential{Header: "Authorization", Secret: v1alpha1.SecretKey{Name: "orders-key", Key: "key"}}
		})
		becomes(t, w.tool, "Published", "True", "Published")
		is(t, true, []string{"orders.get_order"}, "")
		if rules, _ := g.rulesOf("tools", "ap-acts"); len(rules.Tools) != 1 || !rules.Tools[0].Credential || len(rules.Tools[0].Operations) != 2 {
			t.Errorf("the gateway has the Tools %+v", rules.Tools)
		}
		unchanged(t, before)
	})
	t.Run("a record without actsAs", func(t *testing.T) {
		cm := policyMap(t, "ap-acts")
		record, _ := recordOf(t, cm.Name)
		delete(field(record, "tools", "orders").(map[string]any), "actsAs")
		b, _ := json.Marshal(record)
		cm.Data["record"] = string(b)
		if err := cluster.Admin.Update(t.Context(), cm); err != nil {
			t.Fatal(err)
		}
		wakeThroughOrg(t, "ap-acts")
		if m := becomes(t, w.tool, "Published", "False", "NotApproved"); !strings.Contains(m, "accepted without whose identity") {
			t.Errorf("it says %q", m)
		}
		is(t, false, nil, "orders (was not recorded, is agent)")
		unchanged(t, cm)
	})
}

// The gateway's driver has no limits for each user. So a policy that asks for one is refused, all of it, and the one before stays in force.
//
// Rule: docs/CONTROLLER.md#accesspolicy
func TestARefusedPolicyLeavesTheOneBeforeInForce(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := policyWorld(t, "ap-refused", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	limited := granting(map[string][]string{"rogue": {"orders.get_order"}})
	limited.Agents["rogue"] = v1alpha1.AgentGrant{Tools: []string{"orders.get_order"}, PerUser: &v1alpha1.Rate{RequestsPerMinute: 10}}

	// Without one before, nothing is granted.
	p := newPolicy(t, w, limited)
	if m := becomes(t, p, "Enforceable", "False", "NotSupported"); !strings.Contains(m, "nothing is granted") {
		t.Errorf("it says %q", m)
	}
	recordIsGone(t, "policy-ap-refused")

	changePolicy(t, p, granting(getOnly))
	isPublished(t, p)
	liveIs(t, g, map[string][]string{"ap-refused": {"helper:orders.get_order"}})
	before, hash := policyMap(t, "ap-refused"), p.Status.Hash

	changePolicy(t, p, limited)
	if m := becomes(t, p, "Enforceable", "False", "NotSupported"); !strings.Contains(m, "accepted before stays in force: its hash is "+hash) {
		t.Errorf("it doesn't say what's in force: %q", m)
	}
	if c := conditionOf(p, "Published"); c.Status != status.Unknown || c.Reason != "Waiting" {
		t.Errorf("Published is %+v", c)
	}
	if !slices.Equal(p.Status.Unenforceable, []string{"`perUser` and `rate` limits: agentgateway without its setting `counter`"}) {
		t.Errorf("unenforceable: %q", p.Status.Unenforceable)
	}
	if p.Status.Hash != hash || len(p.Status.Agents) != 1 || !slices.Equal(p.Status.Agents["helper"].Tools, []string{"orders.get_order"}) {
		t.Errorf("the status doesn't describe what's in force: %+v", p.Status)
	}
	looksAgain(t, g, 10)
	unchanged(t, before)
	liveIs(t, g, map[string][]string{"ap-refused": {"helper:orders.get_order"}})

	// A policy in force that can't be enforced any more, here for a limit of the Org, stays too.
	changePolicy(t, p, granting(getOnly))
	becomes(t, p, "Enforceable", "True", "Enforceable")
	edit(t, w.org, func(o *v1alpha1.Org) {
		o.Spec.Limits = &v1alpha1.OrgLimits{PerUser: &v1alpha1.Rate{RequestsPerMinute: 10}}
	})
	if m := becomes(t, p, "Enforceable", "False", "NotSupported"); !strings.Contains(m, "this version was accepted before, and stays in force") {
		t.Errorf("it says %q", m)
	}
	unchanged(t, before)
}

// A policy that doesn't fit in its record is refused with `TooLarge`. So is one that only grows too large when its sets are written out
// for each agent. The record before stays as it is. The status names a limited number of unknown names, so it always fits.
//
// Rule: docs/CONTROLLER.md#what-the-messages-say
func TestAPolicyThatIsTooLarge(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := policyWorld(t, "ap-large", nil)
	cluster.Start(t, nil, loops.AccessPolicy)
	p := newPolicy(t, w, granting(getOnly))
	becomes(t, p, "Enforceable", "True", "Enforceable")
	before := policyMap(t, "ap-large")
	large := func(sets int) v1alpha1.AccessPolicySpec {
		s := granting(getOnly)
		s.Sets = map[string]v1alpha1.RightsSet{}
		for i := range sets {
			var ops []string
			for j := range 256 {
				ops = append(ops, fmt.Sprintf("orders.op_%0100d", 1000*i+j))
			}
			s.Sets[fmt.Sprintf("s%d", i)] = v1alpha1.RightsSet{Tools: ops}
		}
		return s
	}
	changePolicy(t, p, large(15))
	if m := becomes(t, p, "Enforceable", "False", "TooLarge"); !strings.Contains(m, "may have 400 KiB") {
		t.Errorf("it says %q", m)
	}
	// The list in the status has a limit too. Without it, the API server would refuse the status.
	if u := p.Status.Unknown; len(u) != 256 || !slices.ContainsFunc(u, func(s string) bool { return strings.HasPrefix(s, "and ") }) {
		t.Errorf("%d names in unknown", len(u))
	}
	unchanged(t, before)

	// A small policy whose sets, written out for each agent, wouldn't fit in a gateway's record.
	written := granting(getOnly)
	written.Sets = map[string]v1alpha1.RightsSet{}
	for i := range 4 {
		tool, set := newTool("ap-large", fmt.Sprintf("t%d", i), "https://orders.example.net/openapi.json"), v1alpha1.RightsSet{}
		tool.Spec.Operations = map[string]v1alpha1.ToolOperation{}
		for j := range 256 {
			op := fmt.Sprintf("op_%055d", j)
			tool.Spec.Operations[op] = v1alpha1.ToolOperation{Effect: "read"}
			set.Tools = append(set.Tools, tool.Name+"."+op)
		}
		put(t, cluster.Git, tool)
		toolStatus(t, tool, slices.Sorted(maps.Keys(tool.Spec.Operations)), true)
		written.Sets[fmt.Sprintf("s%d", i)] = set
	}
	for i := range 8 {
		name := fmt.Sprintf("many-%d", i)
		gatewayAgent(t, w.org, name)
		written.Agents[name] = v1alpha1.AgentGrant{Sets: []string{"s0", "s1", "s2", "s3"}}
	}
	changePolicy(t, p, written)
	testcluster.Eventually(t, func() error {
		if m := becomes(t, p, "Enforceable", "False", "TooLarge"); !strings.Contains(m, "written out for each agent") {
			return fmt.Errorf("it says %q", m)
		}
		return nil
	})
	unchanged(t, before)
}

// A record that isn't the Org's stays as it is. A name can be used again, and an earlier Org's record isn't the new one's.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestARecordThatIsNotTheOrgs(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	const other = "11111111-2222-3333-4444-555555555555"
	for name, c := range map[string]struct {
		mark, uid func(world) string
	}{
		"another-mark": {func(world) string { return other }, func(world) string { return other }},
		"no-mark":      {func(world) string { return "" }, func(w world) string { return string(w.org.UID) }},
		"another-uid":  {func(w world) string { return string(w.org.UID) }, func(world) string { return other }},
	} {
		t.Run(name, func(t *testing.T) {
			w := policyWorld(t, "ap-"+name, nil)
			cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "policy-" + w.org.Name, Namespace: testcluster.Namespace}, Data: map[string]string{
				"record": fmt.Sprintf(`{"format":1,"orgUid":%q,"hash":"x","agents":{"rogue":%q},"tools":{"orders":{"uid":%q,"host":"orders.example.net","actsAs":"user","operations":{"get_order":{"effect":"read","backendName":"get_order"}}}},"spec":{"agents":{"rogue":{"tools":["orders.get_order"]}}}}`,
					c.uid(w), w.agents[1].UID, w.tool.UID)}}
			if mark := c.mark(w); mark != "" {
				cm.Labels = map[string]string{engine.OwnerLabel: mark}
			}
			put(t, cluster.Admin, cm)
			cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
			p := newPolicy(t, w, granting(getOnly))
			if m := becomes(t, p, "Enforceable", "False", "NotOurs"); !strings.Contains(m, string(w.org.UID)) || strings.Contains(m, other) {
				t.Errorf("it says %q", m)
			}
			if p.Status.Hash != "" || len(p.Status.Agents) > 0 {
				t.Errorf("the status has rights: %+v", p.Status)
			}
			unchanged(t, cm)
			gatewaysAre(t, "True", "GatewaysDeployed")
			liveIs(t, g, map[string][]string{w.org.Name: nil}) // nobody uses it either
		})
	}
}

// policy-<org> is lost while no controller runs. The next one makes it again from the gateway's record, byte for byte, and only then judges the
// present policy. So an agent that was made again meanwhile still gets nothing.
//
// Rule: docs/CONTROLLER.md#a-lost-record
func TestALostRecordIsRestored(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*v1alpha1.AccessPolicySpec)
		is     string
	}{
		"same": {nil, "True"},
		"other": {func(s *v1alpha1.AccessPolicySpec) {
			s.Approvals = map[string]v1alpha1.AccessPolicyApproval{"orders.issue_refund": {By: []string{"customer"}}}
		}, "False"},
	} {
		t.Run(name, func(t *testing.T) {
			loops.QuickGateways(t, 0)
			gatewayPlatform(t)
			g := newGate()
			w := policyWorld(t, "ap-lost-"+name, nil)
			p := newPolicy(t, w, granting(both))
			t.Run("first", func(t *testing.T) {
				cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
				isPublished(t, p)
			})
			before := policyMap(t, w.org.Name)
			if err := cluster.Admin.Delete(t.Context(), before.DeepCopy()); err != nil {
				t.Fatal(err)
			}
			remove(t, w.agents[0])
			gatewayAgent(t, w.org, "helper")
			edit(t, w.tool, func(tl *v1alpha1.Tool) { effect(tl, "issue_refund", "read") })
			if c.change != nil {
				edit(t, p, func(p *v1alpha1.AccessPolicy) { c.change(&p.Spec) })
			}
			t.Run("next", func(t *testing.T) {
				cluster.Start(t, gatewayDrivers(g, nil), loops.AccessPolicy)
				testcluster.Eventually(t, func() error {
					cm := &corev1.ConfigMap{}
					if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(before), cm); err != nil {
						return err
					}
					if cm.Data["record"] != before.Data["record"] || cm.Labels[engine.OwnerLabel] != string(w.org.UID) {
						return fmt.Errorf("it isn't the record that was lost: %v %s", cm.Labels, cm.Data["record"])
					}
					return cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p)
				})
				// The status can still be the first controller's for a moment.
				testcluster.Eventually(t, func() error {
					m := becomes(t, p, "Enforceable", c.is, map[string]string{"True": "Enforceable", "False": "NotSupported"}[c.is])
					if !strings.Contains(m, "orders.issue_refund (was irreversible, is read)") {
						return fmt.Errorf("it doesn't say which effect was accepted: %q", m)
					}
					return nil
				})
				r, _ := recordOf(t, before.Name)
				if p.Status.Hash != r["hash"] {
					t.Errorf("the status has the hash %q, and the record %v", p.Status.Hash, r["hash"])
				}
				if field(r, "tools", "orders", "operations", "issue_refund", "effect") != "irreversible" {
					t.Errorf("the effects that were accepted are lost: %v", r["tools"])
				}
			})
		})
	}
}

// heldRecord puts live-<org>--<provider> there, as if a deploy of a policy went live: the text of that policy, by its hash. owner is the mark on
// it, and uid the one in it.
func heldRecord(t *testing.T, org, provider, owner, uid, ref, policy string) {
	t.Helper()
	put(t, cluster.Admin, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "live-" + org + "--" + provider, Namespace: testcluster.Namespace, Labels: map[string]string{engine.OwnerLabel: owner, "loopstrata.org/gateway": provider}},
		Data: map[string]string{"record": fmt.Sprintf(`{"format":1,"orgUid":%q,"provider":%q,"policies":{%q:%s},"newest":%q,"parts":{"tools":{"live":{"hash":"1-0","policy":%q,"rules":{"org":{"name":%q,"uid":%q},"token":{}}}}}}`,
			uid, provider, ref, policy, ref, ref, org, uid)},
	})
}

// A lost record is made again only from a record that's the Org's own, in its label, in it and in the policy that it holds. An earlier Org of
// the same name could else give the new one its rights. If two gateways went live with different policies last, nobody knows which is newer.
//
// Rule: docs/CONTROLLER.md#a-lost-record
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestALostRecordComesOnlyFromTheOrgsOwn(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	const other = "11111111-2222-3333-4444-555555555555"
	for name, c := range map[string]struct {
		owner, uid, inner string // empty for the Org's own
		second            string // what another gateway has: the same policy or another one
		restored          bool
	}{
		"its-own":         {restored: true},
		"another-mark":    {owner: other},
		"another-uid":     {uid: other},
		"another-policy":  {inner: other},
		"all-another":     {owner: other, uid: other, inner: other},
		"two-the-same":    {second: "same", restored: true},
		"two-that-differ": {second: "another"},
	} {
		t.Run(name, func(t *testing.T) {
			w := policyWorld(t, "ap-own-"+name, nil)
			own := string(w.org.UID)
			held := func(hash, op string) string {
				return fmt.Sprintf(`{"format":1,"orgUid":%q,"hash":%q,"agents":{"helper":%q},"tools":{},"spec":{"agents":{"helper":{"tools":[%q]}}}}`,
					cmp.Or(c.inner, own), hash, w.agents[0].UID, op)
			}
			heldRecord(t, w.org.Name, "gw", cmp.Or(c.owner, own), cmp.Or(c.uid, own), "p1", held("one", "orders.get_order"))
			switch c.second {
			case "same":
				heldRecord(t, w.org.Name, "gw-two", own, own, "p1", held("one", "orders.get_order"))
			case "another":
				heldRecord(t, w.org.Name, "gw-two", own, own, "p2", held("two", "orders.issue_refund"))
			}
			cluster.Start(t, nil, loops.AccessPolicy)
			// The present version can't be enforced, so only the restore can write a record.
			spec := granting(both)
			spec.Approvals = map[string]v1alpha1.AccessPolicyApproval{"orders.issue_refund": {By: []string{"customer"}}}
			p := newPolicy(t, w, spec)
			m := becomes(t, p, "Enforceable", "False", "NotSupported")
			if c.restored {
				if r, labels := recordOf(t, "policy-"+w.org.Name); r["hash"] != "one" || labels[engine.OwnerLabel] != own || p.Status.Hash != "one" {
					t.Errorf("it isn't restored: %v %v, and the status has %q", r, labels, p.Status.Hash)
				}
				return
			}
			if !strings.Contains(m, "nothing is granted") || p.Status.Hash != "" || len(p.Status.Agents) > 0 {
				t.Errorf("it says %q, and the status is %+v", m, p.Status)
			}
			recordIsGone(t, "policy-"+w.org.Name)
		})
	}
}

// The same spec can be accepted twice, with other uids or another actsAs: a record went live, and a later one with the same spec is still being
// deployed. Nobody knows which was accepted last, so a lost record is made again from those with the present spec only if they're the same.
// Otherwise the older one could give back what the later one took away.
//
// Rule: docs/CONTROLLER.md#a-lost-record
func TestALostRecordWithThePresentSpec(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	for name, c := range map[string]struct {
		live, deploying, other string // which record a gateway has live, the one that it deploys, and the one that a second gateway has live
		restored               bool
	}{
		"one":            {live: "user", restored: true},
		"deploying":      {live: "agent", deploying: "user"},
		"two":            {live: "agent", other: "user"},
		"two-same":       {live: "user", other: "user", restored: true},
		"deploying-same": {live: "user", deploying: "user", restored: true},
	} {
		t.Run(name, func(t *testing.T) {
			w := policyWorld(t, "ap-twice-"+name, nil)
			own := string(w.org.UID)
			// The present version can't be enforced, so only the restore can write a record.
			spec := granting(both)
			spec.Approvals = map[string]v1alpha1.AccessPolicyApproval{"orders.issue_refund": {By: []string{"customer"}}}
			p := newPolicy(t, w, spec)
			given, err := json.Marshal(p.Spec) // as the API server has it
			if err != nil {
				t.Fatal(err)
			}
			held := func(actsAs string) (ref, policy string) {
				return "p-" + actsAs, fmt.Sprintf(`{"format":1,"orgUid":%q,"hash":%q,"agents":{"helper":%q},"tools":{"orders":{"uid":%q,"host":"orders.example.net","actsAs":%q,"operations":{}}},"spec":%s}`,
					own, "h-"+actsAs, w.agents[0].UID, w.tool.UID, actsAs, given)
			}
			record := func(provider string, live, deploying string) {
				policies, parts := map[string]json.RawMessage{}, map[string]any{}
				ref, policy := held(live)
				policies[ref] = json.RawMessage(policy)
				tools := map[string]any{"live": map[string]any{"hash": "1-0", "policy": ref, "rules": map[string]any{"org": map[string]any{"name": w.org.Name, "uid": own}, "token": map[string]any{}}}}
				if deploying != "" {
					ref, policy := held(deploying)
					policies[ref] = json.RawMessage(policy)
					tools["deploying"] = map[string]any{"hash": "1-1", "policy": ref, "full": true, "rules": map[string]any{"org": map[string]any{"name": w.org.Name, "uid": own}, "token": map[string]any{}}}
				}
				parts["tools"] = tools
				newest, _ := held(live)
				b, err := json.Marshal(map[string]any{"format": 1, "orgUid": own, "provider": provider, "policies": policies, "newest": newest, "parts": parts})
				if err != nil {
					t.Fatal(err)
				}
				put(t, cluster.Admin, &corev1.ConfigMap{
					ObjectMeta: metav1.ObjectMeta{Name: "live-" + w.org.Name + "--" + provider, Namespace: testcluster.Namespace, Labels: map[string]string{engine.OwnerLabel: own, "loopstrata.org/gateway": provider}},
					Data:       map[string]string{"record": string(b)},
				})
			}
			record("gw", c.live, c.deploying)
			if c.other != "" {
				record("gw-two", c.other, "")
			}
			cluster.Start(t, nil, loops.AccessPolicy)
			m := becomes(t, p, "Enforceable", "False", "NotSupported")
			if c.restored {
				if r, labels := recordOf(t, "policy-"+w.org.Name); r["hash"] != "h-user" || field(r, "tools", "orders", "actsAs") != "user" || labels[engine.OwnerLabel] != own || p.Status.Hash != "h-user" {
					t.Errorf("it isn't restored: %v %v, and the status has %q", r, labels, p.Status.Hash)
				}
				return
			}
			if !strings.Contains(m, "nothing is granted") || p.Status.Hash != "" || len(p.Status.Agents) > 0 {
				t.Errorf("it says %q, and the status is %+v", m, p.Status)
			}
			recordIsGone(t, "policy-"+w.org.Name)
		})
	}
}

// A lost record is made again before the policy that's there now is accepted. So a controller that's killed between the two leaves the
// old record, and the next one accepts the new policy.
//
// Rule: docs/CONTROLLER.md#a-lost-record
func TestALostRecordAndANewPolicy(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := policyWorld(t, "ap-lost-new", nil)
	p := newPolicy(t, w, granting(getOnly))
	t.Run("first", func(t *testing.T) {
		cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
		isPublished(t, p)
	})
	before := policyMap(t, w.org.Name)
	if err := cluster.Admin.Delete(t.Context(), before.DeepCopy()); err != nil {
		t.Fatal(err)
	}
	changePolicy(t, p, granting(both))
	t.Run("killed", func(t *testing.T) {
		f := newFuse(1)
		via(f.through).Start(t, gatewayDrivers(g, nil), loops.AccessPolicy)
		testcluster.Eventually(t, func() error {
			if !f.isBurnt() {
				return errors.New("it wrote nothing")
			}
			return nil
		})
	})
	if now := policyMap(t, w.org.Name); now.Data["record"] != before.Data["record"] {
		t.Errorf("its first write isn't the record that was lost: %s", now.Data["record"])
	}
	t.Run("next", func(t *testing.T) {
		cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
		isPublished(t, p)
		liveIs(t, g, map[string][]string{w.org.Name: {"helper:orders.get_order,orders.issue_refund"}})
	})
}

// The gateway's driver leaves out what it can't enforce, and the configuration stays the same. So nothing is deployed, and neither the policy nor
// the Tool is Published. An Org whose policy has nothing of that kind is, and learns nothing of the other.
func TestAPolicyThatTheDriverLeavesOut(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	startReader(t).says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	g := newGate()
	g.leaves = true
	w, other := policyWorld(t, "ap-left", nil), policyWorld(t, "ap-left-b", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Tool, loops.AccessPolicy, loops.Gateways)
	liveIs(t, g, map[string][]string{"ap-left": nil, "ap-left-b": nil})
	gatewaysAre(t, "True", "GatewaysDeployed")
	n := g.deployed("tools")

	p := newPolicy(t, w, granting(getOnly))
	if m := becomes(t, p, "Published", "False", "NotSupported"); !strings.Contains(m, "part tools: ") || !strings.Contains(m, "left out Tool ap-left/orders (NotSupported). The controller's log says why") || strings.Contains(m, "stand-in") {
		t.Errorf("it says %q", m)
	}
	if m := becomes(t, w.tool, "Published", "False", "NotSupported"); !strings.Contains(m, "left out Tool ap-left/orders") {
		t.Errorf("the Tool says %q", m)
	}
	q := newPolicy(t, other, v1alpha1.AccessPolicySpec{Agents: map[string]v1alpha1.AgentGrant{"helper": {}}})
	isPublished(t, q)
	if got := g.deployed("tools") - n; got != 0 {
		t.Errorf("%d deploys of the same configuration", got)
	}
	for org, want := range map[string]string{"ap-left": `[{"reason":"NotSupported","what":"Tool ap-left/orders"}]`, "ap-left-b": "null"} {
		r, _ := recordOf(t, "live-"+org+"--gw")
		if got, _ := json.Marshal(field(r, "parts", "tools", "live", "left")); string(got) != want {
			t.Errorf("the record of %s has left %s", org, got)
		}
	}

	g.set(func(g *gate) { g.leaves = false })
	isPublished(t, p)
	becomes(t, w.tool, "Published", "True", "Published")
}

// What an Org's team writes can grow after the policy was accepted, here a Tool's address. The record at the gateway then has no room for the
// rules. Only that Org waits: another Org's change and removal go live.
//
// Rule: docs/CONTROLLER.md#what-an-org-gets-at-a-gateway
func TestAPolicyWhoseRulesGrowTooLarge(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w, other := policyWorld(t, "ap-grows", nil), policyWorld(t, "ap-grows-b", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	p, q := newPolicy(t, w, granting(getOnly)), newPolicy(t, other, granting(both))
	isPublished(t, p)
	isPublished(t, q)

	address := func(url string) {
		t.Helper()
		edit(t, w.tool, func(tl *v1alpha1.Tool) { tl.Spec.Backend.OpenAPI.URL = url })
		toolStatus(t, w.tool, []string{"get_order", "issue_refund"}, true)
	}
	address("https://orders.example.net/" + strings.Repeat("a", 600<<10))
	if m := becomes(t, p, "Published", "False", "TooLarge"); !strings.Contains(m, "part tools: the Org's rules need up to") {
		t.Errorf("it says %q", m)
	}
	changePolicy(t, q, granting(map[string][]string{"helper": {"orders.get_order"}, "rogue": {"orders.issue_refund"}}))
	isPublished(t, q)
	if got := g.live()["ap-grows-b"]; !slices.Equal(got, []string{"helper:orders.get_order", "rogue:orders.issue_refund"}) {
		t.Errorf("the other Org has %v", got)
	}
	if r, _ := g.rulesOf("tools", "ap-grows"); len(r.Tools) > 0 {
		t.Error("the gateway still has the Tool at its first address")
	}
	gatewaysAre(t, "True", "GatewaysDeployed")

	// Until the status says what was found at the new address, the rules go without the Tool. They fit then, so the policy is Published for that
	// moment. So wait for the Tool first.
	address("https://orders.example.net/openapi.json")
	testcluster.Eventually(t, func() error {
		if r, _ := g.rulesOf("tools", "ap-grows"); len(r.Tools) != 1 {
			return fmt.Errorf("the gateway has %d Tools", len(r.Tools))
		}
		return nil
	})
	isPublished(t, p)
}

// publishedSays waits until Published is so, with these words in its message.
func publishedSays(t *testing.T, p *v1alpha1.AccessPolicy, is, reason, words string) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil {
			return err
		}
		if c := conditionOf(p, "Published"); c.Status != is || c.Reason != reason || c.ObservedGeneration != p.Generation || !strings.Contains(c.Message, words) {
			return fmt.Errorf("Published is %+v", c)
		}
		return nil
	})
}

// Published says why a policy isn't live yet. Examples are an earlier Org's record, a missing place at the identity provider, and a
// deploy that's late. It also says when it's only a guess.
//
// Rule: docs/CONTROLLER.md#status
func TestWhyAPolicyIsNotPublished(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	platform := gatewayPlatform(t)
	g := newGate()
	w, again := policyWorld(t, "ap-why", nil), policyWorld(t, "ap-why-b", nil)
	// The record of an earlier Org of this name. The loop can't read it, so it stays.
	put(t, cluster.Admin, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "live-ap-why-b--gw", Namespace: testcluster.Namespace,
		Labels: map[string]string{engine.OwnerLabel: "an-earlier-one", "loopstrata.org/gateway": "gw"}}, Data: map[string]string{"record": "{}"}})
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	p, q := newPolicy(t, w, granting(getOnly)), newPolicy(t, again, granting(getOnly))
	isPublished(t, p)

	t.Run("an earlier Org's record", func(t *testing.T) {
		publishedSays(t, q, "Unknown", "Deploying", "nothing of an earlier Org of this name is live")
	})
	t.Run("no place at the identity provider", func(t *testing.T) {
		place := func(scopes map[string]string) {
			t.Helper()
			if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.org), w.org); err != nil {
				t.Fatal(err)
			}
			w.org.Status.Scopes = scopes
			writeStatus(t, w.org)
		}
		place(nil)
		publishedSays(t, p, "Unknown", "Deploying", "no place at its identity provider")
		place(map[string]string{"identity": "org/ap-why"})
		isPublished(t, p)
	})
	t.Run("a guess", func(t *testing.T) {
		g.set(func(g *gate) { g.unknown = 1 }) // a nanosecond
		changePolicy(t, p, granting(both))
		publishedSays(t, p, "True", "Published", "this is a guess")
		g.set(func(g *gate) { g.unknown = 0 })
		changePolicy(t, p, granting(getOnly))
		isPublished(t, p)
		publishedSays(t, p, "True", "Published", "")
	})
	t.Run("another address of the provider", func(t *testing.T) {
		g.set(func(g *gate) { g.lag = true })
		edit(t, platform, onProvider("gw", func(p *v1alpha1.Provider) { p.URL = "https://gw-two.example.net" }))
		publishedSays(t, p, "Unknown", "Deploying", "the provider's driver or settings changed")
		g.set(func(g *gate) { g.lag = false })
		isPublished(t, p)
	})
	// The deploy that takes every Org's rights away goes on after the settings are changed back. The Org's record has its old rules until it's live.
	t.Run("another address, and the first one again", func(t *testing.T) {
		at := func(url string) {
			edit(t, platform, onProvider("gw", func(p *v1alpha1.Provider) { p.URL = url }))
		}
		g.set(func(g *gate) { g.lag = true })
		n := g.deployed("tools")
		at("https://gw-three.example.net")
		deploysAre(t, g, n+1)
		testcluster.Eventually(t, func() error { return sentHasNoRights(g) })
		at("https://gw-two.example.net")
		publishedSays(t, p, "Unknown", "Deploying", "so the Org's rights are taken away")
		looksAgain(t, g, 3)
		publishedSays(t, p, "Unknown", "Deploying", "so the Org's rights are taken away")
		g.set(func(g *gate) { g.lag = false })
		isPublished(t, p)
		liveIs(t, g, map[string][]string{"ap-why": {"helper:orders.get_order"}})
	})
	t.Run("not live in time", func(t *testing.T) {
		g.set(func(g *gate) { g.lag = true })
		n := g.deployed("tools")
		changePolicy(t, p, granting(both))
		deploysAre(t, g, n+1)
		publishedSays(t, p, "Unknown", "Deploying", "")
		forward(16 * time.Minute)
		publishedSays(t, p, "False", "NotLive", "The Platform's GatewaysDeployed says why")
		g.set(func(g *gate) { g.lag = false })
		isPublished(t, p)
	})
}

// A Platform needs no gateway for tools. A Tool then can't be Published.
func TestAToolIsPublishedOnlyWithAProvider(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t, func(p *v1alpha1.Platform) { p.Spec.Use.Tools = "" })
	startReader(t).says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	w := policyWorld(t, "ap-no-tools", nil)
	cluster.Start(t, gatewayDrivers(newGate(), nil), loops.Platform, loops.Tool, loops.AccessPolicy, loops.Gateways)
	newPolicy(t, w, granting(getOnly))
	becomes(t, w.tool, "Published", "False", "NoProvider")
}

// The gateway refuses the configuration with this version. The Org's owner sees that, and not what the gateway said of the whole.
func TestAPolicyThatTheGatewayRefuses(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	g.refuses = "rogue"
	w := policyWorld(t, "ap-fails", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	p := newPolicy(t, w, granting(getOnly))
	isPublished(t, p)
	changePolicy(t, p, granting(map[string][]string{"helper": {"orders.get_order"}, "rogue": {"orders.get_order"}}))
	// The gateway refuses it for both parts, and each refusal is recorded apart. So wait for the words too.
	publishedSays(t, p, "False", "DeployFailed", "provider gw, part tools: the gateway refused this Org's change: Refused")
	if m := conditionOf(p, "Published").Message; strings.Contains(m, "refuses the configuration") {
		t.Errorf("it says %q", m)
	}
	liveIs(t, g, map[string][]string{"ap-fails": {"helper:orders.get_order"}})
	becomes(t, p, "Enforceable", "True", "Enforceable")
	changePolicy(t, p, granting(both))
	isPublished(t, p)
	liveIs(t, g, map[string][]string{"ap-fails": {"helper:orders.get_order,orders.issue_refund"}})

	// It's refused again. What stays live is the version before without what this one takes away, and not that version: to go back to it is
	// Published only once the rest is live again.
	changePolicy(t, p, granting(map[string][]string{"helper": {"orders.get_order"}, "rogue": {"orders.get_order"}}))
	becomes(t, p, "Published", "False", "DeployFailed")
	liveIs(t, g, map[string][]string{"ap-fails": {"helper:orders.get_order"}})
	g.set(func(g *gate) { g.lag = true })
	changePolicy(t, p, granting(both))
	becomes(t, p, "Published", "Unknown", "Deploying")
	g.set(func(g *gate) { g.lag = false })
	isPublished(t, p)
	liveIs(t, g, map[string][]string{"ap-fails": {"helper:orders.get_order,orders.issue_refund"}})
}

// This program may be unable to deploy to the Org's gateway, or to say how it knows the Org's tokens. Then no record comes. So Published
// is `False`, and says why.
//
// Rule: docs/CONTROLLER.md#status
func TestAPolicyThatNoGatewayTakes(t *testing.T) {
	for name, c := range map[string]struct {
		use    *v1alpha1.OrgUse
		change func(drivers.Set)
		reason string
		says   string
	}{
		"no-driver": {nil, func(s drivers.Set) { delete(s, "agentgateway") }, "DriverNotFound", "provider gw, part models: this program has no driver agentgateway"},
		"no-deploy": {nil, func(s drivers.Set) { s["agentgateway"] = service{} }, "WrongPart", "provider gw, part tools: this program's driver agentgateway can't deploy a gateway"},
		"no-tokens": {&v1alpha1.OrgUse{Identity: "other-login"}, func(s drivers.Set) { s["keycloak"] = noTokens{s["keycloak"].(drivers.Identity)} }, "NotSupported", "the identity provider other-login"},
	} {
		t.Run(name, func(t *testing.T) {
			loops.QuickGateways(t, 0)
			gatewayPlatform(t, func(p *v1alpha1.Platform) {
				p.Spec.Providers["other-login"] = v1alpha1.Provider{Driver: "keycloak", URL: "https://auth.example.net", Credential: &v1alpha1.Secret{Name: "login"}}
			})
			w := policyWorld(t, "ap-"+name, c.use)
			set := gatewayDrivers(newGate(), nil)
			c.change(set)
			cluster.Start(t, set, loops.Platform, loops.AccessPolicy, loops.Gateways)
			p := newPolicy(t, w, granting(getOnly))
			if m := becomes(t, p, "Published", "False", c.reason); !strings.Contains(m, c.says) {
				t.Errorf("it says %q", m)
			}
		})
	}
}

// A Tool is Published only as the security owner approved it, and as each copy of the gateway has it.
//
// Rule: docs/CONTROLLER.md#tool
func TestAToolIsPublished(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	g := newGate()
	w := policyWorld(t, "ap-tool", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Tool, loops.AccessPolicy, loops.Gateways)
	if m := becomes(t, w.tool, "Published", "False", "NotApproved"); !strings.Contains(m, "no AccessPolicy in force") {
		t.Errorf("it says %q", m)
	}

	p := newPolicy(t, w, granting(map[string][]string{"helper": {"refunds.list"}}))
	becomes(t, p, "Enforceable", "True", "Enforceable")
	testcluster.Eventually(t, func() error {
		if m := becomes(t, w.tool, "Published", "False", "NotApproved"); !strings.Contains(m, "doesn't have this Tool") {
			return fmt.Errorf("it says %q", m)
		}
		return nil
	})
	changePolicy(t, p, granting(getOnly))
	becomes(t, w.tool, "Published", "True", "Published")
	becomes(t, w.tool, "Ready", "True", "Ready")

	// While a copy has it as it was, it isn't Published as it is now. Another address on the same host needs no approval.
	g.set(func(g *gate) { g.lag = true })
	edit(t, w.tool, func(tl *v1alpha1.Tool) { tl.Spec.Backend.OpenAPI.URL = "https://orders.example.net/v2/openapi.json" })
	becomes(t, w.tool, "Published", "Unknown", "Deploying")
	g.set(func(g *gate) { g.lag = false })
	becomes(t, w.tool, "Published", "True", "Published")

	// Its owner writes another host. No call goes there until the security owner has seen it.
	before := policyMap(t, "ap-tool")
	edit(t, w.tool, func(tl *v1alpha1.Tool) { tl.Spec.Backend.OpenAPI.URL = "https://new.example.net/openapi.json" })
	if m := becomes(t, w.tool, "Published", "False", "NotApproved"); !strings.Contains(m, `"orders.example.net"`) {
		t.Errorf("it doesn't name the host that was approved: %q", m)
	}
	unchanged(t, before)
	testcluster.Eventually(t, func() error {
		if rules, _ := g.rulesOf("tools", "ap-tool"); len(rules.Tools) > 0 {
			return fmt.Errorf("the gateway still has %+v", rules.Tools)
		}
		return nil
	})
	changePolicy(t, p, granting(both))
	becomes(t, w.tool, "Published", "True", "Published")
	if record, _ := recordOf(t, "policy-ap-tool"); field(record, "tools", "orders", "host") != "new.example.net" {
		t.Errorf("the record: %v", record)
	}

	// Its owner changes an effect, and then adds an operation. Neither is what the security owner approved.
	edit(t, w.tool, func(tl *v1alpha1.Tool) { effect(tl, "issue_refund", "read") })
	if m := becomes(t, w.tool, "Published", "False", "NotApproved"); !strings.Contains(m, "issue_refund (its effect was irreversible, and is read)") || strings.Contains(m, "get_order") {
		t.Errorf("it doesn't name the operation: %q", m)
	}
	changePolicy(t, p, granting(getOnly))
	becomes(t, w.tool, "Published", "True", "Published")
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue", "list_orders"}})
	edit(t, w.tool, func(tl *v1alpha1.Tool) { effect(tl, "list_orders", "read") })
	if m := becomes(t, w.tool, "Published", "False", "NotApproved"); !strings.Contains(m, "list_orders (it wasn't there)") || strings.Contains(m, "issue_refund") {
		t.Errorf("it doesn't name the operation: %q", m)
	}
	changePolicy(t, p, granting(both))
	becomes(t, w.tool, "Published", "True", "Published")

	// Its owner makes an operation call another one of the backend.
	renamed := func(to string) {
		t.Helper()
		edit(t, w.tool, func(tl *v1alpha1.Tool) {
			about := tl.Spec.Operations["get_order"]
			about.BackendName = to
			tl.Spec.Operations["get_order"] = about
		})
	}
	renamed("refunds.issue")
	if m := becomes(t, w.tool, "Published", "False", "NotApproved"); !strings.Contains(m, "get_order (its name at the backend was get_order, and is refunds.issue)") {
		t.Errorf("it doesn't name the operation: %q", m)
	}
	renamed("")
	becomes(t, w.tool, "Published", "True", "Published")

	// The document makes each operation a DELETE. The names and the effects stay.
	r.calls("delete")
	lookAgainAt(t, w.tool)
	testcluster.Eventually(t, func() error {
		if m := becomes(t, w.tool, "Published", "False", "NotApproved"); !strings.Contains(m, `get_order (its call was GET "/get_order", and is DELETE "/get_order")`) {
			return fmt.Errorf("it doesn't name the call: %q", m)
		}
		return nil
	})
	r.calls("get")
	lookAgainAt(t, w.tool)
	becomes(t, w.tool, "Published", "True", "Published")

	// The gateway refuses the Org's change, and the Tool is in it.
	g.set(func(g *gate) { g.refuses = "rogue" })
	changePolicy(t, p, granting(map[string][]string{"helper": {"orders.get_order"}, "rogue": {"orders.get_order"}}))
	becomes(t, p, "Published", "False", "DeployFailed")
	becomes(t, w.tool, "Published", "True", "Published") // as it is, it's live
	edit(t, w.tool, func(tl *v1alpha1.Tool) { tl.Spec.Backend.OpenAPI.URL = "https://new.example.net/v2/openapi.json" })
	becomes(t, w.tool, "Published", "False", "DeployFailed")
	g.set(func(g *gate) { g.refuses = "" })
	changePolicy(t, p, granting(getOnly))
	becomes(t, w.tool, "Published", "True", "Published")

	// Another Tool of the same name.
	remove(t, w.tool)
	goes(t, w.tool)
	again := newTool("ap-tool", "orders", "https://new.example.net/openapi.json")
	put(t, cluster.Git, again)
	becomes(t, again, "Published", "False", "NewOwner")
	changePolicy(t, p, granting(both))
	becomes(t, again, "Published", "True", "Published")
}

// The controller is killed after each single write. The next one goes on, and the end is the same as for one that nobody killed. That's tried
// for an Org's first policy, and for one that replaces the policy in force.
func TestThePolicysLoopCanBeKilledAnywhere(t *testing.T) {
	loops.QuickGateways(t, 0)
	for what, replaces := range map[string]bool{"new": false, "changed": true} {
		t.Run(what, func(t *testing.T) {
			run := func(name string, writes int) (killed bool, is string) {
				t.Run(name, func(t *testing.T) {
					gatewayPlatform(t)
					g, f := newGate(), newFuse(writes)
					if replaces {
						f = newFuse(1 << 30) // until the first policy is live
					}
					w := policyWorld(t, "ak-"+what+"-"+name, nil)
					p := newPolicy(t, w, granting(getOnly))
					settled := func(allows string) error {
						if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil {
							return err
						}
						if c := conditionOf(p, "Ready"); c.Status != status.True || c.ObservedGeneration != p.Generation {
							return fmt.Errorf("Ready is %+v", c)
						}
						if got := g.live()[w.org.Name]; !slices.Equal(got, []string{allows}) {
							return fmt.Errorf("the copies allow %v", got)
						}
						platform := &v1alpha1.Platform{}
						if err := cluster.Admin.Get(t.Context(), client.ObjectKey{Name: "default"}, platform); err != nil {
							return err
						}
						if c := conditionOf(platform, "GatewaysDeployed"); c.Status != status.True {
							return fmt.Errorf("GatewaysDeployed is %+v", c)
						}
						return nil
					}
					all := []engine.Loop{loops.Platform, loops.AccessPolicy, loops.Gateways}
					end := "helper:orders.get_order"
					t.Run("first", func(t *testing.T) {
						via(f.through).Start(t, gatewayDrivers(g, f), all...)
						if replaces {
							testcluster.Eventually(t, func() error { return settled(end) })
							f.mu.Lock()
							f.left = writes
							f.mu.Unlock()
							changePolicy(t, p, granting(both))
							end = "helper:orders.get_order,orders.issue_refund"
						}
						testcluster.Eventually(t, func() error {
							if killed = f.isBurnt(); killed {
								return nil
							}
							if err := settled(end); err != nil {
								return fmt.Errorf("neither killed nor at the end: %w", err)
							}
							f.mu.Lock() // that write can be the one that kills it. It has the lock until it's over
							defer f.mu.Unlock()
							killed = f.isBurnt()
							return nil
						})
					})
					if killed {
						t.Run("next", func(t *testing.T) {
							cluster.Start(t, gatewayDrivers(g, nil), all...)
							testcluster.Eventually(t, func() error { return settled(end) })
						})
					}
					if err := settled(end); err != nil {
						t.Fatal(err)
					}
					r, labels := recordOf(t, "policy-"+w.org.Name)
					if r["hash"] != p.Status.Hash {
						t.Errorf("the status has the hash %q, and the record %v", p.Status.Hash, r["hash"])
					}
					delete(r, "hash") // it's of the uids too
					b, err := json.Marshal([]any{r, labels, p.Status.Agents})
					if err != nil {
						t.Fatal(err)
					}
					is = strings.NewReplacer(string(w.org.UID), "<org>", string(w.agents[0].UID), "<helper>", string(w.tool.UID), "<orders>").Replace(string(b))
				})
				return killed, is
			}
			_, want := run("never", 1000)
			n := 1
			for ; n < 60; n++ {
				killed, got := run(fmt.Sprintf("after-%d", n), n)
				if got != want {
					t.Errorf("killed after write %d, the end is\n%s\nand not\n%s", n, got, want)
				}
				if !killed {
					break
				}
			}
			t.Logf("killed after each of %d writes", n-1)
			if n-1 < 10 {
				t.Error("that's fewer than 10, so it left some out")
			}
		})
	}
}

// Without an Org there's nothing to accept, and the first condition says so.
func TestAPolicyOutsideAnOrg(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	put(t, cluster.Admin, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ap-no-org"}})
	cluster.Start(t, nil, loops.AccessPolicy)
	p := newPolicy(t, world{org: &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "ap-no-org"}}}, granting(getOnly))
	becomes(t, p, "Enforceable", "False", "NotAnOrg")
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: testcluster.Namespace, Name: "policy-ap-no-org"}, &corev1.ConfigMap{}); client.IgnoreNotFound(err) != nil || err == nil {
		t.Error(errors.Join(errors.New("it has a record"), err))
	}
}

// An Org's team can change its document at any time. So a grant holds only for the server, the method and the path that were accepted: else an
// approved `read` could become a DELETE, with nobody asked. The policy record stays as it was until the policy changes.
//
// Rule: docs/CONTROLLER.md#accesspolicy
// Rule: docs/CONTROLLER.md#tool
func TestACallIsAsThePolicyAcceptedIt(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := policyWorld(t, "ap-calls", nil)
	document := func(t *testing.T, server, get string) {
		t.Helper()
		onlyCopy(t, w.tool, server, map[string]string{"get_order": get, "refunds.issue": "post /refunds"})
	}
	const get = "get /orders/{id}"
	document(t, theServer, get)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	p := newPolicy(t, w, granting(both))
	isPublished(t, p)
	before := policyMap(t, "ap-calls")
	r, _ := recordOf(t, "policy-ap-calls")
	if field(r, "tools", "orders", "server") != theServer || field(r, "tools", "orders", "operations", "get_order", "path") != "/orders/{id}" ||
		field(r, "tools", "orders", "operations", "issue_refund", "method") != "POST" {
		t.Fatalf("the record: %v", r["tools"])
	}

	// is waits until the gateway and the status say the same: what the agent has, and the last words of Enforceable.
	is := func(t *testing.T, says string, helper ...string) {
		t.Helper()
		liveIs(t, g, map[string][]string{"ap-calls": {"helper:" + strings.Join(helper, ",")}})
		testcluster.Eventually(t, func() error {
			if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil {
				return err
			}
			m, tools := conditionOf(p, "Enforceable").Message, slices.Sorted(slices.Values(p.Status.Agents["helper"].Tools))
			if !strings.HasSuffix(m, says) || says == "" && m != "" || !slices.Equal(tools, helper) {
				return fmt.Errorf("the status has %v, and says %q", tools, m)
			}
			return nil
		})
	}
	all := []string{"orders.get_order", "orders.issue_refund"}
	is(t, "", all...)
	const until = ", and nobody gets them until it changes: "
	const call = "these operations don't have the call that the policy was accepted with" + until + "orders.get_order "
	const server = "the documents of these Tools name another server than the policy was accepted with" + until + "orders "

	for _, c := range []struct {
		name, server, get, says string
		helper                  []string
	}{
		{"another method", theServer, "delete /orders/{id}", call + `(its call was GET "/orders/{id}", and is DELETE "/orders/{id}")`, all[1:]},
		{"another path", theServer, "get /customers/{id}", call + `(its call was GET "/orders/{id}", and is GET "/customers/{id}")`, all[1:]},
		{"a long path that's no plain text", theServer, "get /\n" + strings.Repeat("a", 300), call + `(its call was GET "/orders/{id}", and is GET "/\n` + strings.Repeat("a", 98) + `…")`, all[1:]},
		{"another path of the server", "https://api.example.net/admin", get, server + "(was https://api.example.net, and has another path there)", nil},
		{"another host", "https://api2.example.net/v1", get, server + "(was https://api.example.net, and is https://api2.example.net)", nil},
		{"another port", "https://api.example.net:8443/v1", get, server + "(was https://api.example.net, and is https://api.example.net:8443)", nil},
		{"another scheme", "http://api.example.net/v1", get, server + "(was https://api.example.net, and is http://api.example.net)", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			document(t, c.server, c.get)
			is(t, c.says, c.helper...)
			unchanged(t, before)
			document(t, theServer, get)
			is(t, "", all...)
		})
	}

	t.Run("another description: it stays", func(t *testing.T) {
		cm := putCopy(t, w.tool, theServer, "Another title", map[string]string{"get_order": get, "refunds.issue": "post /refunds"})
		looksAgain(t, g, 10)
		is(t, "", all...) // with both copies
		dropsCopies(t, w.tool, cm.Name)
		looksAgain(t, g, 10)
		is(t, "", all...)
	})
	const nothing = "(the controller has no copy of the document that says what it calls)"
	t.Run("two copies: only the present one counts", func(t *testing.T) {
		good := copiesOf(t, w.tool.UID)[0]
		putCopy(t, w.tool, theServer, "", map[string]string{"get_order": "delete /orders/{id}", "refunds.issue": "post /refunds"})
		is(t, call+`(its call was GET "/orders/{id}", and is DELETE "/orders/{id}")`, all[1:]...)
		// The first document is back, and the other copy stays.
		putCopy(t, w.tool, theServer, "", map[string]string{"get_order": get, "refunds.issue": "post /refunds"})
		is(t, "", all...)
		dropsCopies(t, w.tool, good.Name)
	})
	t.Run("a copy that's only there for a gateway", func(t *testing.T) {
		cm := copiesOf(t, w.tool.UID)[0]
		delete(cm.Annotations, presentAnnotation)
		if err := cluster.Admin.Update(t.Context(), &cm); err != nil {
			t.Fatal(err)
		}
		is(t, call+nothing+", orders.issue_refund "+nothing)
		document(t, theServer, get)
		is(t, "", all...)
	})
	t.Run("a copy whose name isn't its hash", func(t *testing.T) {
		good := copiesOf(t, w.tool.UID)[0]
		bad := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: good.Name[:len(good.Name)-4] + "0000", Namespace: good.Namespace, Labels: good.Labels, Annotations: good.Annotations}, Immutable: good.Immutable, Data: good.Data}
		put(t, cluster.Admin, bad)
		dropsCopies(t, w.tool, bad.Name)
		is(t, call+nothing+", orders.issue_refund "+nothing)
		document(t, theServer, get)
		is(t, "", all...)
	})
	t.Run("no copy", func(t *testing.T) {
		dropsCopies(t, w.tool)
		is(t, call+nothing+", orders.issue_refund "+nothing)
		unchanged(t, before)
	})

	t.Run("the security owner approves it", func(t *testing.T) {
		document(t, "https://api2.example.net/v1", "delete /orders/{id}")
		is(t, server+"(was https://api.example.net, and is https://api2.example.net)")
		spec := granting(both)
		spec.Roles["orders.get_order"] = []string{"customer", "clerk"}
		changePolicy(t, p, spec)
		is(t, "", all...)
		r, _ := recordOf(t, "policy-ap-calls")
		if field(r, "tools", "orders", "server") != "https://api2.example.net/v1" || field(r, "tools", "orders", "operations", "get_order", "method") != "DELETE" {
			t.Errorf("the record: %v", r["tools"])
		}
	})
}

// A version that names a Tool whose document isn't read yet waits for it, a minute at most. The version before stays in force meanwhile.
//
// Rule: docs/CONTROLLER.md#waiting-for-a-document
func TestAPolicyWaitsForADocument(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := policyWorld(t, "ap-waits", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	p := newPolicy(t, w, granting(both))
	isPublished(t, p)
	liveIs(t, g, map[string][]string{"ap-waits": {"helper:orders.get_order,orders.issue_refund"}})

	// shipping is a Tool that nobody read yet.
	shipping := func(t *testing.T, name string) *v1alpha1.Tool {
		t.Helper()
		tl := newTool("ap-waits", name, "https://shipping.example.net/openapi.json")
		tl.Spec.Operations = map[string]v1alpha1.ToolOperation{"track": {Effect: "read"}}
		put(t, cluster.Git, tl)
		return tl
	}
	waits := func(t *testing.T, name string) {
		t.Helper()
		if m := becomes(t, p, "Enforceable", "Unknown", "Waiting"); !strings.Contains(m, "a minute at most: "+name+". ") || !strings.Contains(m, "stays in force: its hash is "+p.Status.Hash) {
			t.Errorf("it says %q", m)
		}
		if c := conditionOf(p, "Published"); c.Status != status.Unknown {
			t.Errorf("Published is %+v", c)
		}
	}

	t.Run("it's read in time", func(t *testing.T) {
		tl, before := shipping(t, "read"), policyMap(t, "ap-waits")
		changePolicy(t, p, granting(map[string][]string{"helper": {"orders.get_order", "read.track"}}))
		waits(t, "read")
		looksAgain(t, g, 10)
		unchanged(t, before)
		liveIs(t, g, map[string][]string{"ap-waits": {"helper:orders.get_order,orders.issue_refund"}})
		toolStatus(t, tl, []string{"track"}, true)
		isPublished(t, p)
		liveIs(t, g, map[string][]string{"ap-waits": {"helper:orders.get_order,read.track"}})
	})

	t.Run("it isn't read in a minute", func(t *testing.T) {
		tl, before := shipping(t, "late"), policyMap(t, "ap-waits")
		changePolicy(t, p, granting(map[string][]string{"helper": {"late.track"}}))
		waits(t, "late")
		// Another change begins no new minute: nobody can hold back what takes a right away.
		forward(40 * time.Second)
		changePolicy(t, p, granting(map[string][]string{"helper": {"orders.issue_refund", "late.track"}}))
		waits(t, "late")
		unchanged(t, before)
		forward(25 * time.Second)
		m := becomes(t, p, "Enforceable", "True", "Enforceable")
		const unread = "late.track (the controller has no copy of the document that says what it calls)"
		if !strings.HasSuffix(m, unread) {
			t.Errorf("it says %q", m)
		}
		liveIs(t, g, map[string][]string{"ap-waits": {"helper:orders.issue_refund"}})
		// It's read now, and nobody approved what it calls.
		after := policyMap(t, "ap-waits")
		toolStatus(t, tl, []string{"track"}, true)
		testcluster.Eventually(t, func() error {
			if m := becomes(t, p, "Enforceable", "True", "Enforceable"); !strings.HasSuffix(m, "late.track (its document wasn't read yet when the policy was accepted)") {
				return fmt.Errorf("it says %q", m)
			}
			return nil
		})
		looksAgain(t, g, 10)
		unchanged(t, after)
		liveIs(t, g, map[string][]string{"ap-waits": {"helper:orders.issue_refund"}})
	})

	t.Run("its address changed, and the copy is of the old one", func(t *testing.T) {
		edit(t, w.tool, func(tl *v1alpha1.Tool) { tl.Spec.Backend.OpenAPI.URL = "https://orders.example.net/v2/openapi.json" })
		changePolicy(t, p, granting(getOnly))
		waits(t, "orders")
		toolStatus(t, w.tool, []string{"get_order", "issue_refund"}, true)
		isPublished(t, p)
		liveIs(t, g, map[string][]string{"ap-waits": {"helper:orders.get_order"}})
	})

	t.Run("its document was refused: it doesn't wait", func(t *testing.T) {
		tl := shipping(t, "refused")
		tl.Status = v1alpha1.ToolStatus{StatusHead: v1alpha1.StatusHead{ObservedGeneration: tl.Generation, Conditions: []status.Condition{
			{Type: "OperationsFound", Status: status.False, Reason: "UnsafeDocument", ObservedGeneration: tl.Generation, LastTransitionTime: time.Now().UTC().Format(time.RFC3339)}}}}
		writeStatus(t, tl)
		changePolicy(t, p, granting(map[string][]string{"helper": {"orders.get_order", "refused.track"}}))
		becomes(t, p, "Enforceable", "True", "Enforceable")
	})
}
