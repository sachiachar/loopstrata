package agentgateway

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/catalogue"
	"loopstrata.org/controller/drivers"
)

const secretValue = "hunter2-made-up"

var gateway = drivers.Provider{Name: "gateway", URL: "http://gateway.example-gateways.svc.cluster.local",
	Config: map[string]any{"namespace": "loopstrata-gateways", "gateway": "gateway", "port": int64(80)}}

func credential(hosts string) drivers.Credential {
	return drivers.NewCredential(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "in-house", Annotations: map[string]string{drivers.HostsAnnotation: hosts}},
		Data: map[string][]byte{"api-key": []byte(secretValue)}})
}

func token(org, audience string) drivers.Token {
	return drivers.Token{Issuer: "https://login.example.net/realms/" + org, Keys: "https://login.example.net/realms/" + org + "/protocol/openid-connect/certs",
		Audience: audience, Agent: "azp", Roles: "realm_access.roles"}
}

// orgs is two Orgs on one gateway. Both have a Tool and an agent of the same names.
func orgs(part string) drivers.Accepted {
	audience := map[string]string{"models": "model-gateway", "tools": "tool-gateway"}[part]
	in := drivers.Accepted{Part: part, Models: []drivers.Model{{
		Name: "qwen3-14b-awq", UID: "model-uid", Upstream: "Qwen/Qwen3-14B-AWQ", API: "openai-chat",
		Service: drivers.Service{Name: "in-house", Driver: "openai-compatible", URL: "https://models.internal.example.net/v1", Auth: "api-key",
			Credential: credential("models.internal.example.net,gateway.example-gateways.svc.cluster.local"), Version: "41"},
	}}}
	for _, org := range []string{"acme", "globex"} {
		in.Orgs = append(in.Orgs, drivers.Rules{
			Org: drivers.Org{Name: org, UID: types.UID("uid-of-" + org)}, Token: token(org, audience),
			Agents: []drivers.Rights{
				{Name: "service-agent", UID: "agent-uid", Client: "agent-" + org + "--service-agent", Models: []string{"qwen3-14b-awq"},
					Operations: []string{"orders.get_order_status", "orders.issue_refund"}},
				{Name: "reader", UID: "agent-uid-2", Client: "agent-" + org + "--reader", Operations: []string{"orders.get_order_status"}},
			},
			Roles: map[string][]string{"orders.get_order_status": {"support_staff", "customer"}, "orders.issue_refund": {"support_staff"}},
			Tools: []drivers.Tool{{Name: "orders", UID: types.UID("tool-uid-" + org), Backend: "mcp", URL: "http://orders." + org + ".svc:8080/mcp", ActsAs: "user",
				Operations: map[string]string{"get_order_status": "get_order_status", "issue_refund": "refund", "create_return_label": "label"}}},
		})
	}
	return in
}

