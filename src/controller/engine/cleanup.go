package engine

import (
	"context"
	"errors"
	"time"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/catalogue"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/status"
)

// Finalizer keeps a deleted resource until the controller has cleaned up. A person may remove it from a resource that's being deleted, if a
// provider is gone for ever.
const Finalizer = "loopstrata.org/cleanup"

const (
	deleting        = "Deleting"
	deletionBlocked = "DeletionBlocked"
	namespaceInUse  = "NamespaceInUse"
	// blockedLooks is how often a deletion is tried again that somebody must help with.
	blockedLooks = 30 * time.Second
)

// CleanUp takes the next step to undo what a loop made for a resource. Each step can be done twice: after a crash it starts again from the first.
// It may change the other fields of the resource's status, such as an address that's no longer there.
//
// It's done when it returns no error and `waits` is empty. Otherwise `waits` says for people what it waits for, and it's called again after `again`.
// An *Error says what blocks it, and names the provider.
//
// What has another owner's mark, or none, stays as it is, and holds nothing up: it isn't the resource's.
type CleanUp[T v1alpha1.Object] func(ctx context.Context, k *Kit, o T) (waits string, again time.Duration, err error)

// step does one step, and says in the first condition how far it is. When all is done, it lets the resource go.
func (c CleanUp[T]) step(ctx context.Context, k *Kit, o T) (time.Duration, error) {
	after := o.DeepCopyObject().(T)
	waits, again, err := c(ctx, k, after)
	blocked, is := errors.AsType[*drivers.Error](err)
	if err != nil && !is {
		return 0, err
	}
	if err == nil && waits == "" {
		if err := k.finalizer(ctx, o, controllerutil.RemoveFinalizer); client.IgnoreNotFound(err) != nil {
			return 0, err
		}
		ctrl.LoggerFrom(ctx).Info("cleaned up, so the resource goes")
		return 0, nil
	}
	kind, err := kindOf(o)
	if err != nil {
		return 0, err
	}
	says := status.Judged{Status: status.Unknown, Reason: deleting, Message: "it's being deleted: " + waits}
	if blocked != nil {
		says = status.Judged{Status: status.False, Reason: deletionBlocked, Message: "it's being deleted, and that waits: " + blocked.Message}
		if blocked.Reason == namespaceInUse { // a person decides, and no provider is the cause
			says.Reason = namespaceInUse
		}
	}
	if err := k.WriteStatus(ctx, o, after, Judged{catalogue.TheModel().Conditions[kind][0]: says}); err != nil {
		return 0, err
	}
	switch {
	case blocked != nil && blocked.Again:
		return 0, blocked
	case again == 0:
		again = blockedLooks
	}
	return again, nil
}

// finalizer adds the Finalizer or takes it away, if that changes something. It's an error (a conflict) if the resource changed since it was read.
// It sends nothing else of the resource, so a field that this program doesn't know stays.
func (k *Kit) finalizer(ctx context.Context, o client.Object, change func(client.Object, string) bool) error {
	before := o.DeepCopyObject().(client.Object)
	if !change(o, Finalizer) {
		return nil
	}
	return k.Patch(ctx, o, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}
