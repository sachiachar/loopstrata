package loops

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
)

const (
	// tracesSecret is in an Org's namespace, with what its agents' traces are sent with: a key for each header (keyFor), and the header's whole value.
	// policies/controller-rights.yaml names it.
	tracesSecret = "traces"
	// credentialLabel lets the Org's space use a Secret: LetRead allows no other.
	credentialLabel = "loopstrata.org/credential"
	// sourceAnnotation says which key it is: sourceOf.
	sourceAnnotation = "loopstrata.org/source"
	// addressAnnotation says where the traces go.
	addressAnnotation = "loopstrata.org/address"
)

// keyFor is a header's key in the Secret. It has the host too. A sandbox that runs can still have the rule for the store before, which names a
// key: if the new store's credential had the same one, it would go to the old store.
func keyFor(header, host string) string { return header + "." + hashOf(host) }

// takeTracesAway removes a key that isn't for the store that the Org uses now, and the store's name from the status. It comes before all other
// steps of an Org: what's taken away mustn't wait for a provider that has nothing to do with it.
//
// Only an Org with that name in its status is looked at. An Org that waits for something runs often, and the client sends about 20 calls a
// second for all of them. If the controller stopped after it wrote the key and before the status, `traces` finds the key.
func takeTracesAway(ctx context.Context, k *engine.Kit, o *v1alpha1.Org) error {
	if o.Status.Scopes["traces"] == "" {
		return nil
	}
	whose, store := drivers.Org{Name: o.Name, UID: o.UID}, o.Spec.Traces
	there, err := findSecret(ctx, k, whose, tracesSecret)
	if e, ok := errors.AsType[*drivers.Error](err); ok && e.Reason == "NotOurs" {
		there, err = nil, nil // a team's own
	}
	if err != nil {
		return err
	}
	if there != nil && (store == nil || there.Annotations[sourceAnnotation] != sourceOf(*store)) {
		if err := removeTracesSecret(ctx, k, whose); err != nil {
			return err
		}
		delete(o.Status.Scopes, "traces")
	}
	if store == nil {
		delete(o.Status.Scopes, "traces")
	}
	return nil
}

// sourceOf is where a key in the Secret comes from: the store's driver, its Secret and its host. If one of them changes, it's another key, or
// it's for another place.
func sourceOf(store v1alpha1.TraceStore) string {
	host := ""
	if u, err := url.Parse(store.URL); err == nil {
		host = u.Hostname()
	}
	return store.Driver + "/" + or(store.Credential).Name + "/" + host
}

// traces gives an Org the key for its agents' traces, and gives the name of its place in the trace store. often says that only the store's
// address keeps agents from reading, so the loop must soon look again.
func traces(ctx context.Context, k *engine.Kit, store *v1alpha1.TraceStore, o drivers.Org) (place string, often bool, err error) {
	if store == nil {
		return "", false, removeTracesSecret(ctx, k, o)
	}
	project, err := checkedProject(ctx, k, *store, o)
	if err == nil {
		return project.ID, project.ByAddress, putTracesSecret(ctx, k, o, project, sourceOf(*store))
	}
	// While the store is down, the key stays: the agents that run go on once it's back. In all other cases, nobody knows any more that the key
	// is right, or it's known to be wrong.
	if e, ok := errors.AsType[*drivers.Error](err); ok && e.Reason != "NoAnswer" {
		if err := removeTracesSecret(ctx, k, o); err != nil {
			return project.ID, false, err
		}
	}
	return project.ID, false, err
}

