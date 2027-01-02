package cluster

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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

const smallNamespace = testcluster.SmallNamespace

const smallLabel = "loopstrata.org/small-gateway"

func withSmall(namespace string) drivers.Provider {
	p := provider(80)
	p.Name = "small"
	p.Config["openapi"] = map[string]any{"namespace": namespace, "image": "cr.agentgateway.dev/agentgateway@sha256:" + strings.Repeat("0", 64), "toolsPerOrg": int64(20)}
	return p
}

// openapi is one Org with a Tool that has a small gateway.
func openapi(title string) drivers.Accepted {
	document := []byte(`{"info":{"title":"` + title + `","version":"1"},"openapi":"3.0.3","paths":{"/orders":{"get":{"operationId":"get_order_status","responses":{"200":{"description":"ok"}}}}},"servers":[{"url":"http://orders.acme.svc:8080/v1"}]}`)
	sum := sha256.Sum256(document)
	hash := hex.EncodeToString(sum[:])
	in := accepted("tools")
	in.Orgs, in.Documents = in.Orgs[:1], map[string][]byte{hash: document}
	o := &in.Orgs[0]
	o.Tools = o.Tools[:1]
	o.Tools[0].Backend, o.Tools[0].URL = "openapi", "http://orders.acme.svc:8080/openapi.json"
	o.Tools[0].API = &drivers.API{Hash: hash, Server: "http://orders.acme.svc:8080/v1", Calls: map[string]drivers.Call{"get_order_status": {Method: "GET", Path: "/orders"}}}
	o.Agents[0].Operations = []string{"orders.get_order_status"}
	return in
}

func renderSmall(t *testing.T, in drivers.Accepted) (drivers.Rendered, map[string]*unstructured.Unstructured) {
	t.Helper()
	r, err := agentgateway.New(nil).Render(withSmall(smallNamespace), in)
	if err != nil || len(r.Left) > 0 {
		t.Fatalf("%v %+v", err, r.Left)
	}
	var all []*unstructured.Unstructured
	if err := json.Unmarshal(r.Config, &all); err != nil {
		t.Fatal(err)
	}
	small := map[string]*unstructured.Unstructured{}
	for _, o := range all {
		if o.GetNamespace() == smallNamespace {
			small[o.GetKind()] = o
		}
	}
	if len(small) != 4 {
		t.Fatalf("a small gateway has %d objects", len(small))
	}
	return r, small
}

// With every policy of the repository there, also Substrate's, the controller makes, changes and removes small gateways with only its own rights.
func TestSmallGatewaysWithTheControllersRights(t *testing.T) {
	install(t)
	d := agentgateway.New(cluster.Controller)
	p := withSmall(smallNamespace)
	names := func() []string {
		t.Helper()
		var out []string
		for _, k := range [][2]string{{"networking.k8s.io/v1", "NetworkPolicy"}, {"v1", "ConfigMap"}, {"v1", "Service"}, {"apps/v1", "Deployment"}} {
			l := &unstructured.UnstructuredList{}
			l.SetAPIVersion(k[0])
			l.SetKind(k[1] + "List")
			if err := cluster.Admin.List(t.Context(), l, client.InNamespace(smallNamespace), client.HasLabels{smallLabel}); err != nil {
				t.Fatal(err)
			}
			for _, o := range l.Items {
				out = append(out, k[1]+"/"+o.GetName())
			}
		}
		slices.Sort(out)
		return out
	}
	deploy := func(in drivers.Accepted) []string {
		t.Helper()
		r, small := renderSmall(t, in)
		if err := d.Deploy(t.Context(), p, r); err != nil {
			t.Fatal(err)
		}
		var want []string
		for kind, o := range small {
			want = append(want, kind+"/"+o.GetName())
		}
		slices.Sort(want)
		return want
	}
	if want := deploy(openapi("one")); !slices.Equal(names(), want) {
		t.Errorf("there's %v, and not %v", names(), want)
	}

	// Somebody changes a Deployment. The next deploy puts it back.
	_, small := renderSmall(t, openapi("one"))
	key := client.ObjectKeyFromObject(small["Deployment"])
	there := func() *unstructured.Unstructured {
		o := &unstructured.Unstructured{}
		o.SetAPIVersion("apps/v1")
		o.SetKind("Deployment")
		if err := cluster.Admin.Get(t.Context(), key, o); err != nil {
			t.Fatal(err)
		}
		return o
	}
	o := there()
	if err := unstructured.SetNestedField(o.Object, int64(3), "spec", "replicas"); err != nil {
		t.Fatal(err)
	}
	if err := cluster.Admin.Update(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	deploy(openapi("one"))
	if n, _, _ := unstructured.NestedInt64(there().Object, "spec", "replicas"); n != 1 {
		t.Errorf("the Deployment has %d replicas", n)
	}

	// Another document: another small gateway, and the first one goes.
	if want := deploy(openapi("two")); !slices.Equal(names(), want) {
		t.Errorf("there's %v, and not %v", names(), want)
	}
	// The policy that closes the namespace has no label of the driver's, and stays.
	closed := &unstructured.Unstructured{}
	closed.SetAPIVersion("networking.k8s.io/v1")
	closed.SetKind("NetworkPolicy")
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: smallNamespace, Name: "closed"}, closed); err != nil {
		t.Error(err)
	}
}

