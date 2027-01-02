package loops_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/proxies"
	"loopstrata.org/controller/testcluster"
)

// --- what these tests use ---

// boxes is the Org's sandboxes, by name, with their state.
func (w office) boxes() map[string]string {
	w.ate.mu.Lock()
	defer w.ate.mu.Unlock()
	out := map[string]string{}
	for name, b := range w.ate.boxes {
		if in, of, _ := strings.Cut(name, "/"); in == w.org.Name+"-space" {
			out[of] = string(b.State)
		}
	}
	return out
}

func (w office) box(name string) box {
	w.ate.mu.Lock()
	defer w.ate.mu.Unlock()
	if b := w.ate.boxes[w.org.Name+"-space/"+name]; b != nil {
		return *b
	}
	return box{}
}

func (w office) templates() []string {
	w.ate.mu.Lock()
	defer w.ate.mu.Unlock()
	return slices.Sorted(maps.Keys(w.ate.templates))
}

// eventually waits for something about the Agent, which is read each time.
func (w office) eventually(t *testing.T, what string, ok func(v1alpha1.AgentStatusRevisions) bool) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.agent), w.agent); err != nil {
			return err
		}
		var revs v1alpha1.AgentStatusRevisions
		if r := w.agent.Status.Revisions; r != nil {
			revs = *r
		}
		if !ok(revs) {
			b, _ := json.Marshal(w.agent.Status)
			return fmt.Errorf("not yet: %s. The status is %s, and the sandboxes are %v", what, b, w.boxes())
		}
		return nil
	})
}

// serves waits until a version serves, and gives its template.
func (w office) serves(t *testing.T, number int64, sandboxes int) string {
	t.Helper()
	w.eventually(t, fmt.Sprintf("version %d serves with %d sandboxes", number, sandboxes), func(r v1alpha1.AgentStatusRevisions) bool {
		return r.Current != nil && *r.Current.Number == number && len(r.Current.Sandboxes) == sandboxes && conditionOf(w.agent, "RevisionReady").Status == "True"
	})
	return w.agent.Status.Revisions.Current.Template
}

func (w office) change(t *testing.T, change func(*v1alpha1.AgentSpec)) {
	t.Helper()
	edit(t, w.agent, func(a *v1alpha1.Agent) { change(&a.Spec) })
}

func image(letter string) string {
	return "registry.example.net/agent@sha256:" + strings.Repeat(letter, 64)
}

// proxy stands in for agent-proxy's replicas. Each says the template that it's given, for every agent.
type proxy struct {
	mu     sync.Mutex
	say    []string           // by replica
	boxes  []string           // the sandboxes that each replica sends to. None is a replica that names none
	fails  map[string][]int64 // for a sandbox, since how many seconds each replica gets no answer from it
	refuse bool
	err    error
	asked  int
	uid    types.UID
}

func (p *proxy) Ask(context.Context) ([]proxies.State, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked++
	var out []proxies.State
	for n, t := range p.say {
		s := proxies.State{Replica: fmt.Sprint("replica-", n), RefusesAll: p.refuse}
		if !p.refuse {
			s.Agents = append(s.Agents, proxies.Agent{UID: "another", Template: "other"}, proxies.Agent{UID: p.uid, Template: t})
			for _, b := range p.boxes {
				one := proxies.Sandbox{Name: b}
				if p.fails[b] != nil {
					one.FailingFor = p.fails[b][n]
				}
				s.Agents[1].Sandboxes = append(s.Agents[1].Sandboxes, one)
			}
		}
		out = append(out, s)
	}
	return out, p.err
}

func (p *proxy) set(change func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = 0
	change()
}

func (p *proxy) asks() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.asked
}

func withProxy(t *testing.T) *proxy {
	t.Helper()
	p := &proxy{}
	cluster.Proxies = p
	t.Cleanup(func() { cluster.Proxies = nil })
	return p
}

// started is an office with its policy, and a controller that runs.
func started(t *testing.T, name string, change func(*v1alpha1.AgentSpec)) office {
	t.Helper()
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, name, change)
	newPolicy(t, w.world, granting(getOnly))
	return w
}

// --- the tests ---

// An Agent gets as many sandboxes as it asks for, from a template with its image, settings and limits. They reach only the broker.
// Nothing is written while nothing changes, and one more replica is no new version.
//
// Rule: docs/CONTROLLER.md#releasing
func TestAnAgentIsStarted(t *testing.T) {
	w := started(t, "rel-new", func(s *v1alpha1.AgentSpec) {
		s.Replicas, s.Port, s.Settings = 2, 9000, map[string]any{"tone": "kind"}
		s.Resources = &v1alpha1.AgentResources{CPU: "500m", Memory: "256Mi"}
	})
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 2)
	w.says(t, "Ready", "True", "Ready", "")
	c := w.agent.Status.Revisions.Current
	if !strings.HasPrefix(template, "helper--v1-") || !slices.Equal(c.Sandboxes, []string{template, template + "-2"}) || c.Port != 9000 || c.Image != image("a") || c.Since == "" || c.Returned != nil {
		t.Errorf("it serves %+v", c)
	}
	if w.agent.Status.Endpoint != "https://agents.example.net/rel-new/helper" || w.agent.Status.Revisions.Candidate != nil || len(w.agent.Status.Revisions.History) != 0 {
		t.Errorf("the status is %+v", w.agent.Status)
	}
	w.ate.mu.Lock()
	is := w.ate.templates["rel-new-space/"+template]
	w.ate.mu.Unlock()
	if want := (drivers.Template{Name: template, Image: image("a"), Port: 9000, Ready: "/readyz", CPU: 500, Memory: 256 << 20, Within: 90 * time.Second, Env: map[string]string{
		"AGENT_SETTINGS": `{"tone":"kind"}`, "MODEL_URL": "https://broker.example.net/model", "MCP_URL": "https://broker.example.net/mcp",
		"LOOPSTRATA_REVISION": c.Hash, "OTEL_SERVICE_NAME": "helper", "OTEL_INSTRUMENTATION_GENAI_CAPTURE_CONTENT": "NO_CONTENT"}}); !reflect.DeepEqual(is, want) {
		t.Errorf("the template is\n%+v\nand not\n%+v", is, want)
	}
	for _, name := range c.Sandboxes {
		if b := w.box(name); b.runs != 1 || !reflect.DeepEqual(b.only, []drivers.Reach{broker}) {
			t.Errorf("%s was started %d times, and reaches %+v", name, b.runs, b.only)
		}
	}
	version, writes := w.agent.ResourceVersion, w.ate.written()
	time.Sleep(1500 * time.Millisecond)
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.agent), w.agent); err != nil || w.agent.ResourceVersion != version || w.ate.written() != writes {
		t.Errorf("it wrote something while nothing changed: %v", err)
	}
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Replicas = 3 }) // no new version
	if w.serves(t, 1, 3) != template {
		t.Error("another template for one more replica")
	}
}

// broker is what each sandbox may reach.
var broker = drivers.Reach{Hosts: []string{"broker.example.net"}, Add: []drivers.Added{{Header: "Authorization", Prefix: "Bearer ", Proof: "loopstrata-broker"}}}

