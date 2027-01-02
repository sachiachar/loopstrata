package loops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/checks"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/routes"
)

// Routes writes routes-<org> for the identity broker: where the Org's gateways are, how to get a token for each, and the Org's agents. It's a
// second loop for Org, and writes no status: an Agent's GatewaysReady says what its routes lack.
// docs/CONTROLLER.md#what-the-controller-does-for-the-identity-broker.
var Routes = engine.For("routes", putRoutes, &v1alpha1.Model{},
	engine.Status{Object: &v1alpha1.Platform{}, Reads: func(client.Object) any { return nil }}, // it calls no provider
	engine.Status{Object: &v1alpha1.Org{}, Reads: func(o client.Object) any { return o.(*v1alpha1.Org).Status.Scopes }},
	engine.Status{Object: &v1alpha1.Agent{}, Reads: func(o client.Object) any { return o.(*v1alpha1.Agent).Status.Audience }},
	engine.Status{Object: &v1alpha1.AccessPolicy{}, Reads: func(o client.Object) any { return o.(*v1alpha1.AccessPolicy).Status.Conditions }})

// routesLooks is how often the loop looks at a record that nothing changed. Tests make it shorter.
var routesLooks = time.Minute

func putRoutes(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) (time.Duration, error) {
	live := &v1alpha1.Org{}
	if err := k.Live.Get(ctx, client.ObjectKeyFromObject(o), live); err != nil {
		return 0, client.IgnoreNotFound(err)
	}
	if live.UID != o.UID || live.Generation != o.Generation || !live.DeletionTimestamp.IsZero() {
		return 0, nil // its own change wakes the loop
	}
	platform := &v1alpha1.Platform{}
	if err := k.Get(ctx, types.NamespacedName{Name: "default"}, platform); client.IgnoreNotFound(err) != nil {
		return 0, err
	} else if err != nil {
		platform = nil
	}
	cm, err := routesMap(ctx, k, live)
	if err != nil {
		return 0, err
	}
	want, _, err := routesOf(ctx, k, platform, live)
	if err != nil {
		return 0, err
	}
	name := routes.Prefix + o.Name
	if want == nil { // nothing can be said of the Org, so the broker must not go on with what was
		if cm == nil {
			return routesLooks, nil
		}
		err := k.Delete(ctx, cm, client.Preconditions{UID: &cm.UID, ResourceVersion: &cm.ResourceVersion})
		return routesLooks, writtenAtBroker(client.IgnoreNotFound(err), "remove the ConfigMap "+name)
	}
	_, err = keepIn(ctx, k, routes.Namespace, cm, name, map[string]string{engine.OwnerLabel: string(o.UID)}, want)
	return routesLooks, writtenAtBroker(err, "write the ConfigMap "+name)
}

// routesMap is the ConfigMap as it is now. It's nil if there's none, and NotOurs if it's another's.
func routesMap(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) (*corev1.ConfigMap, error) {
	cm, name := &corev1.ConfigMap{}, routes.Prefix+o.Name
	if err := k.Live.Get(ctx, types.NamespacedName{Namespace: routes.Namespace, Name: name}, cm); apierrors.IsNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, writtenAtBroker(err, "read the ConfigMap "+name)
	}
	return cm, engine.Ours(cm, o.UID, "ConfigMap "+name+" in namespace "+routes.Namespace)
}

// routesAt is the record that the broker has. It's nil if there's none that it can use.
func routesAt(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) (*routes.Routes, error) {
	cm, err := routesMap(ctx, k, o)
	if err != nil {
		return nil, err
	}
	r := &routes.Routes{}
	if !read(cm, r) || r.Good() != nil || r.OrgUID != o.UID {
		return nil, nil
	}
	return r, nil
}

