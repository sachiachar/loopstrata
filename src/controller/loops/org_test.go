package loops_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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

// --- what these tests use ---

// orgPlatform is a Platform with an identity provider and its Secret, until the test ends. `change` can be nil.
func orgPlatform(t *testing.T, change func(*v1alpha1.Platform)) {
	t.Helper()
	putSecret(t, "login", "auth.example.net", "client-id", "client-secret")
	p := &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.PlatformSpec{
		Use: v1alpha1.PlatformUse{Identity: "login", Models: "gateway"},
		Providers: map[string]v1alpha1.Provider{
			"login":   {Driver: "keycloak", URL: "https://auth.example.net", Credential: &v1alpha1.Secret{Name: "login"}},
			"gateway": {Driver: "agentgateway", URL: "https://gw.example.net"},
		}}}
	if change != nil {
		change(p)
	}
	put(t, cluster.Git, p)
}

func newOrg(t *testing.T, name string, roles ...string) *v1alpha1.Org {
	t.Helper()
	o := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.OrgSpec{Roles: roles}}
	put(t, cluster.Git, o)
	return o
}

// changeOrg changes an Org in git. It also makes the loop look again.
func changeOrg(t *testing.T, o *v1alpha1.Org, change func(*v1alpha1.OrgSpec)) {
	t.Helper()
	testcluster.Eventually(t, func() error { // the controller can write the status at the same time
		if err := cluster.Git.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
			return err
		}
		change(&o.Spec)
		return cluster.Git.Update(t.Context(), o)
	})
}

// lookAgain makes the loop run, without a change that matters.
func lookAgain(t *testing.T, o *v1alpha1.Org) {
	t.Helper()
	changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.DisplayName = "at " + time.Now().String() })
}

// orgIs waits until a condition is so, for the Org as it is now. It returns the message.
func orgIs(t *testing.T, o *v1alpha1.Org, condition, is, reason string) string {
	t.Helper()
	message := becomes(t, o, condition, is, reason)
	if strings.Contains(message, password) {
		t.Error("shows a credential")
	}
	return message
}

func orgReady(t *testing.T, o *v1alpha1.Org) { t.Helper(); orgIs(t, o, "Ready", "True", "Ready") }

func namespaceOf(t *testing.T, name string) *corev1.Namespace {
	t.Helper()
	ns := &corev1.Namespace{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Name: name}, ns); err != nil {
		t.Fatal(err)
	}
	return ns
}

// removeNamespace does what Kubernetes' own controller does, which isn't here.
func removeNamespace(t *testing.T, name string) {
	t.Helper()
	ns := namespaceOf(t, name)
	if err := cluster.Admin.Delete(t.Context(), ns); err != nil {
		t.Fatal(err)
	}
	ns = namespaceOf(t, name)
	ns.Spec.Finalizers = nil
	if err := cluster.Admin.SubResource("finalize").Update(t.Context(), ns); err != nil {
		t.Fatal(err)
	}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Name: name}, ns); !apierrors.IsNotFound(err) {
		t.Fatalf("the namespace is still there: %v", err)
	}
}

func marked(o *v1alpha1.Org) string { return drivers.Org{Name: o.Name, UID: o.UID}.Marked() }

// --- the tests ---

// An Org gets a namespace, with the controller's rights there. It also gets a place at the identity provider with its roles, and one for
// its sandboxes. Each place has the Org's mark. To look again writes nothing and restarts nothing.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
// Rule: docs/CONTROLLER.md#org
func TestAnOrgGetsItsPlaces(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := newOrg(t, "org-new", "customer", "auditor")
	orgReady(t, o)

	ns := namespaceOf(t, o.Name)
	if ns.Labels[engine.OrgLabel] != o.Name || ns.Labels[engine.OwnerLabel] != string(o.UID) {
		t.Errorf("the namespace's labels: %v", ns.Labels)
	}
	b := &rbacv1.RoleBinding{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: o.Name, Name: "loopstrata"}, b); err != nil || b.RoleRef != testcluster.OrgRole {
		t.Errorf("the RoleBinding: %v, %v", b, err)
	}
	if got := p.login.get(o.Name); got.mark != o.UID || !slices.Equal(got.roles, []string{"auditor", "customer"}) {
		t.Errorf("its place: %+v", got)
	}
	if got := p.ate.readersOf(o.Name); !slices.Equal(got, []string{marked(o)}) || !p.ate.has(marked(o)) {
		t.Errorf("who reads its Secrets: %v", got)
	}
	if o.Status.Namespace != o.Name || o.Status.Scopes["identity"] != "org/org-new" || o.Status.Scopes["sandboxes"] != marked(o) {
		t.Errorf("its status: %+v", o.Status)
	}

	// To look again writes nothing at the products, and above all restarts nothing: that holds up every Org's agents.
	atLogin, atSubstrate := p.login.writes, p.ate.writes
	lookAgain(t, o)
	orgReady(t, o)
	if p.login.writes != atLogin || p.ate.writes != atSubstrate {
		t.Error("wrote at a product, and nothing had changed")
	}
}