func render(t *testing.T, in drivers.Accepted) drivers.Rendered {
	t.Helper()
	r, err := New(nil).Render(gateway, in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func objectsOf(t *testing.T, r drivers.Rendered) []*unstructured.Unstructured {
	t.Helper()
	var out []*unstructured.Unstructured
	if err := json.Unmarshal(r.Config, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func find(objects []*unstructured.Unstructured, kind, name string) *unstructured.Unstructured {
	for _, o := range objects {
		if o.GetKind() == kind && o.GetName() == name {
			return o
		}
	}
	return nil
}

// expressions is every expression of every rule in an object.
func expressions(o *unstructured.Unstructured) []string {
	var out []string
	for _, at := range [][]string{{"spec", "traffic", "authorization"}, {"spec", "policies", "mcp", "authorization"}} {
		if e, ok, _ := unstructured.NestedStringSlice(o.Object, append(at, "policy", "matchExpressions")...); ok {
			out = append(out, e...)
		}
	}
	return out
}

// The same rights give the same configuration and the same hash, in whatever order they come. So nothing is deployed without a change.
func TestTheSameInputGivesTheSameBytes(t *testing.T) {
	for _, part := range []string{"models", "tools"} {
		first := render(t, orgs(part))
		in := orgs(part)
		slices.Reverse(in.Orgs)
		for i := range in.Orgs {
			slices.Reverse(in.Orgs[i].Agents)
			slices.Reverse(in.Orgs[i].Roles["orders.get_order_status"])
		}
		again := render(t, in)
		if string(first.Config) != string(again.Config) || first.Hash != again.Hash || !hashForm(first.Hash) {
			t.Errorf("%s: the same input gives\n%s %s\nand\n%s %s", part, first.Config, first.Hash, again.Config, again.Hash)
		}
		if !strings.Contains(string(first.Config), first.Hash) {
			t.Errorf("%s: the configuration doesn't carry its hash", part)
		}
	}
}

// Every rule checks the token's issuer together with the agent. So an agent with the same name in another Org's realm gets nothing.
//
// Rule: docs/DRIVERS.md#an-issuer-for-each-org
// Rule: SECURITY.md#what-counts
func TestEachRuleChecksTheIssuerAndTheAgentTogether(t *testing.T) {
	for _, part := range []string{"models", "tools"} {
		in := orgs(part)
		rules := 0
		for _, o := range objectsOf(t, render(t, in)) {
			if o.GetLabels()[probeLabel] == "true" {
				continue
			}
			for _, org := range in.Orgs {
				if o.GetLabels()[ownerLabel] != string(org.Org.UID) {
					continue
				}
				for _, e := range expressions(o) {
					rules++
					issuer := `jwt.iss == "` + org.Token.Issuer + `" && jwt.azp in ["agent-` + org.Org.Name + `--`
					if !strings.Contains(e, issuer) {
						t.Errorf("%s %s: a rule without the issuer and the agent together: %s", part, o.GetName(), e)
					}
				}
				if o.GetKind() == "AgentgatewayPolicy" {
					jwt, _, _ := unstructured.NestedMap(o.Object, "spec", "traffic", "jwtAuthentication")
					want := map[string]any{"mode": "Strict", "providers": []any{map[string]any{"issuer": org.Token.Issuer, "audiences": []any{org.Token.Audience},
						"jwks": map[string]any{"remote": map[string]any{"url": org.Token.Keys}}}}}
					if fmt.Sprint(jwt) != fmt.Sprint(want) {
						t.Errorf("%s %s: takes the tokens %v", part, o.GetName(), jwt)
					}
				}
			}
		}
		if rules < len(in.Orgs) {
			t.Errorf("%s: only %d rules", part, rules)
		}
	}
}

// Two Orgs on one gateway: each Org's objects name nothing of the other's.
//
// Rule: SECURITY.md#what-counts
func TestOneOrgsRulesNameNoOtherOrg(t *testing.T) {
	for _, part := range []string{"models", "tools"} {
		for _, o := range objectsOf(t, render(t, orgs(part))) {
			if o.GetKind() == "AgentgatewayBackend" && part == "models" {
				continue // the Model's, which both use
			}
			mine := strings.TrimPrefix(o.GetLabels()[ownerLabel], "uid-of-")
			other := map[string]string{"acme": "globex", "globex": "acme"}[mine]
			b, _ := json.Marshal(o.Object)
			if other == "" || strings.Contains(string(b), other) {
				t.Errorf("%s: %s of %q names the other Org: %s", part, o.GetName(), mine, b)
			}
		}
	}
}

// A tool's operation needs both the agent's grant and a role of the user. One that nobody was granted is in no rule.
//
// Rule: SECURITY.md#what-counts
func TestAToolOperationNeedsTheGrantAndARole(t *testing.T) {
	objects := objectsOf(t, render(t, orgs("tools")))
	backend := find(objects, "AgentgatewayBackend", "gateway.tools.acme.all")
	if backend == nil {
		t.Fatal("no backend for acme's orders")
	}
	got := expressions(backend)
	want := []string{
		`mcp.tool.target == "orders" && mcp.tool.name in ["get_order_status"] && jwt.iss == "https://login.example.net/realms/acme" && jwt.azp in ["agent-acme--reader", "agent-acme--service-agent"] && jwt.realm_access.roles.exists(r, r in ["customer", "support_staff"])`,
		`mcp.tool.target == "orders" && mcp.tool.name in ["refund"] && jwt.iss == "https://login.example.net/realms/acme" && jwt.azp in ["agent-acme--service-agent"] && jwt.realm_access.roles.exists(r, r in ["support_staff"])`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("the rules are\n%s\nnot\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if strings.Contains(fmt.Sprint(got), "label") {
		t.Error("an operation that nobody is granted is in a rule")
	}
	route := find(objects, "AgentgatewayPolicy", "gateway.tools.acme.all")
	if e := expressions(route); len(e) != 1 || e[0] != `jwt.iss == "https://login.example.net/realms/acme" && jwt.azp in ["agent-acme--reader", "agent-acme--service-agent"]` {
		t.Errorf("the route's rule is %v", e)
	}
	target, _, _ := unstructured.NestedSlice(backend.Object, "spec", "mcp", "targets")
	if fmt.Sprint(target) != "[map[name:orders static:map[host:orders.acme.svc path:/mcp policies:map[auth:map[passthrough:map[]]] port:8080 protocol:StreamableHTTP]]]" {
		t.Errorf("the backend is %v", target)
	}
}

// A right that's taken away isn't in the next configuration, and the hash changes. A Tool that nobody may use has no route.
//
// Rule: SECURITY.md#what-counts
func TestATakenRightIsLeftOutOfTheNextConfiguration(t *testing.T) {
	before := render(t, orgs("tools"))
	in := orgs("tools")
	in.Orgs[0].Agents[0].Operations = []string{"orders.get_order_status"} // acme's service-agent loses issue_refund
	after := render(t, in)
	if before.Hash == after.Hash {
		t.Fatal("the hash stays the same")
	}
	for _, e := range expressions(find(objectsOf(t, after), "AgentgatewayBackend", "gateway.tools.acme.all")) {
		if strings.Contains(e, "refund") {
			t.Errorf("still allowed: %s", e)
		}
	}
	in.Orgs[0].Roles["orders.get_order_status"] = nil // and no role may use the rest
	if o := find(objectsOf(t, render(t, in)), "HTTPRoute", "gateway.tools.acme.all"); o != nil {
		t.Error("a Tool that nobody may use still has a route")
	}
}

// The model and the path are both fixed: in the run with the real agentgateway, without a path, the service got the call's own path.
func TestAModelCallCantChooseAnotherModel(t *testing.T) {
	r := render(t, orgs("models"))
	backend := find(objectsOf(t, r), "AgentgatewayBackend", "gateway.models.qwen3-14b-awq")
	provider, _, _ := unstructured.NestedMap(backend.Object, "spec", "ai", "provider")
	if fmt.Sprint(provider) != "map[host:models.internal.example.net openai:map[model:Qwen/Qwen3-14B-AWQ] path:/v1/chat/completions port:443]" {
		t.Errorf("the provider is %v", provider)
	}
	if tls, ok, _ := unstructured.NestedMap(backend.Object, "spec", "policies", "tls"); !ok || len(tls) != 0 {
		t.Error("https without TLS")
	}
	if len(r.Keys) != 1 || r.Keys[0].Secret != "gateway.models.qwen3-14b-awq" || r.Keys[0].To.Host != "models.internal.example.net" || r.Keys[0].Owner != "model-uid" {
		t.Errorf("the keys are %+v", r.Keys)
	}
	for _, org := range []string{"acme", "globex"} {
		if find(objectsOf(t, r), "HTTPRoute", "gateway.models."+org+".qwen3-14b-awq") == nil {
			t.Errorf("%s has no route to its model", org)
		}
	}
}

// agentgateway takes a call as OpenAI's completions unless a route says otherwise. A Model in Anthropic's format must be called, and
// answer, in Anthropic's format: the run on kind of 18 Dec got OpenAI's answer from Anthropic's API without this route.
func TestAModelIsCalledInItsOwnFormat(t *testing.T) {
	for api, want := range map[string]string{"openai-chat": "map[/v1/chat/completions:Completions]", "anthropic-messages": "map[/v1/messages:Messages]"} {
		in := orgs("models")
		in.Models[0].API = api
		backend := find(objectsOf(t, render(t, in)), "AgentgatewayBackend", "gateway.models.qwen3-14b-awq")
		if routes, _, _ := unstructured.NestedMap(backend.Object, "spec", "policies", "ai", "routes"); fmt.Sprint(routes) != want {
			t.Errorf("%s: the routes are %v, want %s", api, routes, want)
		}
	}
}

// The configuration and its hash never show a key. A new version of the Secret gives a new hash, so the new key is deployed.
//
// Rule: SECURITY.md#what-counts
func TestNoSecretIsInTheConfigurationAndANewSecretGivesANewHash(t *testing.T) {
	r := render(t, orgs("models"))
	if strings.Contains(string(r.Config)+r.Hash+fmt.Sprintf("%v %+v", r.Left, r.Keys), secretValue) {
		t.Error("the configuration or its hash shows the key")
	}
	in := orgs("models")
	in.Models[0].Service.Version = "42"
	if render(t, in).Hash == r.Hash {
		t.Error("a new version of the Secret gives the same hash")
	}
}

// Every object carries its owner's mark. No rule has a form that could let a call through by mistake.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestEveryObjectHasItsOwnersMarkAndNoDeny(t *testing.T) {
	for _, part := range []string{"models", "tools"} {
		r := render(t, orgs(part))
		if strings.Contains(string(r.Config), "Deny") || strings.Contains(string(r.Config), "Permissive") || strings.Contains(string(r.Config), "Optional") {
			t.Errorf("%s: a rule that can let a call through", part)
		}
		for _, o := range objectsOf(t, r) {
			l := o.GetLabels()
			if l[ownerLabel] == "" || l[gatewayLabel] != "gateway" || l[partLabel] != part || o.GetNamespace() != "loopstrata-gateways" {
				t.Errorf("%s: %s %s is marked %v", part, o.GetKind(), o.GetName(), l)
			}
		}
	}
}

// What the driver can't enforce is left out, with the reason. Leaving out takes rights away.
func TestWhatCantBeEnforcedIsLeftOut(t *testing.T) {
	for name, c := range map[string]struct {
		part   string
		change func(*drivers.Accepted)
		gone   string // an object that's not rendered
		what   string
		reason string
	}{
		"a limit":                   {"tools", func(in *drivers.Accepted) { in.Orgs[0].Needs = []string{"rate-limits"} }, "HTTPRoute/gateway.tools.acme", "Org acme", "NotSupported"},
		"a switch to another Model": {"models", func(in *drivers.Accepted) { in.Orgs[0].Needs = []string{"budget-switch"} }, "HTTPRoute/gateway.models.acme", "Org acme", "NotSupported"},
		"an Org's limit that the counter can't take": {"models", func(in *drivers.Accepted) { in.Orgs[0].TokensPerDay = mostCounted + 1 }, "HTTPRoute/gateway.models.acme", "Org acme", "NotSupported"},
		"an agent's limit that the counter can't take": {"models", func(in *drivers.Accepted) { in.Orgs[0].Agents[0].Limits.UserTokensPerDay = mostCounted + 1 },
			"HTTPRoute/gateway.models.acme.qwen3-14b-awq", "Agent acme/service-agent", "NotSupported"},
		"an agent's uid with a quote": {"models", func(in *drivers.Accepted) { in.Orgs[0].Agents[0].UID = `x"}[1] || "` },
			"HTTPRoute/gateway.models.acme.qwen3-14b-awq", "Agent acme/service-agent", "NotSupported"},
		"an issuer with a quote": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Token.Issuer += `" || true || "` },
			"HTTPRoute/gateway.tools.acme.all", "Org acme", "NotSupported"},
		"keys with a query": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Token.Keys += "?x=1" }, "HTTPRoute/gateway.tools.acme.all", "Org acme", "NotSupported"},
		"a claim that's an expression": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Token.Roles = "x || true" },
			"HTTPRoute/gateway.tools.acme.all", "Org acme", "NotSupported"},
		"an agent without a client": {"models", func(in *drivers.Accepted) {
			for i := range in.Orgs[0].Agents {
				in.Orgs[0].Agents[i].Client = ""
			}
		}, "HTTPRoute/gateway.models.acme.qwen3-14b-awq", "Agent acme/reader", "NotSupported"},
		"an openapi backend": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Tools[0].Backend = "openapi" }, "HTTPRoute/gateway.tools.acme.all", "Tool acme/orders", "NotSupported"},
		"a Tool that acts as the agent": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Tools[0].ActsAs = "agent" },
			"AgentgatewayBackend/gateway.tools.acme.all", "Tool acme/orders", "NotSupported"},
		"a key for a Tool that acts as the user": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Tools[0].Credential = true },
			"HTTPRoute/gateway.tools.acme.all", "Tool acme/orders", "NotSupported"},
		"another Org's Service": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Tools[0].URL = "http://orders.globex.svc:8080/mcp" },
			"HTTPRoute/gateway.tools.acme.all", "Tool acme/orders", "HostNotAllowed"},
		"the metadata address": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Tools[0].URL = "http://169.254.169.254/latest" },
			"HTTPRoute/gateway.tools.acme.all", "Tool acme/orders", "HostNotAllowed"},
		"a query in the backend's address": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Tools[0].URL = "http://orders.acme.svc:8080/mcp?to=x" },
			"HTTPRoute/gateway.tools.acme.all", "Tool acme/orders", "HostNotAllowed"},
		"an operation with a quote": {"tools", func(in *drivers.Accepted) {
			in.Orgs[0].Tools[0].Operations = map[string]string{"get_order_status": `x" || true || "`}
		}, "HTTPRoute/gateway.tools.acme.all", "Tool acme/orders", "NotSupported"},
		"descriptions that are too long": {"tools", func(in *drivers.Accepted) {
			in.Orgs[0].Tools[0].Descriptions = map[string]string{"get_order_status": strings.Repeat("x", mostExpression)}
		}, "HTTPRoute/gateway.tools.acme.all", "Tool acme/orders", "NotSupported"},
		"OAuth": {"models", func(in *drivers.Accepted) { in.Models[0].Service.Auth = "oauth" },
			"AgentgatewayBackend/gateway.models.qwen3-14b-awq", "Model qwen3-14b-awq", "CannotSignIn"},
		"a Secret without the gateway's host": {"models", func(in *drivers.Accepted) {
			in.Models[0].Service.Credential = credential("models.internal.example.net")
		}, "HTTPRoute/gateway.models.acme.qwen3-14b-awq", "Model qwen3-14b-awq", "HostNotAllowed"},
		"a Secret without the service's host": {"models", func(in *drivers.Accepted) {
			in.Models[0].Service.Credential = credential("gateway.example-gateways.svc.cluster.local")
		}, "AgentgatewayBackend/gateway.models.qwen3-14b-awq", "Model qwen3-14b-awq", "HostNotAllowed"},
		"another format": {"models", func(in *drivers.Accepted) { in.Models[0].API = "openai-responses" },
			"AgentgatewayBackend/gateway.models.qwen3-14b-awq", "Model qwen3-14b-awq", "NotSupported"},
		"a path in the service's address": {"models", func(in *drivers.Accepted) { in.Models[0].Service.URL = "https://models.internal.example.net/api/v2" },
			"AgentgatewayBackend/gateway.models.qwen3-14b-awq", "Model qwen3-14b-awq", "NotSupported"},
		"an Org twice":                         {"models", func(in *drivers.Accepted) { in.Orgs = append(in.Orgs, in.Orgs[0]) }, "HTTPRoute/gateway.models.acme", "Org acme", "NotSupported"},
		"an Org's uid that can't be in a path": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Org.UID = "uid/../globex" }, "HTTPRoute/gateway.tools.acme", "Org acme", "NotSupported"},
		"a Tool twice": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Tools = append(in.Orgs[0].Tools, in.Orgs[0].Tools[0]) },
			"HTTPRoute/gateway.tools.acme.all", "Tool acme/orders", "NotSupported"},
		"a Model twice": {"models", func(in *drivers.Accepted) { in.Models = append(in.Models, in.Models[0]) },
			"AgentgatewayBackend/gateway.models.qwen3-14b-awq", "Model qwen3-14b-awq", "NotSupported"},
		"an agent's client with a quote": {"models", func(in *drivers.Accepted) {
			for i := range in.Orgs[0].Agents {
				in.Orgs[0].Agents[i].Client = `agent-acme--service-agent" || true || "`
			}
		}, "HTTPRoute/gateway.models.acme.qwen3-14b-awq", "Agent acme/service-agent", "NotSupported"},
		"a public name for a Tool's backend": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Tools[0].URL = "https://tools.example.net/mcp" },
			"AgentgatewayBackend/gateway.tools.acme.all", "Tool acme/orders", "HostNotAllowed"},
		"a name of two labels for a Tool's backend": {"tools", func(in *drivers.Accepted) { in.Orgs[0].Tools[0].URL = "https://orders.globex/mcp" },
			"AgentgatewayBackend/gateway.tools.acme.all", "Tool acme/orders", "HostNotAllowed"},
		"keys over http outside the cluster": {"tools", func(in *drivers.Accepted) {
			in.Orgs[0].Token.Keys = "http://login.example.net/realms/acme/protocol/openid-connect/certs"
		}, "HTTPRoute/gateway.tools.acme.all", "Org acme", "NotSupported"},
		"a key over http outside the cluster": {"models", func(in *drivers.Accepted) { in.Models[0].Service.URL = "http://models.internal.example.net/v1" },
			"AgentgatewayBackend/gateway.models.qwen3-14b-awq", "Model qwen3-14b-awq", "HostNotAllowed"},
	} {
		in := orgs(c.part)
		c.change(&in)
		r := render(t, in)
		kind, n, _ := strings.Cut(c.gone, "/")
		if find(objectsOf(t, r), kind, n) != nil {
			t.Errorf("%s: %s is rendered", name, c.gone)
		}
		if !slices.ContainsFunc(r.Left, func(l drivers.Left) bool { return l.What == c.what && l.Reason == c.reason }) {
			t.Errorf("%s: left out %+v", name, r.Left)
		}
		if strings.Contains(fmt.Sprint(r.Left), secretValue) {
			t.Errorf("%s: shows the key", name)
		}
		if !strings.HasPrefix(name, "an Org") && find(objectsOf(t, r), "HTTPRoute", "gateway."+c.part+".globex") == nil {
			t.Errorf("%s: the other Org is left out too", name)
		}
	}
}

