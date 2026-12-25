package loops_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/status"
	"loopstrata.org/controller/testcluster"
)

// cutsOff cuts copy two of the gateway off, with what it has now. Copy one still gets each deploy.
func cutsOff(g *gate) { g.set(func(g *gate) { g.cut = g.has["tools"] }) }

// One copy is cut off, so a deploy can't become live. A right that's taken away then doesn't wait for that deploy: the healthy copy loses it.
func TestARemovalReplacesAnOpenDeploy(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	a, b := newWorld(t, "gw-open-a"), newWorld(t, "gw-open-b")
	all := map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}}
	a.grant(t, all)
	b.grant(t, all)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	liveIs(t, g, map[string][]string{"gw-open-a": {"helper:orders.get_order,orders.issue_refund"}, "gw-open-b": {"helper:orders.get_order,orders.issue_refund"}})
	gatewaysAre(t, "True", "GatewaysDeployed")

	cutsOff(g)
	a.grant(t, map[string][]string{"helper": {"orders.get_order"}})
	liveIs(t, g, map[string][]string{"gw-open-a": {"helper:orders.get_order"}, "gw-open-b": {"helper:orders.get_order,orders.issue_refund"}})
	b.grant(t, map[string][]string{"helper": {"orders.get_order"}})
	liveIs(t, g, map[string][]string{"gw-open-a": {"helper:orders.get_order"}, "gw-open-b": {"helper:orders.get_order"}})
	gatewaysAre(t, "Unknown", "Deploying")

	// The records say that a copy can still have the first deploy, which gave b the refund. a lost nothing by the second.
	marks := func() []any {
		gw, _ := recordOf(t, "live--gw")
		ra, _ := recordOf(t, "live-gw-open-a--gw")
		rb, _ := recordOf(t, "live-gw-open-b--gw")
		return []any{field(gw, "parts", "tools", "replaced"), field(ra, "parts", "tools", "replaced"), field(rb, "parts", "tools", "replaced")}
	}
	if got := marks(); !slices.Equal(got, []any{true, nil, true}) {
		t.Errorf("replaced, in the records of the gateway, a and b: %v", got)
	}
	g.set(func(g *gate) { g.cut = "" })
	gatewaysAre(t, "True", "GatewaysDeployed")
	if got := marks(); !slices.Equal(got, []any{nil, nil, nil}) {
		t.Errorf("each copy has the last deploy, and replaced is %v", got)
	}
}

