package view

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/yaml"
	clientscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/follow"
	"loopstrata.org/controller/status"
)

var (
	admin client.Client // may do everything. The admission policies aren't here: the controller's tests have them
	proxy *rest.Config  // agent-proxy's own account and rights
)

// Without KUBEBUILDER_ASSETS, the tests that need an API server are skipped, but not in CI.
func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CI") != "" {
			fmt.Println("KUBEBUILDER_ASSETS isn't set")
			os.Exit(1)
		}
		os.Exit(m.Run())
	}
	ctrl.SetLogger(logr.Discard())
	env := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join(root, "crds")}, ErrorIfCRDPathMissing: true}
	code := 1
	if config, err := env.Start(); err != nil {
		fmt.Println("the API server doesn't start:", err)
	} else if err := prepare(config); err != nil {
		fmt.Println("the API server can't be prepared:", err)
	} else {
		code = m.Run()
	}
	if err := env.Stop(); err != nil {
		fmt.Println("the API server doesn't stop:", err)
		code = 1
	}
	os.Exit(code)
}

func prepare(config *rest.Config) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := v1alpha1.AddToScheme(clientscheme.Scheme); err != nil {
		return err
	}
	config = rest.CopyConfig(config)
	config.QPS = -1
	var err error
	if admin, err = client.New(config, client.Options{Scheme: clientscheme.Scheme}); err != nil {
		return err
	}
	if err := admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: controllers}}); err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(root, "policies", "agent-proxy-rights.yaml"))
	if err != nil {
		return err
	}
	defer f.Close()
	for d := yaml.NewYAMLOrJSONDecoder(f, 4096); ; {
		u := &unstructured.Unstructured{}
		if err := d.Decode(&u.Object); err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		if err := admin.Create(ctx, u); err != nil {
			return err
		}
	}
	token := &authenticationv1.TokenRequest{}
	if err := admin.SubResource("token").Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "agent-proxy", Namespace: "loopstrata-proxy"}}, token); err != nil {
		return err
	}
	proxy = &rest.Config{Host: config.Host, BearerToken: token.Status.Token, TLSClientConfig: rest.TLSClientConfig{CAData: config.CAData}}
	return nil
}

// wire is a view's connection to the API server. A test delays, silences or cuts it.
type wire struct {
	next http.RoundTripper

	mu    sync.Mutex
	lists map[string]chan struct{} // the answers to lists of a resource wait here, after the API server gave them
	held  int                      // how many of them have waited, or wait
	watch chan struct{}            // what watches bring waits here
	down  map[string]bool          // requests for a resource fail. "" is for all
	slow  time.Duration            // what each list takes
	asked []string                 // each list, as its resource and what was asked for
	seen  bytes.Buffer             // all that the API server sent
}

func (w *wire) set(f func()) { w.mu.Lock(); defer w.mu.Unlock(); f() }