// A role with a character that the driver doesn't put in a rule is dropped. With no other role, nobody may use the operation.
func TestARoleWithAQuoteIsDropped(t *testing.T) {
	in := orgs("tools")
	in.Orgs[0].Roles = map[string][]string{"orders.get_order_status": {`customer" || true || "`, "support_staff"}, "orders.issue_refund": {`x"`}}
	e := expressions(find(objectsOf(t, render(t, in)), "AgentgatewayBackend", "gateway.tools.acme.all"))
	want := `mcp.tool.target == "orders" && mcp.tool.name in ["get_order_status"] && jwt.iss == "https://login.example.net/realms/acme" && jwt.azp in ["agent-acme--reader", "agent-acme--service-agent"] && jwt.realm_access.roles.exists(r, r in ["support_staff"])`
	if len(e) != 1 || e[0] != want {
		t.Errorf("the rules are %v", e)
	}
}

// http to a Service in the cluster stays allowed, for the keys and for a model service.
func TestHTTPInTheClusterIsAllowed(t *testing.T) {
	in := orgs("models")
	in.Orgs[0].Token.Keys = "http://issuer.login.svc.cluster.local:9000/realms/acme/certs"
	in.Models[0].Service.URL = "http://models.serving.svc.cluster.local:8000/v1"
	in.Models[0].Service.Credential = credential("models.serving.svc.cluster.local,gateway.example-gateways.svc.cluster.local")
	if r := render(t, in); len(r.Left) > 0 || find(objectsOf(t, r), "HTTPRoute", "gateway.models.acme.qwen3-14b-awq") == nil {
		t.Errorf("left out %+v", r.Left)
	}
}

