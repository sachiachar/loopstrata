package engine

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"runtime/debug"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/event"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/catalogue"
	"loopstrata.org/controller/checks"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/reader"
	"loopstrata.org/controller/status"
)

// Kit is what a loop works with.
type Kit struct {
	// Get and List read our own kinds only, from the copy in memory. It can be a moment old. Any other kind is an error there.
	client.Reader
	// Live reads from the API server: every other kind, and what must be true now, such as an owner mark before a change.
	Live client.Reader
	// Create and the like. WriteStatus is for a status.
	client.Writer
	status client.SubResourceWriter

	Drivers   drivers.Set
	Namespace string // the controller's own
	Settings  Settings
	// Documents opens what an Org's team points to, through the reader. The controller never opens such an address itself.
	Documents *reader.Client

	calls chan event.GenericEvent // for the loop with Called
	late  late
}

// Call wakes the loop that has Called. Call it after what that loop must see is written. It never waits: if a call is on its way already, that
// one does it.
func (k *Kit) Call() {
	select {
	case k.calls <- event.GenericEvent{Object: &v1alpha1.Platform{}}:
	default:
	}
}

// --- what's wrong ---

// Judged is what's known of a resource's conditions. The first thing that's wrong with a condition stays.
type Judged map[string]status.Judged

// True says that a condition holds, unless something is wrong with it already.
func (j Judged) True(condition string) {
	if _, there := j[condition]; !there {
		j[condition] = status.Judged{Status: status.True, Reason: condition}
	}
}

// False says what's wrong. A second cause is added to the message.
func (j Judged) False(condition, reason, message string) {
	if old, there := j[condition]; there && old.Status == status.False {
		reason, message = old.Reason, old.Message+"; "+message
	}
	j[condition] = status.Judged{Status: status.False, Reason: reason, Message: message}
}

// Judge takes what a driver answered. None means True. It returns the error only if trying again soon helps: the loop returns that after it
// wrote the status.
func (j Judged) Judge(condition string, answer error) error {
	if answer == nil {
		j.True(condition)
		return nil
	}
	e, ours := errors.AsType[*drivers.Error](answer)
	if !ours { // a bug in the driver. The text could hold a provider's answer
		e = &drivers.Error{Reason: "NoAnswer", Message: fmt.Sprintf("the driver failed, and doesn't say why (%T)", answer), Again: true}
	}
	j.False(condition, e.Reason, e.Message)
	if e.Again {
		return e
	}
	return nil
}

// Check is where a loop begins: what the shared checks say of a resource. A condition without a finding isn't in it: the loop must judge that, or
// it stays NotChecked. What has no condition is left out.
func (k *Kit) Check(ctx context.Context, of v1alpha1.Object) (Judged, error) {
	world, err := k.World(ctx)
	if err != nil {
		return nil, err
	}
	j, _, err := CheckIn(world, of)
	return j, err
}

// CheckIn is Check for a World that the loop has read already. It also gives the findings about the resource that make no condition False:
// they're for the other fields of its status.
func CheckIn(world []checks.Resource, of v1alpha1.Object) (Judged, []checks.Finding, error) {
	kind, err := kindOf(of)
	if err != nil {
		return nil, nil, err
	}
	j, others := Judged{}, []checks.Finding(nil)
	for _, f := range checks.References(world, catalogue.Drivers()) {
		switch {
		case f.Reason == "NoPlatform": // nothing was checked, so nothing goes on
			j.False(catalogue.TheModel().Conditions[kind][0], f.Reason, f.Message)
		case f.Kind != kind || f.Org != of.GetNamespace() || f.Name != of.GetName():
		case f.Condition != "":
			j.False(f.Condition, f.Reason, f.Message)
		default:
			others = append(others, f)
		}
	}
	return j, others, nil
}