// Everything that the driver writes passes, and with one thing changed it doesn't. The controller has every right here, so the policies refuse alone.
//
// Rule: docs/CONTROLLER.md#what-the-admission-policies-refuse
func TestWhatTheControllerMayNotStart(t *testing.T) {
	_, small := renderSmall(t, openapi("refused"))
	controller := cluster.Status // the controller's name, with the rights of a cluster admin
	for kind, o := range small {
		if err := controller.Create(t.Context(), o.DeepCopy(), client.DryRunAll); err != nil {
			t.Errorf("the driver's own %s: %v", kind, err)
		}
	}
	seen := map[string]bool{}
	refused := func(t *testing.T, err error, message string) {
		t.Helper()
		seen[message] = true
		if err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("it says %v, and not %q", err, message)
		}
	}
	type fields = map[string]any
	set := func(value any, at ...string) func(o fields) {
		return func(o fields) {
			if err := unstructured.SetNestedField(o, value, at...); err != nil {
				t.Fatal(err)
			}
		}
	}
	spec := func(value any, at ...string) func(o fields) { return set(value, append([]string{"spec"}, at...)...) }
	pod := func(value any, at ...string) func(o fields) {
		return spec(value, append([]string{"template", "spec"}, at...)...)
	}
	container := func(change func(c fields)) func(o fields) {
		return func(o fields) {
			change(o["spec"].(fields)["template"].(fields)["spec"].(fields)["containers"].([]any)[0].(fields))
		}
	}
	also := func(value any, at ...string) func(o fields) { // one more in a list
		return func(o fields) {
			list, _, _ := unstructured.NestedSlice(o, at...)
			set(append(list, value), at...)(o)
		}
	}
	in := func(namespace string) fields {
		return fields{"matchLabels": fields{"kubernetes.io/metadata.name": namespace}}
	}
	pods := fields{"matchLabels": fields{"app": "x"}}
	port := func(n int64) []any { return []any{fields{"protocol": "TCP", "port": n}} }
	digest := "@sha256:" + strings.Repeat("0", 64)
	const (
		labelled   = "the controller labels each part of a small gateway with its name and its owner"
		one        = "a small gateway has one container"
		image      = "a small gateway runs agentgateway's image, with its digest"
		itsFile    = "a small gateway only reads its own file"
		variables  = "a small gateway gets no variables, so no value of a Secret"
		mounts     = "a small gateway mounts only its own ConfigMap"
		token      = "a small gateway has no service account's token, and no Secret for its image"
		named      = "a small gateway's pods have its name, so that its NetworkPolicy holds for them"
		forItsPods = "the controller's NetworkPolicy is for the pods of one small gateway"
		both       = "a small gateway's NetworkPolicy limits what comes in and what goes out"
		reached    = "a small gateway is reached only at named ports, from named pods of a named namespace"
		reaches    = "a small gateway reaches only named namespaces, and no address"
		platform   = "a small gateway reaches nothing of the platform or of Kubernetes but DNS"
		inside     = "a small gateway's Service has an address in the cluster only"
		leads      = "a small gateway's Service leads only to its own pods"
		files      = "a small gateway's files can't be changed later"
	)
	for _, c := range []struct {
		kind, name string
		change     func(o fields)
		message    string
	}{
		{"ConfigMap", "no name in its label", set("t-other", "metadata", "labels", smallLabel), labelled},
		{"Service", "no owner", set("", "metadata", "labels", "loopstrata.org/owner"), labelled},

		{"Deployment", "a second container", also(fields{"name": "x", "image": "cr.agentgateway.dev/agentgateway" + digest, "args": []any{"-f", "/etc/gateway/config.json"}}, "spec", "template", "spec", "containers"), one},
		{"Deployment", "a container before it", pod([]any{fields{"name": "x", "image": "x"}}, "initContainers"), one},
		{"Deployment", "another image", container(func(c fields) { c["image"] = "example.net/evil" + digest }), image},
		{"Deployment", "an image whose name begins the same", container(func(c fields) { c["image"] = "cr.agentgateway.dev/agentgateway-evil" + digest }), image},
		{"Deployment", "a tag", container(func(c fields) { c["image"] = "cr.agentgateway.dev/agentgateway:v1.8.1" }), image},
		{"Deployment", "a digest that isn't one", container(func(c fields) { c["image"] = "cr.agentgateway.dev/agentgateway@sha256:0" }), image},
		{"Deployment", "a command", container(func(c fields) { c["command"] = []any{"sh"} }), itsFile},
		{"Deployment", "other arguments", container(func(c fields) { c["args"] = []any{"-c", "{}"} }), itsFile},
		{"Deployment", "no arguments", container(func(c fields) { delete(c, "args") }), itsFile},
		{"Deployment", "a hook", container(func(c fields) {
			c["lifecycle"] = fields{"postStart": fields{"exec": fields{"command": []any{"x"}}}}
		}), itsFile},
		{"Deployment", "a probe that runs a program", container(func(c fields) { c["readinessProbe"] = fields{"exec": fields{"command": []any{"x"}}} }), itsFile},
		{"Deployment", "another probe", container(func(c fields) { c["livenessProbe"] = fields{"exec": fields{"command": []any{"x"}}} }), itsFile},
		{"Deployment", "a probe at the start", container(func(c fields) { c["startupProbe"] = fields{"exec": fields{"command": []any{"x"}}} }), itsFile},
		{"Deployment", "a Secret's value", container(func(c fields) {
			c["env"] = []any{fields{"name": "X", "valueFrom": fields{"secretKeyRef": fields{"name": "x", "key": "x"}}}}
		}), variables},
		{"Deployment", "all of a Secret", container(func(c fields) { c["envFrom"] = []any{fields{"secretRef": fields{"name": "x"}}} }), variables},
		{"Deployment", "a Secret's volume", also(fields{"name": "x", "secret": fields{"secretName": "x"}}, "spec", "template", "spec", "volumes"), mounts},
		{"Deployment", "a token's volume", also(fields{"name": "x", "projected": fields{"sources": []any{fields{"serviceAccountToken": fields{"path": "x"}}}}}, "spec", "template", "spec", "volumes"), mounts},
		{"Deployment", "the node's files", also(fields{"name": "x", "hostPath": fields{"path": "/"}}, "spec", "template", "spec", "volumes"), mounts},
		{"Deployment", "another's ConfigMap", also(fields{"name": "x", "configMap": fields{"name": "x"}}, "spec", "template", "spec", "volumes"), mounts},
		{"Deployment", "a token", pod(true, "automountServiceAccountToken"), token},
		{"Deployment", "a token, by default", func(o fields) {
			unstructured.RemoveNestedField(o, "spec", "template", "spec", "automountServiceAccountToken")
		}, token},
		{"Deployment", "another account", pod("x", "serviceAccountName"), token},
		{"Deployment", "a Secret for the image", pod([]any{fields{"name": "x"}}, "imagePullSecrets"), token},
		{"Deployment", "pods with another name", func(o fields) {
			spec("t-other", "template", "metadata", "labels", smallLabel)(o)
			spec("t-other", "selector", "matchLabels", smallLabel)(o)
		}, named},
		{"Deployment", "pods that it finds by another label", func(o fields) {
			spec("x", "template", "metadata", "labels", "app")(o)
			spec(fields{"app": "x"}, "selector", "matchLabels")(o)
		}, named},
		{"Deployment", "fewer pods than have its name", spec([]any{fields{"key": smallLabel, "operator": "Exists"}}, "selector", "matchExpressions"), named},

		{"NetworkPolicy", "all pods", spec(fields{}, "podSelector"), forItsPods},
		{"NetworkPolicy", "another's pods", spec("t-other", "podSelector", "matchLabels", smallLabel), forItsPods},
		{"NetworkPolicy", "only what comes in", spec([]any{"Ingress"}, "policyTypes"), both},
		{"NetworkPolicy", "only what goes out", spec([]any{"Egress"}, "policyTypes"), both},
		{"NetworkPolicy", "from everywhere", also(fields{}, "spec", "ingress"), reached},
		{"NetworkPolicy", "from any pod of a namespace", also(fields{"from": []any{fields{"namespaceSelector": in("x")}}, "ports": port(3000)}, "spec", "ingress"), reached},
		{"NetworkPolicy", "from every namespace", also(fields{"from": []any{fields{"namespaceSelector": fields{}, "podSelector": pods}}, "ports": port(3000)}, "spec", "ingress"), reached},
		{"NetworkPolicy", "from an address", also(fields{"from": []any{fields{"ipBlock": fields{"cidr": "0.0.0.0/0"}}}, "ports": port(3000)}, "spec", "ingress"), reached},
		{"NetworkPolicy", "at every port", also(fields{"from": []any{fields{"namespaceSelector": in("x"), "podSelector": pods}}}, "spec", "ingress"), reached},
		{"NetworkPolicy", "to everywhere", also(fields{}, "spec", "egress"), reaches},
		{"NetworkPolicy", "to every namespace", also(fields{"to": []any{fields{"namespaceSelector": fields{}}}}, "spec", "egress"), reaches},
		{"NetworkPolicy", "to an address", also(fields{"to": []any{fields{"ipBlock": fields{"cidr": "192.0.2.0/24"}}}}, "spec", "egress"), reaches},
		{"NetworkPolicy", "to its own namespace", also(fields{"to": []any{fields{"podSelector": fields{}}}}, "spec", "egress"), reaches},
		{"NetworkPolicy", "to the controller", also(fields{"to": []any{fields{"namespaceSelector": in("loopstrata-system")}}}, "spec", "egress"), platform},
		{"NetworkPolicy", "to all of kube-system", also(fields{"to": []any{fields{"namespaceSelector": in("kube-system")}}}, "spec", "egress"), platform},
		{"NetworkPolicy", "to other pods of kube-system", also(fields{"to": []any{fields{"namespaceSelector": in("kube-system"), "podSelector": pods}}, "ports": port(53)}, "spec", "egress"), platform},
		{"NetworkPolicy", "to DNS at another port", also(fields{"to": []any{fields{"namespaceSelector": in("kube-system"), "podSelector": fields{"matchLabels": fields{"k8s-app": "kube-dns"}}}}, "ports": port(8080)}, "spec", "egress"), platform},
		{"NetworkPolicy", "to DNS at many ports", also(fields{"to": []any{fields{"namespaceSelector": in("kube-system"), "podSelector": fields{"matchLabels": fields{"k8s-app": "kube-dns"}}}},
			"ports": []any{fields{"protocol": "TCP", "port": int64(53), "endPort": int64(9000)}}}, "spec", "egress"), platform},

		{"Service", "a port on each node", spec("NodePort", "type"), inside},
		{"Service", "a load balancer", spec("LoadBalancer", "type"), inside},
		{"Service", "another name", func(o fields) { o["spec"] = fields{"type": "ExternalName", "externalName": "example.net"} }, inside},
		{"Service", "an address from outside", spec([]any{"192.0.2.1"}, "externalIPs"), inside},
		{"Service", "another's pods", spec("t-other", "selector", smallLabel), leads},
		{"Service", "no pods", func(o fields) { unstructured.RemoveNestedField(o, "spec", "selector") }, leads},

		{"ConfigMap", "one that can change", func(o fields) { delete(o, "immutable") }, files},
	} {
		t.Run(c.kind+", "+c.name, func(t *testing.T) {
			o := small[c.kind].DeepCopy()
			c.change(o.Object)
			refused(t, controller.Create(t.Context(), o, client.DryRunAll), c.message)
		})
	}

	t.Run("what isn't a small gateway's stays", func(t *testing.T) {
		const changes = "the controller changes only the parts of small gateways"
		closed := &unstructured.Unstructured{}
		closed.SetAPIVersion("networking.k8s.io/v1")
		closed.SetKind("NetworkPolicy")
		if err := controller.Get(t.Context(), types.NamespacedName{Namespace: smallNamespace, Name: "closed"}, closed); err != nil {
			t.Fatal(err)
		}
		refused(t, controller.Delete(t.Context(), closed.DeepCopy(), client.DryRunAll), changes)
		closed.SetLabels(map[string]string{smallLabel: "closed", "loopstrata.org/owner": "x"})
		closed.Object["spec"] = small["NetworkPolicy"].DeepCopy().Object["spec"]
		spec("closed", "podSelector", "matchLabels", smallLabel)(closed.Object)
		refused(t, controller.Update(t.Context(), closed, client.DryRunAll), changes)
	})
	t.Run("nobody puts a Secret there", func(t *testing.T) {
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: smallNamespace}}
		refused(t, cluster.Admin.Create(t.Context(), s, client.DryRunAll), "the namespace of the small gateways holds no Secrets")
	})
	t.Run("elsewhere, the controller still makes no Deployment", func(t *testing.T) {
		o := small["Deployment"].DeepCopy()
		o.SetNamespace(ns)
		if err := controller.Create(t.Context(), o, client.DryRunAll); err == nil || !strings.Contains(err.Error(), "the controller makes no Deployment") {
			t.Errorf("%v", err)
		}
	})
	t.Run("others aren't limited", func(t *testing.T) {
		o := small["Deployment"].DeepCopy()
		container(func(c fields) { c["image"] = "example.net/other" })(o.Object)
		if err := cluster.Admin.Create(t.Context(), o, client.DryRunAll); err != nil {
			t.Error(err)
		}
	})

	// Each rule in the file has a case here.
	docs, err := testcluster.Read(filepath.Join(testcluster.Root(), "policies", "controller-openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	rules := 0
	for _, d := range docs {
		b, _ := json.Marshal(d)
		var p struct {
			Kind string
			Spec struct{ Validations []struct{ Message string } }
		}
		if err := json.Unmarshal(b, &p); err != nil {
			t.Fatal(err)
		}
		if p.Kind != "ValidatingAdmissionPolicy" {
			continue
		}
		for _, v := range p.Spec.Validations {
			if rules++; !seen[v.Message] {
				t.Errorf("no case for the rule %q", v.Message)
			}
		}
	}
	if rules != len(seen) {
		t.Errorf("the file has %d rules, and the cases name %d", rules, len(seen))
	}
}

// The controller's own rights there: nothing on Secrets, and pods only to list them.
//
// Rule: docs/CONTROLLER.md#security
func TestTheControllersRightsAtTheSmallGateways(t *testing.T) {
	s := &corev1.Secret{}
	if err := cluster.Controller.Get(t.Context(), types.NamespacedName{Namespace: smallNamespace, Name: "x"}, s); !apierrors.IsForbidden(err) {
		t.Errorf("it reads a Secret: %v", err)
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: smallNamespace}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "x", Image: "x"}}}}
	// Pod Security refuses this pod too, so look at who says it.
	if err := cluster.Controller.Create(t.Context(), pod, client.DryRunAll); err == nil || !strings.Contains(err.Error(), `cannot create resource "pods"`) {
		t.Errorf("it makes a pod: %v", err)
	}
	if err := cluster.Controller.List(t.Context(), &corev1.PodList{}, client.InNamespace(smallNamespace)); err != nil {
		t.Error(err)
	}
}
