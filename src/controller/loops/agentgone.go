package loops

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/routes"
)

// cleanUp removes what was made for an Agent that's being deleted: its sandboxes and then their templates, and its client, the client's Secret and
// the keys of its egress profiles. The two halves don't wait for each other: if the sandboxes' provider is down, the agent still loses its account.
//
// agent-proxy, the broker's routes and the gateways' rules leave out an Agent that's being deleted by themselves.
func (g *agents) cleanUp(ctx context.Context, k *engine.Kit, a *v1alpha1.Agent) (string, time.Duration, error) {
	a.Status.Endpoint = ""
	o, platform := &v1alpha1.Org{}, &v1alpha1.Platform{}
	if err := k.Live.Get(ctx, types.NamespacedName{Name: a.Namespace}, o); apierrors.IsNotFound(err) {
		// Only the Org's status says where its places are, so nobody can find the Agent's things any more.
		ctrl.LoggerFrom(ctx).Info("the Org is gone, so what was made for the Agent isn't cleaned up")
		return "", 0, nil
	} else if err != nil {
		return "", 0, err
	}
	if err := client.IgnoreNotFound(k.Get(ctx, types.NamespacedName{Name: "default"}, platform)); err != nil {
		return "", 0, err
	}
	waits, boxes := g.removeSandboxes(ctx, k, platform, o, a)
	account := g.removeAccount(ctx, k, platform, o, a)
	// An error that isn't a driver's says that nothing was found out, so it comes first.
	for _, err := range []error{boxes, account} {
		if _, known := errors.AsType[*drivers.Error](err); err != nil && !known {
			return "", 0, err
		}
	}
	return waits, releaseLooks, both(boxes, account)
}

// both is one *Error for two, and it's tried again soon if that helps one of them.
func both(a, b error) error {
	out, _ := errors.AsType[*drivers.Error](joined([]error{a, b}))
	if out == nil {
		return nil
	}
	for _, err := range []error{a, b} {
		if e, ok := errors.AsType[*drivers.Error](err); ok && e.Again {
			out.Again = true
		}
	}
	return out
}

// removeSandboxes deletes every sandbox with a template of the Agent's name, and then those templates. An Agent's name is used once at a time, so
// what an earlier Agent of this name left goes too. Sandboxes that were deleted are looked for once more, so `waits` isn't empty then.
func (g *agents) removeSandboxes(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, o *v1alpha1.Org, a *v1alpha1.Agent) (waits string, err error) {
	r := &release{g: g, k: k, o: o, live: a, a: a, space: o.Status.Scopes["sandboxes"]}
	if r.space == "" {
		return "", nil // none was ever made
	}
	provider := cmp.Or(platform.Spec.Use.Sandboxes, drivers.DefaultSandboxes)
	if r.d, r.p, err = sandboxes(ctx, k, platform); err != nil {
		return "", named(provider, err)
	}
	var there, templates []string
	if err := engine.Ask(ctx, longestStep, "list the Agent's sandboxes", func(ctx context.Context) error {
		all, err := r.d.Sandboxes(ctx, r.p, r.space)
		if err != nil {
			return err
		}
		for _, s := range all {
			if numberOf(a.Name, s.Template) > 0 {
				there = append(there, s.Name)
			}
		}
		templates, err = r.d.Templates(ctx, r.p, r.space)
		return err
	}); err != nil {
		return "", named(provider, err)
	}
	slices.Sort(there)
	var failed error
	for _, name := range there { // the others don't wait for one that fails
		failed = both(failed, r.remove(ctx, name))
	}
	if failed != nil {
		return "", named(provider, failed)
	}
	if len(there) > 0 {
		return "these sandboxes go: " + strings.Join(there, ", "), nil
	}
	for _, t := range templates {
		if numberOf(a.Name, t) == 0 {
			continue
		}
		if err := engine.Ask(ctx, longestStep, "delete the template "+t, func(ctx context.Context) error { return r.d.RemoveTemplate(ctx, r.p, r.space, t) }); err != nil {
			return "", named(provider, err)
		}
	}
	return "", nil
}

// removeAccount deletes the Agent's client, then the Secret with its credential, and takes away the keys of its profiles. What isn't the Agent's stays.
func (g *agents) removeAccount(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, o *v1alpha1.Org, a *v1alpha1.Agent) error {
	whose := drivers.Org{Name: o.Name, UID: o.UID}
	if _, err := keepEgress(ctx, k, whose, a.Name, nil); err != nil {
		return err
	}
	if place := o.Status.Scopes["identity"]; place != "" {
		provider := cmp.Or(or(o.Spec.Use).Identity, platform.Spec.Use.Identity)
		d, p, err := reach[drivers.Identity](ctx, k, platform, provider, "identity")
		if err == nil {
			err = engine.Ask(ctx, longestStep, "delete the Agent's account", func(ctx context.Context) error {
				return d.RemoveAgent(ctx, p, whose, place, drivers.Agent{Name: a.Name, UID: a.UID})
			})
		}
		if err != nil && !isNotOurs(err) {
			return named(provider, err)
		}
	}
	there, err := credentialOf(ctx, k, a)
	if isNotOurs(err) || err == nil && there == nil {
		return nil
	} else if err != nil {
		return err
	}
	if err := k.Delete(ctx, there, client.Preconditions{UID: &there.UID, ResourceVersion: &there.ResourceVersion}); client.IgnoreNotFound(err) != nil {
		return writtenAtBroker(err, "delete the Secret "+routes.SecretOf(a.Namespace, a.Name))
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.known, a.UID)
	return nil
}

func isNotOurs(err error) bool {
	e, known := errors.AsType[*drivers.Error](err)
	return known && e.Reason == "NotOurs"
}

// named is a driver's error with the provider's name in front, if it isn't there yet.
func named(provider string, err error) error {
	e, known := errors.AsType[*drivers.Error](err)
	if !known || strings.Contains(e.Message, "provider "+provider) {
		return err
	}
	return &drivers.Error{Reason: e.Reason, Message: "provider " + provider + ": " + e.Message, Again: e.Again}
}
