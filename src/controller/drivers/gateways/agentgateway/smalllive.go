package agentgateway

import (
	"context"
	"net"
	"slices"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

// askedAtOnce is how many questions to small gateways are open at the same time: one for each small gateway and copy of the first gateway. The loop
// gives Live 20 s in all, and a question without an answer takes longestCall. So Live is still in time with three times as many of those, and with
// far more that are answered.
const askedAtOnce = 256

// silent asks each small gateway of a configuration whether it gets calls, and names the Tools of those that don't answer. It asks through each copy
// of the first gateway, as an agent's call goes. To ask the pod itself isn't enough: just after a Tool's first start, a copy's node may not know the
// new Service yet, and the copy may still have an earlier answer of DNS. The pod answered, and calls failed for up to 16 s.
//
// A small gateway's answer is its name, which is made of all that it has: so one with another document or other calls can't pass for it.
//
// Live calls it only once each copy of the first gateway has the configuration. A copy then sends a Tool's calls only to the small gateway that is
// named there. So if a silent one still answers agents, they get what was approved, and no more.
func (d *Driver) silent(ctx context.Context, s settings, provider string, objects []*unstructured.Unstructured, copies []string) ([]drivers.Left, error) {
	tools := map[string]string{} // by the small gateway's name
	for _, o := range objects {
		if o.GetKind() == "Deployment" && isSmall(o) {
			tools[o.GetName()] = o.GetAnnotations()[toolAnnotation]
		}
	}
	if len(tools) == 0 {
		return nil, nil
	}
	small := client.MatchingLabels{gatewayLabel: provider, partLabel: "tools"}
	pods := &corev1.PodList{}
	lctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	if err := d.kube.List(lctx, pods, client.InNamespace(s.small.namespace), small); err != nil {
		return nil, asked(err, "to list the pods of the small gateways")
	}
	// A pod that answers isn't enough. A Tool whose small gateway couldn't be written in full has no place in its Org's backend, though an earlier pod
	// may still run. The policy of the Org's Tools has the name of their backend, so it's listed first.
	way := map[string]map[string]bool{"AgentgatewayPolicy": {}, "AgentgatewayBackend": {}, "Service": {}} // the small gateways that have each of these
	whole := map[string]bool{}
	for _, k := range []struct{ apiVersion, kind, namespace string }{{agw, "AgentgatewayPolicy", s.namespace}, {agw, "AgentgatewayBackend", s.namespace}, {"v1", "Service", s.small.namespace}} {
		found := &unstructured.UnstructuredList{}
		found.SetAPIVersion(k.apiVersion)
		found.SetKind(k.kind + "List")
		if err := d.kube.List(lctx, found, client.InNamespace(k.namespace), small); err != nil {
			return nil, asked(err, "to list the "+k.kind+"s of the small gateways")
		}
		for _, o := range found.Items {
			switch {
			case o.GetLabels()[probeLabel] != "": // only Live uses it, and no call
			case k.kind == "AgentgatewayPolicy":
				whole[o.GetName()] = wholly(&o)
			case k.kind == "AgentgatewayBackend":
				for n := range s.smallsOf(&o) {
					way[k.kind][n], way["AgentgatewayPolicy"][n] = true, whole[o.GetName()]
				}
			default:
				way[k.kind][o.GetLabels()[smallLabel]] = true
			}
		}
	}

	runs := map[string]bool{}
	for _, pod := range pods.Items {
		if getsCalls(pod) {
			runs[pod.Labels[smallLabel]] = true
		}
	}

	var mu sync.Mutex
	why := map[string]string{} // for each that hasn't answered
	var all sync.WaitGroup
	room := make(chan struct{}, askedAtOnce)
	for n := range tools {
		switch {
		case !way["AgentgatewayBackend"][n] || !way["Service"][n]:
			why[n] = "the first gateway has no way to its own gateway"
			continue
		case !runs[n]:
			why[n] = "its own gateway has no pod that runs"
			continue
		case !way["AgentgatewayPolicy"][n]:
			why[n] = "agentgateway hasn't taken all of its rules yet, such as the keys of the Org's issuer"
			continue
		}
		for _, at := range copies {
			room <- struct{}{}
			all.Go(func() {
				defer func() { <-room }()
				if d.textAt(ctx, "http://"+at+smallPath(n)) != n {
					mu.Lock()
					defer mu.Unlock()
					why[n] = "a copy of the first gateway gets no answer from its own gateway"
				}
			})
		}
	}
	all.Wait()
	var out []drivers.Left
	for n, message := range why {
		out = append(out, drivers.Left{What: "Tool " + tools[n], Reason: "NotLive", Message: message})
	}
	slices.SortFunc(out, func(a, b drivers.Left) int { return strings.Compare(a.What, b.What) })
	return out, nil
}

// wholly says whether agentgateway's controller took a policy as a whole. It fetches the keys of an issuer only once a policy names them. Until it has
// them, it gives the copies the policy without any key, and each token gets 401. A copy's answer can't show that, but the policy's status does.
//
// Status isn't proof that a copy has something, so it never makes a Tool live: it only keeps one from being called so. A policy that's changed can
// have the status from before for a moment. That's left as it is: to wait for each new one would stop a Tool at each change.
func wholly(policy *unstructured.Unstructured) bool {
	ancestors, _, _ := unstructured.NestedSlice(policy.Object, "status", "ancestors")
	for _, a := range ancestors {
		one, _ := a.(map[string]any)
		conditions, _, _ := unstructured.NestedSlice(one, "conditions")
		for _, c := range conditions {
			if c, _ := c.(map[string]any); c["type"] == "Accepted" {
				return c["status"] == "True" && c["reason"] == "Valid" // with a part left out, 1.8.1 says True and PartiallyValid
			}
		}
	}
	return false
}

// getsCalls says whether a pod of a small gateway can get calls: its Service sends none to one that ends or isn't ready.
func getsCalls(pod corev1.Pod) bool {
	return pod.DeletionTimestamp == nil && pod.Status.Phase == corev1.PodRunning && net.ParseIP(pod.Status.PodIP) != nil &&
		slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool { return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue })
}
