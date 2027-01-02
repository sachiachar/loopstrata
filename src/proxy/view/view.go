// Package view is what agent-proxy knows of the cluster: Orgs, Agents, Holds, and the records signin-<org> and policy-<org>. It also knows how
// old that is. docs/AGENT-PROXY.md#its-view-of-the-cluster has the design.
//
// A watch can be silent because nothing changed, or because it's broken. So the view asks for lists too, and counts its age from the last
// round of lists that was complete. With an old view, the proxy refuses everything.
package view

import (
	"iter"
	"log/slog"
	"slices"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/follow"
	"loopstrata.org/controller/status"
)

// documentLabel is on the controller's copies of OpenAPI documents. They're large, and the proxy doesn't need them.
const documentLabel = "loopstrata.org/document"

// View is safe for use by several goroutines. Make it with New, and Run it.
type View struct {
	*follow.View
	log       *slog.Logger
	namespace string // the controller's, where the records are
	orgs      *follow.Objects[v1alpha1.Org]
	agents    *follow.Objects[v1alpha1.Agent]
	holds     *follow.Objects[v1alpha1.Hold]
	records   *follow.Objects[record]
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
	v := &View{View: follow.New(log), log: log, namespace: namespace}
	ours := func(plural string) schema.GroupVersionResource { return v1alpha1.GroupVersion.WithResource(plural) }
	v.orgs = follow.Add(v.View, follow.Kind[v1alpha1.Org]{Name: "Orgs", Full: full.Resource(ours("orgs")), Names: names.Resource(ours("orgs")), Read: follow.ReadAs[v1alpha1.Org]})
	v.agents = follow.Add(v.View, follow.Kind[v1alpha1.Agent]{Name: "Agents", Full: full.Resource(ours("agents")), Names: names.Resource(ours("agents")), Read: follow.ReadAs[v1alpha1.Agent]})
	v.holds = follow.Add(v.View, follow.Kind[v1alpha1.Hold]{Name: "Holds", Full: full.Resource(ours("holds")), Whole: true, Read: readHold, Changed: v.logHold})
	configMaps := corev1.SchemeGroupVersion.WithResource("configmaps")
	v.records = follow.Add(v.View, follow.Kind[record]{Name: "records", Full: full.Resource(configMaps).Namespace(namespace), Names: names.Resource(configMaps).Namespace(namespace),
		Labels: "!" + documentLabel, Wants: isRecord,
		Read: func(u *unstructured.Unstructured) *record {
			cm := follow.ReadAs[corev1.ConfigMap](u)
			if cm == nil {
				return nil
			}
			return readRecord(cm)
		}})
	return v, nil
}

// readHold reads a Hold. One that nobody can read stops its whole Org: somebody wanted to stop something.
func readHold(u *unstructured.Unstructured) *v1alpha1.Hold {
	if h := follow.ReadAs[v1alpha1.Hold](u); h != nil {
		return h
	}
	all := true
	return &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Name: u.GetName(), Namespace: u.GetNamespace(), UID: u.GetUID()},
		Spec: v1alpha1.HoldSpec{Org: &all, Reason: "agent-proxy can't read this Hold, so it stops the whole Org."}}
}

// ErrOld is the answer of Look while the view is too old.
var ErrOld = follow.ErrOld

// Look runs f with the view, as follow.View's Look does.
func (v *View) Look(f func(Now) error) error { return v.View.Look(func() error { return f(Now{v}) }) }

// Now is the view in a Look. An Org's namespace has the Org's name.
type Now struct{ v *View }

// Org is nil if there's none.
func (n Now) Org(name string) *v1alpha1.Org {
	return n.v.orgs.Get("", name)
}

// Orgs is how many there are.
func (n Now) Orgs() (count int) {
	for range n.v.orgs.All() {
		count++
	}
	return count
}

// Agent is nil if there's none.
func (n Now) Agent(org, name string) *v1alpha1.Agent {
	return n.v.agents.Get(org, name)
}

// Agents is every Agent, in no order.
func (n Now) Agents() iter.Seq[*v1alpha1.Agent] {
	return func(yield func(*v1alpha1.Agent) bool) {
		for _, o := range n.v.agents.All() {
			if !yield(o) {
				return
			}
		}
	}
}

// Holds is every Hold, in no order.
func (n Now) Holds() iter.Seq[*v1alpha1.Hold] {
	return func(yield func(*v1alpha1.Hold) bool) {
		for _, o := range n.v.holds.All() {
			if !yield(o) {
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
		for key := range n.v.orgs.All() {
			if s := n.SignIn(key.Name); s != nil {
				out = append(out, s)
			}
		}
		return nil
	})
	return out, err
}

func (n Now) record(name string) *record {
	return n.v.records.Get(n.v.namespace, name)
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
// Org that's AuditReady if it has an audit. Without an audit, that condition says nothing about the Org: the controller checks nothing for it. And
// it's Unknown while a condition before it isn't True. So a trace store that's down would stop the Org's agents, which don't need it (#402).
func (n Now) Stopped(org, agent string) *Refusal {
	if h := n.heldBy(org, agent); h != nil {
		return &Refusal{Held, h}
	}
	o, a := n.Org(org), n.Agent(org, agent)
	if o == nil || a == nil || o.DeletionTimestamp != nil || a.DeletionTimestamp != nil {
		return &Refusal{Answer: NotReady}
	}
	if o.Spec.Audit != nil && !slices.ContainsFunc(o.Status.Conditions, func(c status.Condition) bool { return c.Type == "AuditReady" && c.Status == "True" }) {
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