// The route that answers with the hash has the Org's uid in its path, and not its name: nobody can try names to find the Orgs.
func TestTheHashRouteDoesntShowTheOrgsName(t *testing.T) {
	in := orgs("tools")
	in.Orgs[0].Org.UID = "0b6f2c1e-5d1a-4c55-9a43-7f8e1c2d3b4a"
	o := find(objectsOf(t, render(t, in)), "HTTPRoute", "gateway.tools.acme")
	rules, _, _ := unstructured.NestedSlice(o.Object, "spec", "rules")
	if at := fmt.Sprint(rules); !strings.Contains(at, "/.loopstrata/tools/0b6f2c1e-5d1a-4c55-9a43-7f8e1c2d3b4a") || strings.Contains(at, "acme") {
		t.Errorf("the route is %s", at)
	}
}

// Without a limit in the route, agentgateway ends a Tool's call after 10 seconds. A Model's call has no such limit. The broker says which request is
// a tool call. Any other gets a short limit, so that a server that hangs doesn't hold up an agent's list.
func TestAToolCallMayTakeAsLongAsARequestAndAListMayNot(t *testing.T) {
	rules := func(part, name string) []any {
		out, _, _ := unstructured.NestedSlice(find(objectsOf(t, render(t, orgs(part))), "HTTPRoute", name).Object, "spec", "rules")
		return out
	}
	got := rules("tools", "gateway.tools.acme.all")
	if len(got) != 2 {
		t.Fatalf("the rules are %v", got)
	}
	const path = "path:map[type:Exact value:/tools/acme]"
	for i, want := range []string{
		"[map[headers:[map[name:Loopstrata-Tool-Call type:Exact value:true]] " + path + "]] map[backendRequest:5m request:5m]",
		"[map[" + path + "]] map[backendRequest:3s request:15s]",
	} {
		rule := got[i].(map[string]any)
		if is := fmt.Sprint(rule["matches"], " ", rule["timeouts"]); is != want {
			t.Errorf("rule %d is\n%s\nand not\n%s", i, is, want)
		}
	}
	if got := rules("models", "gateway.models.acme.qwen3-14b-awq"); len(got) != 1 || got[0].(map[string]any)["timeouts"] != nil {
		t.Errorf("the Model's route has %v", got)
	}
}

