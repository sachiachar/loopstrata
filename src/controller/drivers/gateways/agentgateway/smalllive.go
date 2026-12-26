package agentgateway

import (
	"context"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

// askedAtOnce is how many small gateways are asked at the same time. The loop gives Live 20 s in all, and one that's silent takes longestCall. So
// Live is still in time with three times as many silent ones, and with far more that answer.
const askedAtOnce = 256

// silent asks each small gateway of a configuration whether it runs, and names the Tools of those that don't answer. Its answer is its name, which is
// made of all that it has: so one with another document or other calls can't pass for it.
//
// Live calls it only once each copy of the first gateway has the configuration. A copy then sends a Tool's calls only to the small gateway that is
// named there. So if a silent one still answers agents, such as one that only the controller can't reach, they get what was approved, and no more.
func (d *Driver) silent(ctx context.Context, s settings, provider string, objects []*unstructured.Unstructured) ([]drivers.Left, error) {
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
	// A pod that answers isn't enough. A Tool whose small gateway couldn't be written in full has no place in its Org's backend, though an earlier pod may still run.
	way := map[string]map[string]bool{"AgentgatewayBackend": {}, "Service": {}} // the small gateways that each of these leads to
	for _, k := range []struct{ apiVersion, kind, namespace string }{{agw, "AgentgatewayBackend", s.namespace}, {"v1", "Service", s.small.namespace}} {
		found := &unstructured.UnstructuredList{}
		found.SetAPIVersion(k.apiVersion)
		found.SetKind(k.kind + "List")
		if err := d.kube.List(lctx, found, client.InNamespace(k.namespace), small); err != nil {
			return nil, asked(err, "to list the "+k.kind+"s of the small gateways")
		}
		for _, o := range found.Items {
			if k.kind == "Service" {
				way[k.kind][o.GetLabels()[smallLabel]] = true
			} else {
				maps.Copy(way[k.kind], s.smallsOf(&o))
			}
		}
	}

	var mu sync.Mutex
	why := map[string]string{} // for each that hasn't answered
	for n := range tools {
		why[n] = "its own gateway has no pod that runs"
		if !way["AgentgatewayBackend"][n] || !way["Service"][n] {
			why[n] = "the first gateway has no way to its own gateway"
		}
	}
	var all sync.WaitGroup
	room := make(chan struct{}, askedAtOnce)
	for _, pod := range pods.Items {
		n := pod.Labels[smallLabel]
		if tools[n] == "" || !way["AgentgatewayBackend"][n] || !way["Service"][n] || !getsCalls(pod) {
			continue
		}
		room <- struct{}{}
		all.Go(func() {
			defer func() { <-room }()
			answer := d.textAt(ctx, "http://"+net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(hashPort))+smallHashPath)
			mu.Lock()
			defer mu.Unlock()
			if _, waits := why[n]; !waits {
				return // another pod of it answered: there are two for a moment when one is replaced
			}
			if why[n] = "its own gateway doesn't answer the controller"; answer == n {
				delete(why, n)
			}
		})
	}
	all.Wait()
	var out []drivers.Left
	for n, message := range why {
		out = append(out, drivers.Left{What: "Tool " + tools[n], Reason: "NotLive", Message: message})
	}
	slices.SortFunc(out, func(a, b drivers.Left) int { return strings.Compare(a.What, b.What) })
	return out, nil
}

// getsCalls says whether a pod of a small gateway can get calls: its Service sends none to one that ends or isn't ready.
func getsCalls(pod corev1.Pod) bool {
	return pod.DeletionTimestamp == nil && pod.Status.Phase == corev1.PodRunning && net.ParseIP(pod.Status.PodIP) != nil &&
		slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool { return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue })
}
