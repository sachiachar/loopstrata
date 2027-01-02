package agentgateway

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

// accepted is the condition that agentgateway's controller gives a policy.
func accepted(is, reason, message string) map[string]any {
	return map[string]any{"type": "Accepted", "status": is, "reason": reason, "message": message}
}

// taken is the policies of a configuration as they are in the cluster. agentgateway took each as a whole, or says what `says` has for its name. With nil
// there, nobody looked at it yet.
func taken(t *testing.T, r drivers.Rendered, says map[string]map[string]any) (out []client.Object) {
	t.Helper()
	for _, o := range objectsOf(t, r) {
		if o.GetKind() != "AgentgatewayPolicy" {
			continue
		}
		c, other := says[o.GetName()]
		if !other {
			c = accepted("True", "Valid", "Policy accepted")
		}
		if c != nil {
			o.Object["status"] = map[string]any{"ancestors": []any{map[string]any{"conditions": []any{map[string]any{"type": "Attached", "status": "True", "reason": "Attached"}, c}}}}
		}
		out = append(out, o)
	}
	return out
}

// Issue 252: until agentgateway has the keys of an Org's issuer, the copies have the Org's policies without one, and each valid token gets 401. The Org's
// Models and mcp Tools aren't live then. The other Org's are.
func TestWithoutTheIssuersKeysNothingOfTheOrgIsLive(t *testing.T) {
	const noKeys = `jwks keyset for "https://id.example.net/realms/acme/protocol/openid-connect/certs" isn't available (not yet fetched or fetch failed)`
	for part, item := range map[string]struct{ policy, what string }{
		"models": {"gateway.models.acme.qwen3-14b-awq", "Model acme/qwen3-14b-awq"},
		"tools":  {"gateway.tools.acme.all", "Tool acme/orders"},
	} {
		want := render(t, orgs(part))
		for name, c := range map[string]struct {
			says   map[string]any
			reason string // empty: it's live
		}{
			"it has the keys":           {accepted("True", "Valid", "Policy accepted"), ""},
			"it has no keys":            {accepted("True", "PartiallyValid", noKeys), "KeysMissing"},
			"it took none of it":        {accepted("False", "Invalid", noKeys), "KeysMissing"},
			"another part is left out":  {accepted("True", "PartiallyValid", "a made-up reason"), "NotLive"},
			"it says no more than that": {map[string]any{"type": "Accepted", "status": "True", "reason": "PartiallyValid"}, "NotLive"},
			"nobody looked at it yet":   {nil, "NotLive"},
		} {
			t.Run(part+", "+name, func(t *testing.T) {
				d := copies(t, map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, "uid-of-acme", "uid-of-globex")},
					append(taken(t, want, map[string]map[string]any{item.policy: c.says}), copyAt("gateway-a", "10.0.0.1", corev1.PodRunning))...)
				live, err := d.Live(t.Context(), gateway, want)
				if err != nil || live.Has != "all" {
					t.Fatalf("%+v, %v", live, err)
				}
				if c.reason == "" {
					if len(live.Left) > 0 {
						t.Errorf("%+v", live.Left)
					}
					return
				}
				if len(live.Left) != 1 || live.Left[0].What != item.what || live.Left[0].Reason != c.reason || strings.Contains(live.Left[0].Message, "example.net") {
					t.Errorf("%+v", live.Left)
				}
			})
		}
	}
}

// All of an Org's Tools have one policy. If it lacks the keys, each of them is named, and only once: the mcp ones and the one with a small gateway. No
// Tool of another Org is. If the policy is gone, the driver can't tell, but for an Org whose only Tools have small gateways: Deploy writes no policy
// for it if none of these could be written.
func TestOnePolicyNamesEachToolOfItsOrg(t *testing.T) {
	const noKeys = `jwks keyset for "https://id.example.net/realms/acme/protocol/openid-connect/certs" isn't available (not yet fetched or fetch failed)`
	in := both(nil)
	more(&in, 0, 0, "depot", "get")
	more(&in, 1, 0, "stock", "get")
	want := renderSmall(t, in)
	acme, globex := smallNameOf(t, want, "acme"), smallNameOf(t, want, "globex")
	run := func(t *testing.T, change func(*smallCluster)) (drivers.Live, error) {
		c := newSmallCluster(t)
		c.deploy(t, want)
		c.create(t, copyAt("gateway-a", "10.0.0.1", corev1.PodRunning), smallPod("acme-1", acme, "10.0.1.1"), smallPod("globex-1", globex, "10.0.1.2"))
		change(c)
		c.answers(t, map[string]http.HandlerFunc{"10.0.0.1:80": leads(serves(want.Hash, "uid-of-acme", "uid-of-globex"), map[string]http.HandlerFunc{acme: says(acme), globex: says(globex)})})
		return c.Live(t.Context(), gatewayWithSmall, want)
	}
	policy := func(t *testing.T, c *smallCluster, org string) *unstructured.Unstructured {
		o := object(agw, "AgentgatewayPolicy")
		if err := c.kube.Get(t.Context(), types.NamespacedName{Namespace: "loopstrata-gateways", Name: "gateway.tools." + org + ".all"}, o); err != nil {
			t.Fatal(err)
		}
		return o
	}
	t.Run("no keys", func(t *testing.T) {
		live, err := run(t, func(c *smallCluster) {
			o := policy(t, c, "acme")
			o.Object["status"] = map[string]any{"ancestors": []any{map[string]any{"conditions": []any{accepted("True", "PartiallyValid", noKeys)}}}}
			if err := c.kube.Update(t.Context(), o); err != nil {
				t.Fatal(err)
			}
		})
		var named []string
		for _, l := range live.Left {
			named = append(named, l.What+" "+l.Reason)
		}
		if err != nil || live.Has != "all" || !slices.Equal(named, []string{"Tool acme/depot KeysMissing", "Tool acme/orders KeysMissing", "Tool acme/stock KeysMissing"}) {
			t.Errorf("%+v, %v", live, err)
		}
	})
	t.Run("no policy", func(t *testing.T) {
		live, err := run(t, func(c *smallCluster) {
			if err := c.kube.Delete(t.Context(), policy(t, c, "acme")); err != nil {
				t.Fatal(err)
			}
		})
		if e, is := errors.AsType[*drivers.Error](err); !is || e.Reason != "NoAnswer" || !strings.Contains(e.Message, "Tool acme/depot, Tool acme/stock") || strings.Contains(e.Message, "globex") {
			t.Errorf("%+v, %v", live, err)
		}
	})
}