// The old version serves until the new one answers. Its sandbox goes only when no replica of the proxy can send there, and the longest
// request is over. A return to an old version keeps its number and its template.
//
// Rule: docs/CONTROLLER.md#releasing
func TestARelease(t *testing.T) {
	p := withProxy(t)
	w := started(t, "rel-next", nil)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	v1 := w.serves(t, 1, 1)
	p.set(func() { p.uid, p.say = w.agent.UID, []string{v1, v1} })

	// While the new one starts, the old one serves.
	w.ate.set(func() { w.ate.starts = func(string, string) error { return notYet } })
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("b") })
	w.says(t, "RevisionReady", "Unknown", "Waiting", "version 2 starts")
	if r := w.agent.Status.Revisions; *r.Current.Number != 1 || len(r.Current.Sandboxes) != 1 || w.agent.Status.Endpoint == "" {
		t.Errorf("version 1 doesn't serve: %+v", r.Current)
	}
	w.ate.set(func() { w.ate.starts = nil })
	v2 := w.serves(t, 2, 1)

	// The old sandbox stays until each replica of the proxy sends elsewhere, and then for the longest request.
	stays := func(words string) {
		t.Helper()
		w.says(t, "RevisionReady", "True", "RevisionReady", words)
		time.Sleep(1500 * time.Millisecond) // longer than the longest request
		if _, there := w.boxes()[v1]; !there {
			t.Fatalf("the old sandbox is gone, and %q", words)
		}
	}
	stays("replica-0 of agent-proxy can still send")
	p.set(func() { p.say = []string{v2, v1} })
	stays("replica-1 of agent-proxy can still send")
	p.set(func() { p.say = []string{v2, v2}; p.err = errors.New("replica-1: no answer") })
	stays("replica-1: no answer")
	p.set(func() { p.err, p.refuse = nil, true }) // it has an old view: requests can be under way
	stays("can still send")
	p.set(func() { p.refuse = false })
	agreed := time.Now()
	w.says(t, "RevisionReady", "True", "RevisionReady", "requests that began before")
	w.eventually(t, "the old sandbox is gone", func(v1alpha1.AgentStatusRevisions) bool {
		return maps.Equal(w.boxes(), map[string]string{v2: "Running"})
	})
	if d := time.Since(agreed); d < 900*time.Millisecond {
		t.Errorf("it waited only %s, and a request may take a second", d)
	}
	h := w.agent.Status.Revisions.History
	if len(h) != 1 || *h[0].Number != 1 || h[0].Template != v1 || h[0].Gate != "Passed" || h[0].Since == "" || h[0].Until == "" || h[0].Ready == nil || !*h[0].Ready {
		t.Errorf("the history is %+v", h)
	}
	if got := w.templates(); len(got) != 2 {
		t.Errorf("the templates are %v", got) // the old one can return at once
	}

	// Back to the first: its number and its template.
	p.set(func() { p.say = []string{v1, v1} })
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("a") })
	if again := w.serves(t, 1, 1); again != v1 {
		t.Errorf("version 1 came back as %s", again)
	}
	r := w.agent.Status.Revisions
	if r.Current.Returned == nil || !*r.Current.Returned || len(r.History) != 1 || *r.History[0].Number != 2 {
		t.Errorf("after the return, the revisions are %+v", r)
	}
	w.eventually(t, "version 2's sandbox is gone", func(v1alpha1.AgentStatusRevisions) bool {
		return maps.Equal(w.boxes(), map[string]string{v1: "Running"})
	})

	// A third: only the newest one that served keeps its template.
	p.set(func() { p.say = nil }) // no replica runs, so none can send anything
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("c") })
	v3 := w.serves(t, 3, 1)
	w.eventually(t, "only two templates are left", func(v1alpha1.AgentStatusRevisions) bool {
		return slices.Equal(w.templates(), []string{"rel-next-space/" + v1, "rel-next-space/" + v3})
	})
}

// The switch waits for all of the new version's sandboxes. One alone would get the requests of two.
//
// Rule: docs/CONTROLLER.md#releasing
func TestAReleaseWaitsForAllItsSandboxes(t *testing.T) {
	w := started(t, "rel-all", func(s *v1alpha1.AgentSpec) { s.Replicas = 2 })
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.serves(t, 1, 2)
	w.ate.set(func() {
		w.ate.starts = func(_, name string) error {
			if strings.HasPrefix(name, "helper--v2-") && strings.HasSuffix(name, "-2") {
				return notYet
			}
			return nil
		}
	})
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("b") })
	first := func(r v1alpha1.AgentStatusRevisions) bool {
		return r.Candidate != nil && r.Candidate.Gate == "Passed" && len(r.Candidate.Sandboxes) == 1 && *r.Current.Number == 1 && len(r.Current.Sandboxes) == 2
	}
	w.eventually(t, "the first one answers, and version 1 serves", first)
	time.Sleep(time.Second)
	w.eventually(t, "version 1 still serves", first)
	w.ate.set(func() { w.ate.starts = nil })
	w.serves(t, 2, 2)
}

// What the loop does follows from the status on the API server, and not from the copy in memory, which can be old.
func TestAnOldCopyOfTheStatus(t *testing.T) {
	w := started(t, "rel-old", nil)
	old := slices.Clone(agentLoops)
	at := slices.IndexFunc(old, func(l engine.Loop) bool {
		return reflect.ValueOf(l).Pointer() == reflect.ValueOf(loops.Agent).Pointer()
	})
	if at < 0 {
		t.Fatal("agentLoops has no loop for Agents")
	}
	old[at] = loops.AgentWithoutStatus
	cluster.Start(t, w.drivers(nil), old...)
	template := w.serves(t, 1, 1)
	time.Sleep(time.Second)
	if w.serves(t, 1, 1) != template || w.box(template).runs != 1 || len(w.agent.Status.Revisions.History) != 0 {
		t.Errorf("the revisions are %+v", w.agent.Status.Revisions)
	}
}

// Substrate starts a sandbox apart from the calls, so its start can fail later. The status then says why, or that it ended before it
// answered. Each try waits longer, the old version goes on, and the new one starts once the cause is gone.
//
// Rule: docs/CONTROLLER.md#releasing
func TestAReleaseWhoseStartFailsApart(t *testing.T) {
	for name, c := range map[string]struct {
		forgets bool
		says    string
	}{
		"rel-apart":   {false, "its image is the usual cause"},
		"rel-forgets": {true, "ended before it was seen to answer"},
	} {
		t.Run(name, func(t *testing.T) {
			withProxy(t)
			w := started(t, name, nil)
			cluster.Start(t, w.drivers(nil), agentLoops...)
			v1 := w.serves(t, 1, 1)
			tries := 0
			w.ate.set(func() {
				w.ate.apart, w.ate.forgets = true, c.forgets
				w.ate.starts = func(string, string) error {
					tries++
					return &drivers.Error{Reason: "StartFailed", Message: "its image is the usual cause"}
				}
			})
			w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("b") })
			w.says(t, "RevisionReady", "False", "StartFailed", c.says)

			// It waits longer after each try, and the status doesn't go to and fro.
			version := w.agent.ResourceVersion
			time.Sleep(2500 * time.Millisecond)
			w.ate.set(func() {
				if tries < 2 || tries > 5 { // at 0, 0.3, 0.9, 2.1 and 4.5 seconds, and a little later. Without the delay, about every 0.2 seconds
					t.Errorf("%d tries", tries)
				}
			})
			if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.agent), w.agent); err != nil || w.agent.ResourceVersion != version {
				t.Errorf("the status changed: %+v, %v", w.agent.Status, err)
			}
			if r := w.agent.Status.Revisions; *r.Current.Number != 1 || !slices.Equal(r.Current.Sandboxes, []string{v1}) || w.box(v1).runs != 1 {
				t.Errorf("version 1 doesn't serve as before: %+v", r)
			}

			// The cause goes, and the same version starts.
			w.ate.set(func() { w.ate.starts = nil })
			w.serves(t, 2, 1)
		})
	}
}

