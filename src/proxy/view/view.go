// Package view is what agent-proxy knows of the cluster: Orgs, Agents, Holds, and the records signin-<org> and policy-<org>. It also knows how
// old that is. docs/AGENT-PROXY.md#its-view-of-the-cluster has the design.
//
// A watch can be silent because nothing changed, or because it's broken. So the view asks for lists too, and counts its age from the last
// round of lists that was complete. With an old view, the proxy refuses everything.
package view

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/status"
)

// documentLabel is on the controller's copies of OpenAPI documents. They're large, and the proxy doesn't need them.
const documentLabel = "loopstrata.org/document"

// times are the view's own. They aren't settings: only tests have others.
type times struct {
	every  time.Duration // a round of lists begins
	atMost time.Duration // a round takes
	tooOld time.Duration // then nothing is served
}

var usual = times{every: 10 * time.Second, atMost: 5 * time.Second, tooOld: 30 * time.Second}

// View is safe for use by several goroutines. Make it with New, and Run it.
type View struct {
	times
	log       *slog.Logger
	namespace string // the controller's, where the records are

	// mu guards the tables and when the round began. Requests share it for their last look, and a change waits for them.
	mu          sync.RWMutex
	began       time.Time // when the last complete round of lists began
	beganOnWall time.Time // the same, by the clock on the wall
	listing     bool      // a round of lists is under way
	orgs        *watched[v1alpha1.Org]
	agents      *watched[v1alpha1.Agent]
	holds       *watched[v1alpha1.Hold]
	records     *watched[record]
}

// New is a view of the cluster that config reaches. The records are in the controller's namespace. The view is too old until Run has
// completed a round.
func New(config *rest.Config, namespace string, log *slog.Logger) (*View, error) {
	config = rest.CopyConfig(config)
	config.QPS = -1 // client-go would slow down a round after many changes, and the view would get old. The rounds are the limit
	full, err := dynamic.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	names, err := metadata.NewForConfig(config)
	if err != nil {
		return nil, err
	}
	v := &View{times: usual, log: log, namespace: namespace}
	ours := func(plural string) schema.GroupVersionResource { return v1alpha1.GroupVersion.WithResource(plural) }
	v.orgs = &watched[v1alpha1.Org]{view: v, kind: "Orgs", full: full.Resource(ours("orgs")), names: names.Resource(ours("orgs")),
		read: readAs[v1alpha1.Org], listed: make(chan struct{})}
	v.agents = &watched[v1alpha1.Agent]{view: v, kind: "Agents", full: full.Resource(ours("agents")), names: names.Resource(ours("agents")),
		read: readAs[v1alpha1.Agent], listed: make(chan struct{})}
	v.holds = &watched[v1alpha1.Hold]{view: v, kind: "Holds", full: full.Resource(ours("holds")),
		whole: true, read: readHold, changed: v.logHold, listed: make(chan struct{})}
	configMaps := corev1.SchemeGroupVersion.WithResource("configmaps")
	v.records = &watched[record]{view: v, kind: "records", full: full.Resource(configMaps).Namespace(namespace), names: names.Resource(configMaps).Namespace(namespace),
		labels: "!" + documentLabel, wants: isRecord, listed: make(chan struct{}),
		read: func(u *unstructured.Unstructured) *record {
			cm := readAs[corev1.ConfigMap](u)
			if cm == nil {
				return nil
			}
			return readRecord(cm)
		}}
	return v, nil
}

// readHold reads a Hold. One that nobody can read stops its whole Org: somebody wanted to stop something.
func readHold(u *unstructured.Unstructured) *v1alpha1.Hold {
	if h := readAs[v1alpha1.Hold](u); h != nil {
		return h
	}
	all := true
	return &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Name: u.GetName(), Namespace: u.GetNamespace(), UID: u.GetUID()},
		Spec: v1alpha1.HoldSpec{Org: &all, Reason: "agent-proxy can't read this Hold, so it stops the whole Org."}}
}

