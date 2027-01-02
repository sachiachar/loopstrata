package loops_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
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

// keyFor makes a Secret as docs/CONTROLLER.md#the-key-of-a-tool asks of a Platform admin. Without an org, it names none.
func keyFor(t *testing.T, namespace, org, name string) *corev1.Secret {
	t.Helper()
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Annotations: map[string]string{drivers.HostsAnnotation: "orders.example.net"}},
		StringData: map[string]string{"token": password}}
	if org != "" {
		s.Annotations[drivers.OrgAnnotation] = org
	}
	put(t, cluster.Admin, s)
	return s
}

// A Tool gets a key only from a Secret in the controller's namespace that names its Org. Without one, the Tool isn't published, and all else goes on.
//
// Rule: docs/CONTROLLER.md#the-key-of-a-tool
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
	edit(t, w.tool, names("tool-key-first"))
	// The team's own Secret of that name doesn't count.
	keyFor(t, "tool-key", "tool-key", "tool-key-first")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Tool, loops.AccessPolicy, loops.Gateways)
	newPolicy(t, w, granting(getOnly))

	keys := func() []drivers.ToolKey {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.rendered[g.has["tools"]].ToolKeys
	}
	missing := func() {
		t.Helper()
		if m := becomes(t, w.tool, "Published", "False", "CredentialMissing"); !strings.Contains(m, "hasn't made such a Secret for this Org") || strings.Contains(m, password) {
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
		if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: testcluster.Namespace, Name: secret}, s); err != nil {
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

	// Nobody made it in the controller's namespace.
	missing()
	// These are there, but one names no Org, as a provider's does, and the other names another Org. The Tool's owner can't tell them from one that isn't there.
	keyFor(t, testcluster.Namespace, "", "tool-key-none")
	keyFor(t, testcluster.Namespace, "tool-nokey", "tool-key-other")
	for _, name := range []string{"tool-key-none", "tool-key-other"} {
		edit(t, w.tool, names(name))
		looksAgain(t, g, 3)
		missing()
	}

	edit(t, w.tool, names("tool-key-first"))
	first := keyFor(t, testcluster.Namespace, "tool-key", "tool-key-first")
	has("tool-key-first")
	if err := cluster.Controller.Get(t.Context(), types.NamespacedName{Namespace: "tool-key", Name: "tool-key-first"}, &corev1.Secret{}); !apierrors.IsForbidden(err) {
		t.Errorf("the controller reads the team's own Secret: %v", err)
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

	// A new key is a Secret with another name. It needs no approval of the policy.
	second := keyFor(t, testcluster.Namespace, "tool-key", "tool-key-second")
	n := g.deployed("tools")
	edit(t, w.tool, names("tool-key-second"))
	has("tool-key-second")
	if got := g.deployed("tools") - n; got != 1 {
		t.Errorf("%d deploys for a new key", got)
	}

	// The old one can go. When the new one goes too, the Tool leaves the gateway.
	for _, s := range []*corev1.Secret{first, second} {
		if err := cluster.Admin.Delete(t.Context(), s); err != nil {
			t.Fatal(err)
		}
		if s == first {
			looksAgain(t, g, 3)
			has("tool-key-second")
		}
	}
	missing()
}