// If a new version doesn't start, the old one goes on, and the status says why. Another change gives it up, and its number isn't used
// for another version.
//
// Rule: docs/CONTROLLER.md#releasing
func TestAReleaseThatDoesNotStart(t *testing.T) {
	p := withProxy(t)
	w := started(t, "rel-bad", nil)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	v1 := w.serves(t, 1, 1)
	w.ate.set(func() {
		w.ate.starts = func(string, string) error {
			return &drivers.Error{Reason: "StartFailed", Message: "the agent didn't answer in time"}
		}
	})
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image, s.Replicas = image("b"), 1 })
	w.says(t, "RevisionReady", "False", "StartFailed", "didn't answer in time")
	version := w.agent.ResourceVersion
	time.Sleep(time.Second) // it's tried again, and the status doesn't go to and fro
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.agent), w.agent); err != nil || w.agent.ResourceVersion != version {
		t.Errorf("the status changed: %+v, %v", w.agent.Status, err)
	}
	if r := w.agent.Status.Revisions; *r.Current.Number != 1 || !slices.Equal(r.Current.Sandboxes, []string{v1}) || *r.Candidate.Number != 2 || r.Candidate.Gate != "Pending" || len(r.Candidate.Sandboxes) != 0 {
		t.Errorf("the revisions are %+v", r)
	}

	// Another change gives it up. It never served, so nobody asks the proxy, and its number isn't used again.
	p.set(func() { p.err = errors.New("nobody may ask") })
	w.ate.set(func() { w.ate.starts = func(string, string) error { return notYet } })
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("c") })
	w.eventually(t, "version 3 is the candidate, and version 2 is gone", func(r v1alpha1.AgentStatusRevisions) bool {
		return r.Candidate != nil && *r.Candidate.Number == 3 && len(r.History) == 1 && *r.History[0].Number == 2 && r.History[0].Since == "" && r.History[0].Gate == "Pending" &&
			maps.Equal(w.boxes(), map[string]string{v1: "Running", r.Candidate.Template: "Starting"}) && len(w.templates()) == 2
	})
	if p.asks() != 0 {
		t.Error("the proxy was asked")
	}

	// And the change is taken back.
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("a") })
	w.eventually(t, "only version 1 is left", func(r v1alpha1.AgentStatusRevisions) bool {
		return r.Candidate == nil && len(r.History) == 2 && maps.Equal(w.boxes(), map[string]string{v1: "Running"}) && conditionOf(w.agent, "Ready").Status == "True"
	})
	if w.box(v1).runs != 1 {
		t.Error("version 1 was started again")
	}

	// A version that didn't start keeps its number when it comes back, and didn't serve before.
	w.ate.set(func() { w.ate.starts = nil })
	p.set(func() { p.err = nil })
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("b") })
	w.serves(t, 2, 1)
	if w.agent.Status.Revisions.Current.Returned != nil {
		t.Error("it says that it served before")
	}
}

// A sandbox that crashed gets no more requests and is made again under its name, with its limits. So are sandboxes and a template that
// somebody deleted.
//
// Rule: docs/CONTROLLER.md#sandboxes-of-a-service
func TestASandboxThatCrashes(t *testing.T) {
	w := started(t, "rel-crash", func(s *v1alpha1.AgentSpec) { s.Replicas = 2 })
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 2)
	w.ate.set(func() {
		w.ate.boxes["rel-crash-space/"+template].State = drivers.Crashed
		w.ate.starts = func(string, string) error { return notYet }
	})
	w.eventually(t, "it's off the list, and starts again", func(r v1alpha1.AgentStatusRevisions) bool {
		return slices.Equal(r.Current.Sandboxes, []string{template + "-2"}) && w.boxes()[template] == "Starting"
	})
	w.ate.set(func() { w.ate.starts = nil })
	w.serves(t, 1, 2)
	if b := w.box(template); b.runs != 1 || len(b.only) != 1 {
		t.Errorf("it's %+v, and not a new one with its limits", b)
	}

	// Somebody deletes both, and the template. All is made again, under the same names.
	w.ate.set(func() { clear(w.ate.boxes); clear(w.ate.templates) })
	w.eventually(t, "both are back", func(r v1alpha1.AgentStatusRevisions) bool {
		return len(r.Current.Sandboxes) == 2 && len(w.boxes()) == 2 && r.Current.Template == template && len(w.templates()) == 1
	})
}

// An agent can end or hang while Substrate says that its sandbox runs. The sandbox is made again only when every replica of the proxy
// gets no answer from it. If one reaches it, or can't say, it stays.
//
// Rule: docs/AGENT-PROXY.md#health-checks-of-agents
func TestAnAgentThatDoesNotAnswer(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	p := withProxy(t)
	w := newOffice(t, "rel-hangs", func(s *v1alpha1.AgentSpec) { s.Replicas = 2 })
	newPolicy(t, w.world, granting(getOnly))
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 2)
	second := template + "-2"
	const mark = 7 // on the ones that are there now. One that's made again has another number
	w.ate.set(func() {
		w.ate.boxes["rel-hangs-space/"+template].runs, w.ate.boxes["rel-hangs-space/"+second].runs = mark, mark
	})
	stays := func(why string, change func()) {
		t.Helper()
		p.set(change)
		for range 3 { // what the replicas said is kept for some seconds
			forward(10 * time.Second)
			time.Sleep(700 * time.Millisecond)
		}
		if p.asks() == 0 {
			t.Fatal("no replica was asked")
		}
		if b := w.box(template); b.runs != mark {
			t.Fatalf("%s, and it was made again", why)
		}
	}
	stays("one replica reaches it", func() {
		p.uid, p.say, p.boxes, p.fails = w.agent.UID, []string{template, template}, []string{template, second}, map[string][]int64{template: {5, 0}}
	})
	stays("a replica gives no answer", func() { p.fails[template][1], p.err = 5, errors.New("no answer") })
	stays("no view is fresh", func() { p.err, p.refuse = nil, true })
	p.set(func() { p.refuse = false })
	forward(10 * time.Second)
	w.eventually(t, "it's made again, and the other one stays", func(r v1alpha1.AgentStatusRevisions) bool {
		return w.box(template).runs == 1 && w.box(second).runs == mark && len(r.Current.Sandboxes) == 2
	})
	p.set(func() { p.fails = nil })
	w.serves(t, 1, 2)
}

// A sandbox that crashes three times in ten minutes waits before it starts again, and the status says so. The other sandboxes go on.
//
// Rule: docs/CONTROLLER.md#sandboxes-of-a-service
func TestASandboxThatCrashesTooOften(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "rel-loop", func(s *v1alpha1.AgentSpec) { s.Replicas = 2 })
	newPolicy(t, w.world, granting(getOnly))
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 2)
	crash := func() { w.ate.set(func() { w.ate.boxes["rel-loop-space/"+template].State = drivers.Crashed }) }
	for range 2 {
		crash()
		w.eventually(t, "it's made again", func(r v1alpha1.AgentStatusRevisions) bool {
			return w.box(template).State == drivers.Running && len(r.Current.Sandboxes) == 2 && conditionOf(w.agent, "RevisionReady").Status == "True"
		})
		time.Sleep(600 * time.Millisecond) // until the loop has seen it run
	}
	crash()
	w.says(t, "RevisionReady", "False", "Crashing", template+" crashed 3 times in 10 minutes")
	time.Sleep(time.Second)
	w.eventually(t, "it waits, and the other one serves", func(r v1alpha1.AgentStatusRevisions) bool {
		return maps.Equal(w.boxes(), map[string]string{template + "-2": "Running"}) && slices.Equal(r.Current.Sandboxes, []string{template + "-2"}) && w.agent.Status.Endpoint != ""
	})
	forward(5 * time.Minute)
	w.serves(t, 1, 2)
}

