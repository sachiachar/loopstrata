package engine_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/checks"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/status"
	"loopstrata.org/controller/testcluster"
	"loopstrata.org/controller/testlog"
)

var cluster *testcluster.Cluster

func TestMain(m *testing.M) { testcluster.Main(m, &cluster) }

// answers is a driver for tests. It sends its credential to a host of its own, besides the provider's url.
type answers struct{ hosts []string }

func (a answers) Hosts(drivers.Provider) []string               { return a.hosts }
func (a answers) Check(context.Context, drivers.Provider) error { return nil }

func model(name string) *v1alpha1.Model {
	return &v1alpha1.Model{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.ModelSpec{Provider: "in-house"}}
}

func create(t *testing.T, by client.Client, o client.Object) {
	t.Helper()
	if err := by.Create(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = by.Delete(context.Background(), o) })
}

func platform() *v1alpha1.Platform {
	return &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.PlatformSpec{
		Use: v1alpha1.PlatformUse{Identity: "login", Models: "gateway"},
		Providers: map[string]v1alpha1.Provider{
			"login":    {Driver: "keycloak", URL: "https://auth.example.net", Credential: &v1alpha1.Secret{Name: "login"}},
			"gateway":  {Driver: "akamai-ai-api-manager", URL: "https://gw.example.net", Credential: &v1alpha1.Secret{Name: "gateway"}, Config: map[string]any{"project": "p"}},
			"in-house": {Driver: "openai-compatible", URL: "https://models.example.net", Config: map[string]any{"auth": "none"}},
		}}}
}

// --- loops ---

