package agentgateway

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

const smallNamespace = "loopstrata-gateways-openapi"

// gatewayWithSmall is a provider that serves openapi Tools too.
var gatewayWithSmall = drivers.Provider{Name: "gateway", URL: gateway.URL, Config: map[string]any{"namespace": "loopstrata-gateways", "gateway": "gateway", "port": int64(80),
	"openapiNamespace": smallNamespace, "openapiImage": smallOnes.image}}

// openapiOrgs is two Orgs, each with an openapi Tool `orders`. change changes acme's document.
func openapiOrgs(change func(string) string) drivers.Accepted {
	in := orgs("tools")
	in.Documents = map[string][]byte{}
	for i := range in.Orgs {
		o := &in.Orgs[i]
		d := strings.ReplaceAll(ordersDocument, "acme", o.Org.Name)
		if o.Org.Name == "acme" && change != nil {
			d = change(d)
		}
		tool := ordersTool(d)
		tool.UID = types.UID("tool-uid-" + o.Org.Name)
		tool.API.Server = "http://orders." + o.Org.Name + ".svc:9000/v1"
		o.Tools = []drivers.Tool{tool}
		o.Agents[0].Operations = []string{"orders.get_order", "orders.issue_refund"}
		o.Agents[1].Operations = []string{"orders.get_order"}
		o.Roles = map[string][]string{"orders.get_order": {"customer"}, "orders.issue_refund": {"support_staff"}}
		in.Documents[tool.API.Hash] = []byte(d)
	}
	return in
}

func renderSmall(t *testing.T, in drivers.Accepted) drivers.Rendered {
	t.Helper()
	r, err := New(nil).Render(gatewayWithSmall, in)
	if err != nil || len(r.Left) > 0 {
		t.Fatal(err, r.Left)
	}
	return r
}

// smallNameOf is the name of an Org's small gateway in a configuration.
func smallNameOf(t *testing.T, r drivers.Rendered, org string) string {
	t.Helper()
	for _, o := range objectsOf(t, r) {
		if o.GetKind() == "Deployment" && o.GetLabels()[ownerLabel] == "uid-of-"+org {
			return o.GetName()
		}
	}
	t.Fatalf("%s has no small gateway", org)
	return ""
}

// starting is a client where a Deployment is ready only once `ready` says so.
type starting struct {
	client.Client
	ready func(name string) bool
	asked int
}

func (s *starting) Get(ctx context.Context, key client.ObjectKey, o client.Object, opts ...client.GetOption) error {
	if err := s.Client.Get(ctx, key, o, opts...); err != nil {
		return err
	}
	if u, ok := o.(*unstructured.Unstructured); ok && u.GetKind() == "Deployment" {
		s.asked++
		if s.ready(key.Name) {
			return unstructured.SetNestedField(u.Object, int64(1), "status", "availableReplicas")
		}
	}
	return nil
}

type smallCluster struct {
	*Driver
	kube *starting
	log  *[]string
	fail func(verb string, o client.Object) error
}

func newSmallCluster(t *testing.T) *smallCluster {
	c := &smallCluster{}
	kube, log := writes(t, func(verb string, o client.Object) error {
		if c.fail != nil {
			return c.fail(verb, o)
		}
		return nil
	})
	c.kube, c.log = &starting{Client: kube, ready: func(string) bool { return true }}, log
	c.Driver = newDriver(c.kube, nil)
	c.waits = waits{ready: 200 * time.Millisecond, reach: 20 * time.Millisecond, settle: time.Millisecond, gone: 50 * time.Millisecond, tick: time.Millisecond}
	return c
}

func (c *smallCluster) deploy(t *testing.T, r drivers.Rendered) {
	t.Helper()
	*c.log = nil
	if err := c.Deploy(t.Context(), gatewayWithSmall, r); err != nil {
		t.Fatal(err)
	}
}

func (c *smallCluster) has(t *testing.T, apiVersion, kind, namespace, name string) bool {
	t.Helper()
	err := c.kube.Get(t.Context(), types.NamespacedName{Namespace: namespace, Name: name}, object(apiVersion, kind))
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	return err == nil
}

// sendsTo is the small gateway that the first gateway sends acme's calls to.
func (c *smallCluster) sendsTo(t *testing.T) string {
	t.Helper()
	o := object(agw, "AgentgatewayBackend")
	if err := c.kube.Get(t.Context(), types.NamespacedName{Namespace: "loopstrata-gateways", Name: "gateway.tools.acme.orders"}, o); err != nil {
		t.Fatal(err)
	}
	targets, _, _ := unstructured.NestedSlice(o.Object, "spec", "mcp", "targets")
	host, _, _ := unstructured.NestedString(targets[0].(map[string]any), "static", "host")
	name, _, _ := strings.Cut(host, ".")
	return name
}

