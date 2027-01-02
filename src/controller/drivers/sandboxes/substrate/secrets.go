package substrate

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"loopstrata.org/controller/drivers"
)

// Substrate's credential provider reads Secrets for sandboxes, and adds their values to calls outside them. Its list says which atespace may
// read which namespace. 1.1.0 reads a changed list again once the kubelet has brought it, and says which one it uses only on its own loopback.
// So the driver restarts it after a change: then it knows. Meanwhile calls that need a credential can fail, for every Org. Changes that come
// within a minute share one.
//
// What was read is worked out from marks on both objects. They survive a new controller.
const (
	system   = "ate-system"
	provider = "k8s-credential-provider"                  // the Deployment
	list     = "k8s-credential-provider-namespace-policy" // the ConfigMap
	listFile = "namespace-policy.yaml"

	// On the ConfigMap. due: the provider mayn't restart before this time. sum: the list as the driver wrote it last, so that another's change
	// shows. series: it's new after another's change. The provider may have started while the list had that change, so nothing
	// that's known about it still counts.
	due    = "loopstrata.org/restart-after"
	sum    = "loopstrata.org/list-sum"
	series = "loopstrata.org/list-series"
	// On the provider's pods: the series, and a hash for each atespace's entries, as they were when the driver restarted it.
	// policies/controller-substrate.yaml lets the controller change nothing else of that Deployment.
	read = "loopstrata.org/list"

	// clocks is how much two nodes' clocks may differ. A time that's further ahead than a wait and this is a mistake.
	clocks = time.Minute
)

// grants is the list, as the provider of 1.1.0 reads it. It refuses a field that it doesn't know, and so do we: to write the list without
// that field could allow more than somebody meant.
type grants struct {
	Policies []grant `json:"policies"`
}

type grant struct {
	Atespace          string    `json:"atespace"`
	AllowedNamespaces []string  `json:"allowedNamespaces"`
	SecretSelector    *selector `json:"secretSelector,omitempty"` // without one, it may read every Secret there
}

type selector struct {
	MatchLabels map[string]string `json:"matchLabels,omitempty"`
}

// parse refuses what the provider would refuse. A new pod wouldn't start with such a list.
func parse(text string) (grants, bool) {
	var g grants
	if err := yaml.UnmarshalStrict([]byte(text), &g); err != nil {
		return g, false
	}
	for _, p := range g.Policies {
		if p.Atespace == "" {
			return g, false
		}
		if p.SecretSelector != nil {
			for k, v := range p.SecretSelector.MatchLabels {
				if len(validation.IsQualifiedName(k)) != 0 || len(validation.IsValidLabelValue(v)) != 0 {
					return g, false
				}
			}
		}
	}
	return g, true
}

// hash is a short name for a text, to compare two.
func hash(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:6])
}

// entry is the hash of all that a space may do.
func (g grants) entry(space string) string {
	var its []grant
	for _, p := range g.Policies {
		if p.Atespace == space {
			its = append(its, p)
		}
	}
	text, _ := json.Marshal(its) // it can't fail: there are only strings in it
	return hash(space + string(text))
}

// marks is what `read` says once the provider has started with this list.
func (g grants) marks(series string) string {
	var all []string
	for _, p := range g.Policies {
		all = append(all, g.entry(p.Atespace))
	}
	slices.Sort(all)
	return series + " " + strings.Join(slices.Compact(all), " ")
}

