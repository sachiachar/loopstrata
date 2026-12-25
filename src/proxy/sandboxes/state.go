package sandboxes

import (
	"cmp"
	"slices"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/proxy/view"
)

// State is what the controller asks for: docs/AGENT-PROXY.md#the-address-for-the-controller. It holds nothing of a request.
type State struct {
	Age        int64        `json:"age"` // of the view, in seconds
	RefusesAll bool         `json:"refusesAll"`
	Holds      []HoldState  `json:"holds"`
	Agents     []AgentState `json:"agents"`
}

// HoldState is a Hold that this replica refuses for. Nothing that the Hold stops is under way any more, and nothing begins.
type HoldState struct {
	Org  string    `json:"org"`
	Name string    `json:"name"`
	UID  types.UID `json:"uid"`
}

// AgentState is where an agent's new requests go. Without a template, they go nowhere.
type AgentState struct {
	Org       string         `json:"org"`
	Agent     string         `json:"agent"`
	UID       types.UID      `json:"uid"`
	Template  string         `json:"template,omitempty"`
	Sandboxes []SandboxState `json:"sandboxes"`
}

type SandboxState struct {
	Name       string `json:"name"`
	FailingFor int64  `json:"failingFor,omitempty"` // seconds, after maxFailures
}

// State is true for as long as the controller needs it: what it says of a Hold that exists now stays true while the Hold is there.
//
// With an old view, it names no Hold and no agent. It serves nobody then, and what it knows may be wrong.
func (b *Sandboxes) State() State {
	s := State{Age: int64(b.age() / time.Second), Holds: []HoldState{}, Agents: []AgentState{}}
	// First the view, then the work. In the other order, a request could begin in between.
	staysOld := b.staysOld()
	err := b.look(func(n view.Now) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		for h := range n.Holds() {
			if h.Spec.Agent == "" && (h.Spec.Org == nil || !*h.Spec.Org) {
				continue // it's on a Loop, which the proxy knows nothing of
			}
			if !b.any(func(w *work) bool { return view.Stops(h, w.org, w.agent) }) {
				s.Holds = append(s.Holds, HoldState{h.Namespace, h.Name, h.UID})
			}
		}
		for a := range n.Agents() {
			is := AgentState{Org: a.Namespace, Agent: a.Name, UID: a.UID, Sandboxes: []SandboxState{}}
			for _, t := range current(n, a.Namespace, a.Name) {
				is.Template = t.template
				one := SandboxState{Name: t.name}
				if h := b.health[t]; h != nil && h.failures >= maxFailures {
					one.FailingFor = max(1, int64(time.Since(h.since)/time.Second))
				}
				is.Sandboxes = append(is.Sandboxes, one)
			}
			s.Agents = append(s.Agents, is)
		}
		return nil
	})
	if err != nil && staysOld {
		b.mu.Lock()
		s.RefusesAll = !b.any(func(w *work) bool { return !w.sent })
		b.mu.Unlock()
	}
	slices.SortFunc(s.Holds, func(x, y HoldState) int { return cmp.Or(cmp.Compare(x.Org, y.Org), cmp.Compare(x.Name, y.Name)) })
	slices.SortFunc(s.Agents, func(x, y AgentState) int { return cmp.Or(cmp.Compare(x.Org, y.Org), cmp.Compare(x.Agent, y.Agent)) })
	return s
}

// any looks at what's under way. It's called with the lock.
func (b *Sandboxes) any(is func(*work) bool) bool {
	for w := range b.underWay {
		if is(w) {
			return true
		}
	}
	return false
}