// With fewer replicas, those that serve are kept before one that crashed. A sandbox that's too many goes only when the proxy can't send
// there any more.
//
// Rule: docs/CONTROLLER.md#sandboxes-of-a-service
func TestFewerReplicas(t *testing.T) {
	p := withProxy(t)
	w := started(t, "rel-fewer", func(s *v1alpha1.AgentSpec) { s.Replicas = 3 })
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 3)

	// The first one has crashed, and doesn't start. One that serves stays instead. No replica of the proxy runs.
	w.ate.set(func() {
		w.ate.boxes["rel-fewer-space/"+template].State = drivers.Crashed
		w.ate.starts = func(string, string) error { return notYet }
	})
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Replicas = 1 })
	w.eventually(t, "the second one serves, and the others are gone", func(r v1alpha1.AgentStatusRevisions) bool {
		return slices.Equal(r.Current.Sandboxes, []string{template + "-2"}) && maps.Equal(w.boxes(), map[string]string{template + "-2": "Running"})
	})
	w.ate.set(func() { w.ate.starts = nil })
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Replicas = 3 })
	w.serves(t, 1, 3)
	before := w.box(template).runs

	p.set(func() {
		p.uid, p.say, p.boxes = w.agent.UID, []string{template, template}, []string{template, template + "-2", template + "-3"}
	})
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Replicas = 1 })
	w.serves(t, 1, 1)
	if is := w.agent.Status.Revisions.Current.Sandboxes; !slices.Equal(is, []string{template}) {
		t.Errorf("these serve: %v", is)
	}
	w.says(t, "RevisionReady", "True", "RevisionReady", "can still send")
	time.Sleep(1500 * time.Millisecond) // longer than the longest request
	if len(w.boxes()) != 3 {
		t.Fatalf("one is gone, and the proxy can still send there: %v", w.boxes())
	}
	p.set(func() { p.boxes = []string{template, template + "-3"} })
	w.eventually(t, "only the second one is gone", func(v1alpha1.AgentStatusRevisions) bool {
		return maps.Equal(w.boxes(), map[string]string{template: "Running", template + "-3": "Running"})
	})
	p.set(func() { p.boxes = []string{template} })
	w.eventually(t, "the third is gone too", func(v1alpha1.AgentStatusRevisions) bool {
		return maps.Equal(w.boxes(), map[string]string{template: "Running"}) && conditionOf(w.agent, "RevisionReady").Message == ""
	})
	if w.box(template).runs != before || len(w.agent.Status.Revisions.History) != 0 {
		t.Errorf("it was started again, or there's a new version: %+v", w.agent.Status.Revisions)
	}
}

// newBroker gives the next controller another address of the identity broker: the platform's part of each template.
func newBroker(t *testing.T, address string) {
	t.Helper()
	cluster.Broker = address
	t.Cleanup(func() { cluster.Broker = "" })
}

// When the platform's part changes, new sandboxes replace the old ones under the same version number. The old ones serve until all the
// new ones answer, and go when the proxy can't send there.
//
// Rule: docs/CONTROLLER.md#when-the-platforms-part-changes
func TestARoll(t *testing.T) {
	p := withProxy(t)
	w := started(t, "rel-roll", func(s *v1alpha1.AgentSpec) { s.Replicas = 2 })
	var old, since string
	t.Run("before", func(t *testing.T) {
		cluster.Start(t, w.drivers(nil), agentLoops...)
		old = w.serves(t, 1, 2)
		since = w.agent.Status.Revisions.Current.Since
	})
	p.set(func() { p.uid, p.say = w.agent.UID, []string{old} })
	second := func(_, name string) error {
		if !strings.HasPrefix(name, old) && strings.HasSuffix(name, "-2") {
			return notYet
		}
		return nil
	}
	w.ate.set(func() { w.ate.starts = second })
	newBroker(t, "https://other.example.net")
	cluster.Start(t, w.drivers(nil), agentLoops...)

	// The old ones serve until all the new ones answer.
	w.says(t, "RevisionReady", "True", "RevisionReady", "new sandboxes start: 1 of 2 answer")
	time.Sleep(1500 * time.Millisecond)
	w.eventually(t, "both old ones serve", func(r v1alpha1.AgentStatusRevisions) bool {
		return r.Current.Template == old && len(r.Current.Sandboxes) == 2 && r.Candidate == nil && len(w.boxes()) == 4
	})
	w.ate.set(func() { w.ate.starts = nil })
	w.eventually(t, "the new ones serve", func(r v1alpha1.AgentStatusRevisions) bool { return r.Current.Template != old })
	r := w.agent.Status.Revisions
	is := r.Current.Template
	if *r.Current.Number != 1 || !strings.HasPrefix(is, "helper--v1-") || !slices.Equal(r.Current.Sandboxes, []string{is, is + "-2"}) || len(r.History) != 0 || r.Current.Since != since || r.Current.Returned != nil {
		t.Errorf("after the roll, the revisions are %+v", r)
	}
	w.ate.mu.Lock()
	env := w.ate.templates["rel-roll-space/"+is].Env
	w.ate.mu.Unlock()
	if env["MODEL_URL"] != "https://other.example.net/model" || w.box(is).only[0].Hosts[0] != "other.example.net" {
		t.Errorf("the new ones have %v, and reach %v", env, w.box(is).only)
	}
	w.says(t, "RevisionReady", "True", "RevisionReady", "can still send")
	time.Sleep(1500 * time.Millisecond)
	if len(w.boxes()) != 4 {
		t.Fatalf("an old one is gone, and the proxy can still send there: %v", w.boxes())
	}
	p.set(func() { p.say = []string{is} })
	w.eventually(t, "the old ones are gone, with their template", func(v1alpha1.AgentStatusRevisions) bool {
		return maps.Equal(w.boxes(), map[string]string{is: "Running", is + "-2": "Running"}) && slices.Equal(w.templates(), []string{"rel-roll-space/" + is})
	})
}

// If the new sandboxes of a roll don't start, the old ones go on, and the status says `RollFailed`. When the change is taken back, what
// the roll left goes.
//
// Rule: docs/CONTROLLER.md#when-the-platforms-part-changes
func TestARollThatDoesNotStart(t *testing.T) {
	w := started(t, "rel-rollbad", nil)
	var old string
	t.Run("before", func(t *testing.T) {
		cluster.Start(t, w.drivers(nil), agentLoops...)
		old = w.serves(t, 1, 1)
	})
	w.ate.set(func() {
		w.ate.starts = func(_, name string) error {
			if !strings.HasPrefix(name, old) {
				return &drivers.Error{Reason: "StartFailed", Message: "the agent didn't answer in time"}
			}
			return nil
		}
	})
	t.Run("with another address", func(t *testing.T) {
		newBroker(t, "https://other.example.net")
		cluster.Start(t, w.drivers(nil), agentLoops...)
		w.says(t, "RevisionReady", "False", "RollFailed", "didn't answer in time")
		if r := w.agent.Status.Revisions; r.Current.Template != old || !slices.Equal(r.Current.Sandboxes, []string{old}) || w.agent.Status.Endpoint == "" {
			t.Errorf("the old one doesn't serve: %+v", r)
		}
	})
	// The address is set back. What the roll left goes.
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.eventually(t, "only the old one is there", func(r v1alpha1.AgentStatusRevisions) bool {
		return r.Current.Template == old && maps.Equal(w.boxes(), map[string]string{old: "Running"}) && len(w.templates()) == 1 && conditionOf(w.agent, "Ready").Status == "True"
	})
	if w.box(old).runs != 1 {
		t.Error("the old one was started again")
	}
}

// Nothing rolls while a Hold is there, or while the Agent isn't Granted.
//
// Rule: docs/CONTROLLER.md#when-the-platforms-part-changes
func TestARollThatWaits(t *testing.T) {
	w := started(t, "rel-rollwait", nil)
	var old string
	t.Run("before", func(t *testing.T) {
		cluster.Start(t, w.drivers(nil), agentLoops...)
		old = w.serves(t, 1, 1)
	})
	hold := &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Name: "stop", Namespace: "rel-rollwait"}, Spec: v1alpha1.HoldSpec{Agent: "helper", Reason: "a test", By: "system:serviceaccount:argocd:argocd-application-controller"}}
	put(t, cluster.Git, hold)
	newBroker(t, "https://other.example.net")
	cluster.Start(t, w.drivers(nil), agentLoops...)
	stays := func(when string) {
		t.Helper()
		time.Sleep(time.Second)
		if is := w.boxes(); !maps.Equal(is, map[string]string{old: "Running"}) || len(w.templates()) != 1 {
			t.Errorf("%s, the sandboxes are %v", when, is)
		}
	}
	w.says(t, "Ready", "False", "Held", "stop")
	stays("with a Hold")
	w.eventually(t, "nobody says that a roll goes on", func(v1alpha1.AgentStatusRevisions) bool {
		return conditionOf(w.agent, "RevisionReady").Status == "True" && conditionOf(w.agent, "RevisionReady").Message == ""
	})
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Needs.Tools = []string{"orders.issue_refund"} })
	w.says(t, "Granted", "False", "NotGranted", "")
	if err := cluster.Git.Delete(t.Context(), hold); err != nil {
		t.Fatal(err)
	}
	w.eventually(t, "the Hold is gone", func(v1alpha1.AgentStatusRevisions) bool { return len(w.agent.Status.HeldBy) == 0 })
	stays("without the grant")
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Needs.Tools = nil })
	w.eventually(t, "it's rolled", func(r v1alpha1.AgentStatusRevisions) bool { return r.Current.Template != old && len(w.boxes()) == 1 })
}