// routesOf is what the record must have. It asks no provider. What can't be made is left out, and `lacks` has why: under "models" or "tools" for a
// whole part, under a Model's name for that one, and under "" for the Org. Then there's no record at all.
func routesOf(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, o *v1alpha1.Org) (*routes.Routes, map[string]*drivers.Error, error) {
	lacks := map[string]*drivers.Error{}
	none := func(reason, format string, args ...any) (*routes.Routes, map[string]*drivers.Error, error) {
		lacks[""] = &drivers.Error{Reason: reason, Message: fmt.Sprintf(format, args...)}
		return nil, lacks, nil
	}
	if platform == nil {
		return none("NoPlatform", "there is no Platform named default")
	}
	place, space := o.Status.Scopes["identity"], o.Status.Scopes["sandboxes"]
	if place == "" || space == "" {
		return none("NotFound", "the Org has no place at its identity provider yet, or no space for sandboxes")
	}
	name := cmp.Or(or(o.Spec.Use).Identity, platform.Spec.Use.Identity)
	d, is := k.Drivers[platform.Spec.Providers[name].Driver].(drivers.Identity)
	if !is {
		return none("DriverNotFound", "this program has no driver for the identity provider %s", name)
	}
	whose, p := drivers.Org{Name: o.Name, UID: o.UID}, bare(platform, name)
	r := &routes.Routes{Format: routes.Format, Org: o.Name, OrgUID: o.UID, Space: space, Audit: o.Spec.Audit != nil, Agents: map[string]routes.Agent{}}
	if err := engine.Ask(ctx, longestStep, "find out where the Org's users sign in", func(context.Context) error {
		how, err := d.SignIn(p, whose, place)
		r.Issuer, r.User = how.Issuer, how.User
		return err
	}); err != nil {
		e := asError(err)
		return none(e.Reason, "%s", e.Message)
	}

	agents := &v1alpha1.AgentList{}
	if err := k.List(ctx, agents, client.InNamespace(o.Name)); err != nil {
		return nil, nil, err
	}
	for _, a := range agents.Items {
		if a.Status.Audience != "" && a.DeletionTimestamp.IsZero() {
			r.Agents[a.Name] = routes.Agent{UID: a.UID, Audience: a.Status.Audience}
		}
	}

	for _, part := range gatewayParts {
		gw := gatewayFor(platform, o, part)
		if gw == "" {
			continue
		}
		about := platform.Spec.Providers[gw]
		at, is := k.Drivers[about.Driver].(drivers.Addresses)
		if !is {
			lacks[part] = &drivers.Error{Reason: "NotSupported", Message: "the driver of provider " + gw + " can't say where the gateway is"}
			continue
		}
		to := routes.Gateway{Audience: checks.Audience(gw, about.Audience, part)}
		var tools string
		if err := engine.Ask(ctx, longestStep, "find the gateway for "+part, func(context.Context) (err error) {
			if to.Requests, err = d.TokenRequests(p, whose, place, to.Audience); err == nil && part == "tools" {
				tools, err = at.ToolsAt(bare(platform, gw), o.Name)
			}
			return err
		}); err != nil {
			lacks[part] = asError(err)
			continue
		}
		if part == "tools" {
			r.Tools = &routes.Tools{Gateway: to, URL: tools}
			if lacks[part] = usableRoute(routes.Routes{Tools: r.Tools}, r); lacks[part] != nil {
				r.Tools = nil
			}
			continue
		}
		r.Models = &routes.Models{Gateway: to}
		if lacks[part] = usableRoute(routes.Routes{Models: r.Models}, r); lacks[part] != nil {
			r.Models = nil
			continue
		}
		names, err := modelsGranted(ctx, k, o, agents.Items)
		if err != nil {
			return nil, nil, err
		}
		r.Models.Models = map[string]routes.Model{}
		for _, n := range names {
			m := &v1alpha1.Model{}
			if err := k.Get(ctx, types.NamespacedName{Name: n}, m); apierrors.IsNotFound(err) {
				lacks[n] = &drivers.Error{Reason: "NotFound", Message: "there's no Model " + n}
				continue
			} else if err != nil {
				return nil, nil, err
			}
			var one routes.Model
			if err := engine.Ask(ctx, longestStep, "find the address of the Model "+n, func(context.Context) (err error) {
				one.Call, one.URL, err = at.ModelAt(bare(platform, gw), o.Name, drivers.Model{Name: m.Name, UID: m.UID, Upstream: cmp.Or(m.Spec.Upstream, m.Name), API: m.Spec.API})
				return err
			}); err != nil {
				lacks[n] = asError(err)
				continue
			}
			if lacks[n] = usableRoute(routes.Routes{Models: &routes.Models{Gateway: to, Models: map[string]routes.Model{n: one}}}, r); lacks[n] == nil {
				delete(lacks, n)
				r.Models.Models[n] = one
			}
		}
	}
	for what, e := range lacks {
		if e == nil {
			delete(lacks, what)
		}
	}
	if err := r.Good(); err != nil {
		return none("Refused", "the broker can't use the Org's record: %v", err)
	}
	return r, lacks, nil
}

// usableRoute says why the broker can't use a part, alone in the Org's record. One bad part would make it refuse the whole.
func usableRoute(part routes.Routes, of *routes.Routes) *drivers.Error {
	part.Format, part.Org, part.OrgUID, part.Space, part.Issuer, part.User = of.Format, of.Org, of.OrgUID, of.Space, of.Issuer, of.User
	if err := part.Good(); err != nil {
		return &drivers.Error{Reason: "HostNotAllowed", Message: "the broker can't use it: " + err.Error()}
	}
	return nil
}

// bare is a provider as a driver gets it that calls nobody: without its credential.
func bare(platform *v1alpha1.Platform, name string) drivers.Provider {
	t := targetOf(platform.Spec.Providers[name])
	return drivers.Provider{Name: name, URL: t.URL, Config: t.Config}
}

// modelsGranted is each Model that the policy in force grants an agent that's there.
func modelsGranted(ctx context.Context, k *engine.Kit, o *v1alpha1.Org, agents []v1alpha1.Agent) ([]string, error) {
	_, inForce, err := policyOf(ctx, k, o)
	if _, known := errors.AsType[*drivers.Error](err); known || err == nil && inForce == nil {
		return nil, nil // another's, or none: nobody has a right
	} else if err != nil {
		return nil, err
	}
	var out []string
	for _, a := range agents {
		if inForce.Agents[a.Name] == a.UID {
			out = append(out, inForce.rightsOf(a.Name, nil).Models...)
		}
	}
	return slices.Compact(slices.Sorted(slices.Values(out))), nil
}
