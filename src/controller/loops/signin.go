package loops

import (
	"cmp"
	"context"
	"errors"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
)

// signInRecord is signin-<org>, which tells `agent-proxy` how to check a token of the Org's users. docs/AGENT-PROXY.md#what-the-controller-gives-it.
// Whoever is in it can sign in, so it goes as soon as the Org's place isn't known to be the Org's.
type signInRecord struct {
	Format int       `json:"format"`
	OrgUID types.UID `json:"orgUid"`
	drivers.SignIn
}

func signInName(org string) string { return "signin-" + org }

// takeSignInAway removes a record of another place than the Org has now, such as after a change of the identity provider. It comes before all
// other steps, so that it waits for no provider. The Org's place is in its status, so the Org must come from the API server.
//
// While the provider is the same and only gives no answer, the record stays: the Org's users go on.
func takeSignInAway(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) error {
	whose := drivers.Org{Name: o.Name, UID: o.UID}
	cm, had, err := findSignIn(ctx, k, whose)
	if e, ok := errors.AsType[*drivers.Error](err); ok && e.Reason == "NotOurs" || err == nil && cm == nil {
		return nil // putSignIn says so
	}
	if err != nil {
		return err
	}
	platform := &v1alpha1.Platform{}
	if err := k.Get(ctx, types.NamespacedName{Name: "default"}, platform); err != nil {
		return client.IgnoreNotFound(err) // without a Platform, nobody knows what the Org uses
	}
	name := cmp.Or(or(o.Spec.Use).Identity, platform.Spec.Use.Identity)
	about := platform.Spec.Providers[name]
	if d, ok := k.Drivers[about.Driver].(drivers.Identity); ok {
		var want drivers.SignIn
		err := engine.Ask(ctx, longestStep, "find out where the Org's users sign in", func(context.Context) (err error) {
			want, err = d.SignIn(drivers.Provider{Name: name, URL: about.URL, Config: about.Config}, whose, o.Status.Scopes["identity"])
			return err
		})
		if err == nil && had != nil && want.Issuer == had.Issuer && want.Keys == had.Keys && want.Org == had.Org {
			return nil // the same place. If something else in it changes, putSignIn writes it
		}
	}
	return removeSignIn(ctx, k, whose)
}

// putSignIn writes the record if something in it is wrong. A ConfigMap with another mark, or none, stays as it is.
func putSignIn(ctx context.Context, k *engine.Kit, d drivers.Identity, p drivers.Provider, o drivers.Org, place string) error {
	p.Credential = drivers.Credential{}
	how, err := d.SignIn(p, o, place)
	if err != nil {
		return err
	}
	cm, _, err := findSignIn(ctx, k, o)
	if _, known := errors.AsType[*drivers.Error](err); known {
		return err
	}
	if err == nil {
		_, err = keep(ctx, k, cm, signInName(o.Name), map[string]string{engine.OwnerLabel: string(o.UID)}, signInRecord{1, o.UID, how})
	}
	if apierrors.IsForbidden(err) {
		return made(ctx, "ConfigMap "+signInName(o.Name), err)
	} else if err != nil {
		return drivers.TryAgain("the API server didn't take the ConfigMap %s, or somebody else changed it at the same time", signInName(o.Name))
	}
	return nil
}

// findSignIn is the ConfigMap as it is now, and its record. Both are nil if there's none, and the record is nil if it can't be read.
func findSignIn(ctx context.Context, k *engine.Kit, o drivers.Org) (*corev1.ConfigMap, *signInRecord, error) {
	cm := &corev1.ConfigMap{}
	if err := k.Live.Get(ctx, types.NamespacedName{Namespace: k.Namespace, Name: signInName(o.Name)}, cm); apierrors.IsNotFound(err) {
		return nil, nil, nil
	} else if err != nil {
		return nil, nil, err
	}
	if err := engine.Ours(cm, o.UID, "ConfigMap "+cm.Name); err != nil {
		return nil, nil, err
	}
	r := &signInRecord{}
	if !read(cm, r) || r.Format != 1 || r.OrgUID != o.UID {
		r = nil
	}
	return cm, r, nil
}

// removeSignIn removes the record if it's the controller's. Another's isn't in the way.
func removeSignIn(ctx context.Context, k *engine.Kit, o drivers.Org) error {
	cm, _, err := findSignIn(ctx, k, o)
	if e, ok := errors.AsType[*drivers.Error](err); ok && e.Reason == "NotOurs" || err == nil && cm == nil {
		return nil
	}
	if err != nil {
		return err
	}
	return client.IgnoreNotFound(k.Delete(ctx, cm, client.Preconditions{UID: &cm.UID, ResourceVersion: &cm.ResourceVersion}))
}
