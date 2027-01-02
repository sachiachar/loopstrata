package loops_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/testcluster"
)

// --- what these tests use ---

// orgLoops is every loop that has a part in an Org's deletion.
var orgLoops = []engine.Loop{loops.Platform, loops.Org, loops.AccessPolicy, loops.Gateways, loops.Agent, loops.Routes}

// emptied does what Kubernetes' own controller does with a namespace that's being deleted, until the test ends. That one isn't here.
func emptied(t *testing.T) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			l := &corev1.NamespaceList{}
			if err := cluster.Admin.List(ctx, l, client.HasLabels{engine.OrgLabel}); err == nil {
				for i := range l.Items {
					if ns := &l.Items[i]; !ns.DeletionTimestamp.IsZero() {
						in := client.InNamespace(ns.Name)
						if errors.Join(cluster.Admin.DeleteAllOf(ctx, &corev1.Secret{}, in), cluster.Admin.DeleteAllOf(ctx, &rbacv1.RoleBinding{}, in)) == nil {
							ns.Spec.Finalizers = nil
							_ = cluster.Admin.SubResource("finalize").Update(ctx, ns) // again, if somebody wrote meanwhile
						}
					}
				}
			}
			select {
			case <-ctx.Done():
			case <-time.After(50 * time.Millisecond):
			}
		}
	}()
	t.Cleanup(func() { stop(); <-done })
}

// firm is an Org that the Org's own loop sets up.
type firm struct {
	office
	policy *v1alpha1.AccessPolicy
}

// newFirm adds an Org with a Tool, an Agent and a policy to the same products.
func newFirm(t *testing.T, name string, p products, g *gate) firm {
	t.Helper()
	o := newOrg(t, name, "customer")
	orgIs(t, o, "SandboxesReady", "True", "SandboxesReady")
	w := world{org: o, tool: gatewayTool(t, o)}
	f := firm{office: office{world: w, login: p.login, ate: p.ate, gate: g}}
	f.agent = newAgent(t, name, "helper", nil)
	f.policy = newPolicy(t, w, granting(getOnly))
	f.says(t, "Ready", "True", "Ready", "")
	return f
}

// recordsOf is the name of each record that has the Org's mark.
func recordsOf(t *testing.T, o *v1alpha1.Org) (names []string) {
	t.Helper()
	l := &corev1.ConfigMapList{}
	if err := cluster.Admin.List(t.Context(), l, client.MatchingLabels{engine.OwnerLabel: string(o.UID)}); err != nil {
		t.Fatal(err)
	}
	for _, cm := range l.Items {
		names = append(names, cm.Name)
	}
	slices.Sort(names)
	return names
}

// listed is the spaces on the credential provider's list for a namespace. One that left it is still in force until the next restart.
func (a *ate) listed(namespace string) (spaces []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for r := range a.readers {
		if r.namespace == namespace {
			spaces = append(spaces, r.space)
		}
	}
	return spaces
}

// inSpace is how many sandboxes and templates a space has.
func (a *ate) inSpace(space string) (n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, in := range slices.Concat(slices.Collect(maps.Keys(a.boxes)), slices.Collect(maps.Keys(a.templates))) {
		if strings.HasPrefix(in, space+"/") {
			n++
		}
	}
	return n
}

func hasPlace(p products, o *v1alpha1.Org) bool { return p.login.get(o.Name).mark == o.UID }

// nothingOf is nil once nothing of an Org is left anywhere.
func nothingOf(t *testing.T, p products, o *v1alpha1.Org) error {
	t.Helper()
	if err := isGone(o); err != nil {
		return err
	}
	if err := isGone(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: o.Name}}); err != nil {
		return err
	}
	if in := p.ate.inSpace(marked(o)); hasPlace(p, o) || p.ate.has(marked(o)) || in > 0 || len(p.ate.listed(o.Name)) > 0 {
		return fmt.Errorf("left at the products: its place %v, its space %v with %d things in it, and on the list %v", hasPlace(p, o), p.ate.has(marked(o)), in, p.ate.listed(o.Name))
	}
	if left := recordsOf(t, o); len(left) > 0 {
		return fmt.Errorf("the records %v are left", left)
	}
	return nil
}