// Orgs that come together share one restart of Substrate. Each Org's Secrets can be read only by its own sandboxes.
func TestOrgsShareARestart(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	var all []*v1alpha1.Org
	for i := range 3 {
		all = append(all, newOrg(t, fmt.Sprintf("org-share-%d", i), "a"))
	}
	cluster.Start(t, p.drivers(nil), loops.Org)
	for _, o := range all {
		orgReady(t, o)
		if got := p.ate.readersOf(o.Name); !slices.Equal(got, []string{marked(o)}) {
			t.Errorf("who reads the Secrets of %s: %v", o.Name, got)
		}
	}
	if p.ate.restarts != 1 {
		t.Errorf("%d restarts, for Orgs that came together", p.ate.restarts)
	}
}

// A namespace without the Org's mark is neither used nor changed, and the controller takes no rights there. Nothing else is made for the
// Org, and its status says which uid is expected.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestANamespaceThatIsNotTheOrgsIsLeftAsItIs(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	customers := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "org-customers", Labels: map[string]string{"team": "shop"}}}
	if err := cluster.Admin.Create(t.Context(), customers); err != nil {
		t.Fatal(err)
	}
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := newOrg(t, customers.Name, "a")
	if says := orgIs(t, o, "NamespaceReady", "False", "NotOurs"); !strings.Contains(says, string(o.UID)) {
		t.Errorf("doesn't say which uid it expects: %s", says)
	}
	orgIs(t, o, "IdentityReady", "Unknown", "Waiting")
	if now := namespaceOf(t, o.Name); now.ResourceVersion != customers.ResourceVersion {
		t.Errorf("it was changed: %v", now)
	}
	b := &rbacv1.RoleBindingList{}
	if err := cluster.Admin.List(t.Context(), b, client.InNamespace(o.Name)); err != nil || len(b.Items) > 0 {
		t.Errorf("the controller took rights there: %v, %v", b.Items, err)
	}
	if p.login.writes+p.ate.writes > 0 || o.Status.Namespace != "" || len(o.Status.Scopes) > 0 {
		t.Errorf("made something all the same: %+v", o.Status)
	}
}

// A cluster admin can take the admission policy away and change the mark. The controller then stops using the namespace.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAMarkThatIsChangedByHand(t *testing.T) {
	orgPlatform(t, nil)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	o := newOrg(t, "org-mark", "a")
	orgReady(t, o)
	mark := func(uid string, dry ...client.UpdateOption) error {
		ns := namespaceOf(t, o.Name)
		ns.Labels[engine.OwnerLabel] = uid
		return cluster.Admin.Update(t.Context(), ns, dry...)
	}
	if err := mark("another"); !apierrors.IsInvalid(err) && !apierrors.IsForbidden(err) {
		t.Fatalf("the policy lets somebody change the mark: %v", err)
	}

	defer withoutPolicy(t, "namespaces.loopstrata.org", func() error { return mark("not-allowed", client.DryRunAll) })()
	for _, uid := range []string{"another", ""} {
		testcluster.Eventually(t, func() error { return mark(uid) })
		lookAgain(t, o)
		if says := orgIs(t, o, "NamespaceReady", "False", "NotOurs"); !strings.Contains(says, string(o.UID)) {
			t.Errorf("says: %s", says)
		}
		if got := namespaceOf(t, o.Name).Labels[engine.OwnerLabel]; got != uid {
			t.Errorf("the controller changed the mark to %q", got)
		}
	}
	// The sandboxes are still the Org's, and somebody may have to stop them.
	if o.Status.Scopes["sandboxes"] != marked(o) {
		t.Errorf("lost the name of its space: %v", o.Status.Scopes)
	}
	// Its own mark, but without the label that gives the controller its rights there.
	ns := namespaceOf(t, o.Name)
	ns.Labels = map[string]string{engine.OwnerLabel: string(o.UID)}
	if err := cluster.Admin.Update(t.Context(), ns); err != nil {
		t.Fatal(err)
	}
	lookAgain(t, o)
	if says := orgIs(t, o, "NamespaceReady", "False", "NotOurs"); !strings.Contains(says, engine.OrgLabel) {
		t.Errorf("says: %s", says)
	}
	ns.Labels[engine.OrgLabel] = o.Name
	if err := cluster.Admin.Update(t.Context(), ns); err != nil {
		t.Fatal(err)
	}
	lookAgain(t, o)
	orgReady(t, o)
}