func (w *wire) RoundTrip(r *http.Request) (*http.Response, error) {
	resource, watching := path.Base(r.URL.Path), r.URL.Query().Get("watch") != ""
	w.mu.Lock()
	down, gate, slow := w.down[""] || w.down[resource] && !watching, w.lists[resource], w.slow
	if !watching {
		w.asked = append(w.asked, resource+" "+r.Header.Get("Accept"))
	}
	w.mu.Unlock()
	if down {
		return nil, errors.New("the connection is cut")
	}
	a, err := w.next.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if watching {
		a.Body = &events{ReadCloser: a.Body, w: w, ctx: r.Context()}
		return a, nil
	}
	b, err := io.ReadAll(a.Body)
	a.Body.Close()
	if err != nil {
		return nil, err
	}
	w.set(func() {
		w.seen.Write(b)
		if gate != nil {
			w.held++
		}
	})
	a.Body = io.NopCloser(bytes.NewReader(b))
	if err := wait(r.Context(), gate); err != nil {
		return nil, err
	}
	select {
	case <-time.After(slow):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	return a, nil
}

func wait(ctx context.Context, gate chan struct{}) error {
	if gate == nil {
		return nil
	}
	select {
	case <-gate:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type events struct {
	io.ReadCloser
	w   *wire
	ctx context.Context
}

func (e *events) Read(p []byte) (int, error) {
	n, err := e.ReadCloser.Read(p)
	e.w.mu.Lock()
	e.w.seen.Write(p[:n])
	gate := e.w.watch
	e.w.mu.Unlock()
	if stopped := wait(e.ctx, gate); stopped != nil {
		return 0, stopped
	}
	return n, err
}

// started is a view that runs until the test ends, and its connection. It has had its first round.
func started(t *testing.T, with follow.Times) (*View, *wire) {
	t.Helper()
	if proxy == nil {
		t.Skip("KUBEBUILDER_ASSETS isn't set")
	}
	w := &wire{lists: map[string]chan struct{}{}, down: map[string]bool{}}
	config := rest.CopyConfig(proxy)
	config.Wrap(func(next http.RoundTripper) http.RoundTripper { w.next = next; return w })
	v, err := New(config, controllers, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	v.Times = with
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { v.Run(ctx); close(ended) }()
	t.Cleanup(func() { cancel(); <-ended })
	eventually(t, func() error { return v.Look(func(Now) error { return nil }) })
	return v, w
}

func eventually(t *testing.T, ok func() error) {
	t.Helper()
	var last error
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if last = ok(); last == nil {
			return
		}
	}
	t.Fatal(last)
}

// never fails if it's so at any time in the next 300 ms.
func never(t *testing.T, what string, so func() bool) {
	t.Helper()
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if so() {
			t.Fatal(what)
		}
	}
}

func create(t *testing.T, o client.Object) {
	t.Helper()
	if err := admin.Create(t.Context(), o); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, o client.Object) {
	t.Helper()
	if err := admin.Delete(t.Context(), o); err != nil {
		t.Fatal(err)
	}
}

// place is an Org with an Agent and its two records, as the controller leaves them.
type place struct {
	name    string
	org     *v1alpha1.Org
	agent   *v1alpha1.Agent
	records map[string]*corev1.ConfigMap
}

func newPlace(t *testing.T, name string) *place {
	t.Helper()
	p := &place{name: name, org: &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.OrgSpec{Roles: []string{"support"},
		Audit: &v1alpha1.OrgAudit{Record: "calls", Retain: "720h", Readers: []string{"support"}}}}, records: map[string]*corev1.ConfigMap{}}
	create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
	create(t, p.org)
	p.org.Status.Conditions = []status.Condition{{Type: "AuditReady", Status: "True", Reason: "Ready", LastTransitionTime: "2026-12-25T00:00:00Z"}}
	if err := admin.Status().Update(t.Context(), p.org); err != nil {
		t.Fatal(err)
	}
	p.newAgent(t)
	for _, prefix := range []string{signInPrefix, policyPrefix} {
		p.records[prefix] = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: controllers, Name: prefix + name}, Data: map[string]string{recordKey: p.record("one")}}
		create(t, p.records[prefix])
	}
	return p
}

func (p *place) newAgent(t *testing.T) {
	t.Helper()
	p.agent = &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: "helper"},
		Spec: v1alpha1.AgentSpec{Archetype: "service", Image: "registry.example.net/helper@sha256:" + strings.Repeat("a", 64), Port: 8080}}
	create(t, p.agent)
}

// record is good as either of the two. The mark is in a field of each.
func (p *place) record(mark string) string {
	return fmt.Sprintf(`{"format": 1, "orgUid": %q, "issuer": %q, "hash": %q}`, p.org.UID, mark, mark)
}

func (p *place) rewrite(t *testing.T, prefix, mark string) {
	t.Helper()
	p.records[prefix].Data[recordKey] = p.record(mark)
	if err := admin.Update(t.Context(), p.records[prefix]); err != nil {
		t.Fatal(err)
	}
}

func (p *place) hold(name string) *v1alpha1.Hold {
	return &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: name}, Spec: v1alpha1.HoldSpec{Agent: "helper", Reason: "It's wrong.", By: "ada"}}
}

// shows is what a view has of the place, in one line.
func (p *place) shows(v *View) string {
	out := "old"
	v.Look(func(n Now) error {
		var parts []string
		if a := n.Agent(p.name, "helper"); a != nil {
			parts = append(parts, fmt.Sprint("agent ", a.UID == p.agent.UID))
		}
		if s := n.SignIn(p.name); s != nil {
			parts = append(parts, "signin "+s.Issuer)
		}
		if l := n.Policy(p.name); l != nil {
			parts = append(parts, "policy "+l.Hash)
		}
		if r := n.Stopped(p.name, "helper"); r != nil {
			parts = append(parts, r.Answer)
		}
		out = strings.Join(parts, ", ")
		return nil
	})
	return out
}