func orgPair(p products, g *gate, f *fuse) drivers.Set {
	all := gatewayDrivers(g, f)
	maps.Copy(all, p.drivers(f))
	return all
}

func service80(org, name string) *corev1.Service {
	return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: org}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}}}
}

// --- the tests ---

// A deleted Org waits until it holds nothing of ours. Then all that was made for it goes, and nothing of another Org. One that's made again under
// its name begins with nothing.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedOrgLeavesNothing(t *testing.T) {
	loops.QuickGateways(t, 0)
	loops.QuickAgents(t)
	gatewayPlatform(t)
	emptied(t)
	p, g := newProducts(), newGate()
	p.ate.share = 300 * time.Millisecond
	cluster.Start(t, orgPair(p, g, nil), orgLoops...)
	goner, stays := newFirm(t, "gone-org", p, g), newFirm(t, "gone-other", p, g)
	o := goner.org
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil || !slices.Contains(o.Finalizers, engine.Finalizer) {
		t.Fatalf("its finalizers are %v, %v", o.Finalizers, err)
	}
	if had := recordsOf(t, o); len(had) < 4 {
		t.Fatalf("it has only the records %v", had)
	}
	others, restarted := recordsOf(t, stays.org), p.ate.restartsNow()

	remove(t, o)
	testcluster.Eventually(t, func() error {
		if m := orgIs(t, o, "NamespaceReady", "Unknown", "Deleting"); !strings.Contains(m, "AccessPolicy default, Agent helper, Tool orders") {
			return fmt.Errorf("it says %q", m)
		}
		return nil
	})
	liveIs(t, g, map[string][]string{"gone-other": {"helper:orders.get_order"}}) // its rights don't wait for that
	if !hasPlace(p, o) || !p.ate.has(marked(o)) || !namespaceOf(t, o.Name).DeletionTimestamp.IsZero() {
		t.Error("something of it is gone, and it still has an Agent")
	}
	for _, its := range []client.Object{goner.agent, goner.tool, goner.policy} {
		remove(t, its)
	}
	testcluster.Eventually(t, func() error {
		return errors.Join(isGone(goner.agent), isGone(goner.tool), isGone(goner.policy), nothingOf(t, p, o))
	})

	if !hasPlace(p, stays.org) || !p.ate.has(marked(stays.org)) || !slices.Equal(p.ate.readersOf("gone-other"), []string{marked(stays.org)}) {
		t.Error("something of the other Org is gone")
	}
	if now := recordsOf(t, stays.org); !slices.Equal(now, others) {
		t.Errorf("the other Org has the records %v, and it had %v", now, others)
	}
	if n := p.ate.restartsNow(); n != restarted {
		t.Errorf("the credential provider restarted %d times for it", n-restarted)
	}
	stays.says(t, "Ready", "True", "Ready", "")

	again := newOrg(t, "gone-org", "auditor")
	orgReady(t, again)
	if is := p.login.get("gone-org"); is.mark != again.UID || !slices.Equal(is.roles, []string{"auditor"}) {
		t.Errorf("its place is %+v", is)
	}
}

// What the customer runs in the namespace holds the deletion before anything is deleted at a product.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedOrgWhoseNamespaceIsInUse(t *testing.T) {
	loops.QuickGateways(t, 0)
	orgPlatform(t, nil)
	emptied(t)
	p := newProducts()
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := newOrg(t, "gone-in-use", "customer")
	orgReady(t, o)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: o.Name}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "api", Image: "registry.example.net/api"}}}}
	theirs := []client.Object{pod}
	for i := range 11 {
		theirs = append(theirs, service80(o.Name, fmt.Sprintf("orders-%02d", i)))
	}
	for _, its := range theirs {
		put(t, cluster.Admin, its)
	}
	remove(t, o)
	m := orgIs(t, o, "NamespaceReady", "False", "NamespaceInUse")
	if !strings.Contains(m, "Pod api, Service orders-00") || !strings.Contains(m, "orders-08, and 2 more") {
		t.Errorf("it says %q", m)
	}
	if !hasPlace(p, o) || !p.ate.has(marked(o)) || signInOf(t, o.Name) == nil || !namespaceOf(t, o.Name).DeletionTimestamp.IsZero() {
		t.Error("something of it is gone")
	}
	for _, its := range theirs {
		if err := cluster.Admin.Delete(t.Context(), its, client.GracePeriodSeconds(0)); err != nil {
			t.Fatal(err)
		}
	}
	lookAgain(t, o)
	testcluster.Eventually(t, func() error { return nothingOf(t, p, o) })
}

