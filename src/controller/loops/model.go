package loops

import (
	"context"
	"errors"
	"fmt"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/status"
)

// Model says whether a Model's provider can serve it. The Platform's loop asks the provider, and its answer wakes this one. So many Models at one
// provider ask it once, and one that's slow holds up no Model of another.
var Model = engine.For("model", model, &v1alpha1.Platform{}, &v1alpha1.Org{})

func model(ctx context.Context, k *engine.Kit, m *v1alpha1.Model) (time.Duration, error) {
	judged, err := k.Check(ctx, m)
	if err != nil {
		return 0, err
	}
	if _, wrong := judged["Available"]; !wrong {
		if err := serves(ctx, k, m.Spec.Provider, judged); err != nil {
			return 0, err
		}
	}
	judged.True(status.Ready)
	return 10 * time.Minute, k.WriteStatus(ctx, m, m, judged)
}

// serves judges Available. The error is the API server's.
func serves(ctx context.Context, k *engine.Kit, name string, judged engine.Judged) error {
	platform, orgs := &v1alpha1.Platform{}, &v1alpha1.OrgList{}
	if err := errors.Join(k.Get(ctx, client.ObjectKey{Name: "default"}, platform), k.List(ctx, orgs)); err != nil {
		return err
	}
	p, err := provider(ctx, k, platform, name)
	if e, ours := errors.AsType[*drivers.Error](err); ours {
		judged.False("Available", e.Reason, e.Message)
		return nil
	} else if err != nil {
		return err
	}
	refused := 0
	for _, o := range orgs.Items {
		if o.Spec.Use != nil && maySignIn(platform, name, o.Spec.Use.Models, p.Credential) != nil {
			refused++
		}
	}
	if refused > 0 { // how many, and not which: everyone sees a Model
		judged.False("Available", "HostNotAllowed", fmt.Sprintf("provider %s: its Secret doesn't name the host of %d Orgs' own model gateway", name, refused))
		return nil
	}

	// If it isn't known, this stays NotChecked until the Platform's loop is done.
	if known, err := answers(platform, name); known {
		_ = judged.Judge("Available", err) // the Platform's status wakes this loop
	}
	return nil
}
