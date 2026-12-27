package serve

import "sync"

// limits counts for this replica only. docs/IDENTITY-BROKER.md#limits has the reasons.
type limits struct {
	perSandbox, perReplica int
	memory                 int64 // for the bodies of calls that no gateway has answered yet

	mu        sync.Mutex
	all       int
	orgs      map[string]int
	sandboxes map[string]int
	used      int64
}

func newLimits(s Settings) *limits {
	return &limits{perSandbox: s.PerSandbox, perReplica: s.PerReplica, memory: s.Memory, orgs: map[string]int{}, sandboxes: map[string]int{}}
}

// take gives a call a place, which done gives back. It's nil if there's none. An Org gets at most half of the places if there are several.
func (l *limits) take(org, sandbox string, several bool) (done func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	forOrg := l.perReplica
	if several {
		forOrg = max(1, l.perReplica/2)
	}
	if l.all >= l.perReplica || l.orgs[org] >= forOrg || l.sandboxes[sandbox] >= l.perSandbox {
		return nil
	}
	l.all++
	l.orgs[org]++
	l.sandboxes[sandbox]++
	return sync.OnceFunc(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.all--
		less(l.orgs, org)
		less(l.sandboxes, sandbox)
	})
}

func less(m map[string]int, k string) {
	if m[k]--; m[k] == 0 {
		delete(m, k)
	}
}

// hold gives memory for a body of this size, which done gives back. It is nil if there is none.
func (l *limits) hold(size int64) (done func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.used+size > l.memory {
		return nil
	}
	l.used += size
	return sync.OnceFunc(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.used -= size
	})
}
