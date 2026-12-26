package agentgateway

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

// smallKinds are the kinds of a small gateway's objects, in the order that Deploy writes them: the NetworkPolicy before the pods.
var smallKinds = []struct{ apiVersion, kind string }{
	{"networking.k8s.io/v1", "NetworkPolicy"}, {"v1", "ConfigMap"}, {"v1", "Service"}, {"apps/v1", "Deployment"}}

func isSmall(o *unstructured.Unstructured) bool {
	return slices.ContainsFunc(smallKinds, func(k struct{ apiVersion, kind string }) bool {
		return k.kind == o.GetKind() && k.apiVersion == o.GetAPIVersion()
	})
}

// waits are how long Deploy waits for small gateways. The loop gives a deploy 20 s in all.
type waits struct {
	ready  time.Duration // for the new ones to start, before the first gateway sends them calls
	reach  time.Duration // after that, for each node to learn their address. Without it, 4 to 6 of 900 calls failed at a switch, on 25 Dec 2026
	settle time.Duration // for the copies of the first gateway to take the new addresses, before the old ones go
	gone   time.Duration // for the pods of the old ones to end, before their NetworkPolicy goes
	tick   time.Duration
}

var usualWaits = waits{ready: 6 * time.Second, reach: 1500 * time.Millisecond, settle: 2 * time.Second, gone: 6 * time.Second, tick: 200 * time.Millisecond}

// until asks again and again whether something is so, for a time at most. It says whether it became so.
func (w waits) until(ctx context.Context, most time.Duration, so func() bool) bool {
	for end := time.Now().Add(most); ; {
		if so() {
			return true
		}
		if !time.Now().Before(end) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(w.tick):
		}
	}
}

// putSmall writes the small gateways' objects. If one can't be written, the rest of its small gateway isn't either.
//
// `broken` is each small gateway that this driver can't write, and that trying again doesn't help, such as one over the namespace's quota. Its
// Tool must lose its route, and nothing else: an error of Deploy's would stop every Org's change. The error is one where trying again helps.
func (d *Driver) putSmall(ctx context.Context, objects []*unstructured.Unstructured) (broken map[string]bool, again error) {
	broken = map[string]bool{}
	skip := map[string]bool{}
	for _, k := range smallKinds {
		var of []*unstructured.Unstructured
		for _, o := range objects {
			if o.GetKind() == k.kind && isSmall(o) && !skip[o.GetName()] {
				of = append(of, o)
			}
		}
		for i, err := range each(of, func(o *unstructured.Unstructured) error { return d.putOne(ctx, o) }) {
			if err == nil {
				continue
			}
			n := of[i].GetName()
			skip[n] = true
			if e, ok := errors.AsType[*drivers.Error](err); ok && !e.Again {
				broken[n] = true
			} else {
				again = cmp.Or(again, err)
			}
		}
	}
	return broken, again
}

// putOne writes one object of a small gateway. Its name is made of what it holds, so one that's there is already right, unless somebody changed
// it: then it's put back. The API server adds defaults, so only what the driver sets is compared.
func (d *Driver) putOne(ctx context.Context, want *unstructured.Unstructured) error {
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	what := fmt.Sprintf("to write the %s %s", want.GetKind(), want.GetName())
	there := object(want.GetAPIVersion(), want.GetKind())
	err := d.kube.Get(ctx, client.ObjectKeyFromObject(want), there)
	if apierrors.IsNotFound(err) {
		return asked(d.kube.Create(ctx, want.DeepCopy()), what)
	}
	if err != nil {
		return asked(err, what)
	}
	if err := marked(there.GetLabels(), want.GetLabels(), fmt.Sprintf("The %s %s in the namespace %s", want.GetKind(), want.GetName(), want.GetNamespace())); err != nil {
		return err
	}
	same := within(want.Object["spec"], there.Object["spec"]) && reflect.DeepEqual(want.Object["data"], there.Object["data"]) &&
		maps.Equal(there.GetLabels(), want.GetLabels()) && there.GetAnnotations()[callsAnnotation] == want.GetAnnotations()[callsAnnotation]
	if same {
		return nil
	}
	if want.GetKind() != "Deployment" && want.GetKind() != "NetworkPolicy" {
		// A ConfigMap here can't be changed, and a Service has an address of its own.
		if err := d.remove(ctx, there, "to remove the changed "+want.GetKind()+" "+want.GetName()); err != nil {
			return err
		}
		return asked(d.kube.Create(ctx, want.DeepCopy()), what)
	}
	there.Object["spec"] = want.DeepCopy().Object["spec"]
	there.SetLabels(want.GetLabels())
	annotations := there.GetAnnotations()
	if v := want.GetAnnotations()[callsAnnotation]; v != "" {
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations[callsAnnotation] = v
		there.SetAnnotations(annotations)
	}
	return asked(d.kube.Update(ctx, there), what)
}