// If somebody adds a user to the controller's RoleBinding, the Org isn't ready any more. Once that RoleBinding is removed, the
// controller makes it again.
func TestARoleBindingThatIsNotTheControllers(t *testing.T) {
	orgPlatform(t, nil)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	o := newOrg(t, "org-binding", "a")
	orgReady(t, o)
	b := &rbacv1.RoleBinding{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: o.Name, Name: "loopstrata"}, b); err != nil {
		t.Fatal(err)
	}
	b.Subjects = append(b.Subjects, rbacv1.Subject{Kind: "User", Name: "eve", APIGroup: rbacv1.GroupName})
	if err := cluster.Admin.Update(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	lookAgain(t, o)
	orgIs(t, o, "NamespaceReady", "False", "NotOurs")
	if err := cluster.Admin.Delete(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	lookAgain(t, o)
	orgReady(t, o)
}

// A place at the identity provider with another mark, or none, is neither used nor changed. That's also so if it loses the mark later:
// then the status doesn't have it any more.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAPlaceThatIsNotTheOrgs(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	theirs := place{mark: "", roles: []string{"admin"}} // somebody made it by hand, and it has users
	p.login.put("org-place", theirs)
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := newOrg(t, "org-place", "a")
	for _, mark := range []types.UID{"", "another"} {
		p.login.put(o.Name, place{mark: mark, roles: theirs.roles})
		lookAgain(t, o)
		if says := orgIs(t, o, "IdentityReady", "False", "NotOurs"); !strings.Contains(says, string(o.UID)) {
			t.Errorf("doesn't say which uid it expects: %s", says)
		}
		orgIs(t, o, "SandboxesReady", "Unknown", "Waiting")
		if got := p.login.get(o.Name); got.mark != mark || !slices.Equal(got.roles, theirs.roles) || p.login.writes+p.ate.writes > 0 {
			t.Errorf("it was changed: %+v", got)
		}
	}

	// A person gives it to the Org, and later takes the mark away again.
	p.login.put(o.Name, place{mark: o.UID, roles: theirs.roles})
	lookAgain(t, o)
	orgReady(t, o)
	p.login.put(o.Name, place{roles: theirs.roles})
	lookAgain(t, o)
	orgIs(t, o, "IdentityReady", "False", "NotOurs")
	if _, there := o.Status.Scopes["identity"]; there || o.Status.Scopes["sandboxes"] != marked(o) {
		t.Errorf("its status: %v", o.Status.Scopes)
	}
}

