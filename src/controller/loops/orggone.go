package loops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/routes"
)

// inAnOrg is our kinds that live in an Org's namespace.
var inAnOrg = []string{"AccessPolicy", "Agent", "Eval", "Hold", "Knowledge", "Loop", "Memory", "Tool"}

// ofTheCustomer is what holds an Org's namespace, if it isn't ours: docs/CONTROLLER.md#deleting-and-cleaning-up.
var ofTheCustomer = []string{"PersistentVolumeClaim", "Pod", "Service"}

// mostNamed is how many names a message has.
const mostNamed = 10

// orgGone removes what was made for an Org. Nobody can bring the users at the identity provider back, so all that can hold the deletion comes
// before that: our resources, the customer's own objects, the gateways and the sandboxes.
//
// The gateways' loop and agent-proxy see the deletion too, and give the Org nothing from then on. A trace store's project and the Org's keys in the
// controller's namespace stay: a person deletes these.
func orgGone(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) (string, time.Duration, error) {
	held, err := namesIn(ctx, k, o.Name, v1alpha1.GroupVersion, inAnOrg)
	if err != nil {
		return "", 0, err
	}
	if len(held) > 0 {
		return "delete what it holds first: " + few(held), deployLooks, nil
	}
	ns, err := ownNamespace(ctx, k, o)
	if err != nil {
		return "", 0, err
	}
	if ns != nil && ns.DeletionTimestamp.IsZero() {
		if err := unused(ctx, k, o); err != nil {
			return "", deployLooks, err
		}
	}

	platform := &v1alpha1.Platform{}
	if err := client.IgnoreNotFound(k.Get(ctx, types.NamespacedName{Name: "default"}, platform)); err != nil {
		return "", 0, err
	}
	given, err := gatewaysWhere(ctx, k, o, func(_ *orgRecord, _ string, p *orgPart) bool {
		return p.Live != nil || p.Deploying != nil || p.Replaced
	})
	if err != nil {
		return "", 0, err
	}
	if len(given) > 0 {
		said, blocked, err := whyGiven(ctx, k, platform, o.DeletionTimestamp.Time, "the Org's rights", given)
		if err != nil {
			return "", 0, err
		}
		if blocked {
			return "", deployLooks, &drivers.Error{Reason: "NotLive", Message: said}
		}
		return said, deployLooks, nil
	}

	whose := drivers.Org{Name: o.Name, UID: o.UID}
	if waits, err := removeSpace(ctx, k, platform, o, whose); err != nil || waits != "" {
		return waits, deployLooks, err
	}
	// The record goes first, so that nobody looks for the keys of a place that's gone.
	if err := removeSignIn(ctx, k, whose); err != nil {
		return "", 0, err
	}
	if err := removePlace(ctx, k, platform, o, whose); err != nil {
		return "", deployLooks, err
	}

	if ns != nil {
		if ns.DeletionTimestamp.IsZero() {
			if err := unused(ctx, k, o); err != nil { // it can have come since
				return "", deployLooks, err
			}
			if err := k.Delete(ctx, ns, client.Preconditions{UID: &ns.UID, ResourceVersion: &ns.ResourceVersion}); client.IgnoreNotFound(err) != nil {
				return "", 0, err
			}
			ctrl.LoggerFrom(ctx).Info("deleted the Org's namespace", "namespace", ns.Name)
		} else if now().Sub(ns.DeletionTimestamp.Time) >= notLiveAfter {
			return "", deployLooks, &drivers.Error{Reason: "NotLive", Message: fmt.Sprintf("namespace %s is still there %s after its deletion. Its own status says what holds it", ns.Name, notLiveAfter)}
		}
		return "Kubernetes empties its namespace", deployLooks, nil
	}
	return "", 0, removeRecords(ctx, k, o)
}

// namesIn is `<kind> <name>` for each object of these kinds in a namespace, as the API server has them.
func namesIn(ctx context.Context, k *engine.Kit, namespace string, of schema.GroupVersion, kinds []string) ([]string, error) {
	var out []string
	for _, kind := range kinds {
		list := &metav1.PartialObjectMetadataList{}
		list.SetGroupVersionKind(of.WithKind(kind + "List"))
		if err := k.Live.List(ctx, list, client.InNamespace(namespace)); err != nil {
			return nil, err
		}
		for _, o := range list.Items {
			out = append(out, kind+" "+o.Name)
		}
	}
	slices.Sort(out)
	return out, nil
}

func few(names []string) string {
	if n := len(names) - mostNamed; n > 0 {
		names = append(slices.Clone(names[:mostNamed]), fmt.Sprintf("and %d more", n))
	}
	return strings.Join(names, ", ")
}

// ownNamespace is the Org's namespace as it is now. It's nil if there's none, or if it's another's: that one stays.
func ownNamespace(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) (*corev1.Namespace, error) {
	ns := &corev1.Namespace{}
	if err := k.Live.Get(ctx, types.NamespacedName{Name: o.Name}, ns); apierrors.IsNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if engine.Ours(ns, o.UID, ns.Name) != nil || ns.Labels[engine.OrgLabel] != o.Name {
		return nil, nil
	}
	return ns, nil
}

