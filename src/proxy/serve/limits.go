package serve

import (
	"sync"
	"time"
)

// limits counts for this replica only. docs/AGENT-PROXY.md#limits has the reasons.
type limits struct {
	perUser, perMinute, perReplica int

	mu     sync.Mutex
	all    int
	orgs   map[string]int
	users  map[caller]*usage
	sweeps time.Time // when the last one was
}

// caller is one user at one agent.
type caller struct{ org, agent, user string }

type usage struct {
	underWay int
	began    []time.Time // of the last minute, the oldest first
}

func newLimits(s Settings) *limits {
	return &limits{perUser: s.PerUser, perMinute: s.PerMinute, perReplica: s.PerReplica, orgs: map[string]int{}, users: map[caller]*usage{}}
}

// take gives a place, which done gives back. Without one, wait is when to ask again. An Org gets at most half of the places if there are
// several. A request that gets no place doesn't count, or who asks too often would never get one again.
func (l *limits) take(c caller, several bool, now time.Time) (done func(), wait time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.sweeps) > time.Minute {
		l.sweeps = now
		for k, u := range l.users {
			if u.forget(now); u.underWay == 0 && len(u.began) == 0 {
				delete(l.users, k)
			}
		}
	}
	u := l.users[c]
	if u == nil {
		u = &usage{}
	}
	u.forget(now)
	forOrg := l.perReplica
	if several {
		forOrg = max(1, l.perReplica/2)
	}
	switch {
	case len(u.began) >= l.perMinute:
		return nil, u.began[0].Add(time.Minute).Sub(now)
	case u.underWay >= l.perUser || l.all >= l.perReplica || l.orgs[c.org] >= forOrg:
		return nil, time.Second
	}
	l.users[c] = u
	u.began = append(u.began, now)
	u.underWay++
	l.orgs[c.org]++
	l.all++
	return sync.OnceFunc(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		u.underWay--
		l.all--
		if l.orgs[c.org]--; l.orgs[c.org] == 0 {
			delete(l.orgs, c.org)
		}
	}), 0
}

func (u *usage) forget(now time.Time) {
	for len(u.began) > 0 && now.Sub(u.began[0]) >= time.Minute {
		u.began = u.began[1:]
	}
}