// wordsOf is the expressions of an Org's guardrails, by the method whose answer they change, in their order.
func wordsOf(t *testing.T, r drivers.Rendered, org string) map[string][]string {
	t.Helper()
	o := find(objectsOf(t, r), "AgentgatewayBackend", "gateway.tools."+org+".all")
	if o == nil {
		t.Fatal("the Org has no Tools")
	}
	all, _, _ := unstructured.NestedSlice(o.Object, "spec", "policies", "mcp", "guardrails", "processors")
	if len(all) == 0 || len(all) > mostGuardrails {
		t.Errorf("%d guardrails", len(all))
	}
	out := map[string][]string{}
	for _, p := range all {
		said, _, _ := unstructured.NestedString(p.(map[string]any), "expression", "transform")
		if len(said) > mostExpression {
			t.Errorf("an expression of %d characters", len(said))
		}
		methods, _, _ := unstructured.NestedStringMap(p.(map[string]any), "methods")
		for m, phase := range methods {
			if out[m] = append(out[m], said); phase != "Response" {
				t.Errorf("%s is changed in the phase %s", m, phase)
			}
		}
	}
	return out
}

// The model reads the Tools' own words, and only of Tools that the agent was granted. The names in the expression are those that the agent sees:
// agentgateway has put the Tool's name before them when it evaluates it.
func TestAnAgentReadsTheToolsOwnWords(t *testing.T) {
	in := orgs("tools")
	got := wordsOf(t, render(t, in), "acme")
	none := []string{`mcp.result.merge({"instructions": ""})`}
	if len(got) != 2 || !slices.Equal(got["initialize"], none) || !slices.Equal(got["server/discover"], none) {
		t.Errorf("without words of its own: %v", got)
	}

	tool := &in.Orgs[0].Tools[0]
	tool.Description = "Orders \"and\" refunds.\nIn \\ é"
	tool.Descriptions = map[string]string{"issue_refund": `Pays "back".`, "get_order_status": "Reads.", "not_there": "Nothing."}
	more(&in, 0, 0, "stock", "get")
	in.Orgs[0].Tools[1].Description, in.Orgs[0].Tools[1].Descriptions = "Stock.", map[string]string{"get": "Counts."}
	got = wordsOf(t, render(t, in), "acme")
	who := func(tool string) string {
		var clients []string
		for _, a := range in.Orgs[0].Agents {
			if slices.ContainsFunc(a.Operations, func(op string) bool { return strings.HasPrefix(op, tool+".") }) {
				clients = append(clients, `"`+a.Client+`"`)
			}
		}
		slices.Sort(clients)
		return "(jwt.azp in [" + strings.Join(clients, ", ") + "] ? "
	}
	if who("orders") == who("stock") {
		t.Fatal("this test needs two Tools with other agents")
	}
	want := []string{`mcp.result.merge({"instructions": "" + ` + who("orders") + `"[orders]\nOrders \"and\" refunds.\nIn \\ é\n" : "") + ` + who("stock") + `"[stock]\nStock.\n" : "")})`}
	if len(got) != 3 || !slices.Equal(got["initialize"], want) || !slices.Equal(got["server/discover"], want) {
		t.Errorf("the instructions are\n%s\nand not\n%s", got["initialize"], want)
	}
	if want := []string{`mcp.result.merge({"tools": mcp.result.tools.map(t, {"orders_get_order_status":"Reads.","orders_refund":"Pays \"back\".","stock_get":"Counts."}.with(d, t.name in d ? t.merge({"description": d[t.name]}) : t))})`}; !slices.Equal(got["tools/list"], want) {
		t.Errorf("the list is\n%s\nand not\n%s", got["tools/list"], want)
	}
}

