package engine_test

import (
	"errors"
	"fmt"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"strings"
	"testing"

	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kjson "k8s.io/apimachinery/pkg/util/json"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/testcluster"
)

// If the API server took a value that its Go type can't hold, nobody could list that kind any more: one resource would stop the controller.
func TestWhatTheAPIServerTakesFitsItsType(t *testing.T) {
	const image = `"image": "r.example.net/a@sha256:0000000000000000000000000000000000000000000000000000000000000000"`
	taken := 0
	for i, spec := range []string{
		`"Org": {"roles": ["a"], "limits": {"agents": 5.0}}`,
		`"Org": {"roles": ["a"], "limits": {"agents": 1e3}}`,
		`"Org": {"roles": ["a"], "limits": {"agents": 9223372036854775807}}`,
		`"Org": {"roles": ["a"], "limits": {"agents": 9223372036854775808}}`,
		`"Org": {"roles": ["a"], "limits": {"agents": 100000000000000000000}}`,
		`"Org": {"roles": ["a"], "limits": {"agents": 1.5}}`,
		`"Org": {"roles": ["a"], "limits": {"agents": null}}`,
		`"Org": {"roles": ["a"], "use": null, "defaultEgress": null}`,
		`"Model": {"provider": "x", "price": {"input": 10000000000000000000000000, "output": 0.1}}`,
		`"Agent": {` + image + `, "resources": {"memory": 4294967296, "cpu": "500m"}}`,
		`"Agent": {` + image + `, "resources": {"memory": 100000000000000000000}}`,
		`"Agent": {` + image + `, "settings": {"n": 100000000000000000000, "f": 1.0, "deep": [null, {"a": null}]}}`,
	} {
		kind, _, _ := strings.Cut(strings.TrimPrefix(spec, `"`), `"`)
		u := &unstructured.Unstructured{}
		if err := kjson.Unmarshal([]byte("{"+strings.Replace(spec, `"`+kind+`"`, `"spec"`, 1)+"}"), &u.Object); err != nil {
			t.Fatal(err)
		}
		u.SetAPIVersion("loopstrata.org/v1alpha1")
		u.SetKind(kind)
		u.SetName(fmt.Sprintf("extreme-%d", i))
		if kind == "Agent" {
			u.SetNamespace("default")
		}
		if err := cluster.Git.Create(t.Context(), u); err != nil {
			t.Logf("refused: %s", spec)
			continue
		}
		taken++
		o, err := engine.Scheme().New(u.GroupVersionKind())
		if err != nil {
			t.Fatal(err)
		}
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(u), o.(client.Object)); err != nil {
			t.Errorf("the API server takes %s, and the type doesn't: %v", spec, err)
		}
		if err := cluster.Git.Delete(t.Context(), u); err != nil {
			t.Error(err)
		}
	}
	if taken < 5 {
		t.Errorf("only %d were taken, so this tries little", taken)
	}
}

