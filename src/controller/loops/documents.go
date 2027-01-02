package loops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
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
	// presentAnnotation is on the copy that counts, with a number. If two have it, the higher number counts. So one write is enough to make another
	// copy the present one, and a stop between two writes leaves no doubt. A copy without it is only there for a gateway that may still use it.
	presentAnnotation = "loopstrata.org/present"
	// copyLooks is how often the copies of Tools that are gone are looked for. A Tool that's deleted wakes the loop at once.
	copyLooks = 10 * time.Minute
)

// copyName is a copy's name. It has the Tool's uid, so that two Tools never share one, and the copy's whole hash.
func copyName(tool types.UID, hash string) string { return "openapi-" + string(tool) + "-" + hash }

// present is the number that says that a copy counts. It's 0 for one that doesn't.
func present(c client.Object) int {
	n, err := strconv.Atoi(c.GetAnnotations()[presentAnnotation])
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// keepCopy keeps what was read for a Tool, as its present copy. One that's there already is used only if it has the Tool's mark. If its data isn't
// the copy, or could be changed, it's made again.
func keepCopy(ctx context.Context, k *engine.Kit, t *v1alpha1.Tool, read reader.Read) error {
	name := copyName(t.UID, read.Hash)
	copies, err := copiesOf(ctx, k, client.MatchingLabels{engine.OwnerLabel: string(t.UID)})
	if err != nil {
		return err
	}
	others := 0 // the highest number of another copy
	for i := range copies {
		if copies[i].Name != name {
			others = max(others, present(&copies[i]))
		}
	}
	there := &corev1.ConfigMap{}
	err = k.Live.Get(ctx, types.NamespacedName{Namespace: k.Namespace, Name: name}, there)
	if err == nil {
		if err := engine.Ours(there, t.UID, "ConfigMap "+name); err != nil {
			return err
		}
		if there.Immutable != nil && *there.Immutable && len(there.Data) == 1 && there.Data[documentKey] == string(read.Document) &&
			there.Labels[documentLabel] == documentFormat && there.Labels[engine.OrgLabel] == t.Namespace && there.DeletionTimestamp.IsZero() {
			if present(there) > others {
				return nil
			}
			// The document is again as it was before. Only the data can't change.
			if there.Annotations == nil {
				there.Annotations = map[string]string{}
			}
			there.Annotations[presentAnnotation] = strconv.Itoa(others + 1)
			return k.Update(ctx, there)
		}
		err = k.Delete(ctx, there, client.Preconditions{UID: &there.UID, ResourceVersion: &there.ResourceVersion})
	}
	if client.IgnoreNotFound(err) != nil {
		return err
	}
	return k.Create(ctx, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: k.Namespace,
			Labels:      map[string]string{engine.OwnerLabel: string(t.UID), engine.OrgLabel: t.Namespace, documentLabel: documentFormat},
			Annotations: map[string]string{toolAnnotation: t.Namespace + "/" + t.Name, presentAnnotation: strconv.Itoa(others + 1)}},
		Immutable: new(true),
		Data:      map[string]string{documentKey: string(read.Document)},
	})
}

// dropCopies deletes a Tool's copies but the one with the hash `but`, or all of them if that's empty. One that a gateway may still use stays, and
// doesn't count any more. The next time that the document is read, the loop looks at it again. `found` is what the loop has just said that it found. If
// the API server's Tool doesn't say so, the loop read an old one in memory: then nothing is deleted, and it runs again.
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
	return dropUnused(ctx, k, copies)
}