// An Org that's made again under a name gets nothing of the first one: no namespace, place, sign-in record or Secret. It waits until a
// person has removed each, and never shows the first one's uid.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAnOrgMadeAgainGetsNothingOfTheFirst(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	first := newOrg(t, "org-again", "a")
	t.Run("first", func(t *testing.T) {
		cluster.Start(t, p.drivers(nil), loops.Org)
		orgReady(t, first)
	})
	// Somebody removes its finalizer, so nothing is cleaned up.
	remove(t, first)
	if err := letGo(first); err != nil {
		t.Fatal(err)
	}
	cluster.Start(t, p.drivers(nil), loops.Org)
	second := newOrg(t, first.Name, "b")
	notOurs := func(condition string) {
		t.Helper()
		lookAgain(t, second)
		if says := orgIs(t, second, condition, "False", "NotOurs"); strings.Contains(says, string(first.UID)) {
			t.Errorf("shows the other's mark: %s", says)
		}
	}
	notOurs("NamespaceReady")
	if got := namespaceOf(t, first.Name).Labels[engine.OwnerLabel]; got != string(first.UID) {
		t.Errorf("the first one's namespace is now of %s", got)
	}

	// A person removes what the first one left, one after the other.
	removeNamespace(t, first.Name)
	notOurs("IdentityReady")
	if got := p.login.get(first.Name); got.mark != first.UID || !slices.Equal(got.roles, []string{"a"}) {
		t.Errorf("the first one's place: %+v", got)
	}
	p.login.set(func() { delete(p.login.places, first.Name) })
	notOurs("IdentityReady") // the record of how to check a token is still the first one's
	if err := cluster.Admin.Delete(t.Context(), signInOf(t, first.Name)); err != nil {
		t.Fatal(err)
	}
	notOurs("SandboxesReady") // the first one's sandboxes could read the second one's Secrets
	p.ate.set(func() { clear(p.ate.readers); clear(p.ate.inForce) })
	lookAgain(t, second)
	orgReady(t, second)
	if got := p.ate.readersOf(second.Name); marked(first) == marked(second) || !slices.Equal(got, []string{marked(second)}) {
		t.Errorf("who reads its Secrets: %v", got)
	}
	if got := p.login.get(second.Name); got.mark != second.UID || !slices.Equal(got.roles, []string{"b"}) {
		t.Errorf("its place: %+v", got)
	}
}

// The roles at the identity provider are always those of the Org. One that's added, renamed or removed follows.
func TestRolesFollowTheOrg(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := newOrg(t, "org-roles", "a", "b")
	orgReady(t, o)
	for _, roles := range [][]string{{"a", "b", "c"}, {"a", "c", "renamed"}, {"a"}} {
		changeOrg(t, o, func(s *v1alpha1.OrgSpec) { s.Roles = roles })
		orgReady(t, o)
		if got := p.login.get(o.Name); !slices.Equal(got.roles, roles) || got.mark != o.UID {
			t.Errorf("%v, not %v", got, roles)
		}
	}
}

// waits is a driver that knows when it's done, and says so.
type waits struct {
	ateDriver
	until time.Time
	mu    *sync.Mutex
	asked *int
}

func (w waits) LetRead(ctx context.Context, p drivers.Provider, space, namespace string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if *w.asked++; time.Now().Before(w.until) {
		return &drivers.Error{Reason: "NoAnswer", Message: "it waits", Again: true, After: time.Until(w.until)}
	}
	return nil
}

