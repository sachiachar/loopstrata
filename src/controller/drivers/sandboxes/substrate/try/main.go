// Try runs the driver against a real Substrate, in a pod with the controller's account and rights. tests/cluster/driver.sh starts it.
// It isn't a part of the controller. It makes two atespaces, and entries in the credential provider's list. With an image, it also starts
// sandboxes. That image is this program too (agent.go).
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/sandboxes/substrate"
	"loopstrata.org/controller/engine"
)

var failed bool

func check(ok bool, what string, args ...any) {
	say := "ok    "
	if !ok {
		say, failed = "FAILED ", true
	}
	fmt.Println(say + fmt.Sprintf(what, args...))
}

func reason(err error) string {
	if e, ok := errors.AsType[*drivers.Error](err); ok {
		return e.Reason
	}
	return fmt.Sprint(err)
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "agent" {
		agent()
	}
	if len(os.Args) > 1 && os.Args[1] == "echo" {
		echo()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	kube, err := client.New(ctrl.GetConfigOrDie(), client.Options{Scheme: engine.Scheme()})
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	d, none := substrate.New(kube), drivers.Provider{}
	if len(os.Args) > 1 && os.Args[1] == "stranger" { // with an account that Substrate doesn't know
		err := d.Check(ctx, none)
		check(reason(err) == "Refused", "a stranger is refused: %v", err)
		_, err = d.KeepSpace(ctx, none, drivers.Org{Name: "stranger", UID: "00000000-0000"})
		check(reason(err) == "Refused", "and makes no atespace: %v", err)
		end()
	}
	err = d.Check(ctx, none)
	check(err == nil, "Substrate answers: %v", err)

	if len(os.Args) != 3 {
		fmt.Println("usage: try stranger | agent | echo | <stamp> <image>")
		os.Exit(2)
	}
	stamp := os.Args[1] // 8 characters. An atespace's name is never used twice
	one, two := "try-one-"+stamp, "try-two-"+stamp
	orgs := []drivers.Org{{Name: one, UID: types.UID(stamp + "-1")}, {Name: two, UID: types.UID(stamp + "-2")}}
	spaces := map[string]string{}
	for _, o := range orgs {
		for range 2 {
			space, err := d.KeepSpace(ctx, none, o)
			check(err == nil && space == o.Marked(), "the atespace of %s: %s %v", o.Name, space, err)
			spaces[o.Name] = space
		}
	}

	provider := func() *appsv1.Deployment {
		there := &appsv1.Deployment{}
		if err := kube.Get(ctx, types.NamespacedName{Namespace: "ate-system", Name: "k8s-credential-provider"}, there); err != nil {
			check(false, "the provider's Deployment: %v", err)
		}
		return there
	}
	before, began, last := provider().Generation, time.Now(), ""
	for waiting := true; waiting; {
		waiting = false
		for _, o := range orgs {
			err := d.LetRead(ctx, none, spaces[o.Name], o.Name)
			if err == nil {
				continue
			}
			if now := o.Name + ": " + err.Error(); reason(err) != "NoAnswer" || ctx.Err() != nil {
				check(false, "%s", now)
				end()
			} else if err.Error() != last {
				fmt.Printf("      after %3.0f s, %s\n", time.Since(began).Seconds(), now)
				last = err.Error()
			}
			waiting = true
		}
		if waiting {
			time.Sleep(time.Second)
		}
	}
	check(true, "both may read their Secrets after %.0f s", time.Since(began).Seconds())
	check(provider().Generation == before+1, "with one restart: generation %d, then %d", before, provider().Generation)
	for _, o := range orgs {
		check(d.LetRead(ctx, none, spaces[o.Name], o.Name) == nil, "again for %s", o.Name)
	}
	check(provider().Generation == before+1, "without another restart")
	err = d.LetRead(ctx, none, spaces[two], one)
	check(reason(err) == "NotOurs", "another Org's namespace: %v", err)

	there := provider()
	patch := client.MergeFrom(there.DeepCopy())
	there.Spec.Template.Spec.Containers[0].Image = "registry.example.net/another"
	err = kube.Patch(ctx, there, patch, client.DryRunAll)
	check(err != nil, "another image for the provider: %v", err)

	sandboxes(ctx, d, spaces[one], one, os.Args[2])
	end()
}

func end() {
	if failed {
		fmt.Println("FAILED")
		os.Exit(1)
	}
	fmt.Println("PASSED")
	os.Exit(0)
}
