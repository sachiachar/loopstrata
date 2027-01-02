package loops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/status"
)

// Org gives each customer its namespace, its place at the identity provider and the record of how to check its tokens, its space for
// sandboxes, and the key for its agents' traces.
// docs/CONTROLLER.md#org.
//
// An EgressProfile wakes it because `defaultEgress` names some, and another Org because two can't share a trace store.
// orgGone removes all of that once the Org is being deleted. leftover.go removes what deleted Agents left in these places.
func Org(mgr ctrl.Manager, k *engine.Kit) error {
	left := &leftovers{last: map[types.UID]search{}}
	run := func(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) (time.Duration, error) {
		return org(ctx, k, o, left)
	}
	gone := func(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) (string, time.Duration, error) {
		left.forget(o.UID)
		return orgGone(ctx, k, o)
	}
	return engine.ForWithCleanUp("org", run, gone, &v1alpha1.Platform{}, &v1alpha1.EgressProfile{}, &v1alpha1.Org{})(mgr, k)
}

// longestStep ends a step at a provider that hangs. It's short enough that all steps of a run, and the status, fit in the engine's limit.
const longestStep = 15 * time.Second

// orgLooks is how often the loop looks at an Org, and tracesLooks at one whose trace store isn't right. Its key often comes after the Org, since a
// Langfuse project's id has the Org's uid. Nothing tells us of that Secret. tracesLooks is also for a store whose key can read, behind an address
// that accepts new traces only: if somebody opens the address, the key must go soon.
var orgLooks, tracesLooks = 10 * time.Minute, time.Minute

func org(ctx context.Context, k *engine.Kit, o *v1alpha1.Org, left *leftovers) (time.Duration, error) {
	judged, err := k.Check(ctx, o)
	if err != nil {
		return 0, err
	}
	for _, field := range afterVersion1(o.Spec) {
		judged.False("NamespaceReady", "NotInThisVersion", field+" comes after version 1")
	}

	// The copy in memory can still have an Org that's gone. What was made for it now would keep a new Org of that name out. Or it has an older
	// spec, and a role that's new would be removed, with its users.
	live := &v1alpha1.Org{}
	if err := k.Live.Get(ctx, client.ObjectKeyFromObject(o), live); err != nil {
		return 0, client.IgnoreNotFound(err)
	}
	if live.UID != o.UID || live.Generation != o.Generation || !live.DeletionTimestamp.IsZero() {
		return 0, nil // its own change wakes the loop
	}

	after := o.DeepCopyObject().(*v1alpha1.Org)
	if err := takeSignInAway(ctx, k, live); err != nil {
		return 0, err
	}
	// An Agent's loop keeps its own keys there. This takes away those of Agents that are gone: the last one of an Org wakes no other.
	if _, err := keepEgress(ctx, k, drivers.Org{Name: live.Name, UID: live.UID}, "", nil); err != nil {
		return 0, err
	}
	again, often, err := setUp(ctx, k, after, judged)
	if err != nil {
		return 0, err
	}
	if e, ok := errors.AsType[*drivers.Error](again); ok && e.After > 0 { // it waits, and nothing failed
		return e.After, k.WriteStatus(ctx, o, after, judged)
	}
	look := orgLooks
	if often || judged["TracesReady"].Status == status.False {
		look = tracesLooks
	}
	if err := k.WriteStatus(ctx, o, after, judged); err != nil {
		return look, errors.Join(err, again)
	}
	left.remove(ctx, k, after, judged) // last, so that the status doesn't wait for it
	return look, again
}

// afterVersion1 is the fields that an Org has and version 1 doesn't cover.
func afterVersion1(s v1alpha1.OrgSpec) []string {
	var found []string
	use, limits := or(s.Use), or(s.Limits)
	for _, f := range []struct {
		name  string
		given bool
	}{
		{"use.code", use.Code != ""},
		{"use.history", use.History != ""},
		{"use.memory", use.Memory != ""},
		{"limits.costPerMonth", limits.CostPerMonth != 0},
		{"limits.warnAt", limits.WarnAt != 0},
	} {
		if f.given {
			found = append(found, f.name)
		}
	}
	return found
}

