package agentgateway

import (
	"context"
	"maps"
	"net"
	"slices"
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
func (d *Driver) silent(ctx context.Context, s settings, provider string, objects []*unstructured.Unstructured, policies map[string]*unstructured.Unstructured, copies []string) ([]drivers.Left, error) {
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
	// may still run.
	way := map[string]map[string]bool{"AgentgatewayBackend": {}, "Service": {}} // the small gateways that have each of these
	takes := map[string]*unstructured.Unstructured{}                            // the policy of the route to each. It has the name of its Org's backend
	for _, k := range []struct{ apiVersion, kind, namespace string }{{agw, "AgentgatewayBackend", s.namespace}, {"v1", "Service", s.small.namespace}} {
		found := &unstructured.UnstructuredList{}
		found.SetAPIVersion(k.apiVersion)
		found.SetKind(k.kind + "List")
		if err := d.kube.List(lctx, found, client.InNamespace(k.namespace), small); err != nil {
			return nil, asked(err, "to list the "+k.kind+"s of the small gateways")
		}
		for _, o := range found.Items {
			switch {
			case o.GetLabels()[probeLabel] != "": // only Live uses it, and no call
			case k.kind == "AgentgatewayBackend":
				for n := range s.smallsOf(&o) {
					way[k.kind][n], takes[n] = true, policies[o.GetName()]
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
	why := map[string]drivers.Left{} // for each that isn't live
	not := func(n, reason, message string) {
		mu.Lock()
		defer mu.Unlock()
		why[n] = drivers.Left{What: "Tool " + tools[n], Reason: reason, Message: message}
	}
	var all sync.WaitGroup
	room := make(chan struct{}, askedAtOnce)
	for n := range tools {
		switch {
		case !way["AgentgatewayBackend"][n] || !way["Service"][n]:
			not(n, "NotLive", "the first gateway has no way to its own gateway")
			continue
		case !runs[n]:
			not(n, "NotLive", "its own gateway has no pod that runs")
			continue
		}
		if reason, message := missing(takes[n]); reason != "" {
			not(n, reason, message)
			continue
		}
		for _, at := range copies {
			room <- struct{}{}
			all.Go(func() {
				defer func() { <-room }()
				if said, _ := textAt(ctx, d.probe, "http://"+at+smallPath(n)); said != n {
					not(n, "NotLive", "a copy of the first gateway gets no answer from its own gateway")
				}
			})
		}
	}
	all.Wait()
	return slices.Collect(maps.Values(why)), nil
}

// getsCalls says whether a pod of a small gateway can get calls: its Service sends none to one that ends or isn't ready.
func getsCalls(pod corev1.Pod) bool {
	return pod.DeletionTimestamp == nil && pod.Status.Phase == corev1.PodRunning && net.ParseIP(pod.Status.PodIP) != nil &&
		slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool { return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue })
}