// dropUnused deletes the copies that no gateway's record names. The others stop counting. The one that counts goes last: if the controller stops
// in between, no earlier copy counts again.
func dropUnused(ctx context.Context, k *engine.Kit, copies []metav1.PartialObjectMetadata) error {
	used, err := usedCopies(ctx, k)
	if err != nil {
		return err
	}
	slices.SortStableFunc(copies, func(a, b metav1.PartialObjectMetadata) int { return present(&a) - present(&b) })
	for i := range copies {
		if used[copies[i].Name] {
			err = retireCopy(ctx, k, &copies[i])
		} else {
			err = dropCopy(ctx, k, &copies[i])
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// usedCopies is the name of each copy that a gateway's record names, as live or as being deployed.
func usedCopies(ctx context.Context, k *engine.Kit) (map[string]bool, error) {
	list := &corev1.ConfigMapList{}
	if err := k.Live.List(ctx, list, client.InNamespace(k.Namespace), client.HasLabels{gatewayLabel}); err != nil {
		return nil, err
	}
	used := map[string]bool{}
	for i := range list.Items {
		var r orgRecord
		if !read(&list.Items[i], &r) {
			continue // the gateways' loop doesn't use it either
		}
		for _, p := range r.Parts {
			if p == nil {
				continue
			}
			for _, rules := range []*orgRules{p.Live, p.Deploying} {
				if rules == nil {
					continue
				}
				for _, t := range rules.Rules.Tools {
					if t.API != nil {
						used[copyName(t.UID, t.API.Hash)] = true
					}
				}
			}
		}
	}
	return used, nil
}

// retireCopy makes a copy count no more. Its data stays.
func retireCopy(ctx context.Context, k *engine.Kit, c *metav1.PartialObjectMetadata) error {
	if _, marked := c.Annotations[presentAnnotation]; !marked {
		return nil
	}
	cm := &corev1.ConfigMap{}
	if err := k.Live.Get(ctx, client.ObjectKeyFromObject(c), cm); err != nil {
		return client.IgnoreNotFound(err)
	}
	if cm.UID != c.UID || cm.ResourceVersion != c.ResourceVersion {
		return apierrors.NewConflict(schema.GroupResource{Resource: "configmaps"}, c.Name, errors.New("it changed meanwhile"))
	}
	delete(cm.Annotations, presentAnnotation)
	return k.Update(ctx, cm)
}

// goneTools deletes the copies of Tools that are gone. toolGone does so before a Tool goes. This is for one whose finalizer a person removed, or
// that never had it. A Tool that's made again under its name has another uid, and gets nothing of the first one's.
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
	gone := slices.DeleteFunc(copies, func(c metav1.PartialObjectMetadata) bool { return there[c.Labels[engine.OwnerLabel]] })
	if len(gone) == 0 {
		return copyLooks, nil
	}
	return copyLooks, dropUnused(ctx, k, gone)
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
	if client.IgnoreNotFound(err) == nil {
		apis.Delete(c.UID)
	}
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

// apis has, by its ConfigMap's uid, what each copy says that the operations do. A copy is immutable, so it's read only once.
var apis sync.Map

// apisOf is what the present copies say that each Tool's operations do, by the Tool's uid, for the Tools of one Org. One without a present copy,
// or whose copy can't be used, isn't there: nobody knows what a call of it does. A copy that's kept only for a gateway never counts here.
func apisOf(ctx context.Context, k *engine.Kit, org string, tools []v1alpha1.Tool) (map[types.UID]drivers.API, error) {
	out := map[types.UID]drivers.API{}
	if !slices.ContainsFunc(tools, func(t v1alpha1.Tool) bool { return t.Spec.Backend.OpenAPI != nil }) {
		return out, nil
	}
	copies, err := copiesOf(ctx, k, client.MatchingLabels{engine.OrgLabel: org})
	if err != nil {
		return nil, err
	}
	counts := map[types.UID]*metav1.PartialObjectMetadata{}
	for i := range copies {
		tool := types.UID(copies[i].Labels[engine.OwnerLabel])
		if n := present(&copies[i]); n > 0 && (counts[tool] == nil || n > present(counts[tool])) {
			counts[tool] = &copies[i]
		}
	}
	for _, t := range tools {
		if t.Spec.Backend.OpenAPI == nil || counts[t.UID] == nil {
			continue
		}
		api, err := apiIn(ctx, k, counts[t.UID])
		if apierrors.IsNotFound(err) {
			continue // it was deleted since
		} else if err != nil {
			return nil, err
		}
		if api.Server != "" {
			out[t.UID] = api
		}
	}
	return out, nil
}

// documentOf is the text of one copy that copiesOf listed, for a gateway's driver. It's nil if the copy is gone since, can still change, or isn't
// what the hash says. So its caller may remember it by the copy's uid.
func documentOf(ctx context.Context, k *engine.Kit, c *metav1.PartialObjectMetadata, hash string) ([]byte, error) {
	cm := &corev1.ConfigMap{}
	if err := k.Live.Get(ctx, client.ObjectKeyFromObject(c), cm); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	document := []byte(cm.Data[documentKey])
	if sum := sha256.Sum256(document); cm.UID != c.UID || cm.Immutable == nil || !*cm.Immutable || hex.EncodeToString(sum[:]) != hash {
		return nil, nil
	}
	return document, nil
}

// apiIn reads one copy. Its result is empty if the ConfigMap isn't as keepCopy writes it: only the API server's own rules protect it.
func apiIn(ctx context.Context, k *engine.Kit, c *metav1.PartialObjectMetadata) (drivers.API, error) {
	if api, known := apis.Load(c.UID); known {
		return api.(drivers.API), nil
	}
	cm := &corev1.ConfigMap{}
	if err := k.Live.Get(ctx, client.ObjectKeyFromObject(c), cm); err != nil {
		return drivers.API{}, err
	}
	if cm.UID != c.UID {
		return drivers.API{}, apierrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, c.Name)
	}
	document := []byte(cm.Data[documentKey])
	sum := sha256.Sum256(document)
	hash := hex.EncodeToString(sum[:])
	if cm.Immutable == nil || !*cm.Immutable || cm.Labels[documentLabel] != documentFormat ||
		cm.Name != copyName(types.UID(cm.Labels[engine.OwnerLabel]), hash) {
		return drivers.API{}, nil // not remembered: it can still change
	}
	api, err := reader.APIOf(ctx, document)
	if ctx.Err() != nil {
		return drivers.API{}, ctx.Err()
	} else if err != nil {
		api = drivers.API{}
	}
	api.Hash = hash
	apis.Store(cm.UID, api)
	return api, nil
}
