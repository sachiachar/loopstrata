// Package cluster tests the driver on a real API server, with the controller's own rights and the admission policies. agentgateway isn't
// there: its kinds and those of the Gateway API are stand-ins, which take any spec and fill in the defaults in filled. So this shows what the controller may do, and what the
// driver writes and removes, and not what agentgateway accepts. tests/agentgateway/README.md has the run with the real product.
package cluster

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/gateways/agentgateway"
	"loopstrata.org/controller/testcluster"
)

var cluster *testcluster.Cluster

func TestMain(m *testing.M) { testcluster.Main(m, &cluster) }

const (
	ns  = testcluster.GatewayNamespace
	key = "made-up-model-key"
)

var kinds = []struct{ group, version, kind, plural string }{
	{"gateway.networking.k8s.io", "v1", "Gateway", "gateways"},
	{"gateway.networking.k8s.io", "v1", "HTTPRoute", "httproutes"},
	{"agentgateway.dev", "v1alpha1", "AgentgatewayPolicy", "agentgatewaypolicies"},
	{"agentgateway.dev", "v1alpha1", "AgentgatewayBackend", "agentgatewaybackends"},
}

var installed sync.Once

// filled is what the real kinds fill in where the driver writes something: read on 2 January 2027 from the Gateway API 1.7.0 and agentgateway's
// kinds on a cluster. Each path leads to an object, and `[]` is each item of a list.
var filled = map[string]map[string]map[string]any{
	"HTTPRoute": {
		"spec.parentRefs[]":                {"group": "gateway.networking.k8s.io", "kind": "Gateway"},
		"spec.rules[].backendRefs[]":       {"group": "", "kind": "Service", "weight": int64(1)},
		"spec.rules[].matches[].path":      {"type": "PathPrefix", "value": "/"},
		"spec.rules[].matches[].headers[]": {"type": "Exact"},
	},
	"AgentgatewayPolicy": {
		"spec.traffic.rateLimit.global.backendRef":                          {"group": "", "kind": "Service"},
		"spec.traffic.jwtAuthentication.providers[].jwks.remote.backendRef": {"group": "", "kind": "Service"},
	},
}

// open is the schema of an object that takes anything.
func open() map[string]any {
	return map[string]any{"type": "object", "x-kubernetes-preserve-unknown-fields": true, "properties": map[string]any{}}
}

// schemaOf is the schema of a kind: it takes any spec, and has the defaults in filled.
func schemaOf(kind string) map[string]any {
	root := open()
	for path, defaults := range filled[kind] {
		at := root
		for name := range strings.SplitSeq(path, ".") {
			name, list := strings.CutSuffix(name, "[]")
			fields := at["properties"].(map[string]any)
			if fields[name] == nil && list {
				fields[name] = map[string]any{"type": "array", "items": open()}
			} else if fields[name] == nil {
				fields[name] = open()
			}
			if at = fields[name].(map[string]any); list {
				at = at["items"].(map[string]any)
			}
		}
		for name, value := range defaults {
			is := "string"
			if _, number := value.(int64); number {
				is = "integer"
			}
			at["properties"].(map[string]any)[name] = map[string]any{"type": is, "default": value}
		}
	}
	return root
}

// install puts stand-ins for agentgateway's kinds in place.
func install(t *testing.T) {
	t.Helper()
	installed.Do(func() {
		for _, k := range kinds {
			crd := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition",
				// The Gateway API's group is one of Kubernetes': its CRDs say where they were approved.
				"metadata": map[string]any{"name": k.plural + "." + k.group, "annotations": map[string]any{"api-approved.kubernetes.io": "https://github.com/kubernetes-sigs/gateway-api/pull/1538"}},
				"spec": map[string]any{
					"group": k.group, "scope": "Namespaced",
					"names": map[string]any{"kind": k.kind, "plural": k.plural, "singular": strings.ToLower(k.kind), "listKind": k.kind + "List"},
					"versions": []any{map[string]any{"name": k.version, "served": true, "storage": true, "subresources": map[string]any{"status": map[string]any{}},
						"schema": map[string]any{"openAPIV3Schema": schemaOf(k.kind)}}},
				},
			}}
			if err := cluster.Admin.Create(t.Context(), crd); err != nil && !apierrors.IsAlreadyExists(err) {
				t.Fatal(err)
			}
		}
		for _, k := range kinds {
			testcluster.Eventually(t, func() error {
				l := &unstructured.UnstructuredList{}
				l.SetAPIVersion(k.group + "/" + k.version)
				l.SetKind(k.kind + "List")
				return cluster.Admin.List(t.Context(), l, client.InNamespace(ns))
			})
		}
	})
}