// A sandbox reaches the broker, the trace store, and the hosts of its profiles. A profile counts only if it's both asked for and
// granted. If two profiles have different credentials for one host, it isn't reached. Each change reaches the sandboxes that run.
//
// Rule: docs/CONTROLLER.md#the-key-of-an-egressprofile
// Rule: docs/CONTROLLER.md#when-a-right-is-taken-away
func TestWhatASandboxMayReach(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	credential := func(name string) *v1alpha1.EgressProfileRuleCredential {
		return &v1alpha1.EgressProfileRuleCredential{Header: "X-Key", Prefix: new("Key "), Secret: v1alpha1.SecretKey{Name: name, Key: "value"}}
	}
	usual, granted, more := newProfile("reach-usual", "usual.example.net"), newProfile("reach-granted", "b.example.net", "a.example.net", "broker.example.net"), newProfile("reach-more", "more.example.net")
	granted.Spec.Rules[0].Credential = credential("{agent}-key")
	granted.Spec.Rules = append(granted.Spec.Rules, v1alpha1.EgressProfileRule{HTTPS: &v1alpha1.Destination{Hosts: []string{"*.example.org"}, Ports: []int64{8443}}})
	for _, p := range []*v1alpha1.EgressProfile{usual, granted, more} {
		put(t, cluster.Git, p)
	}
	w := newOffice(t, "rel-reach", func(s *v1alpha1.AgentSpec) { s.Egress = []string{"reach-usual", "reach-granted"} })
	edit(t, w.org, func(o *v1alpha1.Org) { o.Spec.DefaultEgress = []string{"reach-usual"} })
	orgStatus(t, w.org, w.org.Status.Scopes)
	traces := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "traces", Namespace: "rel-reach", Labels: map[string]string{"loopstrata.org/owner": string(w.org.UID), "loopstrata.org/credential": "true"},
		Annotations: map[string]string{"loopstrata.org/hosts": "traces.example.net", "loopstrata.org/address": "https://traces.example.net/otel"}},
		StringData: map[string]string{loops.KeyFor("Authorization", "traces.example.net"): "x", loops.KeyFor("X-Project", "traces.example.net"): "x", loops.KeyFor("Authorization", "old.example.net"): "x"}}
	put(t, cluster.Status, traces)
	put(t, cluster.Admin, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "loopstrata", Namespace: "rel-reach"}, RoleRef: testcluster.OrgRole,
		Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: "controller", Namespace: testcluster.Namespace}}})
	egressSecret(t, "rel-reach", "helper-key", "a.example.net,b.example.net")
	spec := granting(getOnly)
	grant := spec.Agents["helper"]
	grant.Egress = []string{"reach-granted", "reach-more"}
	spec.Agents["helper"] = grant
	policy := newPolicy(t, w.world, spec)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 1)

	key := func(header string) drivers.Added {
		return drivers.Added{Header: header, Secret: &drivers.SecretKey{Namespace: "rel-reach", Name: "traces", Key: loops.KeyFor(header, "traces.example.net")}}
	}
	reaches := func(what string, rest ...drivers.Reach) {
		t.Helper()
		want := append([]drivers.Reach{broker, {Hosts: []string{"traces.example.net"}, Add: []drivers.Added{key("Authorization"), key("X-Project")}}}, rest...)
		order := func(l []drivers.Reach) []drivers.Reach {
			l = slices.Clone(l)
			slices.SortFunc(l, func(a, b drivers.Reach) int { return strings.Compare(a.Hosts[0], b.Hosts[0]) })
			return l
		}
		testcluster.Eventually(t, func() error {
			if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.agent), w.agent); err != nil {
				return err
			}
			c := w.agent.Status.Revisions.Current
			if len(c.Sandboxes) != 1 || len(c.Replacing) != 0 {
				return fmt.Errorf("%s: not yet: %+v", what, c)
			}
			if is := w.box(c.Sandboxes[0]).only; !reflect.DeepEqual(order(is), order(want)) {
				return fmt.Errorf("%s: it reaches\n%+v\nand not\n%+v", what, is, want)
			}
			return nil
		})
	}
	with := func(host string) drivers.Reach { return keyed("rel-reach", "helper-key", host) }
	ofUsual := drivers.Reach{Hosts: []string{"usual.example.net"}, Ports: []int{443}}
	wild := drivers.Reach{Hosts: []string{"*.example.org"}, Ports: []int{8443}}
	// Not reach-more, which it didn't ask for. And the broker's host stays the platform's own.
	reaches("at first", with("a.example.net"), with("b.example.net"), ofUsual, wild)
	w.ate.mu.Lock()
	env := w.ate.templates["rel-reach-space/"+template].Env
	w.ate.mu.Unlock()
	if env["OTEL_EXPORTER_OTLP_ENDPOINT"] != "https://traces.example.net/otel" || env["OTEL_EXPORTER_OTLP_HEADERS"] != "Authorization=none,X-Project=none" {
		t.Errorf("the variables for traces are %v", env)
	}

	// Two profiles with another credential for one host: nobody can say which one counts.
	edit(t, usual, func(p *v1alpha1.EgressProfile) {
		p.Spec.Rules[0].HTTPS.Hosts = []string{"a.example.net"}
		p.Spec.Rules[0].Credential = credential("another")
	})
	reaches("with a clash", with("b.example.net"), wild)
	edit(t, usual, func(p *v1alpha1.EgressProfile) {
		p.Spec.Rules = []v1alpha1.EgressProfileRule{{HTTPS: &v1alpha1.Destination{Hosts: []string{"usual.example.net"}}}}
	})

	// The grant is taken away, and the sandbox can't be told. The Agent isn't Granted, and that condition says both.
	w.ate.set(func() { w.ate.failAt = w.ate.writes + 1 })
	spec = granting(getOnly)
	changePolicy(t, policy, spec)
	w.says(t, "Granted", "False", "NotGranted", "")
	w.ate.set(func() { w.ate.down = false; w.ate.failAt = 0 })
	reaches("without the grant", ofUsual)
	w.eventually(t, "the version goes on", func(r v1alpha1.AgentStatusRevisions) bool { return r.Current != nil && len(r.Current.Sandboxes) == 1 })
	// While it isn't Granted, a sandbox that's gone is made again, and nothing new is released.
	w.ate.set(func() { clear(w.ate.boxes) })
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("b") })
	reaches("made again", ofUsual)
	time.Sleep(time.Second)
	w.eventually(t, "no candidate", func(r v1alpha1.AgentStatusRevisions) bool { return r.Candidate == nil && *r.Current.Number == 1 })
}

// reaching is an office whose agent may use a profile with two hosts. It gives the profile and the policy.
func reaching(t *testing.T, name string, replicas int64) (office, *v1alpha1.EgressProfile, *v1alpha1.AccessPolicy) {
	t.Helper()
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	profile := newProfile(name, "one.example.net", "two.example.net")
	put(t, cluster.Git, profile)
	w := newOffice(t, name, func(s *v1alpha1.AgentSpec) { s.Replicas, s.Egress = replicas, []string{name} })
	spec := granting(getOnly)
	grant := spec.Agents["helper"]
	grant.Egress = []string{name}
	spec.Agents["helper"] = grant
	return w, profile, newPolicy(t, w.world, spec)
}

func oneHost(t *testing.T, p *v1alpha1.EgressProfile) {
	t.Helper()
	edit(t, p, func(p *v1alpha1.EgressProfile) { p.Spec.Rules[0].HTTPS.Hosts = []string{"one.example.net"} })
}

