package serve

import "sync"

// limits counts for this replica only. docs/IDENTITY-BROKER.md#limits has the reasons.
type limits struct {
	perSandbox, perReplica int
	memory                 int64 // for the bodies of all calls under way

	mu        sync.Mutex
	all       int
	orgs      map[string]int
	sandboxes map[string]int
	used      int64
	bodies    map[string]int64 // what each Org uses of it
}

func newLimits(s Settings) *limits {
	return &limits{perSandbox: s.PerSandbox, perReplica: s.PerReplica, memory: s.Memory, orgs: map[string]int{}, sandboxes: map[string]int{}, bodies: map[string]int64{}}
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

// hold gives memory for a body of this size, which done gives back. It's nil if there's none. An Org gets at most half if there are several: a call
// that doesn't say its length takes the most that a body may have, before anything of it comes.
func (l *limits) hold(org string, size int64, several bool) (done func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	forOrg := l.memory
	if several {
		forOrg /= 2
	}
	if l.used+size > l.memory || l.bodies[org]+size > forOrg {
		return nil
	}
	l.used += size
	l.bodies[org] += size
	return sync.OnceFunc(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.used -= size
		if l.bodies[org] -= size; l.bodies[org] == 0 {
			delete(l.bodies, org)
		}
	})
}
