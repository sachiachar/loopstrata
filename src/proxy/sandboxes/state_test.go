package sandboxes

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/proxy/view"
)

// says is what the state has of this Org, as JSON. The view has the other tests' Orgs too.
func (p *place) says() string {
	p.t.Helper()
	s := p.proxy.State()
	s.Age = 0
	s.Holds = slices.DeleteFunc(s.Holds, func(h HoldState) bool { return h.Org != p.name })
	s.Agents = slices.DeleteFunc(s.Agents, func(a AgentState) bool { return a.Org != p.name })
	b, err := json.Marshal(s)
	p.must(err)
	out := string(b)
	for from, to := range map[string]string{p.name: "ORG", string(p.uid): "UID"} {
		out = strings.ReplaceAll(out, `"`+from+`"`, `"`+to+`"`)
	}
	return out
}

func (p *place) names(hold string) bool {
	return slices.ContainsFunc(p.proxy.State().Holds, func(h HoldState) bool { return h.Org == p.name && h.Name == hold })
}

func TestTheState(t *testing.T) {
	p := newPlace(t, calm, "a", "b")
	is := func(want string) {
		t.Helper()
		if got := p.says(); got != want {
			t.Errorf("it says\n%s, and not\n%s", got, want)
		}
	}
	const agent = `"org":"ORG","agent":"helper","uid":"UID"`
	is(`{"age":0,"refusesAll":false,"holds":[],"agents":[{` + agent + `,"template":"v1","sandboxes":[{"name":"a"},{"name":"b"}]}]}`)

	eventually(t, "the sandbox", func() bool { return p.health("a") != nil })
	h := p.health("a")
	failing := func(n int) {
		p.proxy.mu.Lock()
		h.failures, h.since = n, time.Now().Add(-41500*time.Millisecond)
		p.proxy.mu.Unlock()
	}
	failing(2)
	is(`{"age":0,"refusesAll":false,"holds":[],"agents":[{` + agent + `,"template":"v1","sandboxes":[{"name":"a"},{"name":"b"}]}]}`)
	failing(3)
	is(`{"age":0,"refusesAll":false,"holds":[],"agents":[{` + agent + `,"template":"v1","sandboxes":[{"name":"a","failingFor":41},{"name":"b"}]}]}`)

	p.proxy.mu.Lock()
	h.since = time.Now()
	p.proxy.mu.Unlock()
	is(`{"age":0,"refusesAll":false,"holds":[],"agents":[{` + agent + `,"template":"v1","sandboxes":[{"name":"a","failingFor":1},{"name":"b"}]}]}`)

	p.serves("v2", 9090, "c")
	is(`{"age":0,"refusesAll":false,"holds":[],"agents":[{` + agent + `,"template":"v2","sandboxes":[{"name":"c"}]}]}`)
	p.serves("v2", 9090)
	is(`{"age":0,"refusesAll":false,"holds":[],"agents":[{` + agent + `,"sandboxes":[]}]}`)

	p.old.Store(true)
	is(`{"age":0,"refusesAll":true,"holds":[],"agents":[]}`)
	p.listing.Store(true)
	is(`{"age":0,"refusesAll":false,"holds":[],"agents":[]}`)

	// The view gets fresh while it's asked.
	p.old.Store(false)
	p.proxy.staysOld = func() bool { return true }
	is(`{"age":0,"refusesAll":false,"holds":[],"agents":[{` + agent + `,"sandboxes":[]}]}`)
}