// If a driver says when to look again, the loop does it then: not sooner, and not later and later as after a failure.
func TestADriverSaysWhenToLookAgain(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	set := p.drivers(nil)
	w := waits{ateDriver: set["substrate"].(ateDriver), until: time.Now().Add(6 * time.Second), mu: &sync.Mutex{}, asked: new(int)}
	set["substrate"] = w
	cluster.Start(t, set, loops.Org)
	o := newOrg(t, "org-waits", "a")
	orgIs(t, o, "SandboxesReady", "False", "NoAnswer")
	orgReady(t, o)
	if late := time.Since(w.until); late > 3*time.Second {
		t.Errorf("it looked %s after the time", late)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if *w.asked > 3 {
		t.Errorf("it asked %d times", *w.asked)
	}
}

// A provider can go down when half is made, never answer, or crash. The status says so and keeps what was found, and the Org becomes
// ready by itself later.
//
// Rule: docs/CONTROLLER.md#when-something-is-down
func TestAProviderGoesDownInTheMiddle(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	p.login.failAt = 2 // the place is there, and has no role yet
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := newOrg(t, "org-down", "a", "b")
	orgIs(t, o, "IdentityReady", "False", "NoAnswer")
	orgIs(t, o, "SandboxesReady", "Unknown", "Waiting")
	if got := p.login.get(o.Name); got.mark != o.UID || len(got.roles) > 0 {
		t.Errorf("its place: %+v", got)
	}
	p.login.set(func() { p.login.down = false })
	orgReady(t, o) // by itself

	// One that answers never. The status says so, and keeps what was found: somebody may have to stop the sandboxes meanwhile.
	p.ate.set(func() { p.ate.hangs = true })
	lookAgain(t, o)
	time.Sleep(14 * time.Second)
	orgIs(t, o, "SandboxesReady", "False", "NoAnswer")
	if o.Status.Scopes["identity"] == "" || o.Status.Scopes["sandboxes"] != marked(o) {
		t.Errorf("its status: %v", o.Status.Scopes)
	}
	p.ate.set(func() { p.ate.hangs = false })
	orgReady(t, o)

	p.login.set(func() { p.login.crashes = true })
	lookAgain(t, o)
	orgIs(t, o, "IdentityReady", "False", "NoAnswer")
	p.login.set(func() { p.login.crashes = false })
	orgReady(t, o)
}

// An Org that asks for something which comes after version 1 is refused, and the message names the field. Nothing is made for it.
//
// Rule: docs/CONTROLLER.md#what-version-1-covers
func TestWhatComesAfterVersion1IsRefused(t *testing.T) {
	orgPlatform(t, nil)
	p := newProducts()
	cluster.Start(t, p.drivers(nil), loops.Org)
	for field, change := range map[string]func(*v1alpha1.OrgSpec){
		"use.code":            func(s *v1alpha1.OrgSpec) { s.Use = &v1alpha1.OrgUse{Code: "login"} },
		"use.history":         func(s *v1alpha1.OrgSpec) { s.Use = &v1alpha1.OrgUse{History: "login"} },
		"use.memory":          func(s *v1alpha1.OrgSpec) { s.Use = &v1alpha1.OrgUse{Memory: "login"} },
		"limits.costPerMonth": func(s *v1alpha1.OrgSpec) { s.Limits = &v1alpha1.OrgLimits{CostPerMonth: 5} },
		"limits.warnAt":       func(s *v1alpha1.OrgSpec) { s.Limits = &v1alpha1.OrgLimits{WarnAt: 80, ModelTokensPerDay: 5} },
	} {
		o := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "org-" + strings.ToLower(strings.ReplaceAll(field, ".", "-"))}, Spec: v1alpha1.OrgSpec{Roles: []string{"a"}}}
		change(&o.Spec)
		put(t, cluster.Git, o)
		if says := orgIs(t, o, "NamespaceReady", "False", "NotInThisVersion"); !strings.Contains(says, field) {
			t.Errorf("%s: says %s", field, says)
		}
		if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Name: o.Name}, &corev1.Namespace{}); !apierrors.IsNotFound(err) {
			t.Errorf("%s: has a namespace: %v", field, err)
		}
	}
	if p.login.writes+p.ate.writes > 0 {
		t.Error("made something at a product")
	}
}

// Without a Platform nothing is made for an Org, and it says so. The Platform wakes it.
func TestWithoutAPlatformNothingIsMade(t *testing.T) {
	p := newProducts()
	cluster.Start(t, p.drivers(nil), loops.Org)
	o := newOrg(t, "org-nowhere", "a")
	orgIs(t, o, "NamespaceReady", "False", "NoPlatform")
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Name: o.Name}, &corev1.Namespace{}); !apierrors.IsNotFound(err) {
		t.Errorf("has a namespace: %v", err)
	}
	orgPlatform(t, nil)
	orgReady(t, o) // the Platform wakes it
}

// What no step judges yet is never True, and neither is Ready.
//
// Rule: docs/CONTROLLER.md#status
func TestAnAuditIsNotJudgedYet(t *testing.T) {
	orgPlatform(t, func(p *v1alpha1.Platform) {
		p.Spec.Providers["records"] = v1alpha1.Provider{Driver: "s3", URL: "https://storage.example.net/x", Credential: &v1alpha1.Secret{Name: "records"}, Config: map[string]any{"region": "r"}}
		p.Spec.Use.Audit = "records"
	})
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	audited := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "org-audited"}, Spec: v1alpha1.OrgSpec{Roles: []string{"a"}, Audit: &v1alpha1.OrgAudit{Record: "calls", Retain: "24h", Readers: []string{"a"}}}}
	put(t, cluster.Git, audited)
	orgIs(t, audited, "TracesReady", "True", "TracesReady")
	orgIs(t, audited, "AuditReady", "Unknown", "NotChecked")
	orgIs(t, audited, "Ready", "Unknown", "NotChecked")
}