// A loop runs once for a change, and its own status doesn't wake it. A status that didn't change isn't written again.
//
// Rule: docs/CONTROLLER.md#what-wakes-a-loop
func TestALoopJudgesAndWritesOnlyWhatChanged(t *testing.T) {
	create(t, cluster.Git, platform())
	var runs, own, writes atomic.Int64
	cluster.Start(t, nil, engine.For("model", func(ctx context.Context, k *engine.Kit, m *v1alpha1.Model) (time.Duration, error) {
		runs.Add(1)
		if m.Name == "loop-good" {
			own.Add(1)
		}
		j, err := k.Check(ctx, m)
		if err != nil {
			return 0, err
		}
		j.True("Available")
		j.True(status.Ready)
		before := m.ResourceVersion
		if err := k.WriteStatus(ctx, m, m, j); err != nil {
			return 0, err
		}
		// The controller may only list and watch Models, so the test reads with its own rights. A refused read would end each run with an
		// error, and the controller would run it again a second later.
		now := model(m.Name)
		if err := cluster.Admin.Get(ctx, client.ObjectKeyFromObject(m), now); err != nil {
			return 0, err
		}
		if now.ResourceVersion != before {
			writes.Add(1)
		}
		return time.Hour, nil
	}, &v1alpha1.Platform{}))

	good, bad := model("loop-good"), model("loop-bad")
	bad.Spec.Provider = "nobody"
	create(t, cluster.Git, good)
	create(t, cluster.Git, bad)
	testcluster.Eventually(t, func() error { return has(good, "Available", "True", "Available") })
	testcluster.Eventually(t, func() error { return has(bad, "Available", "False", "NotFound") })
	if good.Status.ObservedGeneration != good.Generation || good.Generation == 0 {
		t.Errorf("the status is for generation %d, and the resource has %d", good.Status.ObservedGeneration, good.Generation)
	}

	// Its own status doesn't wake it.
	time.Sleep(time.Second)
	r, w := runs.Load(), writes.Load()
	if n := own.Load(); n != 1 {
		t.Errorf("ran %d times for one change", n)
	}

	// A change to another kind wakes it for every Model, and nothing is written where nothing changed.
	p := platform()
	if err := cluster.Git.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil {
		t.Fatal(err)
	}
	p.Spec.Currency = "EUR"
	if err := cluster.Git.Update(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	testcluster.Eventually(t, func() error {
		if runs.Load() < r+2 {
			return errors.New("the Platform's change didn't wake the Models' loop")
		}
		return nil
	})
	time.Sleep(time.Second)
	if writes.Load() != w {
		t.Errorf("wrote a status that didn't change")
	}

	// A change of its spec wakes it.
	if err := cluster.Git.Get(t.Context(), client.ObjectKeyFromObject(bad), bad); err != nil {
		t.Fatal(err)
	}
	bad.Spec.Provider = "in-house"
	if err := cluster.Git.Update(t.Context(), bad); err != nil {
		t.Fatal(err)
	}
	testcluster.Eventually(t, func() error { return has(bad, "Ready", "True", "Ready") })

	// Without a Platform nothing was checked, so nothing is True.
	if err := cluster.Git.Delete(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	testcluster.Eventually(t, func() error { return has(good, "Available", "False", "NoPlatform") })
}

// has reads a Model and says whether a condition is so.
func has(m *v1alpha1.Model, condition, is, reason string) error {
	if err := cluster.Admin.Get(context.Background(), client.ObjectKeyFromObject(m), m); err != nil {
		return err
	}
	for _, c := range m.Status.Conditions {
		if c.Type == condition && c.Status == is && c.Reason == reason {
			return nil
		}
	}
	return fmt.Errorf("%s isn't %s %s %s: %+v", m.Name, condition, is, reason, m.Status.Conditions)
}

// A run that failed is tried again, also when the status was read too early. The loop doesn't run for a resource that's being deleted.
func TestAFailedRunIsTriedAgainAndOneThatIsBeingDeletedIsNotRun(t *testing.T) {
	var tries, going atomic.Int64
	cluster.Start(t, nil, engine.For("model", func(_ context.Context, _ *engine.Kit, m *v1alpha1.Model) (time.Duration, error) {
		if m.Name == "loop-going" {
			going.Add(1)
		}
		if m.Name == "loop-fails" {
			switch tries.Add(1) {
			case 1:
				return 0, drivers.TryAgain("a test")
			case 2: // a status that was read a moment too early
				return 0, errors.Join(apierrors.NewConflict(schema.GroupResource{Resource: "models"}, m.Name, errors.New("a test")), nil)
			}
		}
		return time.Hour, nil
	}))
	create(t, cluster.Git, model("loop-fails"))
	testcluster.Eventually(t, func() error {
		if n := tries.Load(); n != 3 {
			return fmt.Errorf("tried %d times", n)
		}
		return nil
	})

	m := model("loop-going")
	m.Finalizers = []string{"example.net/somebody-elses"}
	create(t, cluster.Git, m)
	testcluster.Eventually(t, func() error {
		if going.Load() == 0 {
			return errors.New("never ran")
		}
		return nil
	})
	ran := going.Load()
	if err := cluster.Git.Delete(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(m), m); err != nil || m.DeletionTimestamp.IsZero() {
		t.Fatalf("should still be going: %v", err)
	}
	if going.Load() != ran {
		t.Error("the loop ran for a resource that's being deleted")
	}
	m.Finalizers = nil
	if err := cluster.Git.Update(t.Context(), m); err != nil {
		t.Fatal(err)
	}
}

// A kind that cleans up has the finalizer before its first run. Once it's deleted, only the clean-up runs, and the status says how far it is. The
// resource goes when that's done, or when somebody else's finalizer goes too.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestACleanUpHoldsTheResourceUntilItIsDone(t *testing.T) {
	var without, runs atomic.Int64
	var mu sync.Mutex
	answer := func() (string, time.Duration, error) { return "", 0, drivers.TryAgain("provider x: a test") }
	say := func(a func() (string, time.Duration, error)) { mu.Lock(); defer mu.Unlock(); answer = a }
	cluster.Start(t, nil, engine.ForWithCleanUp("agent", func(_ context.Context, _ *engine.Kit, a *v1alpha1.Agent) (time.Duration, error) {
		if !slices.Contains(a.Finalizers, engine.Finalizer) {
			without.Add(1)
		}
		runs.Add(1)
		return time.Hour, nil
	}, func(_ context.Context, _ *engine.Kit, a *v1alpha1.Agent) (string, time.Duration, error) {
		a.Status.Endpoint = ""
		mu.Lock()
		defer mu.Unlock()
		return answer()
	}))
	create(t, cluster.Admin, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "clean-up"}})
	a := &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "goes", Namespace: "clean-up", Finalizers: []string{"example.net/somebody-elses"}},
		Spec: v1alpha1.AgentSpec{Image: "registry.example.net/agent@sha256:" + strings.Repeat("a", 64)}}
	create(t, cluster.Git, a)
	testcluster.Eventually(t, func() error {
		if runs.Load() == 0 {
			return errors.New("never ran")
		}
		return nil
	})
	if without.Load() > 0 {
		t.Error("it ran without the finalizer")
	}
	ran := runs.Load()
	if err := cluster.Git.Delete(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	first := func(is, reason, text string) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(a), a); err != nil {
				return err
			}
			if c := a.Status.Conditions; len(c) == 0 || c[0].Status != is || c[0].Reason != reason || !strings.Contains(c[0].Message, text) {
				return fmt.Errorf("the conditions are %+v", c)
			}
			return nil
		})
	}
	first("False", "DeletionBlocked", "provider x: a test")
	say(func() (string, time.Duration, error) { return "a step", 50 * time.Millisecond, nil })
	first("Unknown", "Deleting", "a step")
	say(func() (string, time.Duration, error) { return "", 0, nil })
	testcluster.Eventually(t, func() error {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(a), a); err != nil {
			return err
		}
		if !slices.Equal(a.Finalizers, []string{"example.net/somebody-elses"}) {
			return fmt.Errorf("its finalizers are %v", a.Finalizers)
		}
		return nil
	})
	if runs.Load() != ran {
		t.Error("the loop ran for a resource that's being deleted")
	}
	a.Finalizers = nil
	if err := cluster.Git.Update(t.Context(), a); err != nil {
		t.Fatal(err)
	}
}

