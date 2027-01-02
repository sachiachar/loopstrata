package loops_test

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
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
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/testcluster"
)

// egressSecret makes the Secret of a key as docs/CONTROLLER.md#the-key-of-an-egressprofile asks of a Platform admin. Without an org, it names none.
func egressSecret(t *testing.T, org, name, hosts string) *corev1.Secret {
	t.Helper()
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testcluster.Namespace, Annotations: map[string]string{drivers.HostsAnnotation: hosts}},
		StringData: map[string]string{"value": password}}
	if org != "" {
		s.Annotations[drivers.OrgAnnotation] = org
	}
	put(t, cluster.Admin, s)
	return s
}

// keyed is what the agent `helper` reaches with a key.
func keyed(org, secret, host string) drivers.Reach {
	return drivers.Reach{Hosts: []string{host}, Ports: []int{443}, Add: []drivers.Added{{Header: "X-Key", Prefix: "Key ",
		Secret: &drivers.SecretKey{Namespace: org, Name: "egress", Key: loops.EgressKey("helper", secret, "value", host)}}}}
}

// letIn gives the controller its rights in an Org's namespace, as the Org's loop does.
func letIn(t *testing.T, org string) {
	t.Helper()
	put(t, cluster.Admin, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "loopstrata", Namespace: org}, RoleRef: testcluster.OrgRole,
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: "controller", Namespace: testcluster.Namespace}}})
}

// copies is what's in the Org's Secret `egress`, or nil if there's none.
func copies(t *testing.T, org string) map[string]string {
	t.Helper()
	s := &corev1.Secret{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: org, Name: "egress"}, s); apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for k, v := range s.Data {
		out[k] = string(v)
	}
	return out
}

// An agent gets a key for a host only from a Secret in the controller's namespace that names its Org and that host.
//
// Rule: docs/CONTROLLER.md#the-key-of-an-egressprofile
func TestTheKeyOfAnEgressProfile(t *testing.T) {
	w, profile, policy := reaching(t, "egress-key", 1)
	letIn(t, "egress-key")
	names := func(secret string) {
		t.Helper()
		edit(t, profile, func(p *v1alpha1.EgressProfile) {
			p.Spec.Rules[0].Credential = &v1alpha1.EgressProfileRuleCredential{Header: "X-Key", Prefix: new("Key "), Secret: v1alpha1.SecretKey{Name: secret, Key: "value"}}
		})
	}
	names("{agent}-egress")
	// The team's own Secret of that name doesn't count.
	put(t, cluster.Admin, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "helper-egress", Namespace: "egress-key",
		Annotations: map[string]string{drivers.HostsAnnotation: "one.example.net,two.example.net", drivers.OrgAnnotation: "egress-key"}}, StringData: map[string]string{"value": password}})
	cluster.Start(t, w.drivers(nil), agentLoops...)

	says := func(reason, text string) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.agent), w.agent); err != nil {
				return err
			}
			c := conditionOf(w.agent, "RevisionReady")
			if c.Status != "False" || c.Reason != reason || !strings.Contains(c.Message, text) || strings.Contains(c.Message, password) {
				return fmt.Errorf("RevisionReady is %+v, and not %s with %q", c, reason, text)
			}
			return nil
		})
	}
	reaches := func(what string, rest ...drivers.Reach) {
		t.Helper()
		want := map[string]string{}
		for _, r := range rest {
			want[r.Add[0].Secret.Key] = password
		}
		testcluster.Eventually(t, func() error {
			if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.agent), w.agent); err != nil {
				return err
			}
			if w.agent.Status.Revisions == nil || w.agent.Status.Revisions.Current == nil {
				return fmt.Errorf("%s: nothing serves", what)
			}
			c := w.agent.Status.Revisions.Current
			if len(c.Sandboxes) != 1 || len(c.Replacing) != 0 {
				return fmt.Errorf("%s: not yet: %+v", what, c)
			}
			if is := w.box(c.Sandboxes[0]).only; !reflect.DeepEqual(is, append([]drivers.Reach{broker}, rest...)) {
				return fmt.Errorf("%s: it reaches %+v", what, is)
			}
			if got := copies(t, "egress-key"); !maps.Equal(got, want) {
				return fmt.Errorf("%s: the copies are %v, and not %v", what, slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
			}
			return nil
		})
	}

	// Nobody made it. Then there's one for no Org, and one for another: the Agent's owner can't tell them from one that isn't there.
	says("CredentialMissing", "helper-egress")
	egressSecret(t, "", "egress-none", "one.example.net,two.example.net")
	egressSecret(t, "someone", "egress-other", "one.example.net,two.example.net")
	for _, name := range []string{"egress-none", "egress-other"} {
		names(name)
		says("CredentialMissing", "hasn't made the Secret "+name+" for this Org")
	}
	if len(w.boxes()) != 0 || copies(t, "egress-key") != nil {
		t.Fatalf("something was released without the key: %v", w.boxes())
	}

	// With the Secret, it starts. The copy has the marks that let the Org's space read it, and that show whose it is.
	egressSecret(t, "egress-key", "helper-egress", "one.example.net,two.example.net")
	names("{agent}-egress")
	w.serves(t, 1, 1)
	one, two := keyed("egress-key", "helper-egress", "one.example.net"), keyed("egress-key", "helper-egress", "two.example.net")
	reaches("with the key", one, two)
	s := &corev1.Secret{}
	if err := cluster.Controller.Get(t.Context(), types.NamespacedName{Namespace: "egress-key", Name: "egress"}, s); err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(s.Labels, map[string]string{engine.OwnerLabel: string(w.org.UID), "loopstrata.org/credential": "true"}) {
		t.Errorf("its labels are %v", s.Labels)
	}
	if err := cluster.Controller.Get(t.Context(), types.NamespacedName{Namespace: "egress-key", Name: "helper-egress"}, &corev1.Secret{}); !apierrors.IsForbidden(err) {
		t.Errorf("the controller reads the team's own Secret: %v", err)
	}

	// A new key names one host only. The other is left out, and the agent goes on.
	egressSecret(t, "egress-key", "egress-narrow", "one.example.net")
	names("egress-narrow")
	says("HostNotAllowed", "two.example.net")
	reaches("with a key for one host", keyed("egress-key", "egress-narrow", "one.example.net"))

	// What's not the Agent's stays if it's an Agent's of this Org, and goes if nobody's.
	other := newAgent(t, "egress-key", "other", nil)
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(s), s); err != nil {
		t.Fatal(err)
	}
	s.Data["nobody.0123"], s.Data["other.0123"] = []byte("x"), []byte("x")
	if err := cluster.Admin.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	gone := func(what string, keys int) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			if is := copies(t, "egress-key"); len(is) != keys {
				return fmt.Errorf("%s: %v", what, slices.Sorted(maps.Keys(is)))
			}
			return nil
		})
	}
	gone("the other Agent asks for no profile", 1)
	if err := cluster.Git.Delete(t.Context(), other); err != nil {
		t.Fatal(err)
	}

	// The grant is taken away, and its key goes with it. Nothing is left, so the Secret goes too.
	changePolicy(t, policy, granting(getOnly))
	reaches("without the grant")
	if is := copies(t, "egress-key"); is != nil {
		t.Errorf("the Secret is still there: %v", slices.Sorted(maps.Keys(is)))
	}
}