func provider(port int) drivers.Provider {
	return drivers.Provider{Name: "gateway", URL: "http://gateway.example-gateways.svc.cluster.local",
		Config: map[string]any{"namespace": ns, "gateway": "gateway", "port": int64(port)}}
}

func credential() drivers.Credential {
	return drivers.NewCredential(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "in-house",
		Annotations: map[string]string{drivers.HostsAnnotation: "models.internal.example.net,gateway.example-gateways.svc.cluster.local"}},
		Data: map[string][]byte{"api-key": []byte(key)}})
}

// accepted is two Orgs on one gateway, with a Tool and a Model each.
func accepted(part string) drivers.Accepted {
	in := drivers.Accepted{Part: part, Models: []drivers.Model{{Name: "qwen3-14b-awq", UID: "model-uid", Upstream: "qwen3-14b-awq", API: "openai-chat",
		Service: drivers.Service{Name: "in-house", URL: "https://models.internal.example.net/v1", Auth: "api-key", Credential: credential(), Version: "1"}}}}
	for _, org := range []string{"acme", "globex"} {
		in.Orgs = append(in.Orgs, drivers.Rules{
			Org: drivers.Org{Name: org, UID: types.UID("uid-of-" + org)},
			Token: drivers.Token{Issuer: "https://login.example.net/realms/" + org, Keys: "https://login.example.net/realms/" + org + "/protocol/openid-connect/certs",
				Audience: part + "-gateway", Agent: "azp", Roles: "realm_access.roles"},
			Agents: []drivers.Rights{{Name: "a", UID: "agent-uid", Client: "agent-" + org + "--a", Models: []string{"qwen3-14b-awq"},
				Operations: []string{"orders.get_order_status", "refunds.list_refunds"}}},
			Roles: map[string][]string{"orders.get_order_status": {"support"}, "refunds.list_refunds": {"support"}},
			Tools: []drivers.Tool{
				{Name: "orders", UID: "tool-uid", Backend: "mcp", URL: "http://orders." + org + ".svc:8080/mcp", ActsAs: "user", Operations: map[string]string{"get_order_status": "get_order_status"}},
				{Name: "refunds", UID: "tool-uid-2", Backend: "mcp", URL: "http://refunds." + org + ".svc:8080/mcp", ActsAs: "user", Operations: map[string]string{"list_refunds": "list_refunds"}},
			},
		})
	}
	return in
}

func render(t *testing.T, d *agentgateway.Driver, in drivers.Accepted) drivers.Rendered {
	t.Helper()
	r, err := d.Render(provider(80), in)
	if err != nil || len(r.Left) > 0 {
		t.Fatalf("%v %+v", err, r.Left)
	}
	return r
}

// there is the objects of a kind in the namespace, by name, with their resourceVersion.
func there(t *testing.T, kind string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, k := range kinds {
		if k.kind != kind {
			continue
		}
		l := &unstructured.UnstructuredList{}
		l.SetAPIVersion(k.group + "/" + k.version)
		l.SetKind(k.kind + "List")
		if err := cluster.Admin.List(t.Context(), l, client.InNamespace(ns)); err != nil {
			t.Fatal(err)
		}
		for _, o := range l.Items {
			out[o.GetName()] = o.GetResourceVersion()
		}
	}
	return out
}

func reason(err error) string {
	var e *drivers.Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return fmt.Sprint(err)
}