// unused is nil if the customer runs and keeps nothing of its own in the Org's namespace.
func unused(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) error {
	if err := binding(ctx, k, o); err != nil { // a controller that was stopped can have made the namespace only
		return err
	}
	theirs, err := namesIn(ctx, k, o.Name, corev1.SchemeGroupVersion, ofTheCustomer)
	if apierrors.IsForbidden(err) {
		// Again: a new RoleBinding takes a moment until the API server knows it.
		return &drivers.Error{Reason: "Refused", Again: true, Message: "the API server doesn't let the controller look for the customer's own objects in namespace " + o.Name + ": install policies/controller-rights.yaml"}
	} else if err != nil {
		return err
	}
	if len(theirs) > 0 {
		return &drivers.Error{Reason: "NamespaceInUse", Message: "namespace " + o.Name + " has the customer's own objects. Nothing of the Org was deleted at its sign-in product yet. Move or delete these: " + few(theirs)}
	}
	return nil
}

// neverHad says whether an error means that there's no such provider, for an Org that has no place there. Then nothing was made.
func neverHad(scope string, err error) bool {
	e, known := errors.AsType[*drivers.Error](err)
	return scope == "" && known && slices.Contains([]string{"NotFound", "DriverNotFound", "WrongPart"}, e.Reason)
}

// removeSpace removes each sandbox and template in the Org's space, and then the space. The Org has no Agent any more, so what's there was left.
func removeSpace(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, o *v1alpha1.Org, whose drivers.Org) (waits string, err error) {
	provider, space := cmp.Or(platform.Spec.Use.Sandboxes, drivers.DefaultSandboxes), o.Status.Scopes["sandboxes"]
	d, p, err := sandboxes(ctx, k, platform)
	if neverHad(space, err) {
		return "", nil
	} else if err != nil {
		return "", named(provider, err)
	}
	if space != "" {
		var there []drivers.Sandbox
		var templates []string
		if err := engine.Ask(ctx, longestStep, "list what's in the Org's space", func(ctx context.Context) (err error) {
			if there, err = d.Sandboxes(ctx, p, space); err == nil {
				templates, err = d.Templates(ctx, p, space)
			}
			return err
		}); err != nil {
			return "", named(provider, err)
		}
		for _, s := range there {
			if err := engine.Ask(ctx, longestStep, "delete the sandbox "+s.Name, func(ctx context.Context) error { return d.Remove(ctx, p, space, s.Name) }); err != nil {
				return "", named(provider, err)
			}
		}
		if len(there) > 0 {
			return fmt.Sprintf("%d sandboxes that were left go", len(there)), nil
		}
		for _, t := range templates {
			if err := engine.Ask(ctx, longestStep, "delete the template "+t, func(ctx context.Context) error { return d.RemoveTemplate(ctx, p, space, t) }); err != nil {
				return "", named(provider, err)
			}
		}
	}
	if err := engine.Ask(ctx, longestStep, "delete the Org's space", func(ctx context.Context) error { return d.RemoveSpace(ctx, p, whose) }); err != nil && !isNotOurs(err) {
		return "", named(provider, err)
	}
	delete(o.Status.Scopes, "sandboxes")
	return "", nil
}

// removePlace deletes the Org's place at its identity provider, with its users.
func removePlace(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, o *v1alpha1.Org, whose drivers.Org) error {
	provider := cmp.Or(or(o.Spec.Use).Identity, platform.Spec.Use.Identity)
	d, p, err := reach[drivers.Identity](ctx, k, platform, provider, "identity")
	if neverHad(o.Status.Scopes["identity"], err) {
		return nil
	}
	if err == nil {
		err = engine.Ask(ctx, longestStep, "delete the Org's place", func(ctx context.Context) error { return d.RemoveOrg(ctx, p, whose) })
	}
	if isNotOurs(err) {
		ctrl.LoggerFrom(ctx).Info("the place at the identity provider isn't the Org's, so it stays", "provider", provider, "why", err.Error())
	} else if err != nil {
		return named(provider, err)
	}
	delete(o.Status.Scopes, "identity")
	return nil
}

// removeRecords deletes what the controller wrote down about the Org. One with another mark stays.
func removeRecords(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) error {
	gone := func(cm *corev1.ConfigMap) error {
		return client.IgnoreNotFound(k.Delete(ctx, cm, client.Preconditions{UID: &cm.UID, ResourceVersion: &cm.ResourceVersion}))
	}
	ours := &corev1.ConfigMapList{}
	if err := k.Live.List(ctx, ours, client.InNamespace(k.Namespace), client.MatchingLabels{engine.OwnerLabel: string(o.UID)}); err != nil {
		return err
	}
	for i := range ours.Items { // policy-<org>, and a live-… that no gateway uses
		if err := gone(&ours.Items[i]); err != nil {
			return err
		}
	}
	cm, err := routesMap(ctx, k, o)
	if isNotOurs(err) || err == nil && cm == nil {
		return nil
	} else if err != nil {
		return err
	}
	return writtenAtBroker(gone(cm), "remove the ConfigMap "+routes.Prefix+o.Name)
}