// counting starts a loop that only counts its runs for one Model. A change of an Org wakes it.
func counting(t *testing.T, at *testcluster.Cluster, name string) (runs func() map[types.UID]int) {
	t.Helper()
	var mu sync.Mutex
	seen := map[types.UID]int{}
	at.Start(t, nil, engine.For("model", func(_ context.Context, _ *engine.Kit, m *v1alpha1.Model) (time.Duration, error) {
		mu.Lock()
		defer mu.Unlock()
		if m.Name == name {
			seen[m.UID]++
		}
		return time.Hour, nil
	}, &v1alpha1.Org{}))
	return func() map[types.UID]int { mu.Lock(); defer mu.Unlock(); return maps.Clone(seen) }
}

func ranFor(t *testing.T, runs func() map[types.UID]int, m *v1alpha1.Model, times int) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		if n := runs()[m.UID]; n < times {
			return fmt.Errorf("ran %d times for it, and not %d", n, times)
		}
		return nil
	})
}

// The status of another resource wakes no loop, and a change of its spec does. Otherwise each write of the controller would make it call
// products again, for every Org.
//
// Rule: docs/CONTROLLER.md#what-wakes-a-loop
func TestAnothersStatusWakesNoLoop(t *testing.T) {
	m, o := model("loop-woken"), &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "wakes"}, Spec: v1alpha1.OrgSpec{Roles: []string{"a"}}}
	create(t, cluster.Git, m)
	create(t, cluster.Git, o)
	runs := counting(t, cluster, m.Name)
	ranFor(t, runs, m, 1)
	time.Sleep(time.Second)
	before := runs()[m.UID]

	o.Status.Namespace = "wakes"
	if err := cluster.Controller.Status().Update(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	if n := runs()[m.UID]; n != before {
		t.Errorf("ran %d times for a status", n-before)
	}
	o.Spec.Roles = []string{"b"}
	if err := cluster.Git.Update(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	ranFor(t, runs, m, before+1)
}

// The controller can miss both a deletion and the new resource of that name. It still runs for the new one, though that has the
// generation of the first.
//
// Rule: docs/CONTROLLER.md#what-wakes-a-loop
func TestAResourceMadeAgainWhileNobodyWatchedIsSeen(t *testing.T) {
	first, second := model("loop-again"), model("loop-again")
	create(t, cluster.Git, first)
	l := &line{}
	at := *cluster
	at.Config = rest.CopyConfig(cluster.Config)
	at.Config.Wrap(func(next http.RoundTripper) http.RoundTripper { l.next = next; return l })
	runs := counting(t, &at, first.Name)
	ranFor(t, runs, first, 1)

	l.cut()
	if err := cluster.Git.Delete(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	create(t, cluster.Git, second)
	if first.Generation != second.Generation {
		t.Fatal("the generations differ, so this tests nothing")
	}
	l.mend()
	ranFor(t, runs, second, 1)
}

// line carries the controller's requests for Models. Cut, it ends the watches too.
type line struct {
	next  http.RoundTripper
	mu    sync.Mutex
	isCut bool
	open  []io.Closer
}

func (l *line) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(r.URL.Path, "/models") {
		return l.next.RoundTrip(r)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.isCut {
		return nil, errors.New("the line is cut")
	}
	answer, err := l.next.RoundTrip(r)
	if err == nil {
		l.open = append(l.open, answer.Body)
	}
	return answer, err
}

func (l *line) cut() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.isCut = true
	for _, body := range l.open {
		body.Close()
	}
}

func (l *line) mend() { l.mu.Lock(); defer l.mu.Unlock(); l.isCut = false }

// --- the kit ---

// withKit runs a function once in a loop, with what loops get.
func withKit(t *testing.T, set drivers.Set, run func(context.Context, *engine.Kit)) {
	t.Helper()
	once := model("kit-" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-")))
	create(t, cluster.Git, once)
	ended := make(chan struct{})
	var began atomic.Bool
	cluster.Start(t, set, engine.For("model", func(ctx context.Context, k *engine.Kit, m *v1alpha1.Model) (time.Duration, error) {
		if m.Name == once.Name && began.CompareAndSwap(false, true) {
			defer close(ended)
			run(ctx, k)
		}
		return time.Hour, nil
	}))
	select {
	case <-ended:
	case <-time.After(30 * time.Second):
		t.Fatal("the loop didn't run")
	}
}

// A status is refused if the resource changed since it was read. So it never describes another spec.
//
// Rule: docs/CONTROLLER.md#when-two-replicas-can-overlap
func TestAStatusIsWrittenOnlyOnTheVersionThatWasRead(t *testing.T) {
	withKit(t, nil, func(ctx context.Context, k *engine.Kit) {
		m := model("version-read")
		create(t, cluster.Git, m)
		changed := m.DeepCopyObject().(*v1alpha1.Model)
		changed.Spec.Provider = "another"
		if err := cluster.Git.Update(ctx, changed); err != nil {
			t.Error(err)
		}
		j := engine.Judged{}
		j.True("Available")
		if err := k.WriteStatus(ctx, m, m, j); !apierrors.IsConflict(err) {
			t.Errorf("a status for the spec before: %v", err)
		}
		if err := k.WriteStatus(ctx, model("version-read"), model("version-read"), j); err == nil {
			t.Error("a status without a version")
		}
		if err := k.WriteStatus(ctx, changed, changed, j); err != nil {
			t.Error(err)
		}
		if len(changed.Status.Conditions) != 0 {
			t.Error("it changed the resource that the loop has")
		}
	})
}

// Secrets are never in the copy in memory. They're read from the API server each time.
func TestOnlyOurKindsAreInMemory(t *testing.T) {
	create(t, cluster.Admin, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "live", Namespace: testcluster.Namespace}})
	withKit(t, nil, func(ctx context.Context, k *engine.Kit) {
		key := types.NamespacedName{Namespace: testcluster.Namespace, Name: "live"}
		if err := k.Get(ctx, key, &corev1.Secret{}); err == nil || !strings.Contains(err.Error(), "not cached") {
			t.Errorf("a Secret from the copy in memory: %v", err)
		}
		if err := k.Live.Get(ctx, key, &corev1.Secret{}); err != nil {
			t.Errorf("a Secret from the API server: %v", err)
		}
	})
}