// What the controller may do, and above all what not. policies/controller-rights.yaml says why.
//
// Rule: docs/CONTROLLER.md#what-the-admission-policies-refuse
func TestTheControllersRights(t *testing.T) {
	for _, c := range []struct {
		verb, group, resource, namespace, name string
		may                                    bool
	}{
		{"list", "loopstrata.org", "agents", "", "", true},
		{"update", "loopstrata.org", "orgs/status", "", "acme", true},
		{"get", "", "secrets", testcluster.Namespace, "login", true},
		{"update", "loopstrata.org", "tools/status", "acme", "orders", true},
		{"update", "loopstrata.org", "accesspolicies/status", "acme", "default", true},
		{"list", "loopstrata.org", "accesspolicies", "acme", "", true}, // it reads the policy again before it writes the record
		{"create", "", "namespaces", "", "", true},
		{"get", "loopstrata.org", "orgs", "", "acme", true},
		{"create", "", "events", testcluster.Namespace, "", true},
		{"patch", "", "events", testcluster.Namespace, "x", true},
		{"get", "", "configmaps", testcluster.Namespace, "policy-acme", true},
		{"list", "", "configmaps", testcluster.Namespace, "", true},
		{"create", "", "configmaps", testcluster.Namespace, "", true},
		{"update", "", "configmaps", testcluster.Namespace, "live-acme--gateway", true},
		{"delete", "", "configmaps", testcluster.Namespace, "live-acme--gateway", true},

		{"create", "", "events", "acme", "", false}, // it has rights there only once it has bound its role
		{"patch", "", "events", "acme", "x", false},
		{"create", "", "events", "default", "", false},

		{"bind", "rbac.authorization.k8s.io", "clusterroles", "", "loopstrata-org", true},

		{"get", "loopstrata.org", "agents", "acme", "x", true},
		{"update", "loopstrata.org", "agents/status", "acme", "x", true},
		{"get", "", "secrets", "loopstrata-broker", "acme--helper", true},
		{"create", "", "secrets", "loopstrata-broker", "", true},
		{"update", "", "secrets", "loopstrata-broker", "acme--helper", true},
		{"delete", "", "secrets", "loopstrata-broker", "acme--helper", true}, // of an Agent that's deleted
		{"patch", "loopstrata.org", "agents", "acme", "x", true},             // the finalizer, and policies/git.yaml refuses the rest
		{"patch", "loopstrata.org", "accesspolicies", "acme", "default", true},
		{"patch", "loopstrata.org", "tools", "acme", "orders", true},
		{"patch", "loopstrata.org", "orgs", "", "acme", true},
		{"delete", "", "namespaces", "", "acme", true}, // policies/controller.yaml refuses each that isn't an Org's
		{"get", "", "configmaps", "loopstrata-broker", "routes-acme", true},
		{"create", "", "configmaps", "loopstrata-broker", "", true},
		{"update", "", "configmaps", "loopstrata-broker", "routes-acme", true},
		{"delete", "", "configmaps", "loopstrata-broker", "routes-acme", true},

		{"create", "authentication.k8s.io", "tokenreviews", "", "", true},
		{"create", "authorization.k8s.io", "subjectaccessreviews", "", "", true},

		{"create", "", "serviceaccounts/token", testcluster.Namespace, "controller", false},
		{"update", "loopstrata.org", "agents", "acme", "x", false},
		{"list", "", "secrets", "loopstrata-broker", "", false},
		{"watch", "", "secrets", "loopstrata-broker", "", false},
		{"list", "", "configmaps", "loopstrata-broker", "", false},
		{"get", "loopstrata.org", "accesspolicies", "acme", "default", false},
		{"update", "loopstrata.org", "accesspolicies", "acme", "default", false},
		{"patch", "loopstrata.org", "accesspolicies/status", "acme", "default", false},
		{"update", "rbac.authorization.k8s.io", "clusterroles", "", "loopstrata-org", false},
		{"create", "", "secrets", "acme", "", false}, // it has rights there only once it has bound its role
		{"list", "", "secrets", testcluster.Namespace, "", false},
		{"watch", "", "secrets", testcluster.Namespace, "", false},
		{"create", "", "secrets", testcluster.Namespace, "", false},
		{"get", "", "secrets", "default", "x", false},
		{"get", "", "secrets", "kube-system", "x", false},
		{"watch", "", "configmaps", testcluster.Namespace, "", false},
		{"patch", "", "configmaps", testcluster.Namespace, "x", false},
		{"get", "", "configmaps", "default", "x", false},
		{"create", "", "configmaps", "default", "", false},
		{"update", "", "namespaces", "", "acme", false},
		{"patch", "", "namespaces", "", "acme", false},
		{"list", "", "namespaces", "", "", false},
		{"update", "loopstrata.org", "orgs", "", "acme", false},
		{"delete", "loopstrata.org", "agents", "acme", "x", false},
		{"delete", "loopstrata.org", "orgs", "", "acme", false},
		{"list", "", "pods", "acme", "", false}, // as for its Events
		{"update", "loopstrata.org", "platforms", "", "default", false},
		{"delete", "loopstrata.org", "holds", "acme", "x", false},
		{"bind", "rbac.authorization.k8s.io", "clusterroles", "", "cluster-admin", false},
		{"escalate", "rbac.authorization.k8s.io", "clusterroles", "", "loopstrata-org", false},
		{"update", "rbac.authorization.k8s.io", "rolebindings", "acme", "x", false},
		{"update", "coordination.k8s.io", "leases", "kube-system", "x", false},
		{"impersonate", "", "users", "", "admin", false},
	} {
		resource, sub, _ := strings.Cut(c.resource, "/")
		r := &authorizationv1.SelfSubjectAccessReview{Spec: authorizationv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authorizationv1.ResourceAttributes{
			Verb: c.verb, Group: c.group, Resource: resource, Subresource: sub, Namespace: c.namespace, Name: c.name}}}
		if err := cluster.Controller.Create(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if r.Status.Allowed != c.may {
			t.Errorf("%s %s %s in %q: allowed is %v", c.verb, c.resource, c.name, c.namespace, r.Status.Allowed)
		}
	}
}