// within says whether everything in want is there too, as it is in want. A list must have the same length.
func within(want, there any) bool {
	switch w := want.(type) {
	case map[string]any:
		t, ok := there.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range w {
			if !within(v, t[k]) {
				return false
			}
		}
		return true
	case []any:
		t, ok := there.([]any)
		if !ok || len(t) != len(w) {
			return false
		}
		for i := range w {
			if !within(w[i], t[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(want, there)
}

// canWait says whether the first gateway may send a Tool's calls to its old small gateway a little longer, while the new one starts. It may only
// if nothing is taken away: each rule that's there is also a new one, and each call that the old one makes is approved now, with the same
// method, path and server. If the driver can't tell, it doesn't wait. `there` is the Tool's backend now, or nil.
func (d *Driver) canWait(ctx context.Context, s settings, backend, there, deployment *unstructured.Unstructured) bool {
	if there == nil {
		return false // nobody uses the Tool yet
	}
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	was := there.GetLabels()[smallLabel]
	if was == "" || was == backend.GetLabels()[smallLabel] || !ours(there.GetLabels(), backend.GetLabels()[gatewayLabel], "tools", backend.GetLabels()[ownerLabel]) {
		return false
	}
	rules := func(b *unstructured.Unstructured) []string {
		out, _, _ := unstructured.NestedStringSlice(b.Object, "spec", "policies", "mcp", "authorization", "policy", "matchExpressions")
		return out
	}
	old := object("apps/v1", "Deployment")
	if err := d.kube.Get(ctx, types.NamespacedName{Namespace: s.small.namespace, Name: was}, old); err != nil {
		return false
	}
	calls := func(o *unstructured.Unstructured) []string {
		return strings.Split(o.GetAnnotations()[callsAnnotation], ",")
	}
	return old.GetAnnotations()[callsAnnotation] != "" && len(rules(there)) > 0 &&
		allIn(rules(there), rules(backend)) && allIn(calls(old), calls(deployment))
}

func allIn(some, all []string) bool {
	return !slices.ContainsFunc(some, func(x string) bool { return !slices.Contains(all, x) })
}

// ready says whether a small gateway has a pod that's ready.
func (d *Driver) ready(ctx context.Context, s settings, name string) bool {
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	o := object("apps/v1", "Deployment")
	if err := d.kube.Get(ctx, types.NamespacedName{Namespace: s.small.namespace, Name: name}, o); err != nil {
		return false
	}
	n, _, _ := unstructured.NestedInt64(o.Object, "status", "availableReplicas")
	return n > 0
}

// pruneSmall removes the small gateways that the configuration doesn't have. The first gateway sends them no calls any more: Deploy has written
// that, and gives its copies a moment to take it. A copy that's cut off from agentgateway's controller doesn't take it, and its calls then fail.
//
// A pod that ends still answers for some seconds. So its NetworkPolicy goes only once no pod is left: without it, any pod could call it, without
// the first gateway's checks. If a pod doesn't end in time, such as on a node that's gone, the policy stays until a later deploy.
func (d *Driver) pruneSmall(ctx context.Context, s settings, provider string, wanted map[string]bool) error {
	labels := client.MatchingLabels{gatewayLabel: provider, partLabel: "tools"}
	list := func(apiVersion, kind string) (*unstructured.UnstructuredList, error) {
		found := &unstructured.UnstructuredList{}
		found.SetAPIVersion(apiVersion)
		found.SetKind(kind + "List")
		ctx, cancel := context.WithTimeout(ctx, longestCall)
		defer cancel()
		err := d.kube.List(ctx, found, client.InNamespace(s.small.namespace), labels)
		return found, asked(err, "to list the "+kind+"s of the small gateways")
	}
	settled := false
	var end time.Time // one limit for the pods of all of them
	for _, k := range slices.Backward(smallKinds) {
		found, err := list(k.apiVersion, k.kind)
		if err != nil {
			return err
		}
		for _, o := range found.Items {
			n := o.GetLabels()[smallLabel]
			if wanted[n] || n == "" || n != o.GetName() || !ours(o.GetLabels(), provider, "tools", "") {
				continue
			}
			if !settled && k.kind != "NetworkPolicy" {
				settled = true
				d.waits.until(ctx, d.waits.settle, func() bool { return false })
			}
			if k.kind == "NetworkPolicy" {
				if end.IsZero() {
					end = time.Now().Add(d.waits.gone)
				}
				if !d.waits.until(ctx, time.Until(end), func() bool { return d.noPods(ctx, s, n) }) {
					continue
				}
			}
			if err := d.remove(ctx, &o, "to remove the "+k.kind+" "+n); err != nil {
				return err
			}
		}
	}
	return nil
}

// noPods says whether a small gateway has no pod left, also none that's ending.
func (d *Driver) noPods(ctx context.Context, s settings, name string) bool {
	ctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	pods := &corev1.PodList{}
	err := d.kube.List(ctx, pods, client.InNamespace(s.small.namespace), client.MatchingLabels{smallLabel: name})
	return err == nil && len(pods.Items) == 0
}
