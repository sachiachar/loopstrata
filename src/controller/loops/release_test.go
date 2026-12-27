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
	say    []string // by replica
	boxes  []string // the sandboxes that each replica sends to. None is a replica that names none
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
				s.Agents[1].Sandboxes = append(s.Agents[1].Sandboxes, proxies.Sandbox{Name: b})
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

func TestARelease(t *testing.T) {
	p := withProxy(t)
	w := started(t, "rel-next", nil)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	v1 := w.serves(t, 1, 1)
	if p.asks() != 0 {
		t.Error("the proxy was asked, and nothing leaves")
	}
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

// A sandbox that works and crashes, again and again.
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

func TestFewerReplicas(t *testing.T) {
	p := withProxy(t)
	w := started(t, "rel-fewer", func(s *v1alpha1.AgentSpec) { s.Replicas = 3 })
	cluster.Start(t, w.drivers(nil), agentLoops...)
	template := w.serves(t, 1, 3)

	// The one that must stay has crashed. Until it answers again, the others serve, and none of them is deleted. No replica of the proxy runs.
	w.ate.set(func() {
		w.ate.boxes["rel-fewer-space/"+template].State = drivers.Crashed
		w.ate.starts = func(string, string) error { return notYet }
	})
	w.change(t, func(s *v1alpha1.AgentSpec) { s.Replicas = 1 })
	others := func(r v1alpha1.AgentStatusRevisions) bool {
		return slices.Equal(r.Current.Sandboxes, []string{template + "-2", template + "-3"}) && len(w.boxes()) == 3
	}
	w.eventually(t, "the other two serve", others)
	time.Sleep(2 * time.Second) // longer than the longest request
	w.eventually(t, "the other two still serve", others)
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
	if p.asks() != 0 {
		t.Error("the proxy was asked, and nothing leaves")
	}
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
			if is := w.box(template).only; !reflect.DeepEqual(order(is), order(want)) {
				return fmt.Errorf("%s: it reaches\n%+v\nand not\n%+v", what, is, want)
			}
			return nil
		})
	}
	with := []drivers.Added{{Header: "X-Key", Prefix: "Key ", Secret: &drivers.SecretKey{Namespace: "rel-reach", Name: "helper-key", Key: "value"}}}
	ofUsual := drivers.Reach{Hosts: []string{"usual.example.net"}, Ports: []int{443}}
	wild := drivers.Reach{Hosts: []string{"*.example.org"}, Ports: []int{8443}}
	// Not reach-more, which it didn't ask for. And the broker's host stays the platform's own.
	reaches("at first", drivers.Reach{Hosts: []string{"a.example.net", "b.example.net"}, Ports: []int{443}, Add: with}, ofUsual, wild)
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
	reaches("with a clash", drivers.Reach{Hosts: []string{"b.example.net"}, Ports: []int{443}, Add: with}, wild)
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

// If Substrate doesn't answer, a sandbox can still reach what was taken away, and the status says so.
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
func TestAReleaseCanBeKilledAnywhere(t *testing.T) {
	killedAnywhere(t, "rkill", 10, func(t *testing.T, w office) { w.change(t, func(s *v1alpha1.AgentSpec) { s.Image = image("b") }) }, func(w office) bool {
		r := w.agent.Status.Revisions
		return *r.Current.Number == 2 && len(r.History) == 1
	})
}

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
	loops.QuickGateways(t, 0)
	run := func(name string, writes int) (killed bool, is string) {
		t.Run(name, func(t *testing.T) {
			gatewayPlatform(t)
			w := newOffice(t, prefix+"-"+name, func(s *v1alpha1.AgentSpec) { s.Replicas = 2 })
			newPolicy(t, w.world, granting(getOnly))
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
