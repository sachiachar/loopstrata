package loops_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/loops"
	readerpkg "loopstrata.org/controller/reader"
	"loopstrata.org/controller/testcluster"
)

// --- what these tests use ---

// isGone is nil once the API server doesn't have the resource any more.
func isGone(o client.Object) error {
	now := o.DeepCopyObject().(client.Object)
	if err := cluster.Admin.Get(context.Background(), client.ObjectKeyFromObject(o), now); apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	if now.GetUID() != o.GetUID() {
		return nil // another of its name
	}
	var says any
	if ours, is := now.(v1alpha1.Object); is {
		says = ours.Head().Conditions
	}
	return fmt.Errorf("%s is still there, with the finalizers %v: %+v", o.GetName(), now.GetFinalizers(), says)
}

func goes(t *testing.T, o client.Object) {
	t.Helper()
	testcluster.Eventually(t, func() error { return isGone(o) })
}

func noPolicyMap(org string) error {
	return isGone(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "policy-" + org, Namespace: testcluster.Namespace}})
}

// grantsNothing says whether policy-<org> is a version that names nobody.
func grantsNothing(t *testing.T, org string) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		r, _ := recordOf(t, "policy-"+org)
		if agents, _ := r["agents"].(map[string]any); len(agents) > 0 {
			return fmt.Errorf("the record still has the agents %v", agents)
		}
		return nil
	})
}

// --- an AccessPolicy ---

// A deleted policy takes each right away at once. It stays until no copy of the gateway has one. Another Org keeps its rights.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedPolicyTakesItsRightsAway(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w, other := policyWorld(t, "del-policy", nil), policyWorld(t, "del-other", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	p, theirs := newPolicy(t, w, granting(getOnly)), newPolicy(t, other, granting(getOnly))
	isPublished(t, p)
	isPublished(t, theirs)
	if !slices.Contains(p.Finalizers, engine.Finalizer) {
		t.Fatalf("its finalizers are %v", p.Finalizers)
	}
	kept := policyMap(t, "del-other")

	g.set(func(g *gate) { g.lag = true })
	remove(t, p)
	grantsNothing(t, "del-policy")
	becomes(t, p, "Enforceable", "Unknown", "Deleting")
	if p.Status.Hash != "" || len(p.Status.Agents) > 0 {
		t.Errorf("the status still has the version %q and the rights %v", p.Status.Hash, p.Status.Agents)
	}
	looksAgain(t, g, 5)
	if isGone(p) == nil {
		t.Fatal("it's gone, and the copies still have its rights")
	}
	g.set(func(g *gate) {
		g.lag, g.has = false, map[string]string{"models": g.sent["models"], "tools": g.sent["tools"]}
	})
	goes(t, p)
	liveIs(t, g, map[string][]string{"del-policy": nil, "del-other": {"helper:orders.get_order"}})
	if err := noPolicyMap("del-policy"); err != nil {
		t.Error(err)
	}
	unchanged(t, kept)

	// A new one of that name gives what it says, and no more.
	again := newPolicy(t, w, granting(map[string][]string{"rogue": {"orders.get_order"}}))
	isPublished(t, again)
	liveIs(t, g, map[string][]string{"del-policy": {"rogue:orders.get_order"}, "del-other": {"helper:orders.get_order"}})
}

// While the gateway gives no answer, the policy stays and says which provider it waits for. If a person lets it go all the same, a new policy
// doesn't bring the old rights back, also not one that can't be enforced.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedPolicyWhoseGatewayIsDown(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := policyWorld(t, "del-down", nil)
	p := newPolicy(t, w, granting(getOnly))
	t.Run("live", func(t *testing.T) {
		cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
		isPublished(t, p)
	})
	g.set(func(g *gate) { g.down = true })
	remove(t, p)
	t.Run("down", func(t *testing.T) {
		cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
		becomes(t, p, "Enforceable", "False", "DeletionBlocked")
		if m := conditionOf(p, "Enforceable").Message; !strings.Contains(m, "provider gw") {
			t.Errorf("it doesn't name the provider: %q", m)
		}
		grantsNothing(t, "del-down")
		if err := letGo(p); err != nil {
			t.Fatal(err)
		}
		goes(t, p)
		bad := granting(getOnly)
		bad.Approvals = map[string]v1alpha1.AccessPolicyApproval{"orders.get_order": {By: []string{"customer"}}}
		p = newPolicy(t, w, bad)
		becomes(t, p, "Enforceable", "False", "NotSupported")
		grantsNothing(t, "del-down")
		remove(t, p)
	})
	g.set(func(g *gate) { g.down = false })
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	goes(t, p)
	liveIs(t, g, map[string][]string{"del-down": nil})
}

