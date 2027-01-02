package loops_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/testcluster"
)

// signInOf is an Org's record of how to check a token. It's nil if there's none.
func signInOf(t *testing.T, org string) *corev1.ConfigMap {
	t.Helper()
	cm := &corev1.ConfigMap{}
	err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: testcluster.Namespace, Name: "signin-" + org}, cm)
	if apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		t.Fatal(err)
	}
	return cm
}

func issuerIn(t *testing.T, cm *corev1.ConfigMap) string {
	t.Helper()
	if cm == nil {
		return ""
	}
	var r struct{ Issuer string }
	if err := json.Unmarshal([]byte(cm.Data["record"]), &r); err != nil {
		t.Fatal(err)
	}
	return r.Issuer
}

func signInWith(t *testing.T, how func(*v1alpha1.Provider)) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		p := &v1alpha1.Platform{}
		if err := cluster.Git.Get(t.Context(), types.NamespacedName{Name: "default"}, p); err != nil {
			return err
		}
		login := p.Spec.Providers["login"]
		how(&login)
		p.Spec.Providers["login"] = login
		return cluster.Git.Update(t.Context(), p)
	})
}

// `agent-proxy` gets a record of how to check the Org's tokens: its issuer, with the Org's uid, and no secret. If somebody changes or
// deletes it, the right one comes back.
//
// Rule: docs/CONTROLLER.md#how-a-users-token-is-checked
func TestAnOrgGetsTheRecordOfHowToCheckItsTokens(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := newOrg(t, "org-signin", "a")
	orgReady(t, o)
	first := signInOf(t, o.Name)
	if first == nil || first.Labels[engine.OwnerLabel] != string(o.UID) {
		t.Fatalf("the record: %+v", first)
	}
	if got := first.Data["record"]; !strings.HasPrefix(got, `{"format":1,"orgUid":"`+string(o.UID)+`","issuer":"https://auth.example.net/org/org-signin",`) || strings.Contains(got, password) {
		t.Errorf("it says %s", got)
	}
	lookAgain(t, o)
	orgReady(t, o)
	if again := signInOf(t, o.Name); again.ResourceVersion != first.ResourceVersion {
		t.Error("it was written again, and nothing had changed")
	}

	// Somebody changes it, and then it's lost. A record that names another issuer goes, and the right one comes.
	first.Data["record"] = strings.ReplaceAll(first.Data["record"], "auth.example.net", "evil.example.net")
	if err := cluster.Admin.Update(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	for _, spoil := range []func(){func() {}, func() {
		if err := cluster.Admin.Delete(t.Context(), signInOf(t, o.Name)); err != nil {
			t.Fatal(err)
		}
	}} {
		spoil()
		lookAgain(t, o)
		orgReady(t, o)
		if got := issuerIn(t, signInOf(t, o.Name)); got != "https://auth.example.net/org/org-signin" {
			t.Errorf("the issuer is %q", got)
		}
	}
}

// While the provider is down, the Org's users go on. But the record of a provider that the Org uses no more goes, and waits for nothing.
//
// Rule: docs/CONTROLLER.md#how-a-users-token-is-checked
func TestARecordOfAnotherProviderGoes(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := newOrg(t, "org-signin-moves", "a")
	orgReady(t, o)
	p.login.set(func() { p.login.down = true })
	lookAgain(t, o)
	orgIs(t, o, "IdentityReady", "False", "NoAnswer")
	if signInOf(t, o.Name) == nil {
		t.Error("the provider gives no answer, and the record is gone")
	}

	signInWith(t, func(l *v1alpha1.Provider) { l.URL = "https://auth.example.net/new" })
	testcluster.Eventually(t, func() error {
		if signInOf(t, o.Name) != nil {
			return errors.New("the record of the provider before is still there")
		}
		return nil
	})
	p.login.set(func() { p.login.down = false })
	orgReady(t, o)
	if got := issuerIn(t, signInOf(t, o.Name)); got != "https://auth.example.net/new/org/org-signin-moves" {
		t.Errorf("the issuer is %q", got)
	}

	// Also if the Org names a provider that isn't there: the checks then stop the step that writes the record.
	changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Use = &v1alpha1.OrgUse{Identity: "nobody"} })
	orgIs(t, o, "IdentityReady", "False", "NotFound")
	if signInOf(t, o.Name) != nil {
		t.Error("the Org's provider isn't there, and the record of the one before stays")
	}
}

// If an Org's place at the identity provider is another's, there's no sign-in record. So no user of that place gets in. The record also
// goes if the place becomes another's later.
//
// Rule: docs/CONTROLLER.md#how-a-users-token-is-checked
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestNoRecordForAPlaceThatIsNotTheOrgs(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	p.login.put("org-signin-place", place{mark: "another", roles: []string{"a"}})
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := newOrg(t, "org-signin-place", "a")
	orgIs(t, o, "IdentityReady", "False", "NotOurs")
	if signInOf(t, o.Name) != nil {
		t.Error("another's users can sign in")
	}
	p.login.put(o.Name, place{mark: o.UID})
	lookAgain(t, o)
	orgReady(t, o)
	p.login.put(o.Name, place{mark: "another"})
	lookAgain(t, o)
	orgIs(t, o, "IdentityReady", "False", "NotOurs")
	if signInOf(t, o.Name) != nil {
		t.Error("the place became another's, and its users can still sign in")
	}
}

// A sign-in record with another mark, or none, isn't changed. The Org says that it isn't its own.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestARecordThatIsNotTheControllersIsLeftAsItIs(t *testing.T) {
	orgPlatform(t, nil)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	for name, mark := range map[string]map[string]string{"org-signin-none": nil, "org-signin-other": {engine.OwnerLabel: "another"}} {
		theirs := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "signin-" + name, Namespace: testcluster.Namespace, Labels: mark}, Data: map[string]string{"record": "{}"}}
		put(t, cluster.Admin, theirs)
		o := newOrg(t, name, "a")
		orgIs(t, o, "IdentityReady", "False", "NotOurs")
		if got := signInOf(t, name); got == nil || got.ResourceVersion != theirs.ResourceVersion {
			t.Errorf("it was changed: %+v", got)
		}
	}
}

// If the API server doesn't remove the record of a place that's another's, the controller tries again soon.
//
// Rule: docs/CONTROLLER.md#how-a-users-token-is-checked
func TestTheAPIServerRefusesTheRecord(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	refuses := make(chan string, 1)
	refuses <- http.MethodPost
	via(func(r *http.Request, next http.RoundTripper) (*http.Response, error) {
		method := <-refuses
		refuses <- method
		if r.Method == method && strings.Contains(r.URL.Path, "/configmaps") {
			return refused(r, http.StatusForbidden), nil
		}
		return next.RoundTrip(r)
	}).Start(t, p.drivers(nil), loops.Org)
	set := func(method string) { <-refuses; refuses <- method }

	o := newOrg(t, "org-signin-refused", "a")
	if m := orgIs(t, o, "IdentityReady", "False", "Refused"); !strings.Contains(m, "refuses to create ConfigMap signin-org-signin-refused") {
		t.Error(m)
	}
	set("none")
	lookAgain(t, o)
	orgReady(t, o)

	set(http.MethodDelete)
	p.login.put(o.Name, place{mark: "another"})
	lookAgain(t, o)
	orgIs(t, o, "IdentityReady", "False", "NoAnswer")
	set("none")
	orgIs(t, o, "IdentityReady", "False", "NotOurs") // by itself
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil || signInOf(t, o.Name) != nil {
		t.Errorf("the record is still there: %v", err)
	}
}