// A gateway that still has the Org holds its deletion, and with it the users that the rights were for.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedOrgStaysUntilNoGatewayHasIt(t *testing.T) {
	loops.QuickGateways(t, 0)
	loops.QuickAgents(t)
	gatewayPlatform(t)
	emptied(t)
	p, g := newProducts(), newGate()
	p.ate.share = 300 * time.Millisecond
	cluster.Start(t, orgPair(p, g, nil), orgLoops...)
	f := newFirm(t, "gone-lag", p, g)
	g.set(func(g *gate) { g.lag = true })
	for _, its := range []client.Object{f.agent, f.tool, f.policy, f.org} {
		remove(t, its)
		if its != f.org && its != f.policy {
			goes(t, its)
		}
	}
	if err := letGo(f.policy); err != nil { // it would wait for the gateway too, and then the Org for it
		t.Fatal(err)
	}
	goes(t, f.policy)
	lookAgain(t, f.org)
	testcluster.Eventually(t, func() error {
		if m := orgIs(t, f.org, "NamespaceReady", "Unknown", "Deleting"); !strings.Contains(m, "provider gw") {
			return fmt.Errorf("it says %q", m)
		}
		return nil
	})
	looksAgain(t, g, 5)
	if !hasPlace(p, f.org) || !p.ate.has(marked(f.org)) {
		t.Error("something of it is gone, and the copies still have its rights")
	}
	g.set(func(g *gate) {
		g.lag, g.has = false, map[string]string{"models": g.sent["models"], "tools": g.sent["tools"]}
	})
	testcluster.Eventually(t, func() error { return nothingOf(t, p, f.org) })
}

// While a provider is down, the Org stays and names it. The users go last, so they stay too.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedOrgWhoseProviderIsDown(t *testing.T) {
	for what, c := range map[string]struct {
		down  func(products, bool)
		names string
		space bool // is it still there?
	}{
		"boxes": {func(p products, is bool) { p.ate.set(func() { p.ate.down = is }) }, "provider substrate", true},
		"login": {func(p products, is bool) { p.login.set(func() { p.login.down = is }) }, "provider login", false},
	} {
		t.Run(what, func(t *testing.T) {
			loops.QuickGateways(t, 0)
			orgPlatform(t, nil)
			emptied(t)
			p := newProducts()
			cluster.Start(t, p.drivers(nil), loops.Org)
			o := newOrg(t, "gone-down-"+what, "customer")
			orgReady(t, o)
			c.down(p, true)
			remove(t, o)
			if m := orgIs(t, o, "NamespaceReady", "False", "DeletionBlocked"); !strings.Contains(m, c.names) {
				t.Errorf("it says %q", m)
			}
			if p.ate.has(marked(o)) != c.space || !hasPlace(p, o) || !namespaceOf(t, o.Name).DeletionTimestamp.IsZero() {
				t.Errorf("its space is there: %v, its place: %v", p.ate.has(marked(o)), hasPlace(p, o))
			}
			c.down(p, false)
			testcluster.Eventually(t, func() error { return nothingOf(t, p, o) })
		})
	}
}