// Ask calls a driver, for a time at most. One that takes longer, or crashes, gave no answer: a mistake in one driver must not stop the others.
//
// step says what the call is for, such as `delete the sandbox helper-1`. A step that fails gets a log line, and with --debug each step gets one.
// Like every line of a driver, it has no secret and nothing that a person said.
func Ask(ctx context.Context, atMost time.Duration, step string, call func(context.Context) error) (err error) {
	began, whole := time.Now(), ctx
	defer func() { drivers.Ended(whole, step, began, err) }() // the last to run, so it sees the error that the caller gets
	ctx, cancel := context.WithTimeout(ctx, atMost)
	defer cancel()
	defer func() {
		if recover() != nil { // what it says isn't logged: it could have a credential in it
			ctrl.LoggerFrom(ctx).Info("a driver crashed", "step", step, "stack", string(debug.Stack()))
			err = drivers.TryAgain("the driver crashed")
		}
	}()
	err = call(ctx)
	if _, known := errors.AsType[*drivers.Error](err); err != nil && !known && ctx.Err() != nil {
		return drivers.TryAgain("no answer within %s", atMost)
	}
	return err
}

// --- reading ---

// World is every resource of ours, as the API server has it: with the defaults, the uid and the time it was made. Don't change them.
// To make it and to check it took 15 ms on a laptop, for 1,150 resources. So each run of a loop does it again.
func (k *Kit) World(ctx context.Context) ([]checks.Resource, error) {
	var world []checks.Resource
	for _, kind := range v1alpha1.Kinds {
		found, err := k.list(ctx, kind)
		if err != nil {
			return nil, err
		}
		for _, o := range found {
			r, err := runtime.DefaultUnstructuredConverter.ToUnstructured(o)
			if err != nil {
				return nil, err
			}
			name, err := kindOf(o)
			if err != nil {
				return nil, err
			}
			r["apiVersion"], r["kind"] = v1alpha1.GroupVersion.String(), name // a list leaves them out
			world = append(world, r)
		}
	}
	return world, nil
}

// list is the resources of a kind, from the copy in memory and not copied again: only for what doesn't change them.
func (k *Kit) list(ctx context.Context, kind v1alpha1.Kind) ([]v1alpha1.Object, error) {
	l := kind.List.DeepCopyObject().(v1alpha1.ObjectList)
	if err := k.List(ctx, l, client.UnsafeDisableDeepCopy); err != nil {
		return nil, err
	}
	var out []v1alpha1.Object
	err := meta.EachListItem(l, func(o runtime.Object) error { out = append(out, o.(v1alpha1.Object)); return nil })
	return out, err
}

var scheme = Scheme()

// kindOf goes by the type, since the field `kind` is often empty.
func kindOf(o v1alpha1.Object) (string, error) {
	gvk, err := apiutil.GVKForObject(o, scheme)
	return gvk.Kind, err
}

// Provider is what a driver needs to reach one of the Platform's providers. It reads the Secret each time, and keeps it nowhere.
//
// It's an *Error if the settings are wrong, a url is missing, the Secret isn't there or lacks a key, or the Secret doesn't name a host that the
// driver sends it to. What's here holds for every use, so each loop gets its provider from here, and not only the Platform's.
func (k *Kit) Provider(ctx context.Context, platform *v1alpha1.Platform, name string) (drivers.Provider, error) {
	p, ok := platform.Spec.Providers[name]
	if !ok {
		return drivers.Provider{}, &drivers.Error{Reason: "NotFound", Message: "provider " + name + ": isn't one of the Platform's providers"}
	}
	return k.provider(ctx, name, "provider "+name, p)
}

// TraceStore is the same for an Org's own trace store.
func (k *Kit) TraceStore(ctx context.Context, store v1alpha1.TraceStore) (drivers.Provider, error) {
	return k.provider(ctx, "traces", "traces", v1alpha1.Provider{Driver: store.Driver, URL: store.URL, Credential: store.Credential, Config: store.Config})
}