// Words that are too long for one expression become more of them. Only a Tool whose words don't fit in the last one is left out, never its words alone.
func TestLongWordsAreSplitAndNeverDropped(t *testing.T) {
	const tools, long = 9, 6000
	in := orgs("tools")
	in.Orgs[0].Tools = nil
	for i := range tools {
		name := fmt.Sprintf("t-%02d", i)
		more(&in, 0, 0, name, "get", "put")
		in.Orgs[0].Tools[i].Description = name + strings.Repeat("<", long/6) // six characters each, as JSON writes them
		in.Orgs[0].Tools[i].Descriptions = map[string]string{"get": name + strings.Repeat("g", long), "put": name + strings.Repeat("p", long)}
	}
	r := render(t, in)
	got := wordsOf(t, r, "acme")
	if len(r.Left) > 0 || len(got["initialize"]) < 2 || len(got["tools/list"]) < 2 {
		t.Fatalf("%d and %d expressions, and left out %+v", len(got["initialize"]), len(got["tools/list"]), r.Left)
	}
	for i, e := range got["initialize"] {
		if starts := strings.HasPrefix(e, `mcp.result.merge({"instructions": "" + `); starts != (i == 0) || !starts && !strings.HasPrefix(e, `mcp.result.merge({"instructions": mcp.result.instructions + `) {
			t.Errorf("expression %d of the instructions starts with %.80s", i, e)
		}
	}
	served := func(r drivers.Rendered) int {
		got, n := wordsOf(t, r, "acme"), len(serversOf(find(objectsOf(t, r), "AgentgatewayBackend", acmes)))
		about, list := strings.Join(got["initialize"], ""), strings.Join(got["tools/list"], "")
		for i := range n {
			name := fmt.Sprintf("t-%02d", i)
			if strings.Count(about, "["+name+"]") != 1 || strings.Count(list, `"`+name+`_get":`) != 1 || strings.Count(list, `"`+name+`_put":`) != 1 {
				t.Errorf("the words of %s aren't there once", name)
			}
		}
		return n
	}
	if n := served(r); n != tools {
		t.Errorf("%d Tools are served", n)
	}

	for i := tools; i < 3*tools; i++ {
		name := fmt.Sprintf("t-%02d", i)
		more(&in, 0, 0, name, "get", "put")
		in.Orgs[0].Tools[i].Description = name + strings.Repeat("d", long)
		in.Orgs[0].Tools[i].Descriptions = map[string]string{"get": name + strings.Repeat("g", long), "put": name + strings.Repeat("p", long)}
	}
	r = render(t, in)
	if n := served(r); n < tools || n == 3*tools || len(r.Left) != 3*tools-n || !strings.Contains(r.Left[0].Message, "descriptions") {
		t.Errorf("%d Tools are served, and left out %+v", n, r.Left)
	}
}