// What has another mark, or none, stays as it is and doesn't hold the Org.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestADeletedOrgAndWhatIsNotIts(t *testing.T) {
	loops.QuickGateways(t, 0)
	orgPlatform(t, nil)
	emptied(t)
	p := newProducts()
	p.login.put("gone-marks", place{"another", []string{"theirs"}})
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "gone-marks"}}
	put(t, cluster.Admin, ns)
	put(t, cluster.Admin, service80(ns.Name, "theirs"))
	var records []*corev1.ConfigMap
	for name, in := range map[string]string{"signin-gone-marks": testcluster.Namespace, "policy-gone-marks": testcluster.Namespace, "routes-gone-marks": "loopstrata-broker"} {
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: in, Labels: map[string]string{engine.OwnerLabel: "another"}}, Data: map[string]string{"record": "{}"}}
		put(t, cluster.Admin, cm)
		records = append(records, cm)
	}
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := newOrg(t, "gone-marks", "customer")
	orgIs(t, o, "NamespaceReady", "False", "NotOurs")
	remove(t, o)
	goes(t, o)
	if is := p.login.get(o.Name); is.mark != "another" || !slices.Equal(is.roles, []string{"theirs"}) {
		t.Errorf("another's place is %+v", is)
	}
	if now := namespaceOf(t, o.Name); now.ResourceVersion != ns.ResourceVersion {
		t.Error("another's namespace was changed or deleted")
	}
	for _, cm := range records {
		unchanged(t, cm)
	}
}

// An Org that never got a place doesn't wait for a provider that isn't there. One that has a place does.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletedOrgWithoutAPlatform(t *testing.T) {
	loops.QuickGateways(t, 0)
	emptied(t)
	p := newProducts()
	var had *v1alpha1.Org
	t.Run("with a Platform", func(t *testing.T) {
		orgPlatform(t, nil)
		cluster.Start(t, p.drivers(nil), loops.Org)
		had = &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "gone-had"}, Spec: v1alpha1.OrgSpec{Roles: []string{"customer"}}}
		if err := cluster.Git.Create(t.Context(), had); err != nil {
			t.Fatal(err)
		}
		orgReady(t, had)
	})
	t.Cleanup(func() {
		if err := client.IgnoreNotFound(letGo(had)); err != nil {
			t.Error(err)
		}
	})
	nowhere := newOrg(t, "gone-nowhere", "customer")
	cluster.Start(t, p.drivers(nil), loops.Org)
	orgIs(t, nowhere, "IdentityReady", "Unknown", "Waiting")
	remove(t, nowhere)
	goes(t, nowhere)
	remove(t, had)
	orgIs(t, had, "NamespaceReady", "False", "DeletionBlocked")
	if !hasPlace(p, had) {
		t.Error("its place is gone")
	}
}

// The controller is killed after each write of a deletion. The next one ends it, and nothing is left: also no sandbox that an Agent left.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestAnOrgsDeletionCanBeKilledAnywhere(t *testing.T) {
	loops.QuickGateways(t, 0)
	emptied(t)
	run := func(name string, writes int) (killed bool) {
		t.Run(name, func(t *testing.T) {
			orgPlatform(t, nil)
			p := newProducts()
			p.ate.share = 300 * time.Millisecond
			o := newOrg(t, "gone-killed-"+name, "customer")
			t.Run("before", func(t *testing.T) {
				cluster.Start(t, p.drivers(nil), loops.Org)
				orgReady(t, o)
			})
			left := marked(o) + "/helper--v1-abcdef"
			p.ate.set(func() {
				p.ate.templates[left] = drivers.Template{Name: "helper--v1-abcdef"}
				p.ate.boxes[left] = &box{Sandbox: drivers.Sandbox{Name: "helper--v1-abcdef", Template: "helper--v1-abcdef", State: drivers.Running}}
			})
			for in, n := range map[string]string{testcluster.Namespace: "policy-", "loopstrata-broker": "routes-"} {
				put(t, cluster.Admin, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: n + o.Name, Namespace: in, Labels: map[string]string{engine.OwnerLabel: string(o.UID)}}, Data: map[string]string{"record": "{}"}})
			}
			remove(t, o)
			end := func() error { return nothingOf(t, p, o) }
			f := newFuse(writes)
			t.Run("first", func(t *testing.T) {
				via(f.through).Start(t, p.drivers(f), loops.Org)
				testcluster.Eventually(t, func() error {
					if killed = f.isBurnt(); killed {
						return nil
					}
					return end()
				})
			})
			if killed {
				t.Run("next", func(t *testing.T) {
					cluster.Start(t, p.drivers(nil), loops.Org)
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
	// The sandbox, the template, the space, the list, signin-, the place, the namespace, policy-, routes-, the finalizer.
	if n-1 < 10 {
		t.Error("that's fewer than 10, so it left some out")
	}
}