// The loop sees the change at once, and doesn't wait for others.
func TestARemovalDoesNotWaitForTheBatch(t *testing.T) {
	forward := loops.QuickGateways(t, time.Hour)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-at-once")
	w.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	gatewaysAre(t, "Unknown", "Deploying")
	forward(time.Hour)
	liveIs(t, g, map[string][]string{"gw-at-once": {"helper:orders.get_order,orders.issue_refund"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	w.grant(t, map[string][]string{"helper": {"orders.get_order"}})
	liveIs(t, g, map[string][]string{"gw-at-once": {"helper:orders.get_order"}})
}

// A policy goes back to the one that's live, while a deploy of another is open. The healthy copy has more than the policy gives, so the policy
// isn't Published until each copy has lost that.
func TestAPolicyThatGoesBackIsNotPublishedTooEarly(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := policyWorld(t, "ap-back", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	p := newPolicy(t, w, granting(getOnly))
	isPublished(t, p)

	cutsOff(g)
	changePolicy(t, p, granting(both))
	liveIs(t, g, map[string][]string{"ap-back": {"helper:orders.get_order,orders.issue_refund"}})
	becomes(t, p, "Published", "Unknown", "Deploying")
	g.set(func(g *gate) { g.lag = true }) // copy one keeps the refund
	changePolicy(t, p, granting(getOnly))
	becomes(t, p, "Enforceable", "True", "Enforceable")
	looksAgain(t, g, 5)
	becomes(t, p, "Published", "Unknown", "Deploying")
	g.set(func(g *gate) { g.lag = false })
	liveIs(t, g, map[string][]string{"ap-back": {"helper:orders.get_order"}})
	g.set(func(g *gate) { g.cut = "" })
	isPublished(t, p)
}

// Each thing that can be taken away wakes the loop, and goes at once. Nothing else would: the loop looks again only after an hour, and a change
// that adds rights waits for as long.
func TestWhatIsTakenAwayWakesTheLoop(t *testing.T) {
	const get = "orders.get_order"
	for i, c := range []struct {
		name string
		take func(t *testing.T, w, other world, p *v1alpha1.AccessPolicy)
		want []string
	}{
		{"a right in the policy", func(t *testing.T, w, _ world, p *v1alpha1.AccessPolicy) { changePolicy(t, p, granting(getOnly)) }, []string{"helper:" + get}},
		{"an Agent", func(t *testing.T, w, _ world, _ *v1alpha1.AccessPolicy) { remove(t, w.agents[0]) }, nil},
		{"an Agent's identity client", func(t *testing.T, w, _ world, _ *v1alpha1.AccessPolicy) { identityClient(t, w.agents[0], "") }, nil},
		{"a Tool", func(t *testing.T, w, _ world, _ *v1alpha1.AccessPolicy) { remove(t, w.tool) }, []string{"helper:"}},
		{"an operation that isn't found any more", func(t *testing.T, w, _ world, _ *v1alpha1.AccessPolicy) {
			toolStatus(t, w.tool, []string{"get_order"}, true)
		}, []string{"helper:" + get}},
		{"a Tool whose document is refused", func(t *testing.T, w, _ world, _ *v1alpha1.AccessPolicy) {
			toolStatus(t, w.tool, []string{"get_order", "issue_refund"}, false)
		}, []string{"helper:"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			loops.QuickGateways(t, 0)
			loops.OnlyWoken(t)
			gatewayPlatform(t)
			g := newGate()
			n := fmt.Sprintf("gw-taken-%d", i)
			w, other := policyWorld(t, n, nil), policyWorld(t, n+"-b", nil)
			cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
			p, q := newPolicy(t, w, granting(both)), newPolicy(t, other, granting(getOnly))
			isPublished(t, p)
			isPublished(t, q)
			gatewaysAre(t, "True", "GatewaysDeployed")
			c.take(t, w, other, p)
			from := time.Now()
			want := map[string][]string{n: c.want, n + "-b": {"helper:" + get}}
			liveIs(t, g, want)
			if took := time.Since(from); took > 5*time.Second {
				t.Errorf("it took %s", took)
			}
		})
	}
}

// A policy that waited for a document is accepted later, and no resource changes then. So the policy's loop wakes the gateways' loop.
func TestAPolicyThatWaitedWakesTheLoop(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	loops.OnlyWoken(t)
	gatewayPlatform(t)
	g := newGate()
	w := policyWorld(t, "gw-waited", nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.AccessPolicy, loops.Gateways)
	p := newPolicy(t, w, granting(both))
	isPublished(t, p)
	late := newTool("gw-waited", "late", "https://late.example.net/openapi.json")
	late.Spec.Operations = map[string]v1alpha1.ToolOperation{"track": {Effect: "read"}}
	put(t, cluster.Git, late)
	changePolicy(t, p, granting(map[string][]string{"helper": {"orders.get_order", "late.track"}}))
	becomes(t, p, "Enforceable", "Unknown", "Waiting")
	gatewaysAre(t, "True", "GatewaysDeployed")
	forward(61 * time.Second)
	liveIs(t, g, map[string][]string{"gw-waited": {"helper:orders.get_order"}})
}

// A Model that's gone is taken away at once. The record of the gateway names the Models that are live, since no Org's record shows that one is gone.
// A Model whose service gives no answer isn't taken away by anybody, so it goes with the next batch.
func TestAModelThatIsGoneGoesAtOnce(t *testing.T) {
	forward := loops.QuickGateways(t, time.Hour)
	m := modelPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-model-gone")
	policy(t, w.org, w.tool, w.agents, map[string]any{"agents": map[string]any{"helper": map[string]any{"models": []string{m.Name}}}}, nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	gatewaysAre(t, "Unknown", "Deploying")
	forward(time.Hour)
	gatewaysAre(t, "True", "GatewaysDeployed")
	models := func() (names []string) {
		g.mu.Lock()
		defer g.mu.Unlock()
		for _, m := range g.rendered[g.has["models"]].Models {
			names = append(names, m.Name)
		}
		return names
	}
	if got := models(); !slices.Equal(got, []string{m.Name}) {
		t.Fatalf("the gateway has the Models %v", got)
	}
	gw, _ := recordOf(t, "live--gw")
	if has, _ := field(gw, "parts", "models", "live", "models").(map[string]any); len(has) != 1 || has[m.Name] == nil {
		t.Errorf("the gateway's record doesn't name the Model: %v", gw)
	}

	available(t, m, false)
	gatewaysSay(t, "Unknown", "Deploying", "a change waits for others")
	if got := models(); len(got) != 1 {
		t.Errorf("a Model whose service doesn't answer was taken away at once")
	}
	available(t, m, true)
	gatewaysAre(t, "True", "GatewaysDeployed")

	remove(t, m)
	eventually(t, func() bool { return len(models()) == 0 }, "the gateway still has the Model")
}

// The same for a Tool: no answer of its document takes nothing away at once, and a refused document does (TestWhatIsTakenAwayWakesTheLoop).
func TestAToolThatDoesNotAnswerWaitsForTheBatch(t *testing.T) {
	forward := loops.QuickGateways(t, time.Hour)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-no-answer")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	gatewaysAre(t, "Unknown", "Deploying")
	forward(time.Hour)
	liveIs(t, g, map[string][]string{"gw-no-answer": {"helper:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")

	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.tool), w.tool); err != nil {
		t.Fatal(err)
	}
	for i := range w.tool.Status.Conditions {
		if c := &w.tool.Status.Conditions[i]; c.Type == "OperationsFound" {
			c.Status, c.Reason = status.Unknown, "NoAnswer"
		}
	}
	writeStatus(t, w.tool)
	gatewaysSay(t, "Unknown", "Deploying", "a change waits for others")
	liveIs(t, g, map[string][]string{"gw-no-answer": {"helper:orders.get_order"}})
	forward(time.Hour)
	liveIs(t, g, map[string][]string{"gw-no-answer": {"helper:"}})
}

// One Org changes its policy without end, and each change takes a right away. Another Org's change still goes live, and is seen to be.
func TestAnOrgThatNeverStopsHoldsBackNoOther(t *testing.T) {
	loops.QuickGateways(t, time.Second)
	loops.RemovalGap(t, time.Second)
	gatewayPlatform(t)
	g := newGate()
	busy, other := newWorld(t, "gw-busy-a"), newWorld(t, "gw-busy-b")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	gatewaysAre(t, "True", "GatewaysDeployed")
	n, from := g.deployed("tools"), time.Now()

	i := 0
	next := func() {
		i++
		busy.grant(t, map[string][]string{[]string{"helper", "rogue"}[i%2]: {"orders.get_order"}})
	}
	next()
	other.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	eventually(t, func() bool {
		next()
		r, _ := recordOf(t, "live-gw-busy-b--gw")
		agents, _ := field(r, "parts", "tools", "live", "rules", "agents").([]any)
		ops, _ := field(agents[0], "operations").([]any)
		return len(ops) == 2
	}, "the other Org's change isn't live in its record")
	if d, most := g.deployed("tools")-n, int(time.Since(from)/time.Second)+2; d > most {
		t.Errorf("%d deploys in %s, with a second between two", d, time.Since(from))
	}
}

// The copies take long to say what they have. A right that's taken away meanwhile doesn't wait for their answer.
func TestARemovalDoesNotWaitForAnAnswer(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-hangs")
	w.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	liveIs(t, g, map[string][]string{"gw-hangs": {"helper:orders.get_order,orders.issue_refund"}})
	gatewaysAre(t, "True", "GatewaysDeployed")

	g.set(func(g *gate) { g.hangs = 8 * time.Second })
	time.Sleep(time.Second) // a question is under way
	n, from := g.deployed("tools"), time.Now()
	w.grant(t, map[string][]string{"helper": {"orders.get_order"}})
	deploysAre(t, g, n+1)
	if took := time.Since(from); took > 4*time.Second {
		t.Errorf("the deploy came after %s", took)
	}
	gatewaysAre(t, "Unknown", "Deploying")
	liveIs(t, g, map[string][]string{"gw-hangs": {"helper:orders.get_order"}}) // the late answer counts
	gatewaysAre(t, "True", "GatewaysDeployed")
}

func eventually(t *testing.T, ok func() bool, not string) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		if !ok() {
			return errors.New(not)
		}
		return nil
	})
}
