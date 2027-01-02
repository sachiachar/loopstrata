package loops_test

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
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

// tracesSecretOf is an Org's Secret `traces`, or nil.
func tracesSecretOf(t *testing.T, org string) *corev1.Secret {
	t.Helper()
	s := &corev1.Secret{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: org, Name: "traces"}, s); apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		t.Fatal(err)
	}
	return s
}

// stores is a Platform, and the Secrets of two trace stores, `one` and `two`, each at a host of its own.
func stores(t *testing.T) {
	t.Helper()
	for _, name := range []string{"one", "two"} {
		putSecret(t, name, name+".example.net", "public-key", "secret-key")
	}
	orgPlatform(t, nil)
}

// storeAt is what an Org says of one of these stores.
func storeAt(name string) *v1alpha1.TraceStore {
	return &v1alpha1.TraceStore{Driver: "langfuse", URL: "https://" + name + ".example.net", Credential: &v1alpha1.Secret{Name: name}}
}

// traced is an Org that keeps its traces in one of these stores. Its only role is `a`, unless some are given.
func traced(t *testing.T, name, store string, roles ...string) *v1alpha1.Org {
	t.Helper()
	if len(roles) == 0 {
		roles = []string{"a"}
	}
	o := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.OrgSpec{Roles: roles, Traces: storeAt(store)}}
	put(t, cluster.Git, o)
	return o
}

// holds checks that the Secret has the key of this store, and the marks that decide who may use it and where it may go.
func holds(t *testing.T, o *v1alpha1.Org, store string) *corev1.Secret {
	t.Helper()
	s := tracesSecretOf(t, o.Name)
	if s == nil {
		t.Fatal("it has no Secret")
	}
	if len(s.Data) != 1 || string(s.Data[loops.KeyFor("Authorization", store+".example.net")]) != store+" "+password {
		t.Errorf("the Secret has the keys %v, or a wrong value", slices.Collect(maps.Keys(s.Data)))
	}
	if want := map[string]string{engine.OwnerLabel: string(o.UID), "loopstrata.org/credential": "true"}; !maps.Equal(s.Labels, want) || s.Annotations[drivers.HostsAnnotation] != store+".example.net" || s.Annotations["loopstrata.org/address"] != "https://"+store+".example.net/otel" || s.Annotations["loopstrata.org/source"] != "langfuse/"+store+"/"+store+".example.net" {
		t.Errorf("its marks: %v %v", s.Labels, s.Annotations)
	}
	return s
}

// An Org gets the key of its trace store in a Secret that says which host may get it. If somebody changes or deletes the Secret, it's
// put right. Another store brings another key, and without a store no key stays.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestAnOrgGetsTheKeyForItsTraces(t *testing.T) {
	stores(t)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	o := traced(t, "org-traces", "one")
	orgReady(t, o)
	if o.Status.Scopes["traces"] != "project/org-traces" {
		t.Errorf("its status: %v", o.Status.Scopes)
	}
	before := holds(t, o, "one")

	// Nothing is written while nothing changes.
	lookAgain(t, o)
	orgReady(t, o)
	if now := holds(t, o, "one"); now.ResourceVersion != before.ResourceVersion {
		t.Error("it wrote the Secret again")
	}

	// Somebody changes it, or removes it.
	s := before.DeepCopy()
	s.Data[loops.KeyFor("Authorization", "one.example.net")], s.Data["More"] = []byte("x"), []byte("y")
	if err := cluster.Admin.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	lookAgain(t, o)
	testcluster.Eventually(t, func() error {
		if s := tracesSecretOf(t, o.Name); s == nil || len(s.Data) != 1 {
			return fmt.Errorf("it isn't right again")
		}
		return nil
	})
	holds(t, o, "one")
	if err := cluster.Admin.Delete(t.Context(), tracesSecretOf(t, o.Name)); err != nil {
		t.Fatal(err)
	}
	lookAgain(t, o)
	testcluster.Eventually(t, func() error {
		if tracesSecretOf(t, o.Name) == nil {
			return fmt.Errorf("it isn't there again")
		}
		return nil
	})

	holds(t, o, "one")

	// What decides who may use it and where it may go is put right too. So is one that nobody can change.
	for what, change := range map[string]func(*corev1.Secret){
		"label":     func(s *corev1.Secret) { delete(s.Labels, "loopstrata.org/credential") },
		"host":      func(s *corev1.Secret) { s.Annotations[drivers.HostsAnnotation] = "elsewhere.example.net" },
		"immutable": func(s *corev1.Secret) { s.Immutable, s.Data["More"] = new(true), []byte("y") },
	} {
		s := tracesSecretOf(t, o.Name)
		change(s)
		// Only the controller may change the hosts.
		if err := cluster.Status.Update(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		lookAgain(t, o)
		testcluster.Eventually(t, func() error {
			if now := tracesSecretOf(t, o.Name); now == nil || now.ResourceVersion == s.ResourceVersion {
				return fmt.Errorf("%s: it isn't right again", what)
			}
			return nil
		})
		holds(t, o, "one")
	}

	// Another store has another key, for another host.
	changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Traces = storeAt("two") })
	orgReady(t, o)
	holds(t, o, "two")

	// Without a store, neither the key nor the name stays.
	changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Traces = nil })
	orgReady(t, o)
	if tracesSecretOf(t, o.Name) != nil || o.Status.Scopes["traces"] != "" {
		t.Errorf("the key is still there, or the name: %v", o.Status.Scopes)
	}
}