// Run keeps the view up to date until the context ends.
func (v *View) Run(ctx context.Context) {
	var all sync.WaitGroup
	defer all.Wait()
	all.Go(func() { v.orgs.follow(ctx) })
	all.Go(func() { v.agents.follow(ctx) })
	all.Go(func() { v.holds.follow(ctx) })
	all.Go(func() { v.records.follow(ctx) })

	tick := time.NewTicker(v.every)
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
	ctx, cancel := context.WithTimeout(ctx, v.atMost)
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
	lists := []func(context.Context) error{v.orgs.round, v.agents.round, v.holds.round, v.records.round}
	wrong := make([]error, len(lists))
	var all sync.WaitGroup
	for i, list := range lists {
		all.Go(func() { wrong[i] = list(ctx) })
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

// Age is the time since the last complete round of lists began. It's as long as can be if there was none.
func (v *View) Age() time.Duration {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.age()
}

// Old says whether the view is too old to serve. Then the proxy isn't ready.
func (v *View) Old() bool { return v.Age() > v.tooOld }

// StaysOld says whether the view is too old, and gets fresh only by lists that begin after this call. So whatever exists now is seen before
// anything is served again. While a round is under way it's false: its lists could be from before now.
func (v *View) StaysOld() bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.age() > v.tooOld && !v.listing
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

// Look runs f with the view, which doesn't change until f returns. So f must be short. While the view is too old, it returns ErrOld, and f
// doesn't run. What f gets from the view may be kept, and never changed.
//
// Don't call Look or Age in f: with a change waiting for f, they would wait for each other.
func (v *View) Look(f func(Now) error) error {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.age() > v.tooOld {
		return ErrOld
	}
	return f(Now{v})
}

// Now is the view in a Look. An Org's namespace has the Org's name.
type Now struct{ v *View }

// Org is nil if there's none.
func (n Now) Org(name string) *v1alpha1.Org {
	return n.v.orgs.table.get(types.NamespacedName{Name: name})
}

// Orgs is how many there are.
func (n Now) Orgs() (count int) {
	for _, e := range n.v.orgs.table.entries {
		if e.object != nil {
			count++
		}
	}
	return count
}

// Agent is nil if there's none.
func (n Now) Agent(org, name string) *v1alpha1.Agent {
	return n.v.agents.table.get(types.NamespacedName{Namespace: org, Name: name})
}

// Agents is every Agent, in no order.
func (n Now) Agents() iter.Seq[*v1alpha1.Agent] {
	return func(yield func(*v1alpha1.Agent) bool) {
		for _, e := range n.v.agents.table.entries {
			if e.object != nil && !yield(e.object) {
				return
			}
		}
	}
}

// Holds is every Hold, in no order.
func (n Now) Holds() iter.Seq[*v1alpha1.Hold] {
	return func(yield func(*v1alpha1.Hold) bool) {
		for _, e := range n.v.holds.table.entries {
			if e.object != nil && !yield(e.object) {
				return
			}
		}
	}
}

// Stops says whether the Hold stops this agent. One on a Loop stops no agent.
func Stops(h *v1alpha1.Hold, org, agent string) bool {
	return h.Namespace == org && (h.Spec.Agent == agent || h.Spec.Org != nil && *h.Spec.Org)
}

// SignIn is how to check a token for the Org. It's nil if there's no good record: none, one of another Org's uid, or an unknown format.
func (n Now) SignIn(org string) *SignIn {
	if r, o := n.record(signInPrefix+org), n.Org(org); r != nil && r.signIn != nil && o != nil && r.signIn.OrgUID == o.UID {
		return r.signIn
	}
	return nil
}

// Policy is the Org's policy in force. It's nil if there's no good record, as for SignIn.
func (n Now) Policy(org string) *Policy {
	if r, o := n.record(policyPrefix+org), n.Org(org); r != nil && r.policy != nil && o != nil && r.policy.OrgUID == o.UID {
		return r.policy
	}
	return nil
}

// SignIns is every Org's good record. An old view has ErrOld.
func (v *View) SignIns() (out []*SignIn, err error) {
	err = v.Look(func(n Now) error {
		for key := range n.v.orgs.table.entries {
			if s := n.SignIn(key.Name); s != nil {
				out = append(out, s)
			}
		}
		return nil
	})
	return out, err
}

func (n Now) record(name string) *record {
	return n.v.records.table.get(types.NamespacedName{Namespace: n.v.namespace, Name: name})
}

// Refusal is why a request doesn't reach an agent.
type Refusal struct {
	Answer string         // one of the names below. docs/AGENT-PROXY.md#what-it-answers-when-it-refuses
	Hold   *v1alpha1.Hold // for Held
}

const (
	Held        = "Held"
	NotReady    = "NotReady"
	NotGranted  = "NotGranted"
	RoleMissing = "RoleMissing"
)

// Denied says why a user with these roles may not use the agent: NotReady, NotGranted or RoleMissing. It's nil if the user may. The policy in
// force decides, and only for the Agent that it was accepted for: one that was made again under the same name gets nobody in.
func (n Now) Denied(org, agent string, roles []string) *Refusal {
	p, o, a := n.Policy(org), n.Org(org), n.Agent(org, agent)
	if p == nil {
		return &Refusal{Answer: NotReady}
	}
	grant, named := p.Spec.Agents[agent]
	if !named || a == nil || a.UID == "" || p.Agents[agent] != a.UID {
		return &Refusal{Answer: NotGranted}
	}
	may := grant.Roles
	if may == nil {
		may = o.Spec.Roles // the policy leaves it open, so each role of the Org will do
	}
	if !slices.ContainsFunc(roles, func(r string) bool { return slices.Contains(may, r) }) {
		return &Refusal{Answer: RoleMissing}
	}
	return nil
}

// Stopped says why the agent gets no request now. It's nil if nothing stops it: no Hold on it or its Org, no deletion of one of them, and an
// Org that's AuditReady.
func (n Now) Stopped(org, agent string) *Refusal {
	if h := n.heldBy(org, agent); h != nil {
		return &Refusal{Held, h}
	}
	o, a := n.Org(org), n.Agent(org, agent)
	if o == nil || a == nil || o.DeletionTimestamp != nil || a.DeletionTimestamp != nil {
		return &Refusal{Answer: NotReady}
	}
	if !slices.ContainsFunc(o.Status.Conditions, func(c status.Condition) bool { return c.Type == "AuditReady" && c.Status == "True" }) {
		return &Refusal{Answer: NotReady}
	}
	return nil
}

// heldBy is a Hold that stops the agent: the first by name, so that the answer stays the same. One that's past its `until`, or being deleted,
// stops until it's gone.
func (n Now) heldBy(org, agent string) *v1alpha1.Hold {
	var by *v1alpha1.Hold
	for h := range n.Holds() {
		if Stops(h, org, agent) && (by == nil || h.Name < by.Name) {
			by = h
		}
	}
	return by
}

// logHold logs a Hold that begins or ends. Who created it and why stay out of the log.
func (v *View) logHold(key types.NamespacedName, was, is *v1alpha1.Hold) {
	switch {
	case was == nil && is != nil:
		v.log.Info("a Hold applies", "org", key.Namespace, "hold", key.Name, "uid", is.UID)
	case was != nil && is == nil:
		v.log.Info("a Hold is gone", "org", key.Namespace, "hold", key.Name, "uid", was.UID)
	}
}