// With only the controller's rights, the driver writes two Orgs' routes, rules and keys. The same again changes nothing. What one Org
// loses goes, and the other Org's objects stay.
func TestTwoOrgsOnOneGatewayWithTheControllersRights(t *testing.T) {
	install(t)
	d := agentgateway.New(cluster.Controller)
	models, tools := render(t, d, accepted("models")), render(t, d, accepted("tools"))
	for _, r := range []drivers.Rendered{models, tools} {
		if err := d.Deploy(t.Context(), provider(80), r); err != nil {
			t.Fatal(r.Part, err)
		}
	}
	routes := there(t, "HTTPRoute")
	for _, n := range []string{"gateway.models.acme", "gateway.models.acme.qwen3-14b-awq", "gateway.models.globex.qwen3-14b-awq",
		"gateway.tools.acme", "gateway.tools.acme.all", "gateway.tools.globex.all"} {
		if routes[n] == "" {
			t.Errorf("no route %s: %v", n, routes)
		}
	}

	// The key: copied, marked, and naming where it goes.
	s := &corev1.Secret{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "gateway.models.qwen3-14b-awq"}, s); err != nil {
		t.Fatal(err)
	}
	if string(s.Data["Authorization"]) != key || s.Labels["loopstrata.org/owner"] != "model-uid" || s.Annotations[drivers.HostsAnnotation] != "models.internal.example.net" {
		t.Errorf("the key's Secret is %v %v", s.Labels, s.Annotations)
	}

	// The same again changes nothing.
	before := there(t, "AgentgatewayPolicy")
	if err := d.Deploy(t.Context(), provider(80), tools); err != nil {
		t.Fatal(err)
	}
	if after := there(t, "AgentgatewayPolicy"); fmt.Sprint(before) != fmt.Sprint(after) {
		t.Errorf("the same configuration changed objects:\n%v\n%v", before, after)
	}

	// Acme's agent loses refunds: only orders stays in Acme's backend. Then it loses orders too, and the route, the policy and the backend go.
	// Globex's stay, and so do the models'.
	in := accepted("tools")
	for _, left := range [][]string{{"orders.get_order_status"}, nil} {
		in.Orgs[0].Agents[0].Operations = left
		globex := there(t, "AgentgatewayBackend")["gateway.tools.globex.all"]
		if err := d.Deploy(t.Context(), provider(80), render(t, d, in)); err != nil {
			t.Fatal(err)
		}
		if len(left) > 0 {
			b := &unstructured.Unstructured{}
			b.SetAPIVersion("agentgateway.dev/v1alpha1")
			b.SetKind("AgentgatewayBackend")
			if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "gateway.tools.acme.all"}, b); err != nil {
				t.Fatal(err)
			}
			if spec := fmt.Sprint(b.Object["spec"]); strings.Contains(spec, "refunds") || !strings.Contains(spec, "orders") {
				t.Errorf("acme's Tools are %s", spec)
			}
		}
		for _, kind := range []string{"HTTPRoute", "AgentgatewayPolicy", "AgentgatewayBackend"} {
			if there(t, kind)["gateway.tools.acme.all"] != "" != (len(left) > 0) {
				t.Errorf("with the operations %v, the %s of acme's Tools is there: %v", left, kind, len(left) == 0)
			}
		}
		if there(t, "AgentgatewayBackend")["gateway.tools.globex.all"] != globex {
			t.Error("globex's backend changed")
		}
	}
	for _, n := range []string{"gateway.tools.globex.all", "gateway.models.acme.qwen3-14b-awq"} {
		if there(t, "HTTPRoute")[n] == "" {
			t.Errorf("%s is gone", n)
		}
	}

	// Without the Model's key, its Secret goes too.
	m := accepted("models")
	m.Models[0].Service.Auth = "none"
	if err := d.Deploy(t.Context(), provider(80), render(t, d, m)); err != nil {
		t.Fatal(err)
	}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "gateway.models.qwen3-14b-awq"}, s); !apierrors.IsNotFound(err) {
		t.Errorf("the key's Secret is still there: %v", err)
	}
}