// No agent gets a key that shows more than it should. What was there before goes too: it could be that key.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestAKeyThatNoAgentMayUse(t *testing.T) {
	loops.QuickGateways(t, 0) // a deleted Org goes sooner
	emptied(t)
	for what, c := range map[string]struct {
		change func(*tracing)
		reason string
		scope  string
	}{
		"reads":  {func(s *tracing) { s.reads["one"] = true }, "KeyCanRead", "project/org-key-reads"},
		"others": {func(s *tracing) { s.owners["one"] = "another" }, "NotOurs", ""},
	} {
		t.Run(what, func(t *testing.T) {
			stores(t)
			p := newProducts()
			cluster.Start(t, p.drivers(nil), loops.Org)
			good := traced(t, "org-key-"+what, "one")
			orgReady(t, good)
			holds(t, good, "one")
			p.tracing.set(func() { c.change(p.tracing) })
			lookAgain(t, good)
			orgIs(t, good, "TracesReady", "False", c.reason)
			orgIs(t, good, "Ready", "False", c.reason)
			if tracesSecretOf(t, good.Name) != nil || good.Status.Scopes["traces"] != c.scope {
				t.Errorf("the key is still there, or the name is wrong: %v", good.Status.Scopes)
			}
			if err := cluster.Git.Delete(t.Context(), good); err != nil {
				t.Fatal(err)
			}
			// One that never had a good key gets none.
			if what == "reads" {
				bad := traced(t, "org-key-new", "one")
				orgIs(t, bad, "TracesReady", "False", c.reason)
				if tracesSecretOf(t, bad.Name) != nil {
					t.Error("it got the key")
				}
			}
		})
	}
}

// gone waits until an Org has no key and no name of a project.
func gone(t *testing.T, o *v1alpha1.Org) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
			return err
		}
		if tracesSecretOf(t, o.Name) != nil || o.Status.Scopes["traces"] != "" {
			return fmt.Errorf("the key is still there, or the name: %v", o.Status.Scopes)
		}
		return nil
	})
}

// What's taken away goes at once, also while another provider is down, or while the Org isn't right for another reason.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestAKeyThatIsTakenAwayWaitsForNothing(t *testing.T) {
	stores(t)
	p := newProducts()
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := traced(t, "org-traces-away", "one")
	orgReady(t, o)
	holds(t, o, "one")
	p.login.set(func() { p.login.down = true })
	changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Traces = nil })
	orgIs(t, o, "IdentityReady", "False", "NoAnswer")
	gone(t, o)

	p.login.set(func() { p.login.down = false })
	changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Traces = storeAt("one") })
	orgReady(t, o)
	holds(t, o, "one")
	changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Traces, s.Limits = nil, &v1alpha1.OrgLimits{CostPerMonth: 5} })
	orgIs(t, o, "NamespaceReady", "False", "NotInThisVersion")
	gone(t, o)
}