// A record with another mark isn't the Org's. It stays, and doesn't hold the policy.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestADeletedPolicyAndARecordThatIsNotTheOrgs(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := policyWorld(t, "del-mark", nil)
	foreign := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "policy-del-mark", Namespace: testcluster.Namespace, Labels: map[string]string{engine.OwnerLabel: "another"}},
		Data: map[string]string{"record": "{}"}}
	put(t, cluster.Admin, foreign)
	cluster.Start(t, gatewayDrivers(newGate(), nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	p := newPolicy(t, w, granting(getOnly))
	becomes(t, p, "Enforceable", "False", "NotOurs")
	remove(t, p)
	goes(t, p)
	unchanged(t, foreign)
}

// A policy in a namespace that isn't an Org's can be deleted. It waits for nothing.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedPolicyOutsideAnOrg(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	put(t, cluster.Admin, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "del-no-org"}})
	cluster.Start(t, nil, loops.AccessPolicy)
	p := newPolicy(t, world{org: &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "del-no-org"}}}, granting(getOnly))
	becomes(t, p, "Enforceable", "False", "NotAnOrg")
	remove(t, p)
	goes(t, p)
}

// --- an Agent ---

// nothingLeft is nil once nothing of the Agent helper is left anywhere.
func (w office) nothingLeft(t *testing.T) error {
	t.Helper()
	if err := isGone(w.agent); err != nil {
		return err
	}
	for name := range w.boxes() {
		if strings.HasPrefix(name, "helper--") {
			return fmt.Errorf("the sandbox %s is left", name)
		}
	}
	for _, name := range w.templates() {
		if strings.Contains(name, "/helper--") {
			return fmt.Errorf("the template %s is left", name)
		}
	}
	if _, there := w.login.accountOf(w.org.Name, "helper"); there {
		return errors.New("its client is left")
	}
	if w.secret(t) != nil {
		return errors.New("its Secret is left")
	}
	return nil
}

// A deleted Agent leaves nothing behind, and nothing of another Agent goes. One that's made again under its name works once the policy changed.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedAgentLeavesNothing(t *testing.T) {
	w := started(t, "del-agent", func(s *v1alpha1.AgentSpec) { s.Replicas = 2 })
	two := "helper-two--v1-abcdef"
	w.ate.set(func() {
		w.ate.templates["del-agent-space/"+two] = drivers.Template{Name: two}
		w.ate.boxes["del-agent-space/"+two] = &box{Sandbox: drivers.Sandbox{Name: two, Template: two, State: drivers.Running}}
		old := "helper--v1-abcdef" // of an earlier Agent
		w.ate.templates["del-agent-space/"+old] = drivers.Template{Name: old}
		w.ate.boxes["del-agent-space/"+old] = &box{Sandbox: drivers.Sandbox{Name: old, Template: old, State: drivers.Running}}
	})
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "Ready", "True", "Ready", "")
	if !slices.Contains(w.agent.Finalizers, engine.Finalizer) {
		t.Fatalf("its finalizers are %v", w.agent.Finalizers)
	}
	remove(t, w.agent)
	testcluster.Eventually(t, func() error { return w.nothingLeft(t) })
	liveIs(t, w.gate, map[string][]string{"del-agent": nil})
	if _, there := w.boxes()[two]; !there || !slices.Contains(w.templates(), "del-agent-space/"+two) {
		t.Errorf("another Agent's went too: %v, %v", w.boxes(), w.templates())
	}

	first := w.agent.UID
	w.agent = newAgent(t, w.org.Name, "helper", nil)
	w.says(t, "Granted", "False", "NewOwner", "an earlier Agent")
	policy := &v1alpha1.AccessPolicy{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: w.org.Name}}
	changePolicy(t, policy, granting(both))
	w.says(t, "Ready", "True", "Ready", "")
	if is, _ := w.login.accountOf(w.org.Name, "helper"); is.agent != w.agent.UID || is.agent == first {
		t.Errorf("its client is for %s", is.agent)
	}
}