// An object of the driver's name without its labels stays as it is, and its Org's routes aren't written. Another Org's are.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAnObjectOfAnotherOwnerStaysAsItIs(t *testing.T) {
	install(t)
	p := provider(80)
	p.Name = "shared"
	d := agentgateway.New(cluster.Controller)
	r, err := d.Render(p, accepted("tools"))
	if err != nil {
		t.Fatal(err)
	}
	for name, labels := range map[string]map[string]string{
		"shared.tools.acme.all": {"made-by": "somebody"},
		"theirs":                nil,
	} {
		o := &unstructured.Unstructured{}
		o.SetAPIVersion("agentgateway.dev/v1alpha1")
		o.SetKind("AgentgatewayPolicy")
		o.SetNamespace(ns)
		o.SetName(name)
		o.SetLabels(labels)
		o.Object["spec"] = map[string]any{"traffic": map[string]any{"authorization": map[string]any{"action": "Allow", "policy": map[string]any{"matchExpressions": []any{"true"}}}}}
		if err := cluster.Admin.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	err = d.Deploy(t.Context(), p, r)
	if reason(err) != "NotOurs" || !strings.Contains(err.Error(), "uid-of-acme") {
		t.Errorf("%v", err)
	}
	policies, routes := there(t, "AgentgatewayPolicy"), there(t, "HTTPRoute")
	if policies["theirs"] == "" || policies["shared.tools.acme.all"] == "" {
		t.Error("another's object was removed")
	}
	if routes["shared.tools.acme.all"] != "" {
		t.Error("the Org's routes were written, though one of its objects is another's")
	}
	if routes["shared.tools.globex.all"] == "" {
		t.Error("another Org's routes weren't written")
	}
	if routes["shared.tools.globex"] != "" {
		t.Error("a route that answers with the hash was written, though the deploy failed")
	}
}

// A Model and an Org deleted and made again under their names have new uids. The objects with the earlier marks are removed, with the
// controller's own rights, and the next deploy writes them again.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAModelAndAnOrgMadeAgainGetTheirObjects(t *testing.T) {
	install(t)
	p := provider(80)
	p.Name = "again"
	d := agentgateway.New(cluster.Controller)
	r, err := d.Render(p, accepted("models"))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Deploy(t.Context(), p, r); err != nil {
		t.Fatal(err)
	}
	in := accepted("models")
	in.Models[0].UID = "model-uid-made-again"
	in.Orgs[0].Org.UID = "uid-of-acme-made-again"
	if r, err = d.Render(p, in); err != nil {
		t.Fatal(err)
	}
	if err := d.Deploy(t.Context(), p, r); reason(err) != "NoAnswer" {
		t.Errorf("the first deploy after: %v", err)
	}
	if there(t, "AgentgatewayBackend")["again.models.qwen3-14b-awq"] != "" || there(t, "HTTPRoute")["again.models.acme.qwen3-14b-awq"] != "" {
		t.Error("an object with the earlier mark is still there")
	}
	if err := d.Deploy(t.Context(), p, r); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		o     client.Object
		name  string
		owner string
	}{
		{&corev1.Secret{}, "again.models.qwen3-14b-awq", "model-uid-made-again"},
		{object("agentgateway.dev/v1alpha1", "AgentgatewayBackend"), "again.models.qwen3-14b-awq", "model-uid-made-again"},
		{object("gateway.networking.k8s.io/v1", "HTTPRoute"), "again.models.acme.qwen3-14b-awq", "uid-of-acme-made-again"},
		{object("gateway.networking.k8s.io/v1", "HTTPRoute"), "again.models.globex.qwen3-14b-awq", "uid-of-globex"},
	} {
		if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: c.name}, c.o); err != nil || c.o.GetLabels()["loopstrata.org/owner"] != c.owner {
			t.Errorf("%s: %v %v", c.name, c.o.GetLabels(), err)
		}
	}
}

func object(apiVersion, kind string) *unstructured.Unstructured {
	o := &unstructured.Unstructured{}
	o.SetAPIVersion(apiVersion)
	o.SetKind(kind)
	return o
}