func TestFailingSinceTheFirstCheck(t *testing.T) {
	p := newPlace(t, fast, "a")
	const takes = 200 * time.Millisecond // a check, until it fails
	p.set("a", func(b *box) { b.connect = func(net.Conn) { time.Sleep(takes) } })
	began := time.Now()
	eventually(t, "a failure", func() bool { return p.failures("a") >= 1 })
	h := p.health("a")
	first := func() time.Time { p.proxy.mu.Lock(); defer p.proxy.mu.Unlock(); return h.since }
	if time.Since(first()) < takes {
		t.Error("it counts from the end of the check, and not from its beginning")
	}
	eventually(t, "three failures", func() bool { return p.failures("a") >= 3 })
	since := first()
	if since.Before(began.Add(-time.Second)) || since.After(time.Now()) {
		t.Error("the first was", since)
	}
	eventually(t, "more failures", func() bool { return p.failures("a") >= 5 })
	if !first().Equal(since) {
		t.Error("a later failure counts as the first")
	}
	p.set("a", func(b *box) { b.connect = nil })
	eventually(t, "it's well", func() bool { return p.failures("a") == 0 })
	p.set("a", func(b *box) { b.connect = func(net.Conn) {} })
	eventually(t, "it fails again", func() bool { return p.failures("a") >= 1 })
	if !first().After(since) {
		t.Error("the new failures count from the old ones")
	}
}

func TestWhichHoldsItNames(t *testing.T) {
	p := newPlace(t, calm, "a")
	all := true
	for name, spec := range map[string]v1alpha1.HoldSpec{"agent": {Agent: "helper"}, "org": {Org: &all}, "loop": {Loop: "nightly"}, "nobody": {Agent: "nobody"}} {
		spec.Reason, spec.By = "It's wrong.", "ada"
		p.must(admin.Create(t.Context(), &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: name}, Spec: spec}))
	}
	p.sees("the Holds", func(n view.Now) bool {
		seen := 0
		for h := range n.Holds() {
			if h.Namespace == p.name {
				seen++
			}
		}
		return seen == 4
	})
	for name, want := range map[string]bool{"agent": true, "org": true, "loop": false, "nobody": true} {
		if p.names(name) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
	for range 10 { // the view has them in no order
		s := p.says()
		if strings.Index(s, `"agent"`) > strings.Index(s, `"nobody"`) || strings.Index(s, `"nobody"`) > strings.LastIndex(s, `"name":"org"`) {
			t.Fatal("they aren't in the order of their names:", s)
		}
	}
}

// A Hold is named only when nothing that it stops is under way.
func TestAHoldIsNamedLate(t *testing.T) {
	for _, what := range []string{"a health check", "a request at /healthz", "a message that can't be written"} {
		t.Run(what, func(t *testing.T) {
			with := calm
			with.health, with.rest = 10*time.Second, 10*time.Second
			with.look = time.Hour // so nothing ends the request
			p := newPlace(t, with, "a")
			other := newPlace(t, calm, "a")
			gate, asked := make(chan struct{}), make(chan struct{}, 1)
			open := sync.OnceFunc(func() { close(gate) })
			t.Cleanup(open)
			r := p.request()
			waits := func(c net.Conn, _ *http.Request) {
				asked <- struct{}{}
				<-gate
				io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
			}
			switch what {
			case "a health check":
				p.set("a", func(b *box) { b.health = waits })
				ctx, stop := context.WithCancel(t.Context())
				h := &health{asking: true}
				p.proxy.mu.Lock()
				w := &work{target: p.whereIs("a"), check: h, stop: func(error) { stop() }}
				p.proxy.underWay[w] = true
				p.proxy.mu.Unlock()
				p.sending.Go(func() { p.proxy.check(ctx, w) })
			case "a request at /healthz":
				p.set("a", func(b *box) { b.health = waits })
				p.sending.Go(func() { p.sendWith(context.Background(), r) })
			default:
				r.Message = []byte(`"` + strings.Repeat("a", 20<<20) + `"`)
				p.set("a", func(b *box) { b.message = stuck(asked, gate) })
				p.sending.Go(func() { p.sendWith(context.Background(), r) })
			}
			<-asked
			p.hold()
			other.hold()
			if !other.names("stop") {
				t.Error("another Org's Hold waits too")
			}
			for range 20 {
				if p.names("stop") {
					t.Fatal("the Hold is named while something is under way")
				}
				time.Sleep(5 * time.Millisecond)
			}
			p.old.Store(true)
			if p.proxy.State().RefusesAll {
				t.Error("it refuses all while something can still be sent")
			}
			p.old.Store(false)
			open()
			eventually(t, "the Hold is named", func() bool { return p.names("stop") })
		})
	}
}