// While a provider is down, the Agent stays and names it. What's at the other provider goes all the same.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedAgentWhoseProviderIsDown(t *testing.T) {
	for what, c := range map[string]struct {
		down  func(office, bool)
		names string
		gone  func(office) bool
	}{
		"boxes": {func(w office, is bool) { w.ate.set(func() { w.ate.down = is }) }, "provider substrate", func(w office) bool {
			_, there := w.login.accountOf(w.org.Name, "helper")
			return !there
		}},
		"login": {func(w office, is bool) { w.login.set(func() { w.login.down = is }) }, "provider login", func(w office) bool {
			return len(w.boxes()) == 0 && len(w.templates()) == 0
		}},
	} {
		t.Run(what, func(t *testing.T) {
			w := started(t, "del-down-"+what, nil)
			cluster.Start(t, w.drivers(nil), agentLoops...)
			w.says(t, "Ready", "True", "Ready", "")
			c.down(w, true)
			remove(t, w.agent)
			w.says(t, "IdentityReady", "False", "DeletionBlocked", c.names)
			testcluster.Eventually(t, func() error {
				if !c.gone(w) {
					return errors.New("what's at the other provider waits too")
				}
				return nil
			})
			if w.agent.Status.Endpoint != "" {
				t.Errorf("it still has the address %s", w.agent.Status.Endpoint)
			}
			c.down(w, false)
			testcluster.Eventually(t, func() error { return w.nothingLeft(t) })
		})
	}
}

// A client and a Secret with another mark stay as they are, and don't hold the Agent.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestADeletedAgentAndWhatIsNotIts(t *testing.T) {
	w := started(t, "del-others", nil)
	w.login.set(func() {
		w.login.accounts = map[string]account{"del-others/helper": {mark: "another", agent: "another", id: "theirs"}}
	})
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "del-others--helper", Namespace: "loopstrata-broker"}, StringData: map[string]string{"id": "theirs"}}
	put(t, cluster.Admin, secret)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "IdentityReady", "False", "NotOurs", "")
	remove(t, w.agent)
	goes(t, w.agent)
	if is, there := w.login.accountOf("del-others", "helper"); !there || is.id != "theirs" {
		t.Errorf("another's client is %+v now", is.id)
	}
	if is := w.secret(t); is == nil || is.ResourceVersion != secret.ResourceVersion {
		t.Error("another's Secret was changed or deleted")
	}
}

// The copies of the keys that an Agent's profiles add go from its Org's Secret.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedAgentLosesItsKeys(t *testing.T) {
	w, profile, _ := reaching(t, "del-keys", 1)
	letIn(t, "del-keys")
	edit(t, profile, func(p *v1alpha1.EgressProfile) {
		p.Spec.Rules[0].Credential = &v1alpha1.EgressProfileRuleCredential{Header: "X-Key", Prefix: new("Key "), Secret: v1alpha1.SecretKey{Name: "{agent}-egress", Key: "value"}}
	})
	egressSecret(t, "del-keys", "helper-egress", "one.example.net,two.example.net")
	cluster.Start(t, w.drivers(nil), agentLoops...)
	testcluster.Eventually(t, func() error {
		if n := len(copies(t, "del-keys")); n == 0 {
			return errors.New("it has no key yet")
		}
		return nil
	})
	remove(t, w.agent)
	testcluster.Eventually(t, func() error { return w.nothingLeft(t) })
	if is := copies(t, "del-keys"); len(is) > 0 {
		t.Errorf("%d of its keys are left", len(is))
	}
}

// --- a Tool ---

var toolLoops = []engine.Loop{loops.Platform, loops.Tool, loops.AccessPolicy, loops.Gateways}