// LetRead keeps one entry for the space in the list, and leaves those of others as they are. Then it sees to it that the provider has read it.
//
// It has two halves: first the list is right (this function), and then it's in force (inForce). Each call does what it can, and gives TryAgain
// until both are done.
func (d *Driver) LetRead(ctx context.Context, _ drivers.Provider, space, namespace string) error {
	// 1. Read the list, and what the provider was last restarted with.
	found := &corev1.ConfigMap{}
	if err := d.kube.Get(ctx, types.NamespacedName{Namespace: system, Name: list}, found); err != nil {
		return kube(err, "to read the ConfigMap "+list)
	}
	text, has := found.Data[listFile]
	now, ok := parse(text)
	if !has || !ok {
		return drivers.Refused("Substrate's credential provider can't read %s in the ConfigMap %s. It was left as it is. Correct it by hand", listFile, list)
	}
	want := grant{Atespace: space, AllowedNamespaces: []string{namespace},
		SecretSelector: &selector{MatchLabels: map[string]string{"loopstrata.org/credential": "true"}}}
	var ours, others []grant
	for _, g := range now.Policies {
		if g.Atespace == space {
			ours = append(ours, g)
		} else {
			others = append(others, g)
		}
	}
	// Perhaps an earlier Org's with that name, whose sandboxes would read this one's Secrets.
	taken := slices.ContainsFunc(others, func(g grant) bool { return slices.Contains(g.AllowedNamespaces, namespace) })

	there := &appsv1.Deployment{}
	if err := d.kube.Get(ctx, types.NamespacedName{Namespace: system, Name: provider}, there); err != nil {
		return kube(err, "to read the Deployment "+provider)
	}
	// 2. Did somebody else change the list? Then nothing that's known about the provider still counts: a new series begins.
	wait, changed := d.share, false
	if found.Annotations[sum] != hash(text) || found.Annotations[series] == "" { // another's change, or the first time
		// This is written down also if the list is then refused. Otherwise nobody would know of it once that's corrected.
		wait, changed = d.settle, true
		found.Annotations = with(found.Annotations, series, rand.Text()[:10])
	}
	// 3. Put the space's entry in, if it isn't there as it should be.
	if !taken && !reflect.DeepEqual(ours, []grant{want}) {
		wait, changed = d.share, true
		now.Policies = append(others, want)
		if knows(there, found.Annotations[series], now.entry(space)) {
			// It was there, and is gone with our marks: somebody put an old copy of the ConfigMap back.
			found.Annotations = with(found.Annotations, series, rand.Text()[:10])
		}
		written, err := yaml.Marshal(now)
		if err != nil {
			return err // a bug
		}
		found.Data[listFile] = string(written)
	}
	// 4. Write the list, with the time from which the provider may restart.
	at, sound := dueAt(found, d.share)
	if changed || !sound {
		next := nextRestart(at, sound, wait, d.settle)
		found.Annotations = with(found.Annotations, due, next.UTC().Format(time.RFC3339Nano))
		found.Annotations = with(found.Annotations, sum, hash(found.Data[listFile]))
		// It's refused if somebody changed it meanwhile.
		if err := wrote(ctx, d.kube.Update(ctx, found), "to change the ConfigMap "+list); err != nil {
			return err
		}
		at = next
	}
	if taken {
		return &drivers.Error{Reason: "NotOurs", Message: "another atespace may read the Secrets in namespace " + namespace +
			". The list was left as it is. Remove that entry from the ConfigMap " + list + ", if it isn't needed any more"}
	}
	return d.inForce(ctx, there, now, space, found.Annotations[series], at)
}

// forget takes the space's entries off the list. The provider isn't restarted for that: the atespace is gone, and no other ever gets its name. The
// next restart, which another Org's LetRead does, brings the shorter list.
func (d *Driver) forget(ctx context.Context, space string) error {
	found := &corev1.ConfigMap{}
	if err := d.kube.Get(ctx, types.NamespacedName{Namespace: system, Name: list}, found); apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return kube(err, "to read the ConfigMap "+list)
	}
	text, has := found.Data[listFile]
	now, ok := parse(text)
	if !has || !ok {
		return drivers.Refused("Substrate's credential provider can't read %s in the ConfigMap %s. It was left as it is. Correct it by hand", listFile, list)
	}
	others := slices.DeleteFunc(slices.Clone(now.Policies), func(g grant) bool { return g.Atespace == space })
	if len(others) == len(now.Policies) {
		return nil
	}
	wait := d.share
	if found.Annotations[sum] != hash(text) || found.Annotations[series] == "" { // another's change, as in LetRead
		wait = d.settle
		found.Annotations = with(found.Annotations, series, rand.Text()[:10])
	}
	written, err := yaml.Marshal(grants{Policies: others})
	if err != nil {
		return err // a bug
	}
	found.Data[listFile] = string(written)
	at, sound := dueAt(found, d.share)
	found.Annotations = with(found.Annotations, due, nextRestart(at, sound, wait, d.settle).UTC().Format(time.RFC3339Nano))
	found.Annotations = with(found.Annotations, sum, hash(found.Data[listFile]))
	return wrote(ctx, d.kube.Update(ctx, found), "to change the ConfigMap "+list)
}

