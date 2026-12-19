package loops

import (
	"sync/atomic"
	"testing"
	"time"
)

// QuickGateways makes the gateways' loop look often, and wait `batch` for changes to share a deploy, until the test ends. Call it before the
// test starts a controller, so that the controller stops first. It gives what moves the loop's clock forward, as if that time had passed.
func QuickGateways(t testing.TB, batch time.Duration) (forward func(time.Duration)) {
	t.Helper()
	var shift atomic.Int64
	was := []time.Duration{batchWindow, idleLooks, deployLooks, retryFirst, retryLast, soonAgain}
	wasNow := now
	now = func() time.Time { return time.Now().Add(time.Duration(shift.Load())) }
	batchWindow, idleLooks, deployLooks, retryFirst, retryLast, soonAgain = batch, 300*time.Millisecond, 100*time.Millisecond, 200*time.Millisecond, time.Second, 50*time.Millisecond
	t.Cleanup(func() {
		now = wasNow
		batchWindow, idleLooks, deployLooks, retryFirst, retryLast, soonAgain = was[0], was[1], was[2], was[3], was[4], was[5]
	})
	return func(d time.Duration) { shift.Add(int64(d)) }
}

// SlowRetries makes the waits before a try again start at `first`, until the test ends. Call it after QuickGateways, so that a test can
// move the clock past each wait, and see that the next one is twice as long.
func SlowRetries(t testing.TB, first, last time.Duration) {
	t.Helper()
	was := []time.Duration{retryFirst, retryLast}
	retryFirst, retryLast = first, last
	t.Cleanup(func() { retryFirst, retryLast = was[0], was[1] })
}