// A copy that lacks the configuration can still allow what was taken away. So nothing is named before each copy has it, whatever a policy's status says.
func TestNoModelIsNamedBeforeEachCopyHasTheConfiguration(t *testing.T) {
	want := render(t, orgs("models"))
	d := copies(t, map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, "uid-of-acme", "uid-of-globex"), "10.0.0.2": serves(want.Hash, "uid-of-acme")},
		append(taken(t, want, map[string]map[string]any{"gateway.models.acme.qwen3-14b-awq": nil}),
			copyAt("gateway-a", "10.0.0.1", corev1.PodRunning), copyAt("gateway-b", "10.0.0.2", corev1.PodRunning))...)
	live, err := d.Live(t.Context(), gateway, want)
	if err != nil || live.Has != "some" || len(live.Left) > 0 {
		t.Errorf("%+v, %v", live, err)
	}
}

// A route whose policy is gone could let anybody through. To name it as not live would say that nobody can use it. So the driver can't tell. The same
// holds if it can't see the policies, or finds only one of another provider or part.
func TestWithoutThePolicyItCantTell(t *testing.T) {
	const name = "gateway.models.acme.qwen3-14b-awq"
	want := render(t, orgs("models"))
	run := func(change func([]client.Object) []client.Object) (drivers.Live, error) {
		return copies(t, map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, "uid-of-acme", "uid-of-globex")},
			append(change(taken(t, want, nil)), copyAt("gateway-a", "10.0.0.1", corev1.PodRunning))...).Live(t.Context(), gateway, want)
	}
	relabel := func(label, to string) func([]client.Object) []client.Object {
		return func(all []client.Object) []client.Object {
			for _, o := range all {
				if o.GetName() == name {
					l := o.GetLabels()
					l[label] = to
					o.SetLabels(l)
				}
			}
			return all
		}
	}
	for what, change := range map[string]func([]client.Object) []client.Object{
		"it's gone": func(all []client.Object) []client.Object {
			return slices.DeleteFunc(all, func(o client.Object) bool { return o.GetName() == name })
		},
		"it's another provider's": relabel(gatewayLabel, "another"),
		"it's of another part":    relabel(partLabel, "tools"),
	} {
		live, err := run(change)
		if e, is := errors.AsType[*drivers.Error](err); !is || e.Reason != "NoAnswer" || !strings.Contains(e.Message, "Model acme/qwen3-14b-awq") {
			t.Errorf("%s: %+v, %v", what, live, err)
		}
	}
	d := copies(t, map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, "uid-of-acme", "uid-of-globex")}, copyAt("gateway-a", "10.0.0.1", corev1.PodRunning))
	d.kube = &blind{Client: d.kube, kind: "AgentgatewayPolicyList"}
	if live, err := d.Live(t.Context(), gateway, want); err == nil {
		t.Errorf("it doesn't see the policies: %+v", live)
	}
}

// A policy whose status is missing, or isn't as expected, counts as not live. The driver never guesses that it is.
func TestAPolicyWithAnotherStatus(t *testing.T) {
	for name, status := range map[string]any{
		"none":           nil,
		"no ancestor":    map[string]any{"ancestors": []any{}},
		"no conditions":  map[string]any{"ancestors": []any{map[string]any{}}},
		"another form":   map[string]any{"ancestors": []any{"made up"}},
		"not Accepted":   map[string]any{"ancestors": []any{map[string]any{"conditions": []any{map[string]any{"type": "Attached", "status": "True", "reason": "Valid"}}}}},
		"one is Unknown": map[string]any{"ancestors": []any{map[string]any{"conditions": []any{accepted("Unknown", "Valid", "")}}}},
	} {
		o := &unstructured.Unstructured{Object: map[string]any{}}
		if status != nil {
			o.Object["status"] = status
		}
		if reason, message := missing(o); reason != "NotLive" || message == "" {
			t.Errorf("%s: %q, %q", name, reason, message)
		}
	}
}
