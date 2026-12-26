package agentgateway

import (
	"context"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

// policies is the driver's policies for a part of the gateway, by name, with the status that agentgateway's controller gave each.
func (d *Driver) policies(ctx context.Context, s settings, provider, part string) (map[string]*unstructured.Unstructured, error) {
	lctx, cancel := context.WithTimeout(ctx, longestCall)
	defer cancel()
	found := &unstructured.UnstructuredList{}
	found.SetAPIVersion(agw)
	found.SetKind("AgentgatewayPolicyList")
	if err := d.kube.List(lctx, found, client.InNamespace(s.namespace), client.MatchingLabels{gatewayLabel: provider, partLabel: part}); err != nil {
		return nil, asked(err, "to list the AgentgatewayPolicys")
	}
	out := map[string]*unstructured.Unstructured{}
	for i := range found.Items {
		out[found.Items[i].GetName()] = &found.Items[i]
	}
	return out, nil
}

// unready names each Org's Model, and each Tool with an mcp backend, whose policy agentgateway hasn't taken as a whole. The Tools with a small
// gateway are for silent.
//
// Live calls it only once each copy has the configuration. A copy that has a policy without the issuer's keys refuses every token, so nobody reaches
// more than the configuration gives. But a route whose policy is gone could let anybody through. Such a Model or Tool must not be named: then it's an
// error, since the driver can't tell what the copies allow.
func unready(objects []*unstructured.Unstructured, policies map[string]*unstructured.Unstructured) ([]drivers.Left, error) {
	var out []drivers.Left
	for _, o := range objects {
		if o.GetKind() != "AgentgatewayPolicy" || o.GetLabels()[probeLabel] != "" || o.GetLabels()[smallLabel] != "" {
			continue
		}
		names := strings.Split(o.GetName(), ".") // <provider>.<part>.<org>.<model or tool>
		kind := map[string]string{"models": "Model", "tools": "Tool"}[o.GetLabels()[partLabel]]
		if len(names) != 4 || kind == "" {
			return nil, &drivers.Error{Reason: "NotSupported", Message: "the configuration isn't one that this driver rendered"}
		}
		what, policy := kind+" "+names[2]+"/"+names[3], policies[o.GetName()]
		if policy == nil {
			return nil, &drivers.Error{Reason: "NoAnswer", Message: "the policy of " + what + " isn't in the cluster, so the gateway may not check its calls"}
		}
		if reason, message := missing(policy); reason != "" {
			out = append(out, drivers.Left{What: what, Reason: reason, Message: message})
		}
	}
	return out, nil
}

// missing says why agentgateway's controller hasn't taken a policy as a whole, or nothing if it has. It fetches the keys of an issuer only once a policy
// names them. Until it has them, it gives the copies the policy without any key, and each token gets 401. A copy's answer can't show that, but the
// policy's status does. Once it has the keys, it keeps them, also while the issuer doesn't answer.
//
// Status isn't proof that a copy has something, so it never makes anything live: it only keeps a Model or a Tool from being called so. A policy that's
// changed can have the status from before for a moment. That's left as it is: to wait for each new one would stop a Model or a Tool at each change.
func missing(policy *unstructured.Unstructured) (reason, message string) {
	const rules = "agentgateway hasn't taken all of its rules yet"
	if policy == nil {
		return "NotLive", rules
	}
	ancestors, _, _ := unstructured.NestedSlice(policy.Object, "status", "ancestors")
	for _, a := range ancestors {
		one, _ := a.(map[string]any)
		conditions, _, _ := unstructured.NestedSlice(one, "conditions")
		for _, c := range conditions {
			c, _ := c.(map[string]any)
			if c["type"] != "Accepted" {
				continue
			}
			if c["status"] == "True" && c["reason"] == "Valid" { // with a part left out, 1.8.1 says True and PartiallyValid
				return "", ""
			}
			// 1.8.1 says `jwks keyset for "<address>" isn't available (not yet fetched or fetch failed)`. If a later version says it in other
			// words, the reason is only less exact.
			if said, _ := c["message"].(string); strings.Contains(said, "jwks") {
				return "KeysMissing", "agentgateway doesn't have the keys of the Org's issuer yet, so it refuses each token"
			}
			return "NotLive", rules
		}
	}
	return "NotLive", rules
}
