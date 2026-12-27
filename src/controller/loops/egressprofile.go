package loops

import (
	"context"
	"errors"
	"slices"
	"time"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/status"
)

// EgressProfile says whether a profile is valid, and counts the Agents that use it. Without a Platform nothing is checked, so that wakes it too.
var EgressProfile = engine.For("egressprofile", egressProfile, &v1alpha1.Platform{}, &v1alpha1.Agent{}, &v1alpha1.Org{})

func egressProfile(ctx context.Context, k *engine.Kit, e *v1alpha1.EgressProfile) (time.Duration, error) {
	judged, err := k.Check(ctx, e)
	if err != nil {
		return 0, err
	}
	// The schema refuses an IP address, and a name in the cluster. Which Services an internal profile may name depends on the Org, so each
	// Agent that uses it is checked (checks.Outside).
	judged.True("Valid")
	judged.True(status.Ready)

	agents, orgs := &v1alpha1.AgentList{}, &v1alpha1.OrgList{}
	if err := errors.Join(k.List(ctx, agents), k.List(ctx, orgs)); err != nil {
		return 0, err
	}
	byDefault := map[string]bool{}
	for _, o := range orgs.Items {
		byDefault[o.Name] = slices.Contains(o.Spec.DefaultEgress, e.Name)
	}
	var used int64
	for _, a := range agents.Items {
		if slices.Contains(a.Spec.Egress, e.Name) || len(a.Spec.Egress) == 0 && byDefault[a.Namespace] {
			used++
		}
	}
	after := e.DeepCopyObject().(*v1alpha1.EgressProfile)
	after.Status.UsedBy = &used
	return 10 * time.Minute, k.WriteStatus(ctx, e, after, judged)
}