// checkedProject is the Org's project, if its key can't read.
func checkedProject(ctx context.Context, k *engine.Kit, store v1alpha1.TraceStore, o drivers.Org) (drivers.Project, error) {
	p, err := k.TraceStore(ctx, store)
	if _, known := errors.AsType[*drivers.Error](err); err != nil && !known {
		err = drivers.TryAgain("traces: the API server didn't give its Secret")
	}
	if err != nil {
		return drivers.Project{}, err
	}
	d, ok := k.Drivers[store.Driver].(drivers.Traces)
	if !ok {
		return drivers.Project{}, &drivers.Error{Reason: "WrongPart", Message: "traces: this program's driver " + store.Driver + " can't be used for traces"}
	}
	project, err := d.KeepProject(ctx, p, o)
	if err == nil && !project.WriteOnly {
		// The egress gateway adds the key to every call to that host. So an agent could read the traces of all the Org's users. A driver
		// that finds the store's address closed to all but new traces says WriteOnly.
		err = &drivers.Error{Reason: "KeyCanRead", Message: "the key of the Org's trace store can read traces, or the store doesn't show that it can't. No agent may use it. " +
			"Give the Org's `traces` a key that can only send them"}
	}
	return project, err
}

// putTracesSecret writes the Secret if something in it is wrong. One with another mark, or none, stays as it is.
func putTracesSecret(ctx context.Context, k *engine.Kit, o drivers.Org, project drivers.Project, source string) error {
	want := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: tracesSecret, Namespace: o.Name,
			Labels:      map[string]string{engine.OwnerLabel: string(o.UID), credentialLabel: "true"},
			Annotations: map[string]string{drivers.HostsAnnotation: project.Host, sourceAnnotation: source, addressAnnotation: project.Address}},
		Data: map[string][]byte{},
	}
	for name, value := range project.Headers {
		want.Data[keyFor(name, project.Host)] = []byte(value)
	}
	there, err := findSecret(ctx, k, o, tracesSecret)
	if err != nil {
		return err
	}
	if there != nil && maps.Equal(there.Labels, want.Labels) && maps.Equal(there.Annotations, want.Annotations) && maps.EqualFunc(there.Data, want.Data, slices.Equal) {
		return nil
	}
	if there != nil && or(there.Immutable) { // nobody can change it, and it can be made again
		if err := removeTracesSecret(ctx, k, o); err != nil {
			return err
		}
		there = nil
	}
	if there == nil {
		return written(k.Create(ctx, want), "make", tracesSecret)
	}
	want.ResourceVersion, want.Type = there.ResourceVersion, there.Type
	return written(k.Update(ctx, want), "change", tracesSecret)
}

// removeTracesSecret removes the Secret if it's the controller's. Another's isn't in the way.
func removeTracesSecret(ctx context.Context, k *engine.Kit, o drivers.Org) error {
	there, err := findSecret(ctx, k, o, tracesSecret)
	if e, ok := errors.AsType[*drivers.Error](err); ok && e.Reason == "NotOurs" || err == nil && there == nil {
		return nil
	}
	if err != nil {
		return err
	}
	only := client.Preconditions{UID: &there.UID, ResourceVersion: &there.ResourceVersion}
	if err := k.Delete(ctx, there, only); !apierrors.IsNotFound(err) {
		return written(err, "remove", tracesSecret)
	}
	return nil
}

// findSecret is the Secret of that name that the controller keeps in the Org's namespace, as it is now. It's nil if there's none.
func findSecret(ctx context.Context, k *engine.Kit, o drivers.Org, name string) (*corev1.Secret, error) {
	there := &corev1.Secret{}
	if err := k.Live.Get(ctx, types.NamespacedName{Namespace: o.Name, Name: name}, there); apierrors.IsNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, written(err, "read", name)
	}
	return there, engine.Ours(there, o.UID, "Secret "+name+" in namespace "+o.Name)
}

// written turns what the API server answered about the Secret into words of our own. Neither a status nor the log has its text: that can hold
// what's in the Secret.
func written(err error, what, name string) error {
	switch {
	case err == nil:
		return nil
	case apierrors.IsForbidden(err):
		// Again: a new RoleBinding takes a moment until the API server knows it.
		return &drivers.Error{Reason: "Refused", Again: true, Message: "the API server doesn't let the controller " + what + " the Secret " + name +
			" in the Org's namespace: install policies/controller-rights.yaml, and look at the quotas and the admission policies"}
	case apierrors.IsInvalid(err):
		return drivers.Refused("the API server refuses the Secret %s: it isn't valid, or it's larger than 1 MiB", name)
	}
	return drivers.TryAgain("the API server didn't %s the Secret %s, or somebody else changed it at the same time", what, name)
}