// The controller may do what the driver needs in the gateway's namespace, and nothing more. It can't list Secrets, change the Gateway,
// start pods or write in another namespace.
//
// Rule: docs/CONTROLLER.md#security
func TestTheControllersRightsInTheGatewaysNamespace(t *testing.T) {
	for _, c := range []struct {
		verb, group, resource, namespace string
		may                              bool
	}{
		{"get", "gateway.networking.k8s.io", "gateways", ns, true},
		{"create", "gateway.networking.k8s.io", "httproutes", ns, true},
		{"delete", "agentgateway.dev", "agentgatewaypolicies", ns, true},
		{"update", "agentgateway.dev", "agentgatewaybackends", ns, true},
		{"create", "", "secrets", ns, true},
		{"list", "", "pods", ns, true},

		{"list", "", "secrets", ns, false},
		{"watch", "", "secrets", ns, false},
		{"create", "gateway.networking.k8s.io", "gateways", ns, false},
		{"update", "gateway.networking.k8s.io", "gateways", ns, false},
		{"create", "gateway.networking.k8s.io", "httproutes", "default", false},
		{"create", "agentgateway.dev", "agentgatewayparameters", ns, false},
		{"update", "agentgateway.dev", "agentgatewaypolicies", "kube-system", false},
		{"get", "", "pods", ns, false},
		{"create", "", "pods", ns, false},
		{"create", "", "pods/exec", ns, false},
		{"create", "", "pods/portforward", ns, false},
		{"update", "apps", "deployments", ns, false},
		{"get", "", "secrets", "kube-system", false},
	} {
		resource, sub, _ := strings.Cut(c.resource, "/")
		r := &authorizationv1.SelfSubjectAccessReview{Spec: authorizationv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authorizationv1.ResourceAttributes{
			Verb: c.verb, Group: c.group, Resource: resource, Subresource: sub, Namespace: c.namespace, Name: ""}}}
		if err := cluster.Controller.Create(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if r.Status.Allowed != c.may {
			t.Errorf("%s %s in %q: allowed is %v", c.verb, c.resource, c.namespace, r.Status.Allowed)
		}
	}
}