// or is what a pointer points to, or an empty one.
func or[T any](p *T) T {
	if p == nil {
		return *new(T)
	}
	return *p
}

// setUp takes the steps in the order of the conditions, and stops at the first that fails. Each looks first at what's there, so a controller
// that was stopped anywhere goes on from there. `again` says that trying again soon helps, `often` that the trace store must be looked at often, and
// `err` that nothing was found out.
func setUp(ctx context.Context, k *engine.Kit, o *v1alpha1.Org, judged engine.Judged) (again error, often bool, err error) {
	if err := takeTracesAway(ctx, k, o); err != nil {
		return nil, false, err
	}
	if _, wrong := judged["NamespaceReady"]; wrong { // no Platform, or refused: nothing is made
		return nil, false, nil
	}
	err = namespace(ctx, k, o)
	if _, known := errors.AsType[*drivers.Error](err); err != nil && !known {
		return nil, false, err
	}
	again = judged.Judge("NamespaceReady", err)
	if err != nil {
		return again, false, nil
	}
	o.Status.Namespace = o.Name

	platform := &v1alpha1.Platform{}
	if err := k.Get(ctx, types.NamespacedName{Name: "default"}, platform); err != nil {
		return nil, false, err
	}
	own := or(o.Spec.Use)
	whose := drivers.Org{Name: o.Name, UID: o.UID}
	for _, step := range []struct {
		condition, part string
		keep            func(context.Context) (string, error)
	}{
		{"IdentityReady", "identity", func(ctx context.Context) (string, error) {
			d, p, err := reach[drivers.Identity](ctx, k, platform, cmp.Or(own.Identity, platform.Spec.Use.Identity), "identity")
			if err != nil {
				return "", err
			}
			place, err := d.KeepOrg(ctx, p, whose, o.Spec.Roles)
			if err != nil {
				// The place is another's, and that one's users could sign in with the record. If it can't be removed now, that must be tried soon.
				if e, ok := errors.AsType[*drivers.Error](err); ok && e.Reason == "NotOurs" && removeSignIn(ctx, k, whose) != nil {
					return "", drivers.TryAgain("the Org's place is another's, and the API server didn't remove the ConfigMap %s", signInName(o.Name))
				}
				return "", err
			}
			return place, putSignIn(ctx, k, d, p, whose, place)
		}},
		{"SandboxesReady", "sandboxes", func(ctx context.Context) (string, error) {
			d, p, err := sandboxes(ctx, k, platform)
			if err != nil {
				return "", err
			}
			space, err := d.KeepSpace(ctx, p, whose)
			if err != nil {
				return "", err
			}
			return space, d.LetRead(ctx, p, space, o.Name) // the space is the Org's, also if this fails
		}},
		{"TracesReady", "traces", func(ctx context.Context) (place string, err error) {
			place, often, err = traces(ctx, k, o.Spec.Traces, whose)
			return place, err
		}},
	} {
		if found, wrong := judged[step.condition]; wrong { // the checks found something
			// A trace store that's wrong by itself takes its key away. With SharedProvider, the first Org's key was found to be its own, and stays.
			if step.part == "traces" && found.Reason != "SharedProvider" {
				return removeTracesSecret(ctx, k, whose), false, nil
			}
			return nil, false, nil
		}
		var scope string
		err := engine.Ask(ctx, longestStep, "keep the Org's part of "+step.part+" ready", func(ctx context.Context) (err error) { scope, err = step.keep(ctx); return err })
		again := judged.Judge(step.condition, err)
		// The name of what was found before stays while a provider is down: to stop the Org's sandboxes, one must find them. Whoever makes
		// something new there looks at the condition first.
		if scope != "" {
			if o.Status.Scopes == nil {
				o.Status.Scopes = map[string]string{}
			}
			o.Status.Scopes[step.part] = scope
		} else if judged[step.condition].Reason == "NotOurs" {
			delete(o.Status.Scopes, step.part)
		}
		if err != nil {
			return again, false, nil
		}
	}

	// Without an audit there's nothing to do. With one, nobody can judge it yet, so it stays NotChecked.
	if o.Spec.Audit == nil {
		judged.True("AuditReady")
	}
	judged.True(status.Ready)
	return nil, often, nil
}