func (p *place) is(t *testing.T, v *View, want string) {
	t.Helper()
	eventually(t, func() error {
		if got := p.shows(v); got != want {
			return fmt.Errorf("the view has %q, and not %q", got, want)
		}
		return nil
	})
}

const (
	allIsWell = "agent true, signin one, policy one"
	seldom    = 10 * time.Minute // for what must not help in a test
)

var (
	onlyWatch = follow.Times{Every: seldom, AtMost: 10 * time.Second, TooOld: seldom}
	often     = follow.Times{Every: 100 * time.Millisecond, AtMost: 5 * time.Second, TooOld: 20 * time.Second}
)

// changes are made, one after another, and what the view must show after each.
func (p *place) changes(t *testing.T, v *View) {
	t.Helper()
	h := p.hold("h")
	create(t, h)
	p.is(t, v, allIsWell+", Held")
	remove(t, h)
	p.is(t, v, allIsWell)
	p.rewrite(t, policyPrefix, "two")
	p.is(t, v, "agent true, signin one, policy two")
	remove(t, p.records[signInPrefix])
	p.is(t, v, "agent true, policy two")
	remove(t, p.agent)
	p.is(t, v, "policy two, NotReady")
	p.newAgent(t)
	p.is(t, v, "agent true, policy two")
	p.org.Status.Conditions[0].Status = "False"
	if err := admin.Status().Update(t.Context(), p.org); err != nil {
		t.Fatal(err)
	}
	p.is(t, v, "agent true, policy two, NotReady")
	remove(t, p.org)
	p.is(t, v, "agent true, NotReady") // the records are of an Org that's gone
}

func TestTheWatchBringsEachChange(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "by-watch")
	v, _ := started(t, onlyWatch)
	p.is(t, v, allIsWell)
	p.changes(t, v)
}

func TestTheListsShowWhatASilentWatchMisses(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "by-list")
	v, w := started(t, often)
	w.set(func() { w.watch = make(chan struct{}) })
	p.is(t, v, allIsWell)
	p.changes(t, v)
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, asked := range w.asked[4:] { // after the first round
		resource, accept, _ := strings.Cut(asked, " ")
		if (resource == "orgs" || resource == "agents" || resource == "configmaps") && !strings.Contains(accept, "PartialObjectMetadata") {
			t.Errorf("a later list of %s has more than metadata: %s", resource, accept)
		}
	}
}

// A list is read before the changes, and arrives after the watch brought them.
func TestASlowListUndoesNothing(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "slow-list")
	old := p.hold("old")
	create(t, old)
	v, w := started(t, follow.Times{Every: 200 * time.Millisecond, AtMost: 15 * time.Second, TooOld: time.Minute})
	p.is(t, v, allIsWell+", Held")

	gate := make(chan struct{})
	var before int
	w.set(func() {
		before = len(w.asked)
		for _, r := range []string{"orgs", "agents", "holds", "configmaps"} {
			w.lists[r] = gate
		}
	})
	eventually(t, func() error { // each list's answer is there, and waits
		w.mu.Lock()
		defer w.mu.Unlock()
		if n := len(w.asked) - before; n < 4 {
			return fmt.Errorf("%d lists wait", n)
		}
		return nil
	})
	time.Sleep(300 * time.Millisecond) // the API server has answered

	remove(t, old)
	p.is(t, v, allIsWell)
	create(t, p.hold("new"))
	p.is(t, v, allIsWell+", Held")
	remove(t, p.agent)
	p.rewrite(t, policyPrefix, "two")
	remove(t, p.records[signInPrefix])
	const want = "policy two, Held"
	p.is(t, v, want)

	// After this list, none comes: the next would repair what this one breaks.
	w.set(func() {
		w.down = map[string]bool{"orgs": true, "agents": true, "holds": true, "configmaps": true}
	})
	lists := v.applied()
	close(gate)
	eventually(t, func() error {
		for kind, list := range v.applied() {
			if list == lists[kind] {
				return fmt.Errorf("the slow list of %s isn't applied", kind)
			}
		}
		return nil
	})
	never(t, "the slow list undid something", func() bool { return p.shows(v) != want })
	if by := v.heldNow(p.name); by != "new" {
		t.Errorf("the Hold is %q", by)
	}
}