// The key of the store before doesn't stay while the new one isn't right.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestAnotherStoreThatIsntRight(t *testing.T) {
	loops.QuickGateways(t, 0) // a deleted Org goes sooner
	emptied(t)
	stores(t)
	p := newProducts()
	cluster.Start(t, p.drivers(nil), loops.Org)
	other := traced(t, "org-other-store", "two")
	orgReady(t, other)
	o := traced(t, "org-change-store", "one")
	orgReady(t, o)
	holds(t, o, "one")
	changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Traces = storeAt("two") })
	orgIs(t, o, "TracesReady", "False", "SharedProvider")
	gone(t, o)
	// The other Org's key was found to be its own. An Org that comes later doesn't take it away.
	orgIs(t, other, "TracesReady", "False", "SharedProvider")
	holds(t, other, "two")

	changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Traces = storeAt("one") })
	orgReady(t, o)
	holds(t, o, "one")
	if err := cluster.Git.Delete(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	p.tracing.set(func() { p.tracing.down = true })
	changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Traces = storeAt("two") })
	orgIs(t, o, "TracesReady", "False", "NoAnswer")
	gone(t, o)
}

// The Org comes first, and then its key. Nothing in the cluster wakes the loop for that, so it looks again by itself.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestAKeyThatComesAfterTheOrg(t *testing.T) {
	orgPlatform(t, nil)
	loops.QuickTraces(t)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	o := traced(t, "org-traces-later", "later")
	orgIs(t, o, "TracesReady", "False", "CredentialMissing")
	putSecret(t, "later", "later.example.net", "public-key", "secret-key")
	orgReady(t, o)
	holds(t, o, "later")
}

// A key that can read, behind an address that takes new traces only. Nothing tells us when somebody opens that address, so the loop looks again
// by itself, and takes the key away.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestAnAddressThatIsOpenedLater(t *testing.T) {
	stores(t)
	loops.QuickTraces(t)
	p := newProducts()
	p.tracing.reads["one"], p.tracing.guarded["one"] = true, true
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := traced(t, "org-traces-opened", "one")
	orgReady(t, o)
	holds(t, o, "one")
	p.tracing.set(func() { p.tracing.guarded["one"] = false })
	orgIs(t, o, "TracesReady", "False", "KeyCanRead")
	if tracesSecretOf(t, o.Name) != nil {
		t.Error("the key is still there")
	}
	p.tracing.set(func() { p.tracing.guarded["one"] = true })
	orgReady(t, o)
	holds(t, o, "one")
}

// The Platform knows nothing of an Org's trace store, so its settings are judged here. While they're wrong, the Org has no key.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestATraceStoreWithWrongSettings(t *testing.T) {
	stores(t)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	o := traced(t, "org-traces-wrong", "one")
	orgReady(t, o)
	for reason, change := range map[string]func(*v1alpha1.TraceStore){
		"DriverNotFound":    func(s *v1alpha1.TraceStore) { s.Driver = "nothing" },
		"WrongPart":         func(s *v1alpha1.TraceStore) { s.Driver = "keycloak" },
		"UrlMissing":        func(s *v1alpha1.TraceStore) { s.URL = "" },
		"ConfigInvalid":     func(s *v1alpha1.TraceStore) { s.Config = map[string]any{"more": "x"} },
		"CredentialMissing": func(s *v1alpha1.TraceStore) { s.Credential = nil },
		"HostNotAllowed":    func(s *v1alpha1.TraceStore) { s.URL = "https://elsewhere.example.net" },
	} {
		changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Traces = storeAt("one"); change(s.Traces) })
		if m := orgIs(t, o, "TracesReady", "False", reason); strings.Contains(m, password) {
			t.Errorf("%s: it shows the key", reason)
		}
		testcluster.Eventually(t, func() error {
			if tracesSecretOf(t, o.Name) != nil {
				return fmt.Errorf("%s: the key is still there", reason)
			}
			return nil
		})
		changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Traces = storeAt("one") })
		orgReady(t, o)
		holds(t, o, "one")
	}
}

// A Platform admin takes the key back: no Org keeps a copy.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestAKeyThatThePlatformTakesBack(t *testing.T) {
	stores(t)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	o := traced(t, "org-traces-back", "one")
	orgReady(t, o)
	holds(t, o, "one")
	if err := cluster.Admin.Delete(t.Context(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: testcluster.Namespace, Name: "one"}}); err != nil {
		t.Fatal(err)
	}
	lookAgain(t, o)
	orgIs(t, o, "TracesReady", "False", "CredentialMissing")
	if tracesSecretOf(t, o.Name) != nil {
		t.Error("the key is still there")
	}
}