// The checks get each resource as the API server has it, with its defaults, its uid and its time.
//
// Rule: docs/CONTROLLER.md#one-set-of-rules-in-two-languages
func TestTheWorldIsAsTheAPIServerHasIt(t *testing.T) {
	create(t, cluster.Git, platform())
	create(t, cluster.Git, model("in-the-world"))
	withKit(t, nil, func(ctx context.Context, k *engine.Kit) {
		var world []checks.Resource
		testcluster.Eventually(t, func() error {
			var err error
			if world, err = k.World(ctx); err != nil {
				return err
			}
			for _, r := range world {
				m, _ := r["metadata"].(map[string]any)
				if r.Kind() == "Model" && r.Name() == "in-the-world" {
					if r.Spec()["api"] != "openai-chat" || m["uid"] == "" || m["creationTimestamp"] == "" || r["apiVersion"] != "loopstrata.org/v1alpha1" {
						return fmt.Errorf("lacks a default, its uid or its time: %v", r)
					}
					return nil
				}
			}
			return fmt.Errorf("no Model in-the-world in %v", world)
		})
	})
}

// A driver gets a provider only if its settings are right. Its Secret must have all keys and name all hosts. Otherwise the message says
// what's wrong, and never shows a value.
//
// Rule: docs/CONTROLLER.md#where-a-secret-may-be-sent
// Rule: SECURITY.md#what-counts
func TestAProviderIsGivenOnlyIfAllOfItIsRight(t *testing.T) {
	secret := func(name, hosts string, keys ...string) {
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testcluster.Namespace, Annotations: map[string]string{drivers.HostsAnnotation: hosts}},
			StringData: map[string]string{}}
		for _, k := range keys {
			s.StringData[k] = "hunter2"
		}
		create(t, cluster.Admin, s)
	}
	secret("right", "auth.example.net,token.example.net", "client-id", "client-secret")
	secret("no-key", "auth.example.net,token.example.net", "client-id")
	secret("no-hosts", "", "client-id", "client-secret")
	secret("one-host", "auth.example.net", "client-id", "client-secret")
	secret("other-host", "token.example.net", "client-id", "client-secret")

	set := drivers.Set{"keycloak": answers{[]string{"token.example.net"}}, "openai-compatible": answers{}}
	withKit(t, set, func(ctx context.Context, k *engine.Kit) {
		for _, c := range []struct {
			name, secret, driver string
			config               map[string]any
			reason, says         string
		}{
			{"right", "right", "keycloak", nil, "", ""},
			{"no secret named", "", "keycloak", nil, "CredentialMissing", "needs a credential"},
			{"no secret there", "nowhere", "keycloak", nil, "CredentialMissing", "there's no Secret nowhere"},
			{"a key is missing", "no-key", "keycloak", nil, "CredentialMissing", "client-id + client-secret"},
			{"no host is named", "no-hosts", "keycloak", nil, "HostNotAllowed", "token.example.net"},
			{"the url's only", "one-host", "keycloak", nil, "HostNotAllowed", "token.example.net"},
			{"the driver's only", "other-host", "keycloak", nil, "HostNotAllowed", "auth.example.net"},
			{"a wrong setting", "right", "keycloak", map[string]any{"pasword": "hunter2"}, "ConfigInvalid", "config"},
			{"not in this program", "right", "ragflow", nil, "DriverNotFound", "ragflow"},
			{"needs no secret", "nowhere", "openai-compatible", map[string]any{"auth": "none"}, "", ""},
		} {
			p := platform()
			tried := v1alpha1.Provider{Driver: c.driver, URL: "https://auth.example.net/x", Config: c.config}
			if c.secret != "" {
				tried.Credential = &v1alpha1.Secret{Name: c.secret}
			}
			p.Spec.Providers["tried"] = tried
			got, err := k.Provider(ctx, p, "tried")
			e, _ := errors.AsType[*drivers.Error](err)
			switch {
			case c.reason == "" && (err != nil || got.Name != "tried" || got.URL != tried.URL):
				t.Errorf("%s: %v, %v", c.name, got, err)
			case c.reason != "" && (e == nil || e.Reason != c.reason || !strings.Contains(e.Message, c.says)):
				t.Errorf("%s: %v, not %s with %q", c.name, err, c.reason, c.says)
			case err != nil && (strings.Contains(err.Error(), "hunter2") || got.Name != ""):
				t.Errorf("%s: shows a value, or gives a provider all the same: %v", c.name, err)
			}
		}
		p := platform()
		p.Spec.Providers["login"] = v1alpha1.Provider{Driver: "keycloak", Credential: &v1alpha1.Secret{Name: "right"}}
		if _, err := k.Provider(ctx, p, "login"); err == nil || !strings.Contains(err.Error(), "UrlMissing") {
			t.Errorf("a provider without its url: %v", err)
		}
		if _, err := k.Provider(ctx, platform(), "nobody"); err == nil || !strings.Contains(err.Error(), "NotFound") {
			t.Errorf("a provider that isn't there: %v", err)
		}
	})
}

