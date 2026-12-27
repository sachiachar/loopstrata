// Package follow keeps a view of some kinds in the cluster, and knows how old that is. agent-proxy and the identity broker use it: both refuse
// everything while their view is old, so that no Hold is missed. docs/AGENT-PROXY.md#its-view-of-the-cluster has the design.
//
// A watch can be silent because nothing changed, or because it's broken. So the view asks for lists too, and counts its age from the last
// round of lists that was complete.
package follow

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"sync"
	"time"
)

// Times are the same for each program. Only tests have others.
type Times struct {
	Every  time.Duration // a round of lists begins
	AtMost time.Duration // a round takes
	TooOld time.Duration // then nothing is served
}

var Usual = Times{Every: 10 * time.Second, AtMost: 5 * time.Second, TooOld: 30 * time.Second}

// View is safe for use by several goroutines. Make it with New, Add each kind, and Run it.
type View struct {
	Times
	log   *slog.Logger
	kinds []kind

	// mu guards the tables and when the round began. Requests share it for their last look, and a change waits for them.
	mu          sync.RWMutex
	began       time.Time // when the last complete round of lists began
	beganOnWall time.Time // the same, by the clock on the wall
	listing     bool      // a round of lists is under way
}

type kind interface {
	round(context.Context) error
	follow(context.Context)
}

// New is a view without a kind. It's too old until Run has completed a round.
func New(log *slog.Logger) *View { return &View{Times: Usual, log: log} }

// Run keeps the view up to date until the context ends.
func (v *View) Run(ctx context.Context) {
	var all sync.WaitGroup
	defer all.Wait()
	for _, k := range v.kinds {
		all.Go(func() { k.follow(ctx) })
	}

	tick := time.NewTicker(v.Every)
	defer tick.Stop()
	for old := true; ; {
		if err := v.round(ctx); err != nil && ctx.Err() == nil {
			v.log.Warn("a round of lists failed", "error", err)
		}
		if is := v.Old(); is != old && ctx.Err() == nil {
			old = is
			if old {
				v.log.Error("the view is too old: every request is refused")
			} else {
				v.log.Info("the view is up to date")
			}
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}

// round lists all kinds at the same time. It's complete when all of them are applied. When it began counts, and not when it ended: a Hold
// can be created while it runs.
func (v *View) round(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, v.AtMost)
	defer cancel()
	v.mu.Lock()
	v.listing = true
	v.mu.Unlock()
	defer func() {
		v.mu.Lock()
		v.listing = false
		v.mu.Unlock()
	}()
	began := time.Now()
	wrong := make([]error, len(v.kinds))
	var all sync.WaitGroup
	for i, k := range v.kinds {
		all.Go(func() { wrong[i] = k.round(ctx) })
	}
	all.Wait()
	if err := errors.Join(wrong...); err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.began, v.beganOnWall = began, began.Round(0)
	return nil
}

// Began is when the last complete round of lists began. It's zero if there was none.
func (v *View) Began() time.Time {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.began
}

// SetBegan is for tests, which put objects in a view that doesn't run. Both are the same time, by Go's clock and by the one on the wall.
func (v *View) SetBegan(at, onWall time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.began, v.beganOnWall = at, onWall
}

// Age is the time since the last complete round of lists began. It's as long as can be if there was none.
func (v *View) Age() time.Duration {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.age()
}

// Old says whether the view is too old to serve. Then the program isn't ready.
func (v *View) Old() bool { return v.Age() > v.TooOld }

// StaysOld says whether the view is too old, and gets fresh only by lists that begin after this call. So whatever exists now is seen before
// anything is served again. While a round is under way it's false: its lists could be from before now.
func (v *View) StaysOld() bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.age() > v.TooOld && !v.listing
}

func (v *View) age() time.Duration {
	if v.began.IsZero() {
		return math.MaxInt64
	}
	// Go's own clock can stand still while the computer sleeps, and the clock on the wall can be set back. So the longer time counts.
	now := time.Now()
	return max(now.Sub(v.began), now.Round(0).Sub(v.beganOnWall))
}

// ErrOld is the answer of Look while the view is too old.
var ErrOld = errors.New("the view of the cluster is too old")

// Look runs f while the view doesn't change. So f must be short. While the view is too old, it returns ErrOld, and f doesn't run. What f gets
// from the view may be kept, and never changed.
//
// Don't call Look or Age in f: with a change waiting for f, they would wait for each other.
func (v *View) Look(f func() error) error {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.age() > v.TooOld {
		return ErrOld
	}
	return f()
}