// nextRestart is when the provider may restart after a change. at is the time that's set already, if sound says that it makes sense.
//
// If a change waits already, this one goes with it. But a pod that starts at once could still get the list without this one, from the
// kubelet's copy. So there's always a moment, settle, between a write and the restart.
func nextRestart(at time.Time, sound bool, wait, settle time.Duration) time.Time {
	next := time.Now().Add(wait)
	if sound && at.After(time.Now()) && at.Before(next) {
		next = at
	}
	if soon := time.Now().Add(settle); next.Before(soon) {
		next = soon
	}
	return next
}

// dueAt is when the provider may restart, and whether that time makes sense.
func dueAt(l *corev1.ConfigMap, share time.Duration) (time.Time, bool) {
	at, err := time.Parse(time.RFC3339Nano, l.Annotations[due])
	return at, err == nil && time.Until(at) <= share+clocks
}

// with sets an annotation, also where there are none yet.
func with(annotations map[string]string, key, value string) map[string]string {
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[key] = value
	return annotations
}

// knows says whether the provider was restarted with this entry, in this series.
func knows(d *appsv1.Deployment, series, entry string) bool {
	marks := strings.Fields(d.Spec.Template.Annotations[read])
	return len(marks) > 0 && marks[0] == series && slices.Contains(marks[1:], entry)
}

// inForce says whether the provider has read the space's entry, and restarts it if that's due for this one or for another.
func (d *Driver) inForce(ctx context.Context, there *appsv1.Deployment, now grants, space, series string, at time.Time) error {
	was, want := there.Spec.Template.Annotations[read], now.marks(series)
	if was == want || time.Now().Before(at) {
		if !knows(there, series, now.entry(space)) {
			return &drivers.Error{Reason: "NoAnswer", Again: true, After: max(time.Until(at), time.Second),
				Message: "the Org's Secrets can be read once Substrate's credential provider has restarted. It waits a minute for changes of other Orgs, and a little longer while more come"}
		}
		if !restarted(there) {
			return drivers.TryAgain("Substrate's credential provider isn't ready, or still restarts")
		}
		return nil // if the list has another's change that waits, it has nothing to do with this space
	}
	before := there.DeepCopy()
	there.Spec.Template.Annotations = with(there.Spec.Template.Annotations, read, want)
	if err := wrote(ctx, d.kube.Patch(ctx, there, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})), "to restart the Deployment "+provider); err != nil {
		return err
	}
	return drivers.TryAgain("Substrate's credential provider restarts")
}

// restarted says whether all pods are of the newest kind, and answer.
func restarted(d *appsv1.Deployment) bool {
	wanted := int32(1)
	if d.Spec.Replicas != nil {
		wanted = *d.Spec.Replicas
	}
	s := d.Status
	return wanted > 0 && s.ObservedGeneration >= d.Generation && s.Replicas <= s.UpdatedReplicas && s.AvailableReplicas >= wanted
}

// wrote is kube after a change. After a conflict, nothing was changed, so the log has no line.
func wrote(ctx context.Context, err error, what string) error {
	conflict := apierrors.IsConflict(err)
	if err != nil {
		err = kube(err, what)
	}
	if !conflict {
		drivers.Changed(ctx, "substrate", strings.TrimPrefix(what, "to "), err)
	}
	return err
}

// kube is what the API server's answer means here. Its words go nowhere.
func kube(err error, what string) error {
	switch {
	case apierrors.IsNotFound(err):
		return drivers.Refused("there's nothing %s: install Substrate 1.1.0 with its credential provider for Kubernetes", what)
	case apierrors.IsForbidden(err), apierrors.IsInvalid(err):
		return drivers.Refused("the API server refuses the controller %s: install policies/controller-substrate.yaml", what)
	case apierrors.IsConflict(err):
		return drivers.TryAgain("something changed while the controller tried %s", what)
	default:
		return drivers.TryAgain("the API server gave no answer %s", what)
	}
}