// --- without an API server ---

// Of several faults in one condition, the first gives the reason, and the message has them all. A later success doesn't hide a fault.
//
// Rule: docs/CONTROLLER.md#status
func TestTheFirstThingThatIsWrongStays(t *testing.T) {
	j := engine.Judged{}
	j.False("A", "First", "one")
	j.False("A", "Second", "two")
	j.True("A")
	if got := j["A"]; got != (status.Judged{Status: "False", Reason: "First", Message: "one; two"}) {
		t.Errorf("%+v", got)
	}
	j.True("B")
	j.False("B", "Wrong", "later")
	if j["B"].Status != "False" {
		t.Error("a condition stays True though something is wrong")
	}
}

// A driver's error gives the condition its reason, and says if a new try helps. An error of another kind counts as no answer, and its
// text isn't shown.
//
// Rule: docs/CONTROLLER.md#status
// Rule: docs/CONTROLLER.md#network-and-logs
func TestADriversAnswerIsJudged(t *testing.T) {
	for _, c := range []struct {
		answer error
		is     string
		reason string
		again  bool
	}{
		{nil, "True", "Reachable", false},
		{drivers.TryAgain("down"), "False", "NoAnswer", true},
		{fmt.Errorf("more: %w", drivers.Refused("the credential")), "False", "Refused", false},
		{drivers.NotOurs("organization acme", "1-2"), "False", "NotOurs", false},
		{errors.New("401: token hunter2 is wrong"), "False", "NoAnswer", true},
	} {
		j := engine.Judged{}
		again := j.Judge("Reachable", c.answer)
		if got := j["Reachable"]; got.Status != c.is || got.Reason != c.reason || (again != nil) != c.again {
			t.Errorf("%v: %+v, %v", c.answer, got, again)
		}
		if strings.Contains(fmt.Sprint(j, again), "hunter2") {
			t.Errorf("shows a provider's answer: %v, %v", j, again)
		}
	}
}