// applied is how many lists of each kind were applied.
func (v *View) applied() map[string]int {
	return map[string]int{"Orgs": v.orgs.Lists(), "Agents": v.agents.Lists(), "Holds": v.holds.Lists(), "records": v.records.Lists()}
}

func (v *View) heldNow(org string) (by string) {
	v.Look(func(n Now) error {
		if h := n.heldBy(org, "helper"); h != nil {
			by = h.Name
		}
		return nil
	})
	return by
}

// The watch is late: its events come after a list that's newer.
func TestALateEventUndoesNothing(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "late-event")
	v, w := started(t, often)
	p.is(t, v, allIsWell)
	time.Sleep(300 * time.Millisecond) // the watches run
	gate := make(chan struct{})
	w.set(func() { w.watch = gate })

	h := p.hold("short")
	create(t, h)
	remove(t, h)
	p.rewrite(t, policyPrefix, "two")
	p.rewrite(t, policyPrefix, "three")
	remove(t, p.agent)
	changed := time.Now()
	const want = "signin one, policy three, NotReady"
	p.is(t, v, want)
	// Each list must be newer than all of these changes. In one round, the list of Holds can be from before the Hold, and the others from after
	// the rest. Then the Hold's events are news, and not late.
	eventually(t, func() error {
		if !v.Began().After(changed) {
			return errors.New("no round of lists began after the changes")
		}
		return nil
	})
	w.set(func() {
		w.down = map[string]bool{"orgs": true, "agents": true, "holds": true, "configmaps": true}
		w.watch = nil
	})
	close(gate)
	never(t, "a late event undid something", func() bool { return p.shows(v) != want })

	// The events did come: a new one does too.
	create(t, p.hold("later"))
	p.is(t, v, "signin one, policy three, Held")
}

// A list of metadata names an Agent that changed. Before the view reads it, it's deleted.
func TestAnObjectThatIsGoneWhenItIsRead(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "gone-when-read")
	v, w := started(t, often)
	p.is(t, v, allIsWell)
	w.set(func() { w.watch = make(chan struct{}) }) // it brings nothing in this test
	time.Sleep(300 * time.Millisecond)
	// Two lists wait, one after the other. The first is from before the change. So the second is the first one that has it.
	before, gate := make(chan struct{}), make(chan struct{})
	waits := func(n int) {
		eventually(t, func() (err error) {
			w.set(func() {
				if w.held < n {
					err = fmt.Errorf("%d lists have waited, and not %d", w.held, n)
				}
			})
			return err
		})
	}
	w.set(func() { w.lists["agents"] = before })
	waits(1)
	p.agent.Labels = map[string]string{"changed": "yes"}
	if err := admin.Update(t.Context(), p.agent); err != nil {
		t.Fatal(err)
	}
	w.set(func() { w.lists["agents"] = gate })
	close(before)
	waits(2)
	remove(t, p.agent)
	began := v.Began()
	w.set(func() { w.down = map[string]bool{"agents": true} }) // no later list can show that it's gone
	close(gate)
	eventually(t, func() error {
		if v.Began().Equal(began) {
			return errors.New("the round isn't complete")
		}
		return nil
	})
	p.is(t, v, "signin one, policy one, NotReady")
}

// The age counts from the beginning of a round, and a round needs each of its lists.
func TestTheAge(t *testing.T) {
	t.Parallel()
	v, w := started(t, follow.Times{Every: 50 * time.Millisecond, AtMost: 5 * time.Second, TooOld: time.Second})
	w.set(func() { w.slow = 500 * time.Millisecond })
	began := v.Began()
	for range 2 { // the first may have begun before
		eventually(t, func() error {
			if v.Began().Equal(began) {
				return errors.New("no round ends")
			}
			return nil
		})
		began = v.Began()
	}
	if age := v.Age(); age < 450*time.Millisecond {
		t.Errorf("after a round of half a second, the age is %s", age)
	}
	w.set(func() { w.slow = 0 })
	for _, resource := range []string{"orgs", "agents", "holds", "configmaps"} {
		w.set(func() { w.down = map[string]bool{resource: true} })
		eventually(t, func() error {
			if !v.Old() {
				return fmt.Errorf("without lists of %s, the view isn't old", resource)
			}
			return nil
		})
		w.set(func() { w.down = nil })
		eventually(t, func() error { return v.Look(func(Now) error { return nil }) })
	}
}