// inOrder checks that the writes have these, one after the other.
func inOrder(t *testing.T, log []string, want ...string) {
	t.Helper()
	at := -1
	for _, w := range want {
		i := slices.Index(log, w)
		if i < 0 || i < at {
			t.Fatalf("%q isn't there, or too early, in\n%s", w, strings.Join(log, "\n"))
		}
		at = i
	}
}

func anotherText(d string) string {
	return strings.Replace(d, `"title":"Orders"`, `"title":"Orders 2"`, 1)
}

func TestASmallGatewayComesBeforeItsCalls(t *testing.T) {
	c := newSmallCluster(t)
	r := renderSmall(t, openapiOrgs(nil))
	n := smallNameOf(t, r, "acme")
	c.deploy(t, r)
	inOrder(t, *c.log, "create NetworkPolicy/"+n, "create ConfigMap/"+n, "create Service/"+n, "create Deployment/"+n,
		"create AgentgatewayBackend/gateway.tools.acme.orders", "create AgentgatewayPolicy/gateway.tools.acme.orders", "create HTTPRoute/gateway.tools.acme.orders",
		"create HTTPRoute/gateway.tools.acme")
	if c.sendsTo(t) != n {
		t.Errorf("the calls go to %s", c.sendsTo(t))
	}
	c.deploy(t, r)
	if len(*c.log) > 0 {
		t.Errorf("the same again writes %v", *c.log)
	}
}

func TestANewDocumentStartsBeforeItGetsTheCalls(t *testing.T) {
	c := newSmallCluster(t)
	before, after := renderSmall(t, openapiOrgs(nil)), renderSmall(t, openapiOrgs(anotherText))
	was, is := smallNameOf(t, before, "acme"), smallNameOf(t, after, "acme")
	c.deploy(t, before)
	asked := 0
	var started, switched time.Time
	c.fail = func(verb string, o client.Object) error {
		if verb == "update" && o.GetObjectKind().GroupVersionKind().Kind == "AgentgatewayBackend" && switched.IsZero() {
			switched = time.Now()
		}
		return nil
	}
	c.kube.ready = func(name string) bool {
		if name == is {
			asked++
			if to := c.sendsTo(t); to != was {
				t.Errorf("it isn't ready, and the calls go to %s", to)
			}
		}
		if asked > 3 && started.IsZero() {
			started = time.Now()
		}
		return asked > 3
	}
	c.deploy(t, after)
	inOrder(t, *c.log, "create Deployment/"+is, "update AgentgatewayBackend/gateway.tools.acme.orders", "delete Deployment/"+was, "delete Service/"+was,
		"delete ConfigMap/"+was, "delete NetworkPolicy/"+was, "update AgentgatewayPolicy/gateway.tools.acme")
	if switched.Sub(started) < c.waits.reach {
		t.Errorf("the calls go there %v after it started: a node may not know its address yet", switched.Sub(started))
	}
	if asked < 4 || c.sendsTo(t) != is {
		t.Errorf("asked %d times, and the calls go to %s", asked, c.sendsTo(t))
	}
	if other := smallNameOf(t, after, "globex"); !c.has(t, "apps/v1", "Deployment", smallNamespace, other) || slices.Contains(*c.log, "update Deployment/"+other) {
		t.Error("the other Org's small gateway was touched")
	}
}

// What's taken away doesn't wait for the new small gateway: the old one can still do it.
func TestWhatIsTakenAwayDoesNotWait(t *testing.T) {
	for name, change := range map[string]func(in *drivers.Accepted){
		"an operation": func(in *drivers.Accepted) {
			delete(in.Orgs[0].Tools[0].Operations, "issue_refund")
		},
		"an agent's right": func(in *drivers.Accepted) { in.Orgs[0].Agents[1].Operations = nil },
		"a call's path": func(in *drivers.Accepted) {
			tool := &in.Orgs[0].Tools[0]
			d := strings.ReplaceAll(string(in.Documents[tool.API.Hash]), "/orders/{id}/refund", "/orders/{id}/ask-refund")
			moved := ordersTool(d)
			tool.API.Hash = moved.API.Hash
			tool.API.Calls["refund"] = drivers.Call{Method: "POST", Path: "/orders/{id}/ask-refund"}
			in.Documents[tool.API.Hash] = []byte(d)
		},
		"the server": func(in *drivers.Accepted) { in.Orgs[0].Tools[0].API.Server = "http://other.acme.svc:9000/v1" },
	} {
		t.Run(name, func(t *testing.T) {
			c := newSmallCluster(t)
			c.deploy(t, renderSmall(t, openapiOrgs(nil)))
			in := openapiOrgs(anotherText) // the document changes too, so there's a new small gateway in each case
			change(&in)
			after := renderSmall(t, in)
			is := smallNameOf(t, after, "acme")
			c.waits.ready = time.Minute
			c.kube.ready = func(name string) bool {
				if name == is && c.sendsTo(t) != is {
					t.Error("it waits, and the calls still go to the old small gateway")
				}
				return true
			}
			c.deploy(t, after)
			if c.sendsTo(t) != is {
				t.Errorf("the calls go to %s", c.sendsTo(t))
			}
		})
	}
}