func put(t *testing.T, apiVersion, kind, name string, spec map[string]any) *unstructured.Unstructured {
	t.Helper()
	o := &unstructured.Unstructured{}
	o.SetAPIVersion(apiVersion)
	o.SetKind(kind)
	o.SetNamespace(ns)
	o.SetName(name)
	o.Object["spec"] = spec
	if err := cluster.Admin.Create(t.Context(), o); apierrors.IsAlreadyExists(err) {
		old := o.DeepCopy()
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(o), old); err != nil {
			t.Fatal(err)
		}
		old.Object["spec"] = spec
		if err := cluster.Admin.Update(t.Context(), old); err != nil {
			t.Fatal(err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	return o
}

// The check needs the Gateway, its class, and the exact policy that refuses every call without a route. Each one that's missing or
// changed has its own message.
func TestCheckAsksForTheGatewayAndThePolicyThatRefuses(t *testing.T) {
	install(t)
	d := agentgateway.New(cluster.Controller)
	p := provider(80)
	p.Config["gateway"] = "checked"
	deny := map[string]any{
		"targetRefs": []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": "checked"}},
		"traffic":    map[string]any{"authorization": map[string]any{"action": "Allow", "policy": map[string]any{"matchExpressions": []any{"false"}}}},
	}
	steps := []struct {
		do   func()
		says string
	}{
		{func() {}, "no Gateway checked"},
		{func() {
			put(t, "gateway.networking.k8s.io/v1", "Gateway", "checked", map[string]any{"gatewayClassName": "other"})
		}, "isn't of the class agentgateway"},
		{func() {
			put(t, "gateway.networking.k8s.io/v1", "Gateway", "checked", map[string]any{"gatewayClassName": "agentgateway"})
		}, "there's no policy loopstrata-deny"},
		{func() {
			changed := map[string]any{"targetRefs": deny["targetRefs"], "traffic": map[string]any{"authorization": map[string]any{"action": "Allow",
				"policy": map[string]any{"matchExpressions": []any{"true"}}}}}
			put(t, "agentgateway.dev/v1alpha1", "AgentgatewayPolicy", agentgateway.DenyPolicy, changed)
		}, "isn't the one in the skill"},
		{func() { put(t, "agentgateway.dev/v1alpha1", "AgentgatewayPolicy", agentgateway.DenyPolicy, deny) }, ""},
	}
	for _, s := range steps {
		s.do()
		err := d.Check(t.Context(), p)
		if s.says == "" && err != nil || s.says != "" && (err == nil || !strings.Contains(err.Error(), s.says)) {
			t.Errorf("%q: %v", s.says, err)
		}
	}
}

// Live asks the pods that the controller may list, at their own address. Here both are at 127.0.0.1, where one server answers for both.
func TestLiveAsksEachCopyWithTheControllersRights(t *testing.T) {
	install(t)
	d := agentgateway.New(cluster.Controller)
	r := render(t, d, accepted("tools"))
	answers := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(r.Hash)) }))
	defer answers.Close()
	_, port, _ := net.SplitHostPort(answers.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	for _, name := range []string{"gateway-a", "gateway-b"} {
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{"gateway.networking.k8s.io/gateway-name": "gateway"}},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "agentgateway", Image: "cr.agentgateway.dev/agentgateway:v1.8.1"}}}}
		if err := cluster.Admin.Create(t.Context(), pod); err != nil {
			t.Fatal(err)
		}
		pod.Status = corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "127.0.0.1", PodIPs: []corev1.PodIP{{IP: "127.0.0.1"}}}
		if err := cluster.Admin.Status().Update(t.Context(), pod); err != nil {
			t.Fatal(err)
		}
	}
	// Without the policies, a route could let anybody through, so the driver can't tell.
	if live, err := d.Live(t.Context(), provider(n), r); err == nil || !strings.Contains(err.Error(), "isn't in the cluster") {
		t.Errorf("without the policies: %+v %v", live, err)
	}
	if err := d.Deploy(t.Context(), provider(n), r); err != nil {
		t.Fatal(err)
	}
	all := func(left int) {
		t.Helper()
		live, err := d.Live(t.Context(), provider(n), r)
		if err != nil || live.Has != "all" || len(live.Copies) != 2 || len(live.Left) != left ||
			slices.ContainsFunc(live.Copies, func(c drivers.Copy) bool { return c.Hash != r.Hash || c.Version != "v1.8.1" }) {
			t.Errorf("%d left: %+v %v", left, live, err)
		}
	}
	// No agentgateway runs here, so each policy waits until the test gives it a status.
	policies := &unstructured.UnstructuredList{}
	policies.SetAPIVersion("agentgateway.dev/v1alpha1")
	policies.SetKind("AgentgatewayPolicyList")
	if err := cluster.Admin.List(t.Context(), policies, client.InNamespace(ns), client.MatchingLabels{"loopstrata.org/gateway": "gateway", "loopstrata.org/part": "tools"}); err != nil {
		t.Fatal(err)
	}
	all(4) // both Tools of both Orgs. The policies of the routes that only Live asks don't count
	for i := range policies.Items {
		o := &policies.Items[i]
		o.Object["status"] = map[string]any{"ancestors": []any{map[string]any{"conditions": []any{
			map[string]any{"type": "Accepted", "status": "True", "reason": "Valid", "message": "Policy accepted"}}}}}
		if err := cluster.Admin.Status().Update(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	all(0)
}

// A key goes to the gateway only if its Secret names the gateway's host, and the host that the gateway sends it to.
//
// Rule: docs/CONTROLLER.md#where-a-secret-may-be-sent
func TestNoKeyGoesToAGatewayThatTheSecretDoesntName(t *testing.T) {
	install(t)
	p := provider(80)
	p.Name = "unnamed"
	d := agentgateway.New(cluster.Controller)
	r, err := d.Render(p, accepted("models"))
	if err != nil || len(r.Keys) != 1 {
		t.Fatal(err, r.Keys)
	}
	r.Keys[0].Credential = drivers.NewCredential(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "in-house",
		Annotations: map[string]string{drivers.HostsAnnotation: "models.internal.example.net"}}, Data: map[string][]byte{"api-key": []byte(key)}})
	if err := d.Deploy(t.Context(), p, r); reason(err) != "HostNotAllowed" || strings.Contains(err.Error(), key) {
		t.Errorf("%v", err)
	}
	s := &corev1.Secret{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "unnamed.models.qwen3-14b-awq"}, s); !apierrors.IsNotFound(err) {
		t.Errorf("the key was copied: %v", err)
	}
	if there(t, "HTTPRoute")["unnamed.models.acme.qwen3-14b-awq"] != "" {
		t.Error("a route to the Model was written without its key")
	}
}