// A driver that hangs or crashes counts as no answer, and doesn't stop the controller. The log names the step, and nothing of what the
// crash said.
//
// Rule: docs/CONTROLLER.md#network-and-logs
// Rule: docs/CONTROLLER.md#to-find-a-fault-in-a-driver
func TestADriverThatHangsOrCrashesGaveNoAnswer(t *testing.T) {
	for what, c := range map[string]struct {
		call func(context.Context) error
		says string // empty for no error
	}{
		"answers":  {func(context.Context) error { return nil }, ""},
		"hangs":    {func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }, "NoAnswer: no answer within 50ms"},
		"crashes":  {func(context.Context) error { panic("hunter2") }, "NoAnswer: the driver crashed"},
		"says why": {func(ctx context.Context) error { <-ctx.Done(); return drivers.Refused("because") }, "Refused: because"},
	} {
		ctx, lines := testlog.Into(t.Context())
		if err := engine.Ask(ctx, 50*time.Millisecond, "try it", c.call); (err == nil) != (c.says == "") || err != nil && err.Error() != c.says {
			t.Errorf("%s: %v, not %q", what, err, c.says)
		}
		// Each step that failed is in the log with its name, and nothing that the crash said.
		text, failed := strings.Join(lines(), "\n"), `"msg":"a driver's step failed","step":"try it"`
		if strings.Contains(text, failed) != (c.says != "") || strings.Contains(text, "hunter2") {
			t.Errorf("%s: the log has %s", what, text)
		}
	}
}

// An object counts as the owner's only if it has that owner's uid. Another mark or none is refused, and the message doesn't show the
// other uid.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAnObjectIsOursOnlyWithItsOwnersMark(t *testing.T) {
	for mark, ours := range map[string]bool{"uid-1": true, "uid-2": false, "": false} {
		o := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{engine.OwnerLabel: mark}}}
		if err := engine.Ours(o, "uid-1", "namespace acme"); (err == nil) != ours || err != nil && strings.Contains(err.Error(), "uid-2") {
			t.Errorf("%q: %v", mark, err)
		}
	}
	// An Org without a uid isn't from an API server, and no object is its own.
	if engine.Ours(&corev1.Namespace{}, "", "namespace acme") == nil {
		t.Error("no mark, for no owner")
	}
}
