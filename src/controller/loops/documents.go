package loops

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/reader"
)

// The trimmed copies of the Tools' OpenAPI documents, each in a ConfigMap of the controller's namespace: docs/CONTROLLER.md#the-trimmed-copy.
// The reader's client checked a copy before it comes here. An Org's team can't reach this namespace, so the copy stays as it was checked.

const (
	// documentLabel is on each copy, with the format that it has. The records of the gateways and the policies don't have it.
	documentLabel  = "loopstrata.org/document"
	documentFormat = "openapi-1"
	// documentKey is the key of the copy in its ConfigMap.
	documentKey = "openapi.json"
	// toolAnnotation says for people whose copy it is, as <org>/<name>. Nothing reads it: the owner mark has the Tool's uid.
	toolAnnotation = "loopstrata.org/tool"
	// copyLooks is how often the copies of Tools that are gone are looked for. A Tool that's deleted wakes the loop at once.
	copyLooks = 10 * time.Minute
)

// copyName is a copy's name. It has the Tool's uid, so that two Tools never share one, and the copy's whole hash.
func copyName(tool types.UID, hash string) string { return "openapi-" + string(tool) + "-" + hash }

// keepCopy keeps what was read for a Tool. One that's there already is used only if it has the Tool's mark. If its data isn't the copy, or could
// be changed, it's made again.
func keepCopy(ctx context.Context, k *engine.Kit, t *v1alpha1.Tool, read reader.Read) error {
	name := copyName(t.UID, read.Hash)
	there := &corev1.ConfigMap{}
	err := k.Live.Get(ctx, types.NamespacedName{Namespace: k.Namespace, Name: name}, there)
	if err == nil {
		if err := engine.Ours(there, t.UID, "ConfigMap "+name); err != nil {
			return err
		}
		if there.Immutable != nil && *there.Immutable && len(there.Data) == 1 && there.Data[documentKey] == string(read.Document) &&
			there.Labels[documentLabel] == documentFormat && there.DeletionTimestamp.IsZero() {
			return nil
		}
		err = k.Delete(ctx, there, client.Preconditions{UID: &there.UID, ResourceVersion: &there.ResourceVersion})
	}
	if client.IgnoreNotFound(err) != nil {
		return err
	}
	return k.Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: k.Namespace,
			Labels:      map[string]string{engine.OwnerLabel: string(t.UID), documentLabel: documentFormat},
			Annotations: map[string]string{toolAnnotation: t.Namespace + "/" + t.Name}},
		Immutable: new(true),
		Data:      map[string]string{documentKey: string(read.Document)},
	})
}

// dropCopies deletes a Tool's copies but the one with the hash `but`, or all of them if that's empty. No gateway uses a copy yet. `found` is
// what the loop has just said that it found. If the API server's Tool doesn't say so, the loop read an old one in memory: then nothing is deleted,
// and it runs again.
func dropCopies(ctx context.Context, k *engine.Kit, t *v1alpha1.Tool, found []string, but string) error {
	copies, err := copiesOf(ctx, k, client.MatchingLabels{engine.OwnerLabel: string(t.UID)})
	if err != nil {
		return err
	}
	if but != "" {
		copies = slices.DeleteFunc(copies, func(c metav1.PartialObjectMetadata) bool { return c.Name == copyName(t.UID, but) })
	}
	if len(copies) == 0 {
		return nil
	}
	// It's a list of one name, since the controller has no right to `get` a Tool.
	live := &v1alpha1.ToolList{}
	if err := k.Live.List(ctx, live, client.InNamespace(t.Namespace), client.MatchingFields{"metadata.name": t.Name}); err != nil {
		return err
	}
	if len(live.Items) == 0 {
		return nil // goneTools deletes them
	}
	now := live.Items[0]
	if now.UID != t.UID || now.Generation != t.Generation || !slices.Equal(now.Status.Found, found) {
		return apierrors.NewConflict(schema.GroupResource{Group: v1alpha1.GroupVersion.Group, Resource: "tools"}, t.Name, errors.New("it changed meanwhile"))
	}
	var failed error
	for i := range copies {
		failed = errors.Join(failed, dropCopy(ctx, k, &copies[i]))
	}
	return failed
}

// goneTools deletes the copies of Tools that are gone. A Tool has no finalizer before step 9 of the build order, so nothing else would. A Tool
// that's made again under its name has another uid, and gets nothing of the first one's.
func goneTools(ctx context.Context, k *engine.Kit, _ *v1alpha1.Platform) (time.Duration, error) {
	// The copies are read first. Each one's Tool was there before it, so a Tool that isn't in the later list is gone, and not new.
	copies, err := copiesOf(ctx, k)
	if err != nil || len(copies) == 0 {
		return copyLooks, err
	}
	tools := &v1alpha1.ToolList{}
	if err := k.Live.List(ctx, tools); err != nil {
		return 0, err
	}
	there := map[string]bool{}
	for _, t := range tools.Items {
		there[string(t.UID)] = true
	}
	var failed error
	for i := range copies {
		if !there[copies[i].Labels[engine.OwnerLabel]] {
			failed = errors.Join(failed, dropCopy(ctx, k, &copies[i]))
		}
	}
	return copyLooks, failed
}

// copiesOf lists the copies, without their data. It leaves out what isn't surely one of ours: its name must have the uid of its mark.
func copiesOf(ctx context.Context, k *engine.Kit, only ...client.ListOption) ([]metav1.PartialObjectMetadata, error) {
	list := &metav1.PartialObjectMetadataList{}
	list.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("ConfigMapList"))
	if err := k.Live.List(ctx, list, append(only, client.InNamespace(k.Namespace), client.HasLabels{documentLabel})...); err != nil {
		return nil, err
	}
	var out []metav1.PartialObjectMetadata
	for _, c := range list.Items {
		if mark := c.Labels[engine.OwnerLabel]; mark != "" && strings.HasPrefix(c.Name, copyName(types.UID(mark), "")) {
			out = append(out, c)
		}
	}
	return out, nil
}

func dropCopy(ctx context.Context, k *engine.Kit, c *metav1.PartialObjectMetadata) error {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: c.Name, Namespace: c.Namespace}}
	err := k.Delete(ctx, cm, client.Preconditions{UID: &c.UID, ResourceVersion: &c.ResourceVersion})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