// A deleted Tool leaves the gateway, and stays until no copy has it. Meanwhile a new version of the policy doesn't wait for it. Another Org's Tool
// of that name goes on.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedToolStaysUntilNoGatewayHasIt(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	r.gives("one", false)
	g := newGate()
	w, other := policyWorld(t, "del-tool", nil), policyWorld(t, "del-tool-other", nil)
	cluster.Start(t, gatewayDrivers(g, nil), toolLoops...)
	oneCopy(t, w.tool, "one")
	oneCopy(t, other.tool, "one")
	p, theirs := newPolicy(t, w, granting(getOnly)), newPolicy(t, other, granting(getOnly))
	isPublished(t, p)
	isPublished(t, theirs)
	becomes(t, w.tool, "Published", "True", "Published")
	if !slices.Contains(w.tool.Finalizers, engine.Finalizer) {
		t.Fatalf("its finalizers are %v", w.tool.Finalizers)
	}

	g.set(func(g *gate) { g.lag = true })
	remove(t, w.tool)
	becomes(t, w.tool, "OperationsFound", "Unknown", "Deleting")
	if len(w.tool.Status.Found) > 0 {
		t.Errorf("the status still has the operations %v", w.tool.Status.Found)
	}
	before := p.Status.Hash
	changePolicy(t, p, granting(map[string][]string{"helper": {"orders.get_order"}, "rogue": {"orders.get_order"}}))
	becomes(t, p, "Enforceable", "True", "Enforceable")
	if p.Status.Hash == before {
		t.Error("the new version isn't in force")
	}
	for name, a := range p.Status.Agents {
		if len(a.Tools) > 0 {
			t.Errorf("the policy's status says that %s has %v", name, a.Tools)
		}
	}
	looksAgain(t, g, 5)
	if isGone(w.tool) == nil {
		t.Fatal("it's gone, and the copies still have it")
	}
	oneCopy(t, w.tool, "one")
	g.set(func(g *gate) {
		g.lag, g.has = false, map[string]string{"models": g.sent["models"], "tools": g.sent["tools"]}
	})
	goes(t, w.tool)
	noCopy(t, w.tool.UID)
	gives := map[string][]string{"del-tool": {"helper:", "rogue:"}, "del-tool-other": {"helper:orders.get_order"}}
	liveIs(t, g, gives)

	// A new one of that name gets nothing before the security owner approved it.
	again := newTool("del-tool", "orders", "https://orders.example.net/openapi.json")
	put(t, cluster.Git, again)
	oneCopy(t, again, "one")
	testcluster.Eventually(t, func() error {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(again), again); err != nil {
			return err
		}
		if c := conditionOf(again, "Published"); c.Status != "False" {
			return fmt.Errorf("Published is %+v", c)
		}
		return nil
	})
	liveIs(t, g, gives)
}

// While the gateway gives no answer, the Tool stays and names the provider.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedToolWhoseGatewayIsDown(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	r.gives("one", false)
	g := newGate()
	w := policyWorld(t, "del-tool-down", nil)
	t.Run("live", func(t *testing.T) {
		cluster.Start(t, gatewayDrivers(g, nil), toolLoops...)
		oneCopy(t, w.tool, "one")
		p := &v1alpha1.AccessPolicy{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: w.org.Name}, Spec: granting(getOnly)}
		if err := cluster.Git.Create(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		isPublished(t, p)
	})
	t.Cleanup(func() {
		p := &v1alpha1.AccessPolicy{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: w.org.Name}}
		if err := errors.Join(client.IgnoreNotFound(cluster.Git.Delete(context.Background(), p)), client.IgnoreNotFound(letGo(p))); err != nil {
			t.Error(err)
		}
	})
	g.set(func(g *gate) { g.down = true })
	remove(t, w.tool)
	t.Run("down", func(t *testing.T) {
		cluster.Start(t, gatewayDrivers(g, nil), toolLoops...)
		if m := becomes(t, w.tool, "OperationsFound", "False", "DeletionBlocked"); !strings.Contains(m, "provider gw") {
			t.Errorf("it doesn't name the provider: %q", m)
		}
	})
	g.set(func(g *gate) { g.down = false })
	cluster.Start(t, gatewayDrivers(g, nil), toolLoops...)
	goes(t, w.tool)
	liveIs(t, g, map[string][]string{"del-tool-down": {"helper:"}})
}