// The rights are enough for an Org's namespace, and no wider than the admission policies.
//
// Rule: docs/CONTROLLER.md#what-the-admission-policies-refuse
func TestTheControllerMakesAnOrgsNamespaceAndNoOther(t *testing.T) {
	named := func(name string, labels map[string]string) *corev1.Namespace {
		return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
	}
	binding := func(namespace string, role rbacv1.RoleRef) *rbacv1.RoleBinding {
		return &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "loopstrata", Namespace: namespace}, RoleRef: role,
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: "controller", Namespace: testcluster.Namespace}}}
	}
	ours := map[string]string{engine.OrgLabel: "rights-org", engine.OwnerLabel: "uid"}
	wider := testcluster.OrgRole
	wider.Name = "cluster-admin"
	for _, c := range []struct {
		what string
		make client.Object
		may  bool
	}{
		{"a namespace without a mark", named("rights-plain", nil), false},
		{"an Org's namespace", named("rights-org", ours), true},
		{"its role there", binding("rights-org", testcluster.OrgRole), true},
		{"its role elsewhere", binding("default", testcluster.OrgRole), false},
		{"a wider role", binding("rights-org", wider), false},
		{"one of our kinds", &v1alpha1.Model{ObjectMeta: metav1.ObjectMeta{Name: "rights"}, Spec: v1alpha1.ModelSpec{Provider: "x"}}, false},
	} {
		if err := cluster.Controller.Create(t.Context(), c.make); (err == nil) != c.may {
			t.Errorf("%s: %v", c.what, err)
		}
	}
	// It says there what it did, and changes nothing that others said.
	said := &corev1.Event{ObjectMeta: metav1.ObjectMeta{Name: "said", Namespace: "rights-org"}, InvolvedObject: corev1.ObjectReference{Namespace: "rights-org"}, Reason: "Test"}
	testcluster.Eventually(t, func() error { return cluster.Controller.Create(t.Context(), said.DeepCopy()) }) // the binding takes a moment
	changed := said.DeepCopy()
	changed.Reason = "Other"
	for what, err := range map[string]error{
		"update": cluster.Controller.Update(t.Context(), changed.DeepCopy()),
		"patch":  cluster.Controller.Patch(t.Context(), changed.DeepCopy(), client.MergeFrom(said)),
		"delete": cluster.Controller.Delete(t.Context(), said.DeepCopy()),
	} {
		if !apierrors.IsForbidden(err) {
			t.Errorf("%s of an Event: %v", what, err)
		}
	}
}

// The Deployment in this folder is one that the API server takes.
func TestTheDeploymentIsValid(t *testing.T) {
	docs, err := testcluster.Read(testcluster.Root() + "/src/controller/deployment.yaml")
	if err != nil || len(docs) == 0 {
		t.Fatal(err)
	}
	for _, d := range docs {
		if err := cluster.Admin.Create(t.Context(), d, client.DryRunAll, client.FieldValidation("Strict")); err != nil {
			t.Errorf("%s: %v", d.GetKind(), err)
		}
	}
}

// The reader gets no token, and only the controller may call it.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestTheReaderHasNoRights(t *testing.T) {
	docs, err := testcluster.Read(testcluster.Root() + "/src/controller/deployment.yaml")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, d := range docs {
		if strings.HasSuffix(d.GetKind(), "Binding") && strings.Contains(fmt.Sprint(d.Object["subjects"]), "reader") {
			t.Errorf("deployment.yaml binds it: %s %s", d.GetKind(), d.GetName())
		}
		if d.GetName() != "reader" {
			continue
		}
		seen[d.GetKind()] = true
		switch d.GetKind() {
		case "ServiceAccount": // a missing field mounts a token too
			if mounts, found, _ := unstructured.NestedBool(d.Object, "automountServiceAccountToken"); !found || mounts {
				t.Error("its ServiceAccount mounts a token")
			}
		case "Deployment":
			if mounts, found, _ := unstructured.NestedBool(d.Object, "spec", "template", "spec", "automountServiceAccountToken"); !found || mounts {
				t.Error("its pods mount a token")
			}
		case "NetworkPolicy":
			types, _, _ := unstructured.NestedStringSlice(d.Object, "spec", "policyTypes")
			from, _, _ := unstructured.NestedSlice(d.Object, "spec", "ingress")
			if strings.Join(types, ",") != "Ingress,Egress" || len(from) != 1 || !strings.Contains(fmt.Sprint(from), "app:controller") {
				t.Errorf("its NetworkPolicy: %v %v", types, from)
			}
		}
	}
	if len(seen) != 4 {
		t.Errorf("only %v", seen)
	}
	// No binding gives it a right: testcluster installed each of policies/, and deployment.yaml was read above.
	roles, clusterRoles := &rbacv1.RoleBindingList{}, &rbacv1.ClusterRoleBindingList{}
	if err := errors.Join(cluster.Admin.List(t.Context(), roles), cluster.Admin.List(t.Context(), clusterRoles)); err != nil {
		t.Fatal(err)
	}
	var subjects []rbacv1.Subject
	for _, b := range roles.Items {
		subjects = append(subjects, b.Subjects...)
	}
	for _, b := range clusterRoles.Items {
		subjects = append(subjects, b.Subjects...)
	}
	for _, s := range subjects {
		if s.Kind == "ServiceAccount" && s.Name == "reader" || s.Kind == "Group" && s.Name == "system:serviceaccounts:"+testcluster.Namespace {
			t.Errorf("a binding names it: %+v", s)
		}
	}
}