// A team's own Secret of the copy's name stays as it is, and no agent gets a key from it.
//
// Rule: docs/CONTROLLER.md#the-key-of-an-egressprofile
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestATeamsOwnSecretForEgress(t *testing.T) {
	w, profile, _ := reaching(t, "egress-theirs", 1)
	letIn(t, "egress-theirs")
	edit(t, profile, func(p *v1alpha1.EgressProfile) {
		p.Spec.Rules[0].Credential = &v1alpha1.EgressProfileRuleCredential{Header: "X-Key", Secret: v1alpha1.SecretKey{Name: "egress-theirs-key", Key: "value"}}
	})
	egressSecret(t, "egress-theirs", "egress-theirs-key", "one.example.net,two.example.net")
	theirs := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "egress", Namespace: "egress-theirs"}, StringData: map[string]string{"own": "x"}}
	put(t, cluster.Admin, theirs)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "RevisionReady", "False", "NotOurs", "Secret egress in namespace egress-theirs")
	if is := copies(t, "egress-theirs"); !maps.Equal(is, map[string]string{"own": "x"}) || len(w.boxes()) != 0 {
		t.Errorf("the team's Secret is %v, and the sandboxes are %v", is, w.boxes())
	}

	// Once it's gone, the controller makes its own.
	if err := cluster.Admin.Delete(t.Context(), theirs); err != nil {
		t.Fatal(err)
	}
	w.serves(t, 1, 1)
}

// The last Agent of an Org wakes no other Agent when it goes. So the Org's loop takes its key away.
//
// Rule: docs/CONTROLLER.md#the-key-of-an-egressprofile
func TestTheKeysOfAgentsThatAreGone(t *testing.T) {
	orgPlatform(t, nil)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	o := newOrg(t, "egress-gone", "a")
	orgReady(t, o)
	put(t, cluster.Status, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "egress", Namespace: "egress-gone", Labels: map[string]string{engine.OwnerLabel: string(o.UID)}},
		StringData: map[string]string{"helper.0123": "x"}})
	lookAgain(t, o)
	testcluster.Eventually(t, func() error {
		if is := copies(t, "egress-gone"); is != nil {
			return fmt.Errorf("it's still there: %v", is)
		}
		return nil
	})
}
