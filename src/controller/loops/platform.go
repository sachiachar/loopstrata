package loops

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/runtime"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/catalogue"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/status"
)

// Platform asks every provider whether it answers. Nothing tells us of a Secret or a product that changes, so it looks again and again.
var Platform = engine.For("platform", platform)

const (
	// platformLooks is how often, if all is well.
	platformLooks = time.Minute
	// longestCheck is how long one provider may take to answer. They're asked at the same time, so a slow one holds up no other.
	longestCheck = 10 * time.Second
)

// laterParts is what a Platform can use and version 1 doesn't have.
var laterParts = []string{"code", "history", "memory", "state"}

func platform(ctx context.Context, k *engine.Kit, p *v1alpha1.Platform) (time.Duration, error) {
	judged, err := k.Check(ctx, p)
	if err != nil {
		return 0, err
	}
	use, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&p.Spec.Use)
	if err != nil {
		return 0, err
	}

	after, live := p.DeepCopyObject().(*v1alpha1.Platform), engine.Judged{}
	after.Status.Providers = map[string]v1alpha1.PlatformStatusProvider{}
	found, err := tryAll(ctx, k, p)
	if err != nil {
		return 0, err
	}
	for _, name := range slices.Sorted(maps.Keys(found)) {
		state := v1alpha1.PlatformStatusProvider{Ready: new(true)}
		for condition, wrong := range found[name] { // one at most
			state.Ready, state.Message = new(false), short(wrong.Message)
			live.False(condition, wrong.Reason, wrong.Message)
		}
		if driver := p.Spec.Providers[name].Driver; k.Drivers[driver] != nil {
			state.Features = catalogue.Drivers().Drivers[driver].Features
		}
		after.Status.Providers[name] = state
	}
	var later []string
	for _, part := range slices.Sorted(maps.Keys(use)) {
		name := use[part].(string)
		if slices.Contains(laterParts, part) {
			later = append(later, "use."+part)
		} else if driver := p.Spec.Providers[name].Driver; k.Drivers[driver] != nil && !k.Drivers.Has(driver, part) {
			live.False("DriversFound", "WrongPart", "use."+part+": this program's driver "+driver+" doesn't do that")
		}
	}

	// The shared checks find some of this too. What they say of a condition is enough, and `providers` has the rest.
	for condition, wrong := range live {
		if _, said := judged[condition]; !said {
			judged[condition] = wrong
		}
	}
	if len(later) > 0 {
		// This reason comes first, whatever else is wrong: before an upgrade, people look for it.
		old, more := judged["DriversFound"]
		judged["DriversFound"] = status.Judged{Status: status.False, Reason: "NotInThisVersion", Message: "version 1 doesn't have " + strings.Join(later, ", ")}
		if more {
			judged.False("DriversFound", old.Reason, old.Message)
		}
	}
	for _, condition := range []string{"DriversFound", "ConfigValid", "Reachable"} {
		judged.True(condition)
	}
	// The gateways' loop judges GatewaysDeployed, and writes only that. What it said for this spec stays.
	if _, said := judged["GatewaysDeployed"]; !said {
		for _, c := range p.Status.Conditions {
			if c.Type == "GatewaysDeployed" && c.ObservedGeneration == p.Generation && c.Reason != "Waiting" && c.Reason != "NotChecked" {
				judged["GatewaysDeployed"] = status.Judged{Status: c.Status, Reason: c.Reason, Message: c.Message}
			}
		}
	}
	judged.True(status.Ready)
	return soon(p.Status.Conditions, judged), k.WriteStatus(ctx, p, after, judged)
}

// soon is when to look again. While a provider doesn't answer, that's after 1 s, and then about twice as long each time. But it's never longer than
// usual: the engine's retries become rarer than that, and one provider that's down would hide for longer what happens to the others.
//
// If a condition before Reachable is False, a person must act first. Reachable is then only Waiting, so nothing says since when the provider is
// down, and it's the usual time.
func soon(old []status.Condition, judged engine.Judged) time.Duration {
	if judged["Reachable"].Reason != "NoAnswer" || judged["DriversFound"].Status != status.True || judged["ConfigValid"].Status != status.True {
		return platformLooks
	}
	for _, c := range old {
		if c.Type == "Reachable" && c.Status == status.False {
			since, _ := time.Parse(time.RFC3339, c.LastTransitionTime)
			return min(max(time.Since(since), time.Second), platformLooks)
		}
	}
	return time.Second
}