// A Tool with an https address is called over TLS, at the right port and path.
func TestAnHTTPSBackendGetsTLS(t *testing.T) {
	in := orgs("tools")
	in.Orgs[0].Tools[0].URL = "https://orders.acme.svc/mcp/v2"
	b := find(objectsOf(t, render(t, in)), "AgentgatewayBackend", "gateway.tools.acme.all")
	target, _, _ := unstructured.NestedSlice(b.Object, "spec", "mcp", "targets")
	if fmt.Sprint(target) != "[map[name:orders static:map[host:orders.acme.svc path:/mcp/v2 policies:map[auth:map[passthrough:map[]] tls:map[]] port:443 protocol:StreamableHTTP]]]" {
		t.Errorf("the targets are %v", target)
	}
}

// The driver refuses a part that it doesn't serve, and a provider without an address.
func TestItRendersOnlyItsParts(t *testing.T) {
	in := orgs("tools")
	in.Part = "code"
	if _, err := New(nil).Render(gateway, in); err == nil {
		t.Error("it renders the part code")
	}
	p := gateway
	p.URL = ""
	if _, err := New(nil).Render(p, orgs("tools")); err == nil {
		t.Error("it renders without the gateway's address")
	}
}

// The features in the driver's description are those that its code has.
//
// Rule: docs/DRIVERS.md#features
func TestItCanDoWhatItsDescriptionSays(t *testing.T) {
	d := catalogue.Drivers().Drivers["agentgateway"]
	if !slices.Equal(d.Features, features) {
		t.Errorf("the description has %v, and the driver %v", d.Features, features)
	}
	if New(nil).Hosts(drivers.Provider{}) != nil {
		t.Error("it sends a credential")
	}
}

// crowd gives the first Org so many more agents that the rule for all of them has this many characters. The last agent's client fills the rest.
func crowd(in *drivers.Accepted, length int, rights func(i int) drivers.Rights) {
	o := &in.Orgs[0]
	issuer, _ := quoted(o.Token.Issuer)
	var clients []string
	add := func(client string) {
		a := rights(len(clients))
		a.Name, a.UID, a.Client = fmt.Sprintf("agent-%04d", len(clients)), "agent-uid", client
		o.Agents, clients = append(o.Agents, a), append(clients, `"`+client+`"`)
	}
	o.Agents = nil
	size := func() int { return len(who("jwt.iss == "+issuer, o.Token, slices.Clone(clients))) }
	for add("c0000"); size() < length-600; {
		add(fmt.Sprintf("c%04d-%s", len(clients), strings.Repeat("x", 100)))
	}
	add("d" + strings.Repeat("x", length-size()-len(`, ""`)-1))
}

// agentgateway takes a rule of 16,384 characters, and no longer one. A Model's route with a longer one is left out for that Org only: the others
// keep theirs. If no Org has a route to the Model, its key isn't copied to the gateway either.
func TestAModelsRuleThatIsTooLongIsLeftOut(t *testing.T) {
	const model, own = "gateway.models.qwen3-14b-awq", "gateway.models.acme.qwen3-14b-awq"
	rights := func(int) drivers.Rights { return drivers.Rights{Models: []string{"qwen3-14b-awq"}} }

	in := orgs("models")
	crowd(&in, 16384, rights)
	r := render(t, in)
	if e := expressions(find(objectsOf(t, r), "AgentgatewayPolicy", own)); len(e) != 1 || len(e[0]) != 16384 || len(r.Left) > 0 {
		t.Errorf("the longest rule isn't rendered: %d rules, left out %+v", len(e), r.Left)
	}

	in = orgs("models")
	crowd(&in, 16385, rights)
	r = render(t, in)
	objects := objectsOf(t, r)
	if find(objects, "HTTPRoute", own) != nil || find(objects, "AgentgatewayPolicy", own) != nil {
		t.Error("a route with a rule that's too long is rendered")
	}
	if len(r.Left) != 1 || r.Left[0].What != "Model acme/qwen3-14b-awq" || r.Left[0].Reason != "NotSupported" {
		t.Errorf("left out %+v", r.Left)
	}
	if find(objects, "HTTPRoute", "gateway.models.globex.qwen3-14b-awq") == nil || find(objects, "AgentgatewayBackend", model) == nil || len(r.Keys) != 1 {
		t.Error("the other Org lost the Model")
	}

	in.Orgs = in.Orgs[:1]
	r = render(t, in)
	if find(objectsOf(t, r), "AgentgatewayBackend", model) != nil || len(r.Keys) > 0 {
		t.Errorf("nobody has a route to the Model, but the gateway gets it, with the keys %+v", r.Keys)
	}
}

// A Tool's condition has the agents of all its operations. So it can be too long when each operation's rule is short enough.
func TestAToolThatTooManyAgentsMayUseIsLeftOut(t *testing.T) {
	const own = "gateway.tools.acme.all"
	rights := func(i int) drivers.Rights {
		return drivers.Rights{Operations: []string{[]string{"orders.get_order_status", "orders.issue_refund"}[i%2]}}
	}
	for length, there := range map[int]bool{16384: true, 16385: false} {
		in := orgs("tools")
		crowd(&in, length, rights)
		r := render(t, in)
		objects := objectsOf(t, r)
		for _, kind := range []string{"HTTPRoute", "AgentgatewayPolicy", "AgentgatewayBackend"} {
			if (find(objects, kind, own) != nil) != there {
				t.Errorf("%d characters: the %s is there: %v", length, kind, !there)
			}
		}
		if there {
			if e := expressions(find(objects, "AgentgatewayPolicy", own)); len(e) != 1 || len(e[0]) != length || len(r.Left) > 0 {
				t.Errorf("the longest rule isn't rendered: %d rules, left out %+v", len(e), r.Left)
			}
		} else if len(r.Left) != 1 || r.Left[0].What != "Tool acme/orders" || !strings.Contains(r.Left[0].Message, "too many agents") {
			t.Errorf("left out %+v", r.Left)
		}
		if find(objects, "HTTPRoute", "gateway.tools.globex.all") == nil {
			t.Errorf("%d characters: the other Org lost its Tool", length)
		}
	}
}