func TestADocumentThatDoesNotStartStopsOnlyItsTool(t *testing.T) {
	c := newSmallCluster(t)
	before, after := renderSmall(t, openapiOrgs(nil)), renderSmall(t, openapiOrgs(anotherText))
	c.deploy(t, before)
	is := smallNameOf(t, after, "acme")
	c.kube.ready = func(name string) bool { return name != is }
	c.deploy(t, after)
	if c.sendsTo(t) != is || c.has(t, "apps/v1", "Deployment", smallNamespace, smallNameOf(t, before, "acme")) {
		t.Error("the old small gateway still serves")
	}
	if h := probeHash(t, c.kube, "globex"); h != after.Hash {
		t.Errorf("the deploy isn't done: %s", h)
	}
}

func TestTheNetworkPolicyStaysWhileAPodEnds(t *testing.T) {
	c := newSmallCluster(t)
	before, after := renderSmall(t, openapiOrgs(nil)), renderSmall(t, openapiOrgs(anotherText))
	c.deploy(t, before)
	was := smallNameOf(t, before, "acme")
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "ending", Namespace: smallNamespace, Labels: map[string]string{smallLabel: was}}}
	if err := c.kube.Create(t.Context(), pod); err != nil {
		t.Fatal(err)
	}
	c.deploy(t, after)
	if c.has(t, "apps/v1", "Deployment", smallNamespace, was) || !c.has(t, "networking.k8s.io/v1", "NetworkPolicy", smallNamespace, was) {
		t.Error("the Deployment must go, and the NetworkPolicy stay while a pod is there")
	}
	if err := c.kube.Delete(t.Context(), pod); err != nil {
		t.Fatal(err)
	}
	c.deploy(t, after)
	if c.has(t, "networking.k8s.io/v1", "NetworkPolicy", smallNamespace, was) {
		t.Error("the NetworkPolicy is still there after the pod ended")
	}
}

func TestAToolThatIsTakenAwayLosesItsRouteFirst(t *testing.T) {
	c := newSmallCluster(t)
	before := renderSmall(t, openapiOrgs(nil))
	c.deploy(t, before)
	in := openapiOrgs(nil)
	in.Orgs[0].Tools = nil
	after := renderSmall(t, in)
	c.deploy(t, after)
	was := smallNameOf(t, before, "acme")
	inOrder(t, *c.log, "delete HTTPRoute/gateway.tools.acme.orders", "delete AgentgatewayPolicy/gateway.tools.acme.orders", "delete AgentgatewayBackend/gateway.tools.acme.orders",
		"delete Deployment/"+was, "delete NetworkPolicy/"+was, "update AgentgatewayPolicy/gateway.tools.acme")
}