// Two Orgs can't share a trace store that doesn't keep their traces apart. Neither is then ready for traces, and the second gets no key.
// When one goes, the other is ready again.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestOrgsThatCantShareATraceStore(t *testing.T) {
	loops.QuickGateways(t, 0) // a deleted Org goes sooner
	emptied(t)
	stores(t)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	first := traced(t, "org-share-first", "one")
	orgIs(t, first, "TracesReady", "True", "TracesReady")
	second := traced(t, "org-share-second", "one")
	orgIs(t, second, "TracesReady", "False", "SharedProvider")
	orgIs(t, first, "TracesReady", "False", "SharedProvider") // the second wakes it
	if tracesSecretOf(t, second.Name) != nil {
		t.Error("the second has the first's key")
	}
	if err := cluster.Git.Delete(t.Context(), second); err != nil {
		t.Fatal(err)
	}
	orgIs(t, first, "TracesReady", "True", "TracesReady")
}

// A provider that never answers stops only the Orgs that use it. That's also so if they're more than the loop can run at once. When it
// answers again, they become ready by themselves.
//
// Rule: docs/CONTROLLER.md#when-something-is-down
func TestAProviderThatHangsStopsOnlyItsOrgs(t *testing.T) {
	p := acme(t, func(p *v1alpha1.Platform) {
		own := p.Spec.Providers["login"]
		own.URL, own.Credential = "https://own.example.net", &v1alpha1.Secret{Name: "own"}
		p.Spec.Providers["own"] = own
		p.Spec.Providers["own-models"], p.Spec.Providers["own-tools"] = p.Spec.Providers["ai-gateway"], p.Spec.Providers["mcp-gateway"]
	})
	putSecret(t, "own", "own.example.net", "client-id", "client-secret")
	n, set := acmes()
	n.set("auth.example.net", "slow")
	cluster.Start(t, set, loops.Platform, loops.Org)
	becomes(t, p, "Reachable", "False", "NoAnswer")
	var waiting []*v1alpha1.Org
	for i := range 8 {
		waiting = append(waiting, newOrg(t, fmt.Sprintf("org-hangs-%d", i), "a"))
	}
	one := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "org-hangs-not"},
		Spec: v1alpha1.OrgSpec{Roles: []string{"a"}, Use: &v1alpha1.OrgUse{Identity: "own", Models: "own-models", Tools: "own-tools"}}}
	put(t, cluster.Git, one)
	orgIs(t, one, "IdentityReady", "True", "IdentityReady")
	for _, o := range waiting {
		orgIs(t, o, "IdentityReady", "False", "NoAnswer")
	}
	n.set("auth.example.net", "")
	// The Platform's next look is about as far away as the provider was down, and a look that has begun takes 10 seconds to fail.
	for end := time.Now().Add(time.Minute); time.Now().Before(end) && conditionOf(p, "Reachable").Status != "True"; time.Sleep(100 * time.Millisecond) {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil {
			t.Fatal(err)
		}
	}
	for _, o := range waiting {
		orgIs(t, o, "IdentityReady", "True", "IdentityReady") // the Platform's status wakes them
	}
}

