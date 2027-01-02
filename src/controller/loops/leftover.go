package loops

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/routes"
	"loopstrata.org/controller/status"
)

// leftLooks is how often an Org's places are searched for what was left. A sandbox goes only if two searches in a row found it, so this must be
// longer than engine.MostRequest: a request that began before the first has ended by the second.
var leftLooks = 10 * time.Minute

// leftovers finds what an Agent left that nobody cleans up any more: a person removed the Agent's finalizer, or its status forgot an old version.
// It remembers only what the last search found. A new controller begins again, and then things stay a little longer.
type leftovers struct {
	mu   sync.Mutex
	last map[types.UID]search // by Org
}

type search struct {
	at    time.Time
	found map[string]bool // sandboxes and templates, by name
}

func (l *leftovers) of(o types.UID) search {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last[o]
}

func (l *leftovers) set(o types.UID, s search) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last[o] = s
}

func (l *leftovers) forget(o types.UID) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.last, o)
}

// remove searches an Org's places, if it's time, and removes what was left. If it fails, the Org is as ready as before: the log has it, and the
// next search tries again.
func (l *leftovers) remove(ctx context.Context, k *engine.Kit, o *v1alpha1.Org, judged engine.Judged) {
	was := l.of(o.UID)
	if !was.at.IsZero() && now().Sub(was.at) < leftLooks {
		return
	}
	next := search{at: now(), found: was.found}
	platform := &v1alpha1.Platform{}
	err := k.Get(ctx, types.NamespacedName{Name: "default"}, platform)
	if err == nil && judged["SandboxesReady"].Status == status.True {
		var found map[string]bool
		var failed error
		if found, failed = leftBoxes(ctx, k, platform, o, was.found); found != nil {
			next.found = found
		}
		err = errors.Join(err, failed)
	}
	if judged["IdentityReady"].Status == status.True {
		err = errors.Join(err, leftAccounts(ctx, k, platform, o))
	}
	l.set(o.UID, next)
	if err != nil {
		ctrl.LoggerFrom(ctx).Info("couldn't remove all that deleted Agents left. The next search tries again", "why", err.Error())
	}
}

// agentsIn is the Org's Agents by name, as the API server has them now. Ask only after the product gave its list: what's on the list and has no
// Agent here then has none any more.
func agentsIn(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) (map[string]*v1alpha1.Agent, error) {
	all := &v1alpha1.AgentList{}
	if err := k.Live.List(ctx, all, client.InNamespace(o.Name)); err != nil {
		return nil, err
	}
	out := map[string]*v1alpha1.Agent{}
	for i := range all.Items {
		out[all.Items[i].Name] = &all.Items[i]
	}
	return out, nil
}

// isLeft says whether a template's Agent doesn't know it any more. A name that isn't one of an Agent's templates is never left: somebody else made it.
func isLeft(template string, agents map[string]*v1alpha1.Agent) bool {
	name, rest, _ := strings.Cut(template, "--v")
	digits, _, _ := strings.Cut(rest, "-")
	n := numberOf(name, template)
	if n == 0 || digits != strconv.FormatInt(n, 10) {
		return false
	}
	a := agents[name]
	if a == nil {
		return true
	}
	if !a.DeletionTimestamp.IsZero() { // its own clean-up does it
		return false
	}
	// An Agent's numbers go up, and its first is above those of an earlier Agent of its name. So what's below all that its status has is an
	// earlier Agent's, or so old that the history forgot it. What's above can be this Agent's own, if somebody put an old status back.
	first := lowestNumber(a)
	return first > 0 && n < first
}

// lowestNumber is the lowest number of a version in an Agent's status. It's 0 if it has none: a status that was lost says nothing.
func lowestNumber(a *v1alpha1.Agent) (lowest int64) {
	revs := or(a.Status.Revisions)
	all := []*int64{or(revs.Current).Number, or(revs.Candidate).Number}
	for _, h := range revs.History {
		all = append(all, h.Number)
	}
	for _, n := range all {
		if n != nil && (lowest == 0 || *n < lowest) {
			lowest = *n
		}
	}
	return lowest
}