// One Tool whose small gateway can't be written loses its route. Everything else goes on, and the deploy succeeds.
func TestASmallGatewayThatCannotBeWritten(t *testing.T) {
	before, after := renderSmall(t, openapiOrgs(nil)), renderSmall(t, openapiOrgs(anotherText))
	is, was := smallNameOf(t, after, "acme"), smallNameOf(t, before, "acme")
	for _, kind := range []string{"NetworkPolicy", "ConfigMap", "Service", "Deployment"} {
		t.Run("forbidden "+kind, func(t *testing.T) {
			c := newSmallCluster(t)
			c.deploy(t, before)
			c.fail = func(verb string, o client.Object) error {
				if o.GetName() == is && o.GetObjectKind().GroupVersionKind().Kind == kind {
					return apierrors.NewForbidden(schema.GroupResource{}, is, errors.New("over quota"))
				}
				return nil
			}
			c.deploy(t, after)
			if c.has(t, gwAPI, "HTTPRoute", "loopstrata-gateways", "gateway.tools.acme.orders") || c.has(t, "apps/v1", "Deployment", smallNamespace, was) {
				t.Error("the Tool still has its route, or its old small gateway")
			}
			if !c.has(t, gwAPI, "HTTPRoute", "loopstrata-gateways", "gateway.tools.globex.orders") || probeHash(t, c.kube, "globex") != after.Hash {
				t.Error("the other Org's Tool is held up")
			}
			if slices.Contains(*c.log, "create Deployment/"+is) { // also if it was removed again
				t.Errorf("its pods start without its %s", kind)
			}
		})
	}
	t.Run("for a moment", func(t *testing.T) {
		c := newSmallCluster(t)
		c.deploy(t, before)
		c.fail = func(verb string, o client.Object) error {
			if o.GetName() == is {
				return apierrors.NewTimeoutError("made up", 1)
			}
			return nil
		}
		e, ok := errors.AsType[*drivers.Error](c.Deploy(t.Context(), gatewayWithSmall, after))
		if !ok || !e.Again || probeHash(t, c.kube, "acme") != before.Hash || !c.has(t, "apps/v1", "Deployment", smallNamespace, was) {
			t.Errorf("it says %v, the hash is %s", e, probeHash(t, c.kube, "acme"))
		}
		c.fail = nil
		c.deploy(t, after)
		if probeHash(t, c.kube, "acme") != after.Hash || c.has(t, "apps/v1", "Deployment", smallNamespace, was) {
			t.Error("the next deploy doesn't finish the work")
		}
	})
	t.Run("another's Service has the name", func(t *testing.T) {
		c := newSmallCluster(t)
		theirs := object("v1", "Service")
		theirs.SetName(is)
		theirs.SetNamespace(smallNamespace)
		theirs.SetLabels(map[string]string{"made-by": "somebody"})
		if err := c.kube.Create(t.Context(), theirs); err != nil {
			t.Fatal(err)
		}
		c.deploy(t, after)
		if c.has(t, agw, "AgentgatewayBackend", "loopstrata-gateways", "gateway.tools.acme.orders") {
			t.Error("the user's token would go to another's Service")
		}
		if err := c.kube.Get(t.Context(), client.ObjectKeyFromObject(theirs), theirs); err != nil || theirs.GetLabels()["made-by"] != "somebody" {
			t.Errorf("another's Service was changed: %v", err)
		}
	})
}

func TestWhatSomebodyChangedIsPutBack(t *testing.T) {
	c := newSmallCluster(t)
	r := renderSmall(t, openapiOrgs(nil))
	n := smallNameOf(t, r, "acme")
	c.deploy(t, r)
	key := types.NamespacedName{Namespace: smallNamespace, Name: n}
	for _, x := range []struct {
		apiVersion, kind string
		value            any
		at               []string
	}{
		{"networking.k8s.io/v1", "NetworkPolicy", []any{map[string]any{}}, []string{"spec", "ingress"}},
		{"v1", "ConfigMap", "{}", []string{"data", "openapi.json"}},
		{"v1", "Service", map[string]any{"app": "other"}, []string{"spec", "selector"}},
		{"apps/v1", "Deployment", int64(0), []string{"spec", "replicas"}},
	} {
		o := object(x.apiVersion, x.kind)
		if err := c.kube.Get(t.Context(), key, o); err != nil {
			t.Fatal(err)
		}
		right, _, _ := unstructured.NestedFieldCopy(o.Object, x.at...)
		if err := unstructured.SetNestedField(o.Object, x.value, x.at...); err != nil {
			t.Fatal(err)
		}
		delete(o.Object, "immutable")
		// A default that the API server adds isn't a change.
		_ = unstructured.SetNestedField(o.Object, "added", "spec", "aDefault")
		if err := c.kube.Update(t.Context(), o); err != nil {
			t.Fatal(err)
		}
		c.deploy(t, r)
		if err := c.kube.Get(t.Context(), key, o); err != nil {
			t.Fatal(err)
		}
		if now, _, _ := unstructured.NestedFieldCopy(o.Object, x.at...); !within(right, now) || !within(now, right) {
			t.Errorf("%s: %v, and not %v", x.kind, now, right)
		}
	}
}

func TestSmallGatewaysNeedTheirOwnNamespace(t *testing.T) {
	for name, change := range map[string]map[string]any{
		"the Gateway's own":         {"openapiNamespace": "loopstrata-gateways"},
		"no image":                  {"openapiImage": ""},
		"an image without a digest": {"openapiImage": "cr.agentgateway.dev/agentgateway:v1.8.1"},
	} {
		p := gatewayWithSmall
		p.Config = map[string]any{}
		for _, from := range []map[string]any{gatewayWithSmall.Config, change} {
			for k, v := range from {
				p.Config[k] = v
			}
		}
		if _, err := New(nil).Render(p, openapiOrgs(nil)); err == nil || !strings.Contains(err.Error(), "namespace of their own") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Without the setting, openapi Tools are left out as before.
	r, err := New(nil).Render(gateway, openapiOrgs(nil))
	if err != nil || len(r.Left) != 2 || r.Left[0].Reason != "NotSupported" {
		t.Errorf("%v %v", err, r.Left)
	}
}