func reachesTwo(b box) bool {
	return slices.ContainsFunc(b.only, func(r drivers.Reach) bool { return slices.Contains(r.Hosts, "two.example.net") })
}

func mustGo(r v1alpha1.AgentStatusRevisions) (names []string) {
	for _, g := range r.Current.Replacing {
		names = append(names, g.Sandbox)
	}
	return names
}

// A right that's taken away can still be open in a sandbox that runs. So new sandboxes without it take over, and the old ones go when
// the proxy can't send there. A right that's added replaces nothing.
//
// Rule: docs/CONTROLLER.md#connections-that-stay-open
func TestSandboxesAreReplaced(t *testing.T) {
	p := withProxy(t)
	w, profile, policy := reaching(t, "rel-open", 2)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 2)
	old, new := []string{template, template + "-2"}, []string{template + "-3", template + "-4"}
	p.set(func() { p.uid, p.say, p.boxes = w.agent.UID, []string{template}, old })

	// More is no reason to replace anything.
	edit(t, profile, func(p *v1alpha1.EgressProfile) {
		p.Spec.Rules[0].HTTPS.Hosts = append(p.Spec.Rules[0].HTTPS.Hosts, "three.example.net")
	})
	w.eventually(t, "both reach the third host", func(r v1alpha1.AgentStatusRevisions) bool {
		b := w.box(template)
		return len(b.only) == 2 && len(b.only[1].Hosts) == 3 && len(r.Current.Replacing) == 0
	})

	w.ate.set(func() { w.ate.starts = func(string, string) error { return notYet } })
	changePolicy(t, policy, granting(getOnly)) // the grant is gone, and the Agent still asks for the profile
	w.says(t, "Granted", "False", "NotGranted", "can still have a connection")
	w.eventually(t, "both must go, and serve until the new ones answer", func(r v1alpha1.AgentStatusRevisions) bool {
		return slices.Equal(mustGo(r), old) && slices.Equal(r.Current.Sandboxes, old) && r.Current.Replacing[0].Since != "" && !reachesTwo(w.box(template)) &&
			maps.Equal(w.boxes(), map[string]string{old[0]: "Running", old[1]: "Running", new[0]: "Starting", new[1]: "Starting"})
	})
	w.ate.set(func() { w.ate.starts = nil })
	w.eventually(t, "the new ones serve", func(r v1alpha1.AgentStatusRevisions) bool {
		return slices.Equal(r.Current.Sandboxes, new) && slices.Equal(mustGo(r), old)
	})
	if reachesTwo(w.box(new[0])) || w.agent.Status.Revisions.Current.Template != template || len(w.agent.Status.Revisions.History) != 0 {
		t.Errorf("the new ones reach %+v, and the status is %+v", w.box(new[0]).only, w.agent.Status.Revisions)
	}
	time.Sleep(1500 * time.Millisecond) // longer than the longest request
	if len(w.boxes()) != 4 {
		t.Fatalf("an old one is gone, and the proxy can still send there: %v", w.boxes())
	}
	w.ate.set(func() { w.ate.boxes["rel-open-space/"+old[1]].State = drivers.Crashed }) // nothing can be open or under way there
	w.eventually(t, "the one that crashed is gone", func(v1alpha1.AgentStatusRevisions) bool {
		return maps.Equal(w.boxes(), map[string]string{old[0]: "Running", new[0]: "Running", new[1]: "Running"})
	})
	p.set(func() { p.boxes = new })
	w.eventually(t, "the old ones are gone", func(r v1alpha1.AgentStatusRevisions) bool {
		return maps.Equal(w.boxes(), map[string]string{new[0]: "Running", new[1]: "Running"}) && len(r.Current.Replacing) == 0 && !strings.Contains(conditionOf(w.agent, "Granted").Message, "connection")
	})

	// A third sandbox takes the lowest number that's free.
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Egress, s.Replicas = nil, 3 })
	w.serves(t, 1, 3)
	if is := w.agent.Status.Revisions.Current.Sandboxes; !slices.Equal(is, []string{template, new[0], new[1]}) {
		t.Errorf("these serve: %v", is)
	}
}

// After a host is taken away, no sandbox of the Agent starts for some time, also not after a crash. Substrate's gateway could still use
// the old policy for it. RevisionReady says so.
//
// Rule: docs/CONTROLLER.md#the-old-policy-lasts-a-little-longer
func TestNothingStartsWhileThePolicyCanBeOld(t *testing.T) {
	loops.LongestQuiet(t, 3*time.Second)
	w, profile, _ := reaching(t, "rel-quiet", 1)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 1)
	oneHost(t, profile)
	w.says(t, "RevisionReady", "Unknown", "ConnectionsOpen", "no sandbox starts")
	if reachesTwo(w.box(template)) {
		t.Error("it may still reach the second host")
	}
	w.ate.set(func() { w.ate.boxes["rel-quiet-space/"+template].State = drivers.Crashed }) // the gateway can still know its name
	time.Sleep(time.Second)
	if is := w.boxes(); len(is) != 1 && len(is) != 0 {
		t.Errorf("something started: %v", is)
	}
	w.eventually(t, "a new one serves", func(r v1alpha1.AgentStatusRevisions) bool {
		return len(r.Current.Replacing) == 0 && len(r.Current.Sandboxes) == 1 && len(w.boxes()) == 1 && conditionOf(w.agent, "Ready").Status == "True"
	})
}

// A new controller doesn't know when the policy changed. It waits the full time again.
//
// Rule: docs/CONTROLLER.md#the-old-policy-lasts-a-little-longer
func TestItIsQuietAgainAfterARestart(t *testing.T) {
	loops.LongestQuiet(t, 3*time.Second)
	w, profile, _ := reaching(t, "rel-again2", 1)
	t.Run("first", func(t *testing.T) {
		cluster.Start(t, w.drivers(nil), agentLoops...)
		template := w.serves(t, 1, 1)
		oneHost(t, profile)
		w.eventually(t, "it must go, and has the new policy", func(r v1alpha1.AgentStatusRevisions) bool {
			return len(r.Current.Replacing) == 1 && !reachesTwo(w.box(template))
		})
	})
	if len(w.boxes()) != 1 {
		t.Fatalf("the first controller started something: %v", w.boxes())
	}
	began := time.Now()
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.eventually(t, "a new one starts", func(v1alpha1.AgentStatusRevisions) bool { return len(w.boxes()) == 2 })
	if d := time.Since(began); d < 3*time.Second {
		t.Errorf("it started after %s", d)
	}
}

// A new version takes over while sandboxes of the one before must go. They aren't forgotten, though the proxy never answers.
//
// Rule: docs/CONTROLLER.md#connections-that-stay-open
func TestAReleaseKeepsWhatMustGo(t *testing.T) {
	loops.LongestOpen(t, 5*time.Second)
	p := withProxy(t)
	w, profile, _ := reaching(t, "rel-keeps", 1)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 1)
	p.set(func() { p.err = errors.New("replica-0: no answer") })
	w.ate.set(func() {
		w.ate.starts = func(_, name string) error {
			if strings.HasPrefix(name, template) {
				return notYet // nothing of version 1 takes its place
			}
			return nil
		}
	})
	oneHost(t, profile)
	w.eventually(t, "it must go", func(r v1alpha1.AgentStatusRevisions) bool { return slices.Equal(mustGo(r), []string{template}) })
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("b") })
	w.eventually(t, "version 2 serves, and the old one must still go", func(r v1alpha1.AgentStatusRevisions) bool {
		return *r.Current.Number == 2 && slices.Contains(mustGo(r), template)
	})
	w.eventually(t, "it's gone", func(r v1alpha1.AgentStatusRevisions) bool {
		_, there := w.boxes()[template]
		return !there && len(r.Current.Replacing) == 0
	})
}