// namespace keeps the Org's namespace, and the controller's own rights in it. One that's there with another mark, or none, stays as it is.
func namespace(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) error {
	what := "namespace " + o.Name
	ns := &corev1.Namespace{}
	err := k.Live.Get(ctx, types.NamespacedName{Name: o.Name}, ns)
	if apierrors.IsNotFound(err) {
		// With its mark from the first moment: the admission policies let nobody add it later.
		ns = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: o.Name, Labels: map[string]string{engine.OrgLabel: o.Name, engine.OwnerLabel: string(o.UID)}}}
		err = made(ctx, what, k.Create(ctx, ns))
	}
	if err != nil {
		return err
	}
	if err := engine.Ours(ns, o.UID, what); err != nil {
		return err
	}
	if ns.Labels[engine.OrgLabel] != o.Name {
		return &drivers.Error{Reason: "NotOurs", Message: fmt.Sprintf("%s lacks the label %s: %s. It was left as it is", what, engine.OrgLabel, o.Name)}
	}
	if !ns.DeletionTimestamp.IsZero() {
		return drivers.TryAgain("%s is being deleted. The controller makes it again once it's gone", what)
	}

	return binding(ctx, k, o)
}

// binding keeps the controller's own rights in the Org's namespace.
func binding(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) error {
	want := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "loopstrata", Namespace: o.Name},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "loopstrata-org"},
		Subjects:   []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: "controller", Namespace: k.Namespace}},
	}
	what := "RoleBinding loopstrata in namespace " + o.Name
	found := &rbacv1.RoleBinding{}
	if err := k.Live.Get(ctx, client.ObjectKeyFromObject(want), found); apierrors.IsNotFound(err) {
		return made(ctx, what, k.Create(ctx, want))
	} else if err != nil {
		return err
	}
	// It needs no mark: one that gives the same right to the same account is as good, whoever made it.
	if found.RoleRef != want.RoleRef || !equality.Semantic.DeepEqual(found.Subjects, want.Subjects) {
		return &drivers.Error{Reason: "NotOurs", Message: what + " isn't the controller's. It was left as it is. Delete it, and the controller makes its own"}
	}
	return nil
}

// made is what the API server answered to a create. If it refuses, trying again soon doesn't help. Its words can be another program's, such as
// a webhook's, so only the log has them.
func made(ctx context.Context, what string, answer error) error {
	if !apierrors.IsForbidden(answer) {
		return answer
	}
	ctrl.LoggerFrom(ctx).Error(answer, "can't create "+what)
	return drivers.Refused("the API server refuses to create %s: look at the controller's rights, the quotas and the admission policies. Its log has the answer", what)
}

// reach is one of the Platform's providers, and its driver for a part. One that's known to give no answer isn't called: each Org would wait for
// it, and those that don't use it would wait behind them. The Platform's status wakes the loop when it answers again.
func reach[D drivers.Driver](ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, name, part string) (D, drivers.Provider, error) {
	p, err := k.Provider(ctx, platform, name)
	if _, known := errors.AsType[*drivers.Error](err); err != nil && !known {
		err = drivers.TryAgain("provider %s: the API server didn't give its Secret", name)
	}
	if err != nil {
		return *new(D), p, err
	}
	d, ok := k.Drivers[platform.Spec.Providers[name].Driver].(D)
	if !ok {
		return d, p, &drivers.Error{Reason: "WrongPart", Message: fmt.Sprintf("provider %s: its driver can't be used for %s", name, part)}
	}
	_, err = answers(platform, name)
	return d, p, err
}

// sandboxes is what runs the agents. If nobody names a provider for it, it's the usual one at its usual address.
func sandboxes(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform) (drivers.Sandboxes, drivers.Provider, error) {
	if name := platform.Spec.Use.Sandboxes; name != "" {
		return reach[drivers.Sandboxes](ctx, k, platform, name, "sandboxes")
	}
	d, ok := k.Drivers[drivers.DefaultSandboxes].(drivers.Sandboxes)
	if !ok {
		return nil, drivers.Provider{}, &drivers.Error{Reason: "DriverNotFound", Message: "this program has no driver " + drivers.DefaultSandboxes}
	}
	return d, drivers.Provider{}, nil
}