// provider is what both share. what is how a message names it.
func (k *Kit) provider(ctx context.Context, name, what string, p v1alpha1.Provider) (drivers.Provider, error) {
	none := drivers.Provider{}
	wrong := func(reason, format string, args ...any) error {
		return &drivers.Error{Reason: reason, Message: what + ": " + fmt.Sprintf(format, args...)}
	}
	driver, about := k.Drivers[p.Driver], catalogue.Drivers().Drivers[p.Driver]
	if driver == nil || about.Config == nil {
		return none, wrong("DriverNotFound", "this program has no driver %s", p.Driver)
	}
	given := p.Config
	if given == nil {
		given = map[string]any{}
	}
	if problems := checks.Config(about.Config, given, "config"); len(problems) > 0 {
		return none, wrong("ConfigInvalid", "%s", strings.Join(problems, "; "))
	}
	if about.URL && p.URL == "" {
		return none, wrong("UrlMissing", "driver %s needs a url", p.Driver)
	}
	out := drivers.Provider{Name: name, URL: p.URL, Config: about.Config.WithDefaults(given).(map[string]any)}
	sets, err := catalogue.Drivers().KeysOf(map[string]any{"driver": p.Driver, "config": out.Config})
	if err != nil {
		return none, wrong("ConfigInvalid", "%v", err)
	}
	if len(sets) == 0 {
		return out, nil // it needs none. One that's named all the same isn't read
	}
	if p.Credential == nil {
		return none, wrong("CredentialMissing", "needs a credential")
	}

	secret := &corev1.Secret{}
	if err := k.Live.Get(ctx, types.NamespacedName{Namespace: k.Namespace, Name: p.Credential.Name}, secret); apierrors.IsNotFound(err) {
		return none, wrong("CredentialMissing", "there's no Secret %s in %s", p.Credential.Name, k.Namespace)
	} else if err != nil {
		return none, err
	}
	out.Credential = drivers.NewCredential(secret)
	complete, asked := false, []string{}
	for _, keys := range sets {
		complete = complete || out.Credential.Has(keys...)
		asked = append(asked, strings.Join(keys, " + "))
	}
	if !complete {
		return none, wrong("CredentialMissing", "Secret %s needs %s", secret.Name, strings.Join(asked, " or "))
	}
	var hosts []string
	if err := Ask(ctx, longestRun, "find out where the key of the provider "+out.Name+" goes", func(context.Context) error { hosts = driver.Hosts(out); return nil }); err != nil {
		return none, err
	}
	if p.URL != "" {
		address, err := url.Parse(p.URL)
		if err != nil { // not the error itself: it has the whole address
			return none, wrong("HostNotAllowed", "its url can't be read")
		}
		hosts = append(hosts, address.Hostname())
	}
	if err := out.Credential.Allows(hosts...); err != nil {
		return none, err
	}
	return out, nil
}

// --- the owner mark ---

const (
	// OwnerLabel is the owner mark on an object in the cluster: the uid of the Org, the Agent or the Tool that it was made for.
	OwnerLabel = "loopstrata.org/owner"
	// OrgLabel is on an Org's namespace, and on the copies of its Tools' documents, with the Org's name.
	OrgLabel = "loopstrata.org/org"
)

// SecretFor is a Secret that an Org's resource names, with a key that a person put in the controller's namespace for that Org. It's nil if there's none,
// and also if it's for another Org or for none: whoever wrote the resource must not learn which Secrets the platform has.
func (k *Kit) SecretFor(ctx context.Context, org, name string) (*corev1.Secret, error) {
	s := &corev1.Secret{}
	if err := k.Live.Get(ctx, types.NamespacedName{Namespace: k.Namespace, Name: name}, s); apierrors.IsNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	if org == "" || s.Annotations[drivers.OrgAnnotation] != org {
		return nil, nil
	}
	return s, nil
}

// Ours is an *Error, NotOurs, if an object doesn't have the owner's mark. Ask with what Live read, before each use, change or deletion, and write
// with its resourceVersion. `what` names the object for people, such as `namespace acme`.
func Ours(o client.Object, owner types.UID, what string) error {
	if mark := o.GetLabels()[OwnerLabel]; mark == "" || mark != string(owner) {
		return drivers.NotOurs(what, owner)
	}
	return nil
}

