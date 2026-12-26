// Package view is what the broker knows of the cluster: Holds, and in its own namespace each Org's routes and each agent's credential. It also
// knows how old that is, and with an old view the broker refuses every call. docs/IDENTITY-BROKER.md#its-view-of-the-cluster has the design.
package view

import (
	"encoding/json"
	"log/slog"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/metadata"
	"k8s.io/client-go/rest"

	"loopstrata.org/broker/proof"
	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/follow"
	"loopstrata.org/controller/routes"
)

// View is safe for use by several goroutines. Make it with New, and Run it.
type View struct {
	*follow.View
	log         *slog.Logger
	namespace   string
	holds       *follow.Objects[v1alpha1.Hold]
	routes      *follow.Objects[routes.Routes]
	credentials *follow.Objects[credential]
	stopped     func(org, agent string)
}

// credential is an agent's Secret.
type credential struct {
	owner types.UID
	drivers.Credential
}

// New is a view of the cluster that config reaches. namespace is the broker's own. stopped is told of each new Hold: the Org's name, and the
// agent's or "" for all. The view waits for it, so it must be short, and must not Look.
func New(config *rest.Config, namespace string, stopped func(org, agent string), log *slog.Logger) (*View, error) {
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
	v := &View{View: follow.New(log), log: log, namespace: namespace, stopped: stopped}
	v.holds = follow.Add(v.View, follow.Kind[v1alpha1.Hold]{Name: "Holds", Full: full.Resource(v1alpha1.GroupVersion.WithResource("holds")), Whole: true,
		Read: readHold, Changed: v.changed})
	configMaps, secrets := corev1.SchemeGroupVersion.WithResource("configmaps"), corev1.SchemeGroupVersion.WithResource("secrets")
	v.routes = follow.Add(v.View, follow.Kind[routes.Routes]{Name: "routes", Full: full.Resource(configMaps).Namespace(namespace), Names: names.Resource(configMaps).Namespace(namespace),
		Wants: func(name string) bool { return strings.HasPrefix(name, routes.Prefix) }, Read: v.readRoutes})
	v.credentials = follow.Add(v.View, follow.Kind[credential]{Name: "credentials", Full: full.Resource(secrets).Namespace(namespace), Names: names.Resource(secrets).Namespace(namespace),
		Wants: func(name string) bool { return strings.Contains(name, "--") }, Read: readCredential})
	return v, nil
}

// readHold reads a Hold. One that nobody can read stops its whole Org: somebody wanted to stop something.
func readHold(u *unstructured.Unstructured) *v1alpha1.Hold {
	if h := follow.ReadAs[v1alpha1.Hold](u); h != nil {
		return h
	}
	all := true
	return &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Name: u.GetName(), Namespace: u.GetNamespace(), UID: u.GetUID()}, Spec: v1alpha1.HoldSpec{Org: &all}}
}

func (v *View) readRoutes(u *unstructured.Unstructured) *routes.Routes {
	cm := follow.ReadAs[corev1.ConfigMap](u)
	if cm == nil {
		return nil
	}
	r := &routes.Routes{}
	err := json.Unmarshal([]byte(cm.Data[routes.Key]), r)
	if err == nil {
		err = r.Good()
	}
	if err != nil || cm.Name != routes.Prefix+r.Org {
		v.log.Error("an Org's routes can't be used, so its agents' calls are refused", "record", u.GetName(), "error", err)
		return nil
	}
	return r
}

func readCredential(u *unstructured.Unstructured) *credential {
	s := follow.ReadAs[corev1.Secret](u)
	if s == nil {
		return nil
	}
	return &credential{types.UID(s.Labels[routes.OwnerLabel]), drivers.NewCredential(s)}
}

// changed logs a Hold that begins or ends. Who created it and why stay out of the log.
func (v *View) changed(key types.NamespacedName, was, is *v1alpha1.Hold) {
	if is == nil {
		if was != nil {
			v.log.Info("a Hold is gone", "org", key.Namespace, "hold", key.Name)
		}
		return
	}
	if was == nil {
		v.log.Info("a Hold applies", "org", key.Namespace, "hold", key.Name)
	}
	if is.Spec.Org != nil && *is.Spec.Org {
		v.stopped(key.Namespace, "")
	} else if is.Spec.Agent != "" {
		v.stopped(key.Namespace, is.Spec.Agent)
	}
}

// Agent is the one that a sandbox belongs to, with what the broker needs to act as it.
type Agent struct {
	Name       string
	Agent      routes.Agent
	Org        *routes.Routes     // of its Org. Never change it
	Credential drivers.Credential // empty if there's none with the Agent's mark
}

// Now is the view in a Look.
type Now struct{ v *View }

// Look runs f with the view, as follow.View's Look does.
func (v *View) Look(f func(Now)) error { return v.View.Look(func() error { f(Now{v}); return nil }) }

// Find gives the agent of a sandbox. The Org is the one that has the sandbox's space. The agent is the one in the sandbox's name, before `--`.
// It's nil if there's none.
func (n Now) Find(s proof.Sandbox) *Agent {
	var org *routes.Routes
	for _, r := range n.v.routes.All() {
		if r.Space != s.Space {
			continue
		}
		if org != nil {
			return nil // two Orgs say that it's theirs, and nobody can tell which is right
		}
		org = r
	}
	name, _, made := strings.Cut(s.Name, "--")
	if org == nil || !made {
		return nil
	}
	a, there := org.Agents[name]
	if !there {
		return nil
	}
	out := &Agent{Name: name, Agent: a, Org: org}
	if c := n.v.credentials.Get(n.v.namespace, routes.SecretOf(org.Org, name)); c != nil && c.owner == a.UID {
		out.Credential = c.Credential
	}
	return out
}

// Orgs is how many have good routes.
func (n Now) Orgs() (count int) {
	for range n.v.routes.All() {
		count++
	}
	return count
}

// Held says whether a Hold stops the agent. candidate is for the Evals of a new revision: they pass a Hold on the Agent, and not one on the Org.
// A Hold that's past its `until`, or being deleted, stops until it's gone.
func (n Now) Held(org, agent string, candidate bool) bool {
	for key, h := range n.v.holds.All() {
		if key.Namespace == org && (h.Spec.Org != nil && *h.Spec.Org || h.Spec.Agent == agent && !candidate) {
			return true
		}
	}
	return false
}