// If no new sandbox starts in time, the old ones are suspended one after the other, and start again. That ends their connections, and
// one always serves.
//
// Rule: docs/CONTROLLER.md#connections-that-stay-open
func TestSandboxesThatNothingReplaces(t *testing.T) {
	loops.LongestOpen(t, 2*time.Second)
	w, profile, _ := reaching(t, "rel-overdue", 2)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 2)
	old := []string{template, template + "-2"}
	w.ate.set(func() {
		w.ate.starts = func(_, name string) error {
			if !slices.Contains(old, name) {
				return &drivers.Error{Reason: "StartFailed", Message: "the agent didn't answer in time"}
			}
			return nil
		}
	})
	oneHost(t, profile)
	w.eventually(t, "both were suspended, and serve again", func(r v1alpha1.AgentStatusRevisions) bool {
		if len(r.Current.Sandboxes) == 0 {
			t.Error("none serves")
		}
		return slices.Equal(r.Current.Sandboxes, old) && len(r.Current.Replacing) == 0 && w.box(old[0]).stops == 1 && w.box(old[1]).stops == 1 && len(w.boxes()) == 2
	})
	w.says(t, "Ready", "True", "Ready", "")
}

// A sandbox that must go and can't be suspended is deleted.
//
// Rule: docs/CONTROLLER.md#connections-that-stay-open
func TestASandboxThatCannotBeStopped(t *testing.T) {
	loops.LongestOpen(t, 2*time.Second)
	w, profile, _ := reaching(t, "rel-sticks", 1)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 1)
	w.ate.set(func() { w.ate.sticks = true; w.ate.starts = func(string, string) error { return notYet } })
	oneHost(t, profile)
	w.eventually(t, "it's gone", func(r v1alpha1.AgentStatusRevisions) bool {
		_, there := w.boxes()[template]
		return !there && len(r.Current.Sandboxes) == 0
	})
	w.ate.set(func() { w.ate.starts = nil })
	w.eventually(t, "another one serves", func(r v1alpha1.AgentStatusRevisions) bool {
		return len(r.Current.Sandboxes) == 1 && len(r.Current.Replacing) == 0
	})
}

// The new ones serve, and a replica of the proxy never says that it sends there. The old ones don't stay for ever.
//
// Rule: docs/CONTROLLER.md#connections-that-stay-open
func TestTheProxyIsNotAskedForEver(t *testing.T) {
	loops.LongestOpen(t, 3*time.Second)
	p := withProxy(t)
	w, profile, _ := reaching(t, "rel-forever", 1)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 1)
	p.set(func() { p.err = errors.New("replica-0: no answer") })
	oneHost(t, profile)
	w.eventually(t, "the new one serves, and the old one is gone", func(r v1alpha1.AgentStatusRevisions) bool {
		return maps.Equal(w.boxes(), map[string]string{template + "-2": "Running"}) && len(r.Current.Replacing) == 0
	})
	if w.box(template).stops != 0 {
		t.Error("it was suspended")
	}
}

// If a host is taken away while a new version starts, its sandboxes are made again at once. They have no user yet. The release then goes
// on.
//
// Rule: docs/CONTROLLER.md#connections-that-stay-open
func TestACandidateLosesAHost(t *testing.T) {
	w, profile, _ := reaching(t, "rel-cand", 2)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 2)
	w.ate.set(func() {
		w.ate.starts = func(_, name string) error {
			if strings.HasSuffix(name, "-2") && !strings.HasPrefix(name, template) {
				return notYet
			}
			return nil
		}
	})
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("b") })
	w.eventually(t, "one of the new version answers", func(r v1alpha1.AgentStatusRevisions) bool {
		return r.Candidate != nil && len(r.Candidate.Sandboxes) == 1
	})
	first := w.agent.Status.Revisions.Candidate.Template
	w.ate.set(func() { w.ate.boxes["rel-cand-space/"+first].runs = 100 })
	oneHost(t, profile)
	w.eventually(t, "it's made again", func(r v1alpha1.AgentStatusRevisions) bool {
		b := w.box(first)
		return b.runs == 1 && !reachesTwo(b) && r.Candidate != nil && !slices.Contains(mustGo(r), first)
	})
	w.ate.set(func() { w.ate.starts = nil })
	w.eventually(t, "version 2 serves, and all the old ones are gone", func(r v1alpha1.AgentStatusRevisions) bool {
		return *r.Current.Number == 2 && len(r.Current.Sandboxes) == 2 && len(w.boxes()) == 2 && len(r.Current.Replacing) == 0
	})
}

// While a Hold is there, no new sandbox takes the place of one that must go. So each is suspended in the end, and starts again without
// the lost host when the Hold is gone.
//
// Rule: docs/CONTROLLER.md#connections-that-stay-open
// Rule: docs/CONTROLLER.md#holds
func TestAHoldAndOpenConnections(t *testing.T) {
	loops.LongestOpen(t, 2*time.Second)
	w, profile, _ := reaching(t, "rel-holdopen", 2)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 2)
	hold := &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Name: "stop", Namespace: "rel-holdopen"}, Spec: v1alpha1.HoldSpec{Agent: "helper", Reason: "a test", By: "system:serviceaccount:argocd:argocd-application-controller"}}
	put(t, cluster.Git, hold)
	w.says(t, "Ready", "False", "Held", "stop")
	oneHost(t, profile)
	w.eventually(t, "both are suspended", func(r v1alpha1.AgentStatusRevisions) bool {
		return len(r.Current.Sandboxes) == 0 && len(r.Current.Replacing) == 0 && maps.Equal(w.boxes(), map[string]string{template: "Stopped", template + "-2": "Stopped"})
	})
	if err := cluster.Git.Delete(t.Context(), hold); err != nil {
		t.Fatal(err)
	}
	w.serves(t, 1, 2)
	if w.box(template).stops != 1 || reachesTwo(w.box(template)) {
		t.Errorf("it is %+v", w.box(template))
	}
}

// A killed controller forgets no sandbox that can have an old connection.
//
// Rule: docs/CONTROLLER.md#connections-that-stay-open
func TestAReplacementCanBeKilledAnywhere(t *testing.T) {
	profiles := map[string]*v1alpha1.EgressProfile{}
	killedAnywhereIn(t, "openkill", 8, func(t *testing.T, name string) office {
		w, profile, _ := reaching(t, name, 2)
		profiles[name] = profile
		return w
	}, func(t *testing.T, w office) { oneHost(t, profiles[w.org.Name]) }, func(w office) bool {
		r := w.agent.Status.Revisions
		t := r.Current.Template
		return *r.Current.Number == 1 && len(r.Current.Replacing) == 0 && slices.Equal(r.Current.Sandboxes, []string{t + "-3", t + "-4"}) && !reachesTwo(w.box(t+"-3"))
	})
}

// If Substrate doesn't answer, a sandbox can still reach what was taken away, and the status says so.
//
// Rule: docs/CONTROLLER.md#when-a-right-is-taken-away
func TestALimitThatIsNotApplied(t *testing.T) {
	w := started(t, "rel-limit", nil)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 1)
	w.ate.set(func() { w.ate.boxes["rel-limit-space/"+template].only = nil; w.ate.stuck = true })
	w.says(t, "RevisionReady", "False", "EgressNotApplied", template)
	w.ate.set(func() { w.ate.stuck = false })
	w.says(t, "Ready", "True", "Ready", "")
	w.ate.set(func() { w.ate.boxes["rel-limit-space/"+template].only = nil; w.ate.stuck = true })
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Needs.Tools = []string{"orders.issue_refund"} })
	w.says(t, "Granted", "False", "NotGranted", "may still reach what was taken away")
}