// A Tool that no gateway ever had goes too, and so does one in a namespace that isn't an Org.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedToolThatNobodyUsed(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	r := startReader(t)
	r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	r.gives("one", false)
	o := gatewayOrg(t, "del-tool-unused", nil)
	put(t, cluster.Admin, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "del-tool-no-org"}})
	cluster.Start(t, gatewayDrivers(newGate(), nil), toolLoops...)
	for _, org := range []string{o.Name, "del-tool-no-org"} {
		tl := newTool(org, "orders", "https://orders.example.net/openapi.json")
		put(t, cluster.Git, tl)
		testcluster.Eventually(t, func() error {
			if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(tl), tl); err != nil {
				return err
			}
			if len(tl.Status.Conditions) == 0 {
				return errors.New("no loop judged it yet")
			}
			return nil
		})
		remove(t, tl)
		goes(t, tl)
		noCopy(t, tl.UID)
	}
}

// --- a crash ---

// The controller is killed after each write of a deletion. The next one ends it, and nothing is left.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletionCanBeKilledAnywhere(t *testing.T) {
	for what, least := range map[string]int{"agent": 6, "policy": 6, "tool": 5} {
		t.Run(what, func(t *testing.T) {
			run := func(name string, writes int) (killed bool) {
				t.Run(name, func(t *testing.T) {
					w, all := started(t, "del-"+what+"-"+name, nil), agentLoops
					if what == "tool" {
						r := startReader(t)
						r.says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
						r.gives("one", false)
						all = append(slices.Clone(agentLoops), loops.Tool)
					}
					p := &v1alpha1.AccessPolicy{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: w.org.Name}}
					t.Run("before", func(t *testing.T) {
						cluster.Start(t, w.drivers(nil), all...)
						w.says(t, "Ready", "True", "Ready", "")
						isPublished(t, p)
						if what == "tool" { // without its finalizer, it would be gone at once
							testcluster.Eventually(t, func() error {
								if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.tool), w.tool); err != nil {
									return err
								}
								if !slices.Contains(w.tool.Finalizers, engine.Finalizer) {
									return errors.New("the Tool's loop hasn't run yet")
								}
								return nil
							})
							becomes(t, w.tool, "Published", "True", "Published")
						}
					})
					end := func() error { return w.nothingLeft(t) }
					switch what {
					case "agent":
						remove(t, w.agent)
					case "tool":
						remove(t, w.tool)
						end = func() error {
							for _, a := range w.gate.live()[w.org.Name] {
								if strings.Contains(a, "orders.") {
									return fmt.Errorf("the copies still allow %s", a)
								}
							}
							if n := len(copiesOf(t, w.tool.UID)); n > 0 {
								return errors.Join(fmt.Errorf("%d copies of its document are left", n), isGone(w.tool))
							}
							return isGone(w.tool)
						}
					default:
						remove(t, p)
						end = func() error {
							if live := w.gate.live()[w.org.Name]; len(live) > 0 {
								return fmt.Errorf("the copies still allow %v", live)
							}
							return errors.Join(isGone(p), noPolicyMap(w.org.Name))
						}
					}
					f := newFuse(writes)
					t.Run("first", func(t *testing.T) {
						via(f.through).Start(t, w.drivers(f), all...)
						testcluster.Eventually(t, func() error {
							if killed = f.isBurnt(); killed {
								return nil
							}
							return end()
						})
					})
					if killed {
						t.Run("next", func(t *testing.T) {
							cluster.Start(t, w.drivers(nil), all...)
							testcluster.Eventually(t, end)
						})
					}
				})
				return killed
			}
			n := 1
			for ; n < 40 && run(fmt.Sprintf("after-%d", n), n); n++ {
			}
			t.Logf("killed after each of %d writes", n-1)
			if n-1 < least {
				t.Errorf("that's fewer than %d, so it left some out", least)
			}
		})
	}
}