// --- writing a status ---

// WriteFirst writes the fields that `change` changes in a status, before the loop does what they say. The conditions stay as they are. `live` and
// `after` are then of the version that was written, so that WriteStatus can go on from there.
func (k *Kit) WriteFirst(ctx context.Context, live, after *v1alpha1.Agent, change func(*v1alpha1.AgentStatus)) error {
	first := live.DeepCopyObject().(*v1alpha1.Agent)
	change(&first.Status)
	if err := k.status.Update(ctx, first); err != nil {
		return err
	}
	*live, after.ResourceVersion = *first, first.ResourceVersion
	return nil
}

// WriteStatus writes what a loop found. `before` is the resource as the loop got it. `after` is a copy with the other fields of its status, or
// `before` itself if there are none. The conditions come from `judged`.
//
// It writes only if something changed, and only on the version that the loop read: after a change meanwhile it's an error (a conflict), and the
// loop runs again.
func (k *Kit) WriteStatus(ctx context.Context, before, after v1alpha1.Object, judged Judged) error {
	kind, err := kindOf(before)
	if err != nil {
		return err
	}
	if before.GetResourceVersion() == "" || before.GetResourceVersion() != after.GetResourceVersion() {
		return errors.New("a status is written only on the version that was read")
	}
	var heldBy []string
	if a, is := after.(*v1alpha1.Agent); is {
		heldBy = a.Status.HeldBy
	}
	conditions, err := status.Conditions(status.Resource{Kind: kind, Generation: before.GetGeneration(), Old: before.Head().Conditions, HeldBy: heldBy}, judged, time.Now())
	if err != nil {
		return err
	}
	after = after.DeepCopyObject().(v1alpha1.Object)
	after.Head().ObservedGeneration, after.Head().Conditions = before.GetGeneration(), conditions
	if equality.Semantic.DeepEqual(before, after) {
		return nil
	}
	if err := k.status.Update(ctx, after); err != nil {
		return err
	}
	ready := conditions[len(conditions)-1]
	ctrl.LoggerFrom(ctx).Info("wrote the status", "ready", ready.Status, "reason", ready.Reason)
	return nil
}

// --- Events ---

// Event is a short note on a resource: what the controller did there. `kubectl describe` shows it, and Kubernetes deletes it after a while.
type Event struct {
	Warning         bool   // something went wrong
	Reason, Message string // Message is the controller's own words, for the Org's team
}

const writeEventFor = 5 * time.Second

// Record writes Events on a resource with a namespace. Call it only after the status that they follow from is written: so a retry makes none. One
// that can't be written is lost, and the loop goes on: the status is what counts.
//
// It makes each one itself, and doesn't use client-go's recorder: that one also changes Events, and so needs the right to change everybody's.
func (k *Kit) Record(ctx context.Context, on v1alpha1.Object, events ...Event) {
	kind, err := kindOf(on)
	if err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "an Event isn't written")
		return
	}
	for _, e := range events {
		at, how := metav1.Now(), corev1.EventTypeNormal
		if e.Warning {
			how = corev1.EventTypeWarning
		}
		limited, cancel := context.WithTimeout(ctx, writeEventFor)
		err := k.Create(limited, &corev1.Event{
			ObjectMeta: metav1.ObjectMeta{Namespace: on.GetNamespace(), GenerateName: on.GetName() + "."},
			InvolvedObject: corev1.ObjectReference{APIVersion: v1alpha1.GroupVersion.String(), Kind: kind, Namespace: on.GetNamespace(), Name: on.GetName(),
				UID: on.GetUID(), ResourceVersion: on.GetResourceVersion()},
			Type: how, Reason: e.Reason, Message: e.Message, Count: 1, FirstTimestamp: at, LastTimestamp: at, Source: corev1.EventSource{Component: "loopstrata-controller"},
		})
		cancel()
		if err != nil {
			ctrl.LoggerFrom(ctx).Error(err, "an Event isn't written", "event", e.Reason)
		}
	}
}