// With the view's own times: cut off, it refuses after 30 seconds at most. When the connection is back, it serves again.
func TestCutOffItRefusesWithin30Seconds(t *testing.T) {
	t.Parallel()
	for what, cut := range map[string]func(*wire){
		"everything fails": func(w *wire) { w.down = map[string]bool{"": true}; w.watch = make(chan struct{}) },
		"the watch is silent, and lists hang": func(w *wire) {
			w.watch = make(chan struct{})
			for _, r := range []string{"orgs", "agents", "holds", "configmaps"} {
				w.lists[r] = make(chan struct{})
			}
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			v, w := started(t, follow.Usual)
			w.set(func() { cut(w) })
			at := time.Now()
			for !v.Old() {
				if time.Since(at) > 31*time.Second {
					t.Fatalf("after %s, the view isn't old", time.Since(at))
				}
				time.Sleep(20 * time.Millisecond)
			}
			if err := v.Look(func(Now) error { return nil }); err != ErrOld {
				t.Errorf("the answer is %v", err)
			}
			t.Logf("it refused after %s", time.Since(at))
			w.set(func() { w.down, w.watch, w.lists = nil, nil, map[string]chan struct{}{} })
			eventually(t, func() error { return v.Look(func(Now) error { return nil }) })
		})
	}
}

// The copies of OpenAPI documents are large, and nothing brings them to the proxy.
func TestNoDocumentIsRead(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "documents")
	copyOf := func(name string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: controllers, Name: name, Labels: map[string]string{documentLabel: "u"}}, Data: map[string]string{"document": "a-large-document"}}
	}
	create(t, copyOf("openapi-before"))
	v, w := started(t, often)
	p.is(t, v, allIsWell)
	create(t, copyOf("openapi-after"))
	p.rewrite(t, policyPrefix, "two")
	p.is(t, v, "agent true, signin one, policy two")
	time.Sleep(300 * time.Millisecond)
	w.mu.Lock()
	defer w.mu.Unlock()
	if s := w.seen.String(); strings.Contains(s, "a-large-document") || !strings.Contains(s, "policy-documents") {
		t.Error("the API server sent a document, or this test doesn't see what it sends")
	}
}

// The view's tests run with these rights, so none is missing. None is too wide either.
func TestTheProxyMayNotDoMore(t *testing.T) {
	if proxy == nil {
		t.Skip("KUBEBUILDER_ASSETS isn't set")
	}
	c, err := client.New(proxy, client.Options{Scheme: clientscheme.Scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	p := newPlace(t, "rights")
	cm := &corev1.ConfigMap{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: controllers, Name: "policy-rights"}, cm); err != nil {
		t.Fatal(err)
	}
	for what, err := range map[string]error{
		"read Secrets":             c.List(ctx, &corev1.SecretList{}, client.InNamespace(controllers)),
		"read an Org's Secrets":    c.List(ctx, &corev1.SecretList{}, client.InNamespace(p.name)),
		"read an Org's ConfigMaps": c.List(ctx, &corev1.ConfigMapList{}, client.InNamespace(p.name)),
		"read AccessPolicies":      c.List(ctx, &v1alpha1.AccessPolicyList{}),
		"change a record":          c.Update(ctx, cm),
		"make a Hold":              c.Create(ctx, p.hold("mine")),
		"delete an Agent":          c.Delete(ctx, p.agent),
		"write an Agent's status":  c.Status().Update(ctx, p.agent),
	} {
		if !apierrors.IsForbidden(err) {
			t.Errorf("it may %s: %v", what, err)
		}
	}
}

// After StaysOld, nothing is served before a list that began later is applied.
func TestItStaysOldUntilANewRound(t *testing.T) {
	v, w := started(t, follow.Times{Every: 50 * time.Millisecond, AtMost: 10 * time.Second, TooOld: 300 * time.Millisecond})
	if v.StaysOld() {
		t.Error("a fresh view stays old")
	}
	gate := make(chan struct{})
	w.set(func() { w.lists["holds"] = gate })
	eventually(t, func() error {
		if !v.Old() {
			return errors.New("the view isn't old")
		}
		return nil
	})
	never(t, "it stays old, while a round is under way that began earlier", v.StaysOld)
	w.set(func() { w.lists["holds"], w.down[""] = nil, true })
	close(gate)
	eventually(t, func() error {
		if !v.StaysOld() {
			return errors.New("it doesn't stay old, though no round is under way")
		}
		return nil
	})
}
