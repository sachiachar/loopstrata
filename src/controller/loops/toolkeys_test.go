package loops_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/loops"
	readerpkg "loopstrata.org/controller/reader"
	"loopstrata.org/controller/testcluster"
)

// allowKey does what docs/CONTROLLER.md#the-key-of-a-tool asks of a cluster admin: the controller may read this one Secret.
func allowKey(t *testing.T, org, secret string) (role, binding client.Object) {
	t.Helper()
	named := metav1.ObjectMeta{Name: "tool-key-" + secret, Namespace: org}
	role = &rbacv1.Role{ObjectMeta: named, Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"secrets"}, ResourceNames: []string{secret}, Verbs: []string{"get"}}}}
	binding = &rbacv1.RoleBinding{ObjectMeta: named, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: named.Name},
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: "controller", Namespace: testcluster.Namespace}}}
	put(t, cluster.Admin, role)
	put(t, cluster.Admin, binding)
	return role, binding
}

func keyOfTeam(t *testing.T, org, name string) *corev1.Secret {
	t.Helper()
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: org, Annotations: map[string]string{drivers.HostsAnnotation: "orders.example.net"}},
		StringData: map[string]string{"token": password}}
	put(t, cluster.Admin, s)
	return s
}

// The controller reads a Tool's key only where a cluster admin allowed that Secret by name. Without it, the Tool isn't published, and all else goes on.
func TestTheKeyOfATool(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	startReader(t).says(readerpkg.Answer{Found: []string{"get_order", "refunds.issue"}})
	g := newGate()
	g.keys = true
	w := policyWorld(t, "tool-key", nil)
	newWorld(t, "tool-nokey")
	prefix := ""
	names := func(secret string) func(*v1alpha1.Tool) {
		return func(tl *v1alpha1.Tool) {
			tl.Spec.ActsAs = "agent"
			tl.Spec.Backend = v1alpha1.ToolBackend{MCP: &v1alpha1.ToolBackendMCP{URL: "https://orders.example.net/mcp",
				Credential: &v1alpha1.BackendCredential{Header: "x-api-key", Prefix: &prefix, Secret: v1alpha1.SecretKey{Name: secret, Key: "token"}}}}
		}
	}
	edit(t, w.tool, names("first"))
	keyOfTeam(t, "tool-key", "first")
	keyOfTeam(t, "tool-key", "private")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Tool, loops.AccessPolicy, loops.Gateways)
	newPolicy(t, w, granting(getOnly))

	keys := func() []drivers.ToolKey {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.rendered[g.has["tools"]].ToolKeys
	}
	missing := func() {
		t.Helper()
		if m := becomes(t, w.tool, "Published", "False", "CredentialMissing"); !strings.Contains(m, "a cluster admin hasn't allowed") || strings.Contains(m, password) {
			t.Errorf("it says %q", m)
		}
		testcluster.Eventually(t, func() error {
			if r, _ := g.rulesOf("tools", "tool-key"); len(r.Tools) > 0 {
				return fmt.Errorf("the gateway has %+v", r.Tools)
			}
			if r, _ := g.rulesOf("tools", "tool-nokey"); len(r.Tools) != 1 {
				return fmt.Errorf("the other Org has %+v", r.Tools)
			}
			return nil
		})
	}
	has := func(secret string) {
		t.Helper()
		becomes(t, w.tool, "Published", "True", "Published")
		s := &corev1.Secret{}
		if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: "tool-key", Name: secret}, s); err != nil {
			t.Fatal(err)
		}
		testcluster.Eventually(t, func() error {
			k := keys()
			if len(k) != 1 || k[0].Tool != w.tool.UID || k[0].Header != "x-api-key" || k[0].Prefix != "" || k[0].Key != "token" || !k[0].Credential.Has("token") ||
				k[0].Version != string(s.UID)+"/"+s.ResourceVersion {
				return fmt.Errorf("the gateway has the keys %+v", k)
			}
			return nil
		})
	}

	// The Secret is there, and nobody allowed it.
	missing()
	// Another Secret is allowed.
	allowKey(t, "tool-key", "second")
	looksAgain(t, g, 3)
	missing()

	_, binding := allowKey(t, "tool-key", "first")
	has("first")
	for name, may := range map[string]bool{"first": true, "private": false} {
		if err := cluster.Controller.Get(t.Context(), types.NamespacedName{Namespace: "tool-key", Name: name}, &corev1.Secret{}); (err == nil) != may || !may && !apierrors.IsForbidden(err) {
			t.Errorf("the controller reads %s: %v", name, err)
		}
	}

	// Nothing that's stored holds the key.
	all := &corev1.ConfigMapList{}
	if err := cluster.Admin.List(t.Context(), all, client.InNamespace(testcluster.Namespace)); err != nil {
		t.Fatal(err)
	}
	stored, _ := json.Marshal(all)
	g.mu.Lock()
	config, _ := json.Marshal(g.rendered[g.has["tools"]])
	g.mu.Unlock()
	if strings.Contains(string(stored)+string(config), password) {
		t.Error("a record or the configuration holds the key")
	}

	// A new key is a Secret with another name. It needs its own permission, which is there already, and no approval of the policy.
	keyOfTeam(t, "tool-key", "second")
	n := g.deployed("tools")
	edit(t, w.tool, names("second"))
	has("second")
	if got := g.deployed("tools") - n; got != 1 {
		t.Errorf("%d deploys for a new key", got)
	}

	// Back to the first, whose permission goes: the Tool leaves the gateway.
	edit(t, w.tool, names("first"))
	has("first")
	if err := cluster.Admin.Delete(t.Context(), binding); err != nil {
		t.Fatal(err)
	}
	missing()

	// A Secret that's gone does the same.
	edit(t, w.tool, names("second"))
	has("second")
	if err := cluster.Admin.Delete(t.Context(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "second", Namespace: "tool-key"}}); err != nil {
		t.Fatal(err)
	}
	missing()
}