// An Org's own provider replaces the Platform's. It's refused if it's missing, does another part, or has a credential for another host.
// A gateway that accepts one issuer can't serve two Orgs.
//
// Rule: docs/CONTROLLER.md#where-a-secret-may-be-sent
func TestWhichProviderAnOrgUses(t *testing.T) {
	orgPlatform(t, func(p *v1alpha1.Platform) {
		p.Spec.Providers["own"] = p.Spec.Providers["login"]
		for _, name := range []string{"for-own", "for-wrong", "for-lost", "for-host", "for-two"} { // it accepts only one issuer
			p.Spec.Providers[name] = v1alpha1.Provider{Driver: "akamai-ai-api-manager", URL: "https://gw.example.net", Credential: &v1alpha1.Secret{Name: "gateway"}, Config: map[string]any{"project": "p"}}
		}
		p.Spec.Providers["ate"] = v1alpha1.Provider{Driver: "substrate"}
		p.Spec.Providers["stranger"] = v1alpha1.Provider{Driver: "keycloak", URL: "https://elsewhere.example.net", Credential: &v1alpha1.Secret{Name: "login"}}
		p.Spec.Use.Sandboxes = "ate"
	})
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	for name, c := range map[string]struct {
		use                *v1alpha1.OrgUse
		condition, is, why string
	}{
		"org-use-none":  {nil, "Ready", "True", "Ready"},
		"org-use-own":   {&v1alpha1.OrgUse{Identity: "own", Models: "for-own"}, "Ready", "True", "Ready"},
		"org-use-share": {&v1alpha1.OrgUse{Identity: "own"}, "Ready", "True", "Ready"}, // the Platform's gateway accepts every Org's issuer
		"org-use-named": {&v1alpha1.OrgUse{Identity: "own", Models: "gateway"}, "Ready", "True", "Ready"},
		"org-use-wrong": {&v1alpha1.OrgUse{Identity: "ate", Models: "for-wrong"}, "IdentityReady", "False", "WrongPart"},
		"org-use-lost":  {&v1alpha1.OrgUse{Identity: "nobody", Models: "for-lost"}, "IdentityReady", "False", "NotFound"},
		"org-use-host":  {&v1alpha1.OrgUse{Identity: "stranger", Models: "for-host"}, "IdentityReady", "False", "HostNotAllowed"},
		"org-use-later": {&v1alpha1.OrgUse{Identity: "own", Models: "nobody"}, "Ready", "False", "NotFound"},
	} {
		o := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.OrgSpec{Roles: []string{"a"}, Use: c.use}}
		put(t, cluster.Git, o)
		orgIs(t, o, c.condition, c.is, c.why)
	}
	// Each Org has an issuer of its own, so two can't share a gateway that accepts only one.
	var two []*v1alpha1.Org
	for _, name := range []string{"org-use-two", "org-use-two-too"} {
		two = append(two, &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.OrgSpec{Roles: []string{"a"}, Use: &v1alpha1.OrgUse{Models: "for-two"}}})
		put(t, cluster.Git, two[len(two)-1])
	}
	for _, o := range two {
		orgIs(t, o, "IdentityReady", "False", "TokensNotAccepted")
	}
}

// Without a driver, an Org gets its namespace, and a reason.
func TestAnOrgWithoutADriver(t *testing.T) {
	orgPlatform(t, nil)
	cluster.Start(t, nil, loops.Org)
	orgIs(t, newOrg(t, "org-driverless", "a"), "IdentityReady", "False", "DriverNotFound")
}

// An Org whose default profile is missing isn't ready. It becomes ready by itself when the profile is there.
func TestAnEgressProfileWakesTheOrgsThatWaitForIt(t *testing.T) {
	orgPlatform(t, nil)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	o := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "org-egress"}, Spec: v1alpha1.OrgSpec{Roles: []string{"a"}, DefaultEgress: []string{"org-profile"}}}
	put(t, cluster.Git, o)
	orgIs(t, o, "Ready", "False", "NotFound")
	put(t, cluster.Git, &v1alpha1.EgressProfile{ObjectMeta: metav1.ObjectMeta{Name: "org-profile"}, Spec: v1alpha1.EgressProfileSpec{
		Rules: []v1alpha1.EgressProfileRule{{HTTPS: &v1alpha1.Destination{Hosts: []string{"api.example.net"}}}}}})
	orgReady(t, o)
}

// A namespace that a person deletes is made again, with the mark of the same Org.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestANamespaceThatIsBeingDeleted(t *testing.T) {
	orgPlatform(t, nil)
	cluster.Start(t, newProducts().drivers(nil), loops.Org)
	o := newOrg(t, "org-gone", "a")
	orgReady(t, o)
	if err := cluster.Admin.Delete(t.Context(), namespaceOf(t, o.Name)); err != nil {
		t.Fatal(err)
	}
	lookAgain(t, o)
	orgIs(t, o, "NamespaceReady", "False", "NoAnswer")
	ns := namespaceOf(t, o.Name)
	ns.Spec.Finalizers = nil
	if err := cluster.Admin.SubResource("finalize").Update(t.Context(), ns); err != nil {
		t.Fatal(err)
	}
	orgReady(t, o)
	if got := namespaceOf(t, o.Name); got.UID == ns.UID || got.Labels[engine.OwnerLabel] != string(o.UID) {
		t.Errorf("the namespace: %v", got.ObjectMeta)
	}
}