// leftBoxes removes the sandboxes and the templates that were left, if `before` has them too. It gives what this search found, or nil if it
// couldn't search.
func leftBoxes(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, o *v1alpha1.Org, before map[string]bool) (found map[string]bool, err error) {
	provider, space := cmp.Or(platform.Spec.Use.Sandboxes, drivers.DefaultSandboxes), o.Status.Scopes["sandboxes"]
	d, p, err := sandboxes(ctx, k, platform)
	if err != nil {
		return nil, named(provider, err)
	}
	err = engine.Ask(ctx, longestStep, "remove sandboxes that were left", func(ctx context.Context) error {
		boxes, err := d.Sandboxes(ctx, p, space)
		if err != nil {
			return err
		}
		templates, err := d.Templates(ctx, p, space)
		if err != nil {
			return err
		}
		agents, err := agentsIn(ctx, k, o)
		if err != nil {
			return err
		}
		found = map[string]bool{}
		used := map[string]bool{} // templates that a sandbox still has
		var failed error
		for _, s := range boxes {
			used[s.Template] = true
			if isLeft(s.Template, agents) {
				found["sandbox "+s.Name] = true
			}
		}
		for _, s := range boxes {
			if name := "sandbox " + s.Name; found[name] && before[name] {
				failed = both(failed, d.Remove(ctx, p, space, s.Name))
			}
		}
		for _, t := range templates {
			if !isLeft(t, agents) {
				continue
			}
			found["template "+t] = true
			if before["template "+t] && !used[t] { // or the next search does it
				failed = both(failed, d.RemoveTemplate(ctx, p, space, t))
			}
		}
		return failed
	})
	return found, named(provider, err)
}

// leftAccounts removes each client whose Agent is gone, and first its Secret at the broker. An Agent that was made again under the name is another.
//
// A Secret without a client isn't found: the controller may not list the broker's Secrets.
func leftAccounts(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, o *v1alpha1.Org) error {
	provider, place := cmp.Or(or(o.Spec.Use).Identity, platform.Spec.Use.Identity), o.Status.Scopes["identity"]
	d, p, err := reach[drivers.Identity](ctx, k, platform, provider, "identity")
	if err != nil {
		return named(provider, err)
	}
	whose := drivers.Org{Name: o.Name, UID: o.UID}
	return named(provider, engine.Ask(ctx, longestStep, "remove clients that were left", func(ctx context.Context) error {
		clients, err := d.Agents(ctx, p, whose, place)
		if err != nil {
			return err
		}
		agents, err := agentsIn(ctx, k, o)
		if err != nil {
			return err
		}
		var failed error
		for _, c := range clients {
			if a := agents[c.Name]; a != nil && a.UID == c.UID {
				continue
			}
			err := removeCredential(ctx, k, &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: c.Name, Namespace: o.Name, UID: c.UID}})
			if err == nil {
				err = d.RemoveAgent(ctx, p, whose, place, c)
			}
			if _, known := errors.AsType[*drivers.Error](err); err != nil && !known {
				return err
			} else if !isNotOurs(err) {
				failed = both(failed, err)
			}
		}
		return failed
	}))
}

// removeCredential deletes the Secret with an Agent's credential. One with another mark stays.
func removeCredential(ctx context.Context, k *engine.Kit, a *v1alpha1.Agent) error {
	there, err := credentialOf(ctx, k, a)
	if isNotOurs(err) || err == nil && there == nil {
		return nil
	} else if err != nil {
		return err
	}
	if err := k.Delete(ctx, there, client.Preconditions{UID: &there.UID, ResourceVersion: &there.ResourceVersion}); client.IgnoreNotFound(err) != nil {
		return writtenAtBroker(err, "delete the Secret "+routes.SecretOf(a.Namespace, a.Name))
	}
	return nil
}