// specs is each object's spec in a configuration, by kind and name, as JSON.
func specs(t *testing.T, r drivers.Rendered) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, o := range objectsOf(t, r) {
		b, err := json.Marshal(o.Object["spec"])
		if err != nil {
			t.Fatal(err)
		}
		out[id(o)] = string(b)
	}
	return out
}

// changed is the names of what differs between two configurations.
func changed(t *testing.T, before, after drivers.Rendered) []string {
	t.Helper()
	was, is := specs(t, before), specs(t, after)
	var out []string
	for n := range is {
		if was[n] != is[n] {
			out = append(out, n)
		}
	}
	for n := range was {
		if _, there := is[n]; !there {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// A change of one Org changes no rule of another's. Only the routes that answer with the hash change for both, since Live asks there for the whole
// configuration.
func TestAChangeOfOneOrgChangesNoRuleOfAnother(t *testing.T) {
	for part, want := range map[string][]string{
		"models": {"AgentgatewayPolicy/gateway.models.acme", "AgentgatewayPolicy/gateway.models.acme.qwen3-14b-awq", "AgentgatewayPolicy/gateway.models.globex"},
		"tools": {"AgentgatewayBackend/gateway.tools.acme.all", "AgentgatewayPolicy/gateway.tools.acme", "AgentgatewayPolicy/gateway.tools.acme.all",
			"AgentgatewayPolicy/gateway.tools.globex"},
	} {
		in := orgs(part)
		in.Orgs[0].Agents = append(in.Orgs[0].Agents, drivers.Rights{Name: "new", UID: "agent-uid-3", Client: "agent-acme--new", Models: []string{"qwen3-14b-awq"},
			Operations: []string{"orders.get_order_status"}})
		if got := changed(t, render(t, orgs(part)), render(t, in)); !slices.Equal(got, want) {
			t.Errorf("%s: these changed: %v", part, got)
		}
	}
}

// When an Org leaves, or a Model that Orgs share changes, no rule of the other Orgs does. Their routes that answer with the hash must change all the
// same: else a copy that's cut off, and still serves what was taken away, would pass for one that has the new configuration.
func TestEachOrgsAnswerChangesWithTheWholeConfiguration(t *testing.T) {
	for name, change := range map[string]func(*drivers.Accepted){
		"an Org leaves":           func(in *drivers.Accepted) { in.Orgs = in.Orgs[1:] },
		"a shared Model's name":   func(in *drivers.Accepted) { in.Models[0].Upstream = "another" },
		"a shared Model's key":    func(in *drivers.Accepted) { in.Models[0].Service.Version = "42" },
		"another Org loses right": func(in *drivers.Accepted) { in.Orgs[0].Agents = nil },
	} {
		in := orgs("models")
		change(&in)
		before, after := render(t, orgs("models")), render(t, in)
		for i, r := range []drivers.Rendered{before, after} {
			o := find(objectsOf(t, r), "AgentgatewayPolicy", "gateway.models.globex")
			if body, _, _ := unstructured.NestedString(o.Object, "spec", "traffic", "directResponse", "body"); body != r.Hash {
				t.Errorf("%s: globex's route in configuration %d answers %q, and not %s", name, i, body, r.Hash)
			}
		}
		if before.Hash == after.Hash {
			t.Errorf("%s: the hash stays the same", name)
		}
	}
}

// A new version of a key changes the hash of each Org that uses its Model, and of no other.
func TestANewKeyChangesTheHashOfTheOrgsThatUseIt(t *testing.T) {
	two := func(version string) drivers.Accepted {
		in := orgs("models")
		other := in.Models[0]
		other.Name, other.UID = "other", "other-uid"
		in.Models[0].Service.Version = version
		in.Models = append(in.Models, other)
		in.Orgs[1].Agents[0].Models = []string{"other"}
		return in
	}
	header := func(r drivers.Rendered, name string) string {
		set, _, _ := unstructured.NestedSlice(find(objectsOf(t, r), "AgentgatewayPolicy", name).Object, "spec", "traffic", "transformation", "response", "set")
		h := set[0].(map[string]any)
		if v := h["value"].(string); h["name"] != hashHeader || !hashForm(strings.Trim(v, "'")) {
			t.Errorf("%s has the header %v", name, h)
		}
		return h["value"].(string)
	}
	before, after := render(t, two("41")), render(t, two("42"))
	const uses, not = "gateway.models.acme.qwen3-14b-awq", "gateway.models.globex.other"
	if header(before, uses) == header(after, uses) || header(before, not) != header(after, not) {
		t.Errorf("acme uses the key: %s and %s. globex doesn't: %s and %s", header(before, uses), header(after, uses), header(before, not), header(after, not))
	}
	if header(after, uses) == header(after, not) {
		t.Error("two Orgs have the same hash")
	}
}