// Until the reply is there or the request is ended, a sent message counts. Another agent's Hold doesn't wait for it.
func TestAHoldWaitsForASentMessage(t *testing.T) {
	with := calm
	with.rest, with.look = 10*time.Second, time.Hour // so nothing ends the request
	p := newPlace(t, with, "a")
	release := p.waits("a")
	p.sends(t.Context())
	eventually(t, "the message", func() bool { return p.messages("a") == 1 })
	p.must(admin.Create(t.Context(), &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: "nobody"}, Spec: v1alpha1.HoldSpec{Agent: "nobody", Reason: "none", By: "ada"}}))
	eventually(t, "the other agent's Hold", func() bool { return p.names("nobody") })
	p.hold()
	for range 20 {
		if p.names("stop") {
			t.Fatal("the Hold is named while the agent works")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	eventually(t, "the Hold is named", func() bool { return p.names("stop") })
}

// What was sent goes on with an old view, and doesn't count.
func TestRefusesAllWithASentMessage(t *testing.T) {
	p := newPlace(t, calm, "a")
	release := p.waits("a")
	got := p.sends(t.Context())
	eventually(t, "the message", func() bool { return p.messages("a") == 1 })
	p.old.Store(true)
	eventually(t, "it refuses all", func() bool { return p.proxy.State().RefusesAll })
	close(release)
	if r := <-got; r.no != nil {
		t.Error(r.no)
	}
}

// 500 senders, while the view changes all the time. Once a Hold is named, nothing of the Org is under way.
func TestNothingPassesANamedHold(t *testing.T) {
	p := newPlace(t, calm, "a", "b")
	p.proxy.PerSandbox = 1000
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	var all sync.WaitGroup
	defer all.Wait()
	defer stop()
	var answered, changes atomic.Int64
	r := p.request()
	for range 500 {
		all.Go(func() {
			for ctx.Err() == nil {
				if _, err := p.proxy.Send(ctx, r); err == nil {
					answered.Add(1)
				}
				time.Sleep(100 * time.Millisecond)
			}
		})
	}
	busy := newPlace(t, calm)
	for i := range 8 {
		all.Go(func() {
			h := &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: busy.name, Name: fmt.Sprint("busy-", i)}, Spec: v1alpha1.HoldSpec{Agent: "nobody", Reason: "none", By: "ada"}}
			if admin.Create(ctx, h) != nil {
				return
			}
			for n := 0; ctx.Err() == nil; n++ {
				time.Sleep(25 * time.Millisecond) // about 300 changes a second in all
				h.Labels = map[string]string{"n": fmt.Sprint(n)}
				if admin.Update(ctx, h) == nil {
					changes.Add(1)
				}
			}
		})
	}
	began := time.Now()
	underWay := func() bool {
		p.proxy.mu.Lock()
		defer p.proxy.mu.Unlock()
		return p.proxy.any(func(w *work) bool { return w.org == p.name })
	}
	for range 4 {
		before := answered.Load()
		eventually(t, "answers", func() bool { return answered.Load() > before+200 })
		p.hold()
		eventually(t, "the Hold is named", func() bool { return p.names("stop") })
		for end := time.Now().Add(200 * time.Millisecond); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if underWay() {
				t.Fatal("something passes a Hold that was named")
			}
		}
		p.must(admin.Delete(t.Context(), &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: "stop"}}))
		if time.Since(began) > 5*time.Second {
			break // with the race detector, one round takes that long
		}
	}
	t.Logf("%d answers, and %.0f changes a second", answered.Load(), float64(changes.Load())/time.Since(began).Seconds())
}

// stuck reads nothing of a message until the gate opens.
func stuck(asked chan struct{}, gate chan struct{}) func(net.Conn, *bufio.Reader, *http.Request) {
	return func(net.Conn, *bufio.Reader, *http.Request) { asked <- struct{}{}; <-gate }
}

func (p *place) whereIs(name string) (is target) {
	cluster.Look(func(n view.Now) error {
		for _, t := range current(n, p.name, "helper") {
			if t.name == name {
				is = t
			}
		}
		return nil
	})
	return is
}