// While the store is down, what was found before stays: the agents that run go on sending.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
// Rule: docs/CONTROLLER.md#when-something-is-down
func TestATraceStoreThatIsDown(t *testing.T) {
	stores(t)
	p := newProducts()
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := traced(t, "org-traces-down", "one")
	orgReady(t, o)
	p.tracing.set(func() { p.tracing.down = true })
	lookAgain(t, o)
	orgIs(t, o, "TracesReady", "False", "NoAnswer")
	holds(t, o, "one")
	if o.Status.Scopes["traces"] == "" {
		t.Error("the project's name is gone")
	}
	p.tracing.set(func() { p.tracing.down = false })
	orgReady(t, o) // by itself
}

// An Org's team can have a Secret of that name. It stays as it is, also if the Org uses no store.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestASecretOfTheTeamsOwn(t *testing.T) {
	stores(t)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	o := newOrg(t, "org-traces-own", "a")
	orgReady(t, o)
	own := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: o.Name, Name: "traces"}, StringData: map[string]string{"theirs": password}}
	if err := cluster.Admin.Create(t.Context(), own); err != nil {
		t.Fatal(err)
	}
	lookAgain(t, o)
	orgReady(t, o)
	changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Traces = storeAt("one") })
	if m := orgIs(t, o, "TracesReady", "False", "NotOurs"); !strings.Contains(m, "Secret traces") {
		t.Error(m)
	}
	if s := tracesSecretOf(t, o.Name); s == nil || s.UID != own.UID || len(s.Data) != 1 || string(s.Data["theirs"]) != password {
		t.Error("it changed the team's Secret")
	}
	if err := cluster.Admin.Delete(t.Context(), own); err != nil {
		t.Fatal(err)
	}
	lookAgain(t, o)
	orgReady(t, o)
	holds(t, o, "one")
}

// The rights that the controller gives itself in an Org's namespace: that one Secret, and nothing else.
func TestTheControllersRightsInAnOrgsNamespace(t *testing.T) {
	stores(t)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	o := traced(t, "org-traces-rights", "one")
	orgReady(t, o)
	theirs := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: o.Name, Name: "theirs"}, StringData: map[string]string{"a": password}}
	if err := cluster.Admin.Create(t.Context(), theirs); err != nil {
		t.Fatal(err)
	}
	as := cluster.Controller
	for what, err := range map[string]error{
		"reads another Secret":          as.Get(t.Context(), client.ObjectKeyFromObject(theirs), &corev1.Secret{}),
		"lists Secrets":                 as.List(t.Context(), &corev1.SecretList{}, client.InNamespace(o.Name)),
		"removes another Secret":        as.Delete(t.Context(), theirs.DeepCopy()),
		"makes a Secret without a mark": as.Create(t.Context(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: o.Name, Name: "more"}}),
	} {
		if !apierrors.IsForbidden(err) && !apierrors.IsInvalid(err) {
			t.Errorf("it %s: %v", what, err)
		}
	}
}

// The API server's own words about a Secret can hold what's in it. No status shows them, and a right that's late is waited for.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
// Rule: SECURITY.md#what-counts
func TestTheAPIServerRefusesTheSecret(t *testing.T) {
	stores(t)
	refuse := make(chan struct{})
	via(func(r *http.Request, next http.RoundTripper) (*http.Response, error) {
		select {
		case <-refuse:
			return next.RoundTrip(r)
		default:
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/namespaces/org-traces-late/secrets") {
			return refused(r, http.StatusForbidden), nil
		}
		return next.RoundTrip(r)
	}).Start(t, newProducts().drivers(nil), loops.Org)
	o := traced(t, "org-traces-late", "one")
	if m := orgIs(t, o, "TracesReady", "False", "Refused"); !strings.Contains(m, "controller-rights.yaml") {
		t.Error(m)
	}
	time.Sleep(time.Second)
	close(refuse)
	orgReady(t, o) // by itself
	holds(t, o, "one")
}
