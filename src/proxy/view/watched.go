package view

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/metadata"
)

const (
	watchFor   = 5 * time.Minute // then a new one starts, in case the old one is broken and silent
	watchAgain = time.Second     // after one that ended
)

// watched is a kind that the view follows: a watch brings a change at once, and the lists show what the watch missed.
type watched[T any] struct {
	view   *View
	kind   string
	full   dynamic.ResourceInterface  // the objects
	names  metadata.ResourceInterface // only their metadata. Not needed with whole
	labels string                     // a selector, for the lists and the watch
	whole  bool                       // each list has the objects. Otherwise only the first has
	wants  func(name string) bool     // nil for all
	read   func(*unstructured.Unstructured) *T
	// changed is told of each change, for the log. It may be nil.
	changed func(key types.NamespacedName, was, is *T)

	table  table[T]      // the view's lock guards it
	listed chan struct{} // closed after the first list
}

// round asks for a list and applies it. No resourceVersion is given, so the API server answers with its newest state.
func (w *watched[T]) round(ctx context.Context) error {
	v, items, err := w.list(ctx)
	if err != nil {
		return fmt.Errorf("to list %s: %w", w.kind, err)
	}
	w.view.mu.RLock()
	unread := w.table.unread(items)
	w.view.mu.RUnlock()
	for _, key := range unread {
		// Each is applied as soon as it's read. So if there's no time for all of them, the next round has less to do.
		if err := w.again(ctx, key); err != nil {
			return fmt.Errorf("to read one of %s: %w", w.kind, err)
		}
	}

	w.view.mu.Lock()
	defer w.view.mu.Unlock()
	before, first := w.table.entries, w.table.list == 0
	if err := w.table.apply(v, items); err != nil {
		return fmt.Errorf("to list %s: %w", w.kind, err)
	}
	if first {
		close(w.listed)
	}
	if w.changed != nil {
		for key, e := range w.table.entries {
			if was := before[key]; was.version != e.version {
				w.changed(key, was.object, e.object)
			}
		}
		for key, was := range before {
			if _, there := w.table.entries[key]; !there {
				w.changed(key, was.object, nil)
			}
		}
	}
	return nil
}

// list is a list's version, and what's in it: the objects, or only their versions.
func (w *watched[T]) list(ctx context.Context) (version, map[types.NamespacedName]entry[T], error) {
	w.view.mu.RLock()
	whole := w.whole || w.table.list == 0
	w.view.mu.RUnlock()
	items, options := map[types.NamespacedName]entry[T]{}, metav1.ListOptions{LabelSelector: w.labels}
	add := func(o metav1.Object, read func() *T) error {
		if w.wants != nil && !w.wants(o.GetName()) {
			return nil
		}
		v, err := versionOf(o.GetResourceVersion())
		items[keyOf(o)] = entry[T]{v, read()}
		return err
	}
	if whole {
		l, err := w.full.List(ctx, options)
		if err != nil {
			return 0, nil, err
		}
		for i := range l.Items {
			if err := add(&l.Items[i], func() *T { return w.read(&l.Items[i]) }); err != nil {
				return 0, nil, err
			}
		}
		v, err := versionOf(l.GetResourceVersion())
		return v, items, err
	}
	l, err := w.names.List(ctx, options)
	if err != nil {
		return 0, nil, err
	}
	for i := range l.Items {
		if err := add(&l.Items[i], func() *T { return nil }); err != nil {
			return 0, nil, err
		}
	}
	v, err := versionOf(l.GetResourceVersion())
	return v, items, err
}

// again reads an object that a list of metadata named. If it's gone since, the list has nothing to show for it.
func (w *watched[T]) again(ctx context.Context, key types.NamespacedName) error {
	full := w.full
	if key.Namespace != "" {
		if n, ok := full.(dynamic.NamespaceableResourceInterface); ok {
			full = n.Namespace(key.Namespace)
		}
	}
	u, err := full.Get(ctx, key.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	v, err := versionOf(u.GetResourceVersion())
	if err != nil {
		return err
	}
	w.event(key, v, w.read(u))
	return nil
}

func (w *watched[T]) event(key types.NamespacedName, v version, object *T) {
	w.view.mu.Lock()
	defer w.view.mu.Unlock()
	was := w.table.get(key)
	if w.table.event(key, v, object) && w.changed != nil {
		w.changed(key, was, object)
	}
}

// follow watches until the context ends. A watch that ends or fails starts again from the newest list. So it can bring what's known already,
// which changes nothing.
func (w *watched[T]) follow(ctx context.Context) {
	select {
	case <-w.listed:
	case <-ctx.Done():
	}
	for ctx.Err() == nil {
		if err := w.watch(ctx); err != nil && ctx.Err() == nil {
			w.view.log.Warn("a watch ended", "kind", w.kind, "error", err)
		}
		select {
		case <-time.After(watchAgain):
		case <-ctx.Done():
		}
	}
}

func (w *watched[T]) watch(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, watchFor+30*time.Second) // if the API server doesn't end it
	defer cancel()
	w.view.mu.RLock()
	from := w.table.list
	w.view.mu.RUnlock()
	seconds := int64(watchFor / time.Second)
	events, err := w.full.Watch(ctx, metav1.ListOptions{LabelSelector: w.labels, ResourceVersion: fmt.Sprint(from), TimeoutSeconds: &seconds})
	if err != nil {
		return err
	}
	defer events.Stop()
	for e := range events.ResultChan() {
		if e.Type == watch.Error {
			return apierrors.FromObject(e.Object) // such as a version that the API server no longer has. The next list has a newer one
		}
		u, ok := e.Object.(*unstructured.Unstructured)
		if !ok {
			return fmt.Errorf("an event has a %T", e.Object)
		}
		if w.wants != nil && !w.wants(u.GetName()) {
			continue
		}
		v, err := versionOf(u.GetResourceVersion())
		if err != nil {
			return err
		}
		var object *T
		if e.Type != watch.Deleted {
			object = w.read(u)
		}
		w.event(keyOf(u), v, object)
	}
	return nil
}

func keyOf(o metav1.Object) types.NamespacedName {
	return types.NamespacedName{Namespace: o.GetNamespace(), Name: o.GetName()}
}

// readAs reads a resource as a Go type. It's nil if that's impossible, and then the view has nothing for that name.
func readAs[T any](u *unstructured.Unstructured) *T {
	u.SetManagedFields(nil) // large, and nobody asks for them
	b, err := json.Marshal(u.Object)
	if err != nil {
		return nil
	}
	o := new(T)
	if json.Unmarshal(b, o) != nil {
		return nil
	}
	return o
}
