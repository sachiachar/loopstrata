package loops

import (
	"context"
	"slices"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
)

// staying is the Tools without those that are being deleted. Nobody gets an operation of these any more.
func staying(tools []v1alpha1.Tool) []v1alpha1.Tool {
	return slices.DeleteFunc(tools, func(t v1alpha1.Tool) bool { return !t.DeletionTimestamp.IsZero() })
}

// toolGone waits until no copy of a gateway has the Tool, and then deletes the copies of its document. The gateways' loop sees the deletion too, and
// leaves the Tool out of its next deploy: docs/CONTROLLER.md#deleting-and-cleaning-up.
func toolGone(ctx context.Context, k *engine.Kit, t *v1alpha1.Tool) (string, time.Duration, error) {
	first := len(t.Status.Found) > 0
	t.Status.Found = nil
	o, platform := &v1alpha1.Org{}, &v1alpha1.Platform{}
	if err := k.Live.Get(ctx, types.NamespacedName{Name: t.Namespace}, o); apierrors.IsNotFound(err) {
		return "", 0, nil // the gateways' loop takes all away that an Org had, and goneTools deletes the copies
	} else if err != nil {
		return "", 0, err
	}
	if first {
		// The gateways' loop can have read the Tool just before its deletion, and not have written yet that it deploys it. So the records count from
		// the next look on. The status keeps that this one was made.
		return "the gateways take it away", deployLooks, nil
	}
	has := func(rules *orgRules) bool {
		return rules != nil && slices.ContainsFunc(rules.Rules.Tools, func(at drivers.Tool) bool { return at.Name == t.Name })
	}
	given, err := gatewaysWhere(ctx, k, o, func(_ *orgRecord, part string, p *orgPart) bool {
		return part == "tools" && (p.Replaced || has(p.Live) || has(p.Deploying))
	})
	if err != nil {
		return "", 0, err
	}
	if len(given) > 0 {
		if err := client.IgnoreNotFound(k.Get(ctx, types.NamespacedName{Name: "default"}, platform)); err != nil {
			return "", 0, err
		}
		said, blocked, err := whyGiven(ctx, k, platform, t.DeletionTimestamp.Time, "the Tool", given)
		if err != nil {
			return "", 0, err
		}
		if blocked {
			return "", deployLooks, &drivers.Error{Reason: "NotLive", Message: said}
		}
		return said, deployLooks, nil
	}
	copies, err := copiesOf(ctx, k, client.MatchingLabels{engine.OwnerLabel: string(t.UID)})
	if err != nil || len(copies) == 0 {
		return "", 0, err
	}
	return "", 0, dropUnused(ctx, k, copies)
}
