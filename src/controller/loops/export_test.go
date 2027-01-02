package loops

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
)

// QuickGateways makes the gateways' loop look often, and wait `batch` for changes to share a deploy, until the test ends. Call it before the
// test starts a controller, so that the controller stops first. It gives what moves the loop's clock forward, as if that time had passed.
func QuickGateways(t testing.TB, batch time.Duration) (forward func(time.Duration)) {
	t.Helper()
	var shift atomic.Int64
	was := []time.Duration{batchWindow, idleLooks, deployLooks, retryFirst, retryLast, soonAgain, removalGap, quickLooks}
	wasNow := now
	now = func() time.Time { return time.Now().Add(time.Duration(shift.Load())) }
	batchWindow, idleLooks, deployLooks, retryFirst, retryLast, soonAgain = batch, 300*time.Millisecond, 100*time.Millisecond, 200*time.Millisecond, time.Second, 50*time.Millisecond
	removalGap, quickLooks = 0, 100*time.Millisecond
	t.Cleanup(func() {
		now = wasNow
		removalGap, quickLooks = was[6], was[7]
		batchWindow, idleLooks, deployLooks, retryFirst, retryLast, soonAgain = was[0], was[1], was[2], was[3], was[4], was[5]
	})
	return func(d time.Duration) { shift.Add(int64(d)) }
}

// OnlyWoken makes the loop look again only after an hour, until the test ends. So what it does sooner, something woke it for. Call it after
// QuickGateways, and before the test starts a controller.
func OnlyWoken(t testing.TB) {
	t.Helper()
	was := idleLooks
	idleLooks = time.Hour
	t.Cleanup(func() { idleLooks = was })
}

// SlowRetries makes the waits before a try again start at `first`, until the test ends. Call it after QuickGateways, so that a test can
// move the clock past each wait, and see that the next one is twice as long.
func SlowRetries(t testing.TB, first, last time.Duration) {
	t.Helper()
	was := []time.Duration{retryFirst, retryLast}
	retryFirst, retryLast = first, last
	t.Cleanup(func() { retryFirst, retryLast = was[0], was[1] })
}

// RemovalGap is the least time between two deploys, until the test ends. Call it after QuickGateways, which has none.
func RemovalGap(t testing.TB, gap time.Duration) {
	t.Helper()
	removalGap = gap
	t.Cleanup(func() { removalGap = 0 })
}

// KeepsAtMost is how many Orgs a configuration names as kept, until the test ends. Call it before the test starts a controller.
func KeepsAtMost(t testing.TB, n int) {
	t.Helper()
	was := mostKept
	mostKept = n
	t.Cleanup(func() { mostKept = was })
}

// KeyFor is keyFor.
var KeyFor = keyFor

// QuickTraces lets the Orgs' loop look sooner at an Org whose trace store isn't right.
func QuickTraces(t testing.TB) {
	t.Helper()
	was := tracesLooks
	tracesLooks = 300 * time.Millisecond
	t.Cleanup(func() { tracesLooks = was })
}

// QuickLeft makes an Org's loop look for what was left each time that it runs, and run often, until the test ends. Call it before the test starts
// a controller.
func QuickLeft(t testing.TB) {
	t.Helper()
	was := []time.Duration{leftLooks, orgLooks}
	leftLooks, orgLooks = 300*time.Millisecond, 300*time.Millisecond
	t.Cleanup(func() { leftLooks, orgLooks = was[0], was[1] })
}

// IsLeft is isLeft.
func IsLeft(template string, agents ...*v1alpha1.Agent) bool {
	by := map[string]*v1alpha1.Agent{}
	for _, a := range agents {
		by[a.Name] = a
	}
	return isLeft(template, by)
}

// LeftLooks is how far apart two searches are.
func LeftLooks() time.Duration { return leftLooks }

// QuickAgents makes the loops for Agents and for the broker's routes look often, until the test ends. Call it before the test starts a controller.
func QuickAgents(t testing.TB) {
	t.Helper()
	was := []time.Duration{agentLooks, agentIdle, routesLooks, releaseLooks, startFirst, quietFor, servesLooks}
	releaseLooks, startFirst = 100*time.Millisecond, 300*time.Millisecond
	quietFor, servesLooks = quietIs, 500*time.Millisecond
	agentLooks, agentIdle, routesLooks = 200*time.Millisecond, 500*time.Millisecond, 500*time.Millisecond
	t.Cleanup(func() {
		agentLooks, agentIdle, routesLooks, releaseLooks, startFirst, quietFor, servesLooks = was[0], was[1], was[2], was[3], was[4], was[5], was[6]
	})
}

// AgentWithoutStatus is the Agents' loop with a copy in memory that never has a status, as if it were always too old.
func AgentWithoutStatus(mgr ctrl.Manager, k *engine.Kit) error {
	a := newAgents()
	return agentsWith(func(ctx context.Context, k *engine.Kit, of *v1alpha1.Agent) (time.Duration, error) {
		of = of.DeepCopyObject().(*v1alpha1.Agent)
		of.Status = v1alpha1.AgentStatus{}
		return a.run(ctx, k, of)
	}, a.cleanUp)(mgr, k)
}

// LongestOpen is how long a sandbox that must go may stay at most, until the test ends. Call it before the test starts a controller.
func LongestOpen(t testing.TB, d time.Duration) {
	t.Helper()
	was := longestOpen
	longestOpen = d
	t.Cleanup(func() { longestOpen = was })
}

// LongestQuiet is how long nothing of an Agent starts after something was taken away. Call it before the test makes an office's agent, which
// makes that short, so it holds from the start of the controller.
func LongestQuiet(t testing.TB, d time.Duration) {
	t.Helper()
	quietIs = d
	t.Cleanup(func() { quietIs = 400 * time.Millisecond })
}

var quietIs = 400 * time.Millisecond

// EgressKey is where the value of a profile's key is in the Secret `egress`.
func EgressKey(agent, secret, key, host string) string {
	return egressKey(agent, drivers.SecretKey{Name: secret, Key: key}, host)
}