// While a Hold is there, no sandbox starts and no version is released, also after a crash. A Hold for another agent changes nothing.
// When it's gone, the new version starts.
//
// Rule: docs/CONTROLLER.md#holds
func TestAHoldStartsNothing(t *testing.T) {
	w := started(t, "rel-hold", nil)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 1)
	hold := &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Name: "stop", Namespace: "rel-hold"}, Spec: v1alpha1.HoldSpec{Agent: "helper", Reason: "a test", By: "system:serviceaccount:argocd:argocd-application-controller"}}
	put(t, cluster.Git, hold)
	other := &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Name: "another", Namespace: "rel-hold"}, Spec: v1alpha1.HoldSpec{Agent: "somebody", Reason: "a test", By: "system:serviceaccount:argocd:argocd-application-controller"}}
	put(t, cluster.Git, other)
	w.says(t, "Ready", "False", "Held", "stop")
	if !slices.Equal(w.agent.Status.HeldBy, []string{"stop"}) {
		t.Errorf("it's held by %v", w.agent.Status.HeldBy)
	}
	w.ate.set(func() { w.ate.boxes["rel-hold-space/"+template].State = drivers.Crashed })
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("b") })
	w.eventually(t, "the crashed one is off the list", func(r v1alpha1.AgentStatusRevisions) bool { return len(r.Current.Sandboxes) == 0 })
	time.Sleep(time.Second)
	if is := w.boxes(); !maps.Equal(is, map[string]string{template: "Crashed"}) {
		t.Errorf("the sandboxes are %v", is)
	}
	w.eventually(t, "no candidate", func(r v1alpha1.AgentStatusRevisions) bool { return r.Candidate == nil && *r.Current.Number == 1 })
	if err := cluster.Git.Delete(t.Context(), hold); err != nil {
		t.Fatal(err)
	}
	w.serves(t, 2, 1)
	w.says(t, "Ready", "True", "Ready", "")
}

// This version can't run an Eval that must pass first. So the new version is refused, and the old one goes on.
func TestAnEvalThatBlocks(t *testing.T) {
	w := started(t, "rel-eval", nil)
	put(t, cluster.Git, &v1alpha1.Eval{ObjectMeta: metav1.ObjectMeta{Name: "golden", Namespace: "rel-eval"}, Spec: v1alpha1.EvalSpec{Description: "a test", Users: []v1alpha1.EvalUser{{Name: "tester", Role: "customer", Credential: v1alpha1.SecretKey{Name: "tester", Key: "password"}}}, Cases: &v1alpha1.EvalCases{ConfigMap: "golden"}}})
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.serves(t, 1, 1)
	w.change(t, func(s *v1alpha1.AgentSpec) {
		s.Image, s.Evals = image("b"), []v1alpha1.AgentEval{{Name: "golden", Blocks: new(true)}}
	})
	w.says(t, "RevisionReady", "False", "NotInThisVersion", "Eval")
	if r := w.agent.Status.Revisions; *r.Current.Number != 1 || r.Candidate != nil || len(w.boxes()) != 1 {
		t.Errorf("the revisions are %+v", r)
	}
}

// An earlier Agent's sandboxes and templates are left alone, and their number isn't used again.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAnAgentMadeAgainStartsItsOwn(t *testing.T) {
	w := started(t, "rel-again", nil)
	old := "helper--v7-abcdef"
	w.ate.set(func() {
		w.ate.templates["rel-again-space/"+old] = drivers.Template{Name: old}
		w.ate.templates["rel-again-space/helper--v8-abcdef"] = drivers.Template{Name: "helper--v8-abcdef"} // its sandboxes are gone
		w.ate.boxes["rel-again-space/"+old] = &box{Sandbox: drivers.Sandbox{Name: old, Template: old, State: drivers.Running}}
		w.ate.boxes["rel-again-space/helper-two--v1-abcdef"] = &box{Sandbox: drivers.Sandbox{Name: "helper-two--v1-abcdef", Template: "helper-two--v1-abcdef", State: drivers.Running}}
	})
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.serves(t, 9, 1)
	time.Sleep(500 * time.Millisecond)
	if is := w.boxes(); len(is) != 3 || w.box(old).only != nil || w.box("helper-two--v1-abcdef").only != nil || len(w.templates()) != 3 {
		t.Errorf("the sandboxes are %v, and the templates %v", is, w.templates())
	}
}

// The controller is killed after each write of a release. The next one ends it, and the end is the same.
//
// Rule: docs/CONTROLLER.md#releasing
func TestAReleaseCanBeKilledAnywhere(t *testing.T) {
	killedAnywhere(t, "rkill", 10, func(t *testing.T, w office) { w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("b") }) }, func(w office) bool {
		r := w.agent.Status.Revisions
		return *r.Current.Number == 2 && len(r.History) == 1
	})
}

// The controller is killed after each write of a roll. The next one ends it, with one template and the same version number.
//
// Rule: docs/CONTROLLER.md#when-the-platforms-part-changes
func TestARollCanBeKilledAnywhere(t *testing.T) {
	killedAnywhere(t, "rollkill", 6, func(t *testing.T, w office) { newBroker(t, "https://other.example.net") }, func(w office) bool {
		r := w.agent.Status.Revisions
		w.ate.mu.Lock()
		defer w.ate.mu.Unlock()
		new := w.ate.templates[w.org.Name+"-space/"+r.Current.Template].Env["MODEL_URL"] == "https://other.example.net/model"
		return new && *r.Current.Number == 1 && len(r.History) == 0 && len(w.ate.templates) == 1
	})
}

// killedAnywhere has an Agent with two sandboxes. It makes the change, and kills the controller after its first write, after its second, and so on.
// `ended` says whether the status is as it must be at the end.
func killedAnywhere(t *testing.T, prefix string, least int, change func(*testing.T, office), ended func(office) bool) {
	killedAnywhereIn(t, prefix, least, func(t *testing.T, name string) office {
		loops.QuickGateways(t, 0)
		gatewayPlatform(t)
		w := newOffice(t, name, func(s *v1alpha1.AgentSpec) { s.Replicas = 2 })
		newPolicy(t, w.world, granting(getOnly))
		return w
	}, change, ended)
}

// killedAnywhereIn is the same with an office of its own.
func killedAnywhereIn(t *testing.T, prefix string, least int, in func(*testing.T, string) office, change func(*testing.T, office), ended func(office) bool) {
	run := func(name string, writes int) (killed bool, is string) {
		t.Run(name, func(t *testing.T) {
			w := in(t, prefix+"-"+name)
			var old string
			t.Run("before", func(t *testing.T) {
				cluster.Start(t, w.drivers(nil), agentLoops...)
				old = w.serves(t, 1, 2)
				w.says(t, "Ready", "True", "Ready", "")
			})
			change(t, w)
			end := func() error {
				if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.agent), w.agent); err != nil {
					return err
				}
				if c := conditionOf(w.agent, "RevisionReady"); !ended(w) || c.Status != "True" || c.Message != "" || len(w.boxes()) != 2 {
					return fmt.Errorf("it isn't at the end: %+v, %+v, %v", w.agent.Status.Revisions, c, w.boxes())
				}
				return nil
			}
			f := newFuse(writes)
			t.Run("first", func(t *testing.T) {
				via(f.through).Start(t, w.drivers(f), agentLoops...)
				testcluster.Eventually(t, func() error {
					if killed = f.isBurnt(); killed {
						return nil
					}
					if err := end(); err != nil {
						return fmt.Errorf("neither killed nor at the end: %w", err)
					}
					f.mu.Lock()
					defer f.mu.Unlock()
					killed = f.isBurnt()
					return nil
				})
			})
			if killed {
				t.Run("next", func(t *testing.T) {
					cluster.Start(t, w.drivers(nil), agentLoops...)
					testcluster.Eventually(t, end)
				})
			}
			r := w.agent.Status.Revisions
			now := r.Current.Template
			r.Current.Since = ""
			for i := range r.History {
				r.History[i].Since, r.History[i].Until = "", ""
			}
			b, err := json.Marshal([]any{r, w.boxes(), w.templates()})
			if err != nil {
				t.Fatal(err)
			}
			is = strings.NewReplacer(old, "<old>", now, "<now>", w.org.Name, "<name>").Replace(string(b))
		})
		return killed, is
	}
	_, want := run("never", 1000)
	n := 1
	for ; n < 40; n++ {
		killed, got := run(fmt.Sprintf("after-%d", n), n)
		if got != want {
			t.Errorf("killed after write %d, the end is\n%s\nand not\n%s", n, got, want)
		}
		if !killed {
			break
		}
	}
	t.Logf("killed after each of %d writes", n-1)
	if n-1 < least {
		t.Errorf("that's fewer than %d, so it left some out", least)
	}
}