// short is a message for a provider's state. The condition has the whole of it.
func short(message string) string {
	const most = 1000
	if len(message) <= most {
		return message
	}
	return strings.ToValidUTF8(message[:most], "") + "…"
}

// tryAll asks every provider at the same time. For each it gives what's wrong, under the condition that this makes False: nothing if it's ready.
// The error is the API server's.
func tryAll(ctx context.Context, k *engine.Kit, p *v1alpha1.Platform) (map[string]engine.Judged, error) {
	var (
		all   sync.WaitGroup
		lock  sync.Mutex
		found = map[string]engine.Judged{}
		errs  []error
	)
	for name := range p.Spec.Providers {
		all.Go(func() {
			condition, answer := try(ctx, k, p, name)
			lock.Lock()
			defer lock.Unlock()
			if answer != nil && condition == "" {
				errs = append(errs, answer)
				return
			}
			found[name] = engine.Judged{}
			if answer == nil {
				return
			}
			_ = found[name].Judge(condition, answer) // `soon` decides when to try again
			wrong := found[name][condition]
			if about := "provider " + name + ": "; !strings.HasPrefix(wrong.Message, about) {
				wrong.Message = about + wrong.Message
				found[name][condition] = wrong
			}
		})
	}
	all.Wait()
	return found, errors.Join(errs...)
}

// try asks one provider. With an error it gives the condition that this makes False; none if the error is the API server's.
func try(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, name string) (condition string, err error) {
	driver := platform.Spec.Providers[name].Driver
	p, err := provider(ctx, k, platform, name)
	if e, ours := errors.AsType[*drivers.Error](err); ours && e.Reason == "DriverNotFound" {
		return "DriversFound", err
	} else if ours && e.Again { // its driver crashed
		return "Reachable", err
	} else if ours {
		return "ConfigValid", err
	} else if err != nil {
		return "", err
	}
	if servesModels(driver) {
		p.Credential = drivers.Credential{} // a model gateway signs in to it, and the controller doesn't
	}
	return "Reachable", engine.Ask(ctx, longestCheck, "check the provider "+name, func(ctx context.Context) error { return k.Drivers[driver].Check(ctx, p) })
}

// provider is one of the Platform's providers, if all that it needs is there. The Secret of a service that serves models must also name the
// Platform's model gateway, which gets the value.
func provider(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, name string) (drivers.Provider, error) {
	p, err := k.Provider(ctx, platform, name)
	if err != nil {
		return drivers.Provider{}, err
	}
	if err := maySignIn(platform, name, platform.Spec.Use.Models, p.Credential); err != nil {
		return drivers.Provider{}, err
	}
	return p, nil
}

// maySignIn says whether a model gateway may get the credential of a provider that serves models.
func maySignIn(platform *v1alpha1.Platform, name, gateway string, credential drivers.Credential) error {
	p, to := platform.Spec.Providers[name], platform.Spec.Providers[gateway].URL
	auth := catalogue.Drivers().AuthOf(map[string]any{"driver": p.Driver, "config": p.Config})
	if !servesModels(p.Driver) || auth == "none" || to == "" { // a gateway without a url isn't ConfigValid itself
		return nil
	}
	address, err := url.Parse(to)
	if err != nil { // not the error itself: it has the whole address
		return &drivers.Error{Reason: "HostNotAllowed", Message: "the url of provider " + gateway + " can't be read"}
	}
	return credential.Allows(address.Hostname())
}

// answers is what the Platform's loop found of a provider: nil, or an *Error. `known` is false while its status is about an older spec, which can
// have another address.
func answers(platform *v1alpha1.Platform, name string) (known bool, err error) {
	ready := platform.Status.Providers[name].Ready
	if platform.Status.ObservedGeneration != platform.Generation || ready == nil {
		return false, nil
	}
	if !*ready {
		return true, &drivers.Error{Reason: "NoAnswer", Message: "provider " + name + " isn't ready. The Platform's status says why"}
	}
	return true, nil
}

func servesModels(driver string) bool {
	return slices.Contains(catalogue.Drivers().Drivers[driver].Parts, "model-api")
}
