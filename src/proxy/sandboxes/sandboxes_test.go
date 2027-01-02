package sandboxes

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clientscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/status"
	"loopstrata.org/proxy/view"
)

const controllers = "loopstrata-system"

var (
	admin   client.Client
	server  *rest.Config
	cluster *view.View // one for all tests: each has an Org of its own
)

// Without KUBEBUILDER_ASSETS, the tests are skipped, but not in CI.
func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CI") != "" {
			fmt.Println("KUBEBUILDER_ASSETS isn't set")
			os.Exit(1)
		}
		os.Exit(m.Run())
	}
	ctrl.SetLogger(logr.Discard())
	env := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join("..", "..", "..", "crds")}, ErrorIfCRDPathMissing: true}
	code := 1
	ctx, cancel := context.WithCancel(context.Background())
	if config, err := env.Start(); err != nil {
		fmt.Println("the API server doesn't start:", err)
	} else if err := prepare(ctx, config); err != nil {
		fmt.Println("the API server can't be prepared:", err)
	} else {
		code = m.Run()
	}
	cancel()
	if err := env.Stop(); err != nil {
		fmt.Println("the API server doesn't stop:", err)
		code = 1
	}
	os.Exit(code)
}

func prepare(ctx context.Context, config *rest.Config) (err error) {
	if err = v1alpha1.AddToScheme(clientscheme.Scheme); err != nil {
		return err
	}
	config.QPS = -1
	server = config
	if admin, err = client.New(config, client.Options{Scheme: clientscheme.Scheme}); err != nil {
		return err
	}
	if err = admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: controllers}}); err != nil {
		return err
	}
	if cluster, err = view.New(config, controllers, slog.New(slog.DiscardHandler)); err != nil {
		return err
	}
	go cluster.Run(ctx)
	return nil
}

func eventually(t *testing.T, what string, so func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if so() {
			return
		}
	}
	t.Fatal("this never came: ", what)
}

// place is an Org with an Agent that serves, and a proxy that reaches its sandboxes.
type place struct {
	t       *testing.T
	name    string
	org     *v1alpha1.Org
	agent   *v1alpha1.Agent
	uid     types.UID // the agent's, set once: senders read it while serves writes the agent
	policy  *corev1.ConfigMap
	signIn  *corev1.ConfigMap
	router  *router
	proxy   *Sandboxes
	old     atomic.Bool // the view is too old
	listing atomic.Bool // a round of lists is under way
	sending sync.WaitGroup
}

func (p *place) must(err error) {
	p.t.Helper()
	if err != nil {
		p.t.Fatal(err)
	}
}

func (p *place) sees(what string, so func(view.Now) bool) {
	p.t.Helper()
	eventually(p.t, what, func() (is bool) {
		cluster.Look(func(n view.Now) error { is = so(n); return nil })
		return is
	})
}

var places atomic.Int64

// fast is for tests that wait for the health checks.
var fast = times{open: time.Second, health: 300 * time.Millisecond, first: 300 * time.Millisecond, rest: 300 * time.Millisecond,
	every: 60 * time.Millisecond, look: 15 * time.Millisecond, files: 50 * time.Millisecond}

// calm has no regular health checks in a test's time.
var calm = times{open: time.Second, health: time.Second, first: time.Second, rest: time.Second, every: time.Hour, look: 15 * time.Millisecond, files: time.Hour}

func newPlace(t *testing.T, with times, names ...string) *place {
	t.Helper()
	return newPlaceAt(t, with, nil, "", names...)
}

// newPlaceAt uses the router and the atespace that it's given. Without them, it plays the router, and each Org has an atespace of its own.
func newPlaceAt(t *testing.T, with times, at *Settings, atespace string, names ...string) *place {
	t.Helper()
	if admin == nil {
		t.Skip("KUBEBUILDER_ASSETS isn't set")
	}
	name := fmt.Sprint("org-", places.Add(1))
	meta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Namespace: controllers, Name: name} }
	p := &place{t: t, name: name, org: &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.OrgSpec{Roles: []string{"support", "audit"}}}}
	p.must(admin.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}))
	p.must(admin.Create(t.Context(), p.org))
	p.org.Status.Conditions = []status.Condition{{Type: "AuditReady", Status: "True", Reason: "Ready", LastTransitionTime: "2026-12-25T00:00:00Z"}}
	if atespace == "" {
		atespace = name + "-space"
	}
	p.org.Status.Scopes = map[string]string{"sandboxes": atespace}
	p.must(admin.Status().Update(t.Context(), p.org))
	p.agent = &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Namespace: name, Name: "helper"},
		Spec: v1alpha1.AgentSpec{Archetype: "service", Image: "registry.example.net/helper@sha256:" + strings.Repeat("a", 64), Port: 9999}}
	p.must(admin.Create(t.Context(), p.agent))
	p.uid = p.agent.UID
	p.signIn = &corev1.ConfigMap{ObjectMeta: meta("signin-" + name), Data: map[string]string{"record": fmt.Sprintf(`{"format": 1, "orgUid": %q, "issuer": "one"}`, p.org.UID)}}
	p.must(admin.Create(t.Context(), p.signIn))
	p.policy = &corev1.ConfigMap{ObjectMeta: meta("policy-" + name), Data: map[string]string{"record": p.allows("support")}}
	p.must(admin.Create(t.Context(), p.policy))
	p.serves("v1", 8080, names...)
	p.sees("the records", func(n view.Now) bool {
		o := n.Org(name)
		return o != nil && o.Status.Scopes["sandboxes"] == atespace && n.Stopped(name, "helper") == nil && n.SignIn(name) != nil && n.Denied(name, "helper", []string{"support"}) == nil
	})

	if at == nil {
		p.router = newRouter(t)
		at = &p.router.settings
	}
	var err error
	p.proxy, err = New(*at, cluster, slog.New(slog.DiscardHandler))
	p.must(err)
	p.proxy.times = with
	p.proxy.look = func(f func(view.Now) error) error {
		if p.old.Load() {
			return view.ErrOld
		}
		return cluster.Look(f)
	}
	p.proxy.staysOld = func() bool { return p.old.Load() && !p.listing.Load() }
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { p.proxy.Run(ctx); close(ended) }()
	t.Cleanup(func() { cancel(); <-ended; p.sending.Wait() })
	return p
}

func (p *place) allows(role string) string {
	return fmt.Sprintf(`{"format": 1, "orgUid": %q, "hash": "one", "agents": {"helper": %q}, "spec": {"agents": {"helper": {"roles": [%q]}}}}`, p.org.UID, p.uid, role)
}

// serves writes what the controller will: which sandboxes of which revision serve.
func (p *place) serves(template string, port int64, names ...string) {
	p.t.Helper()
	one := int64(1)
	p.agent.Status.Revisions = &v1alpha1.AgentStatusRevisions{Current: &v1alpha1.AgentStatusRevisionsCurrent{Number: &one, Template: template, Port: port, Sandboxes: names}}
	p.must(admin.Status().Update(p.t.Context(), p.agent))
	p.sees("the sandboxes", func(n view.Now) bool {
		a := n.Agent(p.name, "helper")
		return a != nil && a.ResourceVersion == p.agent.ResourceVersion
	})
}

func (p *place) hold() {
	p.t.Helper()
	p.must(admin.Create(context.Background(), &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: "stop"}, Spec: v1alpha1.HoldSpec{Agent: "helper", Reason: "It's wrong.", By: "ada"}}))
	p.sees("the Hold", func(n view.Now) bool { return n.Stopped(p.name, "helper") != nil })
}

func (p *place) box(name string) *box { return p.router.box(p.name + "-space/" + name) }

func (p *place) set(name string, f func(*box)) {
	b := p.box(name)
	p.router.set(func() { f(b) })
}

func (p *place) messages(name string) int { return p.router.messages(p.name + "-space/" + name) }
func (p *place) checks(name string) int   { return p.router.checks(p.name + "-space/" + name) }

const text = `{"message":{}}`

func (p *place) request() Request {
	r := Request{Org: p.name, Agent: "helper", UID: p.uid, Roles: []string{"support"}, Message: []byte(text), Context: "c1",
		Headers: func(atespace, sandbox string) (http.Header, error) {
			return http.Header{"Loopstrata-Request": {"for " + atespace + "/" + sandbox}}, nil
		}}
	cluster.Look(func(n view.Now) error { r.SignIn = n.SignIn(p.name); return nil })
	return r
}

func (p *place) send() (string, *Refused) { return p.sendWith(p.t.Context(), p.request()) }

func (p *place) sendWith(ctx context.Context, r Request) (string, *Refused) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	reply, err := p.proxy.Send(ctx, r)
	var no *Refused
	if err != nil && !errors.As(err, &no) {
		p.t.Errorf("the error is a %T: %v", err, err)
	}
	if err != nil && reply != nil {
		p.t.Error("there's a reply and an error")
	}
	return string(reply), no
}

type result struct {
	reply string
	no    *Refused
}

// sends sends in the background.
func (p *place) sends(ctx context.Context) chan result {
	out, r := make(chan result, 1), p.request()
	p.sending.Go(func() { reply, no := p.sendWith(ctx, r); out <- result{reply, no} })
	return out
}

func (p *place) refused(no *Refused, answer, why string) {
	p.t.Helper()
	if no == nil {
		p.t.Fatalf("it was answered, and not refused with %s", answer)
	}
	if no.Answer != answer || no.Why != why {
		p.t.Fatalf("got %s (%s), want %s (%s)", no.Answer, no.Why, answer, why)
	}
}

func (p *place) underWay() int {
	p.proxy.mu.Lock()
	defer p.proxy.mu.Unlock()
	return len(p.proxy.underWay)
}

// health is what the proxy knows of a sandbox. It's nil if that isn't on the list. The view has the other tests' Orgs too.
func (p *place) health(name string) *health {
	p.proxy.mu.Lock()
	defer p.proxy.mu.Unlock()
	for t, h := range p.proxy.health {
		if t.org == p.name && t.name == name {
			return h
		}
	}
	return nil
}

func (p *place) failures(name string) int {
	h := p.health(name)
	p.proxy.mu.Lock()
	defer p.proxy.mu.Unlock()
	if h == nil {
		return -1
	}
	return h.failures
}

func (p *place) tunnels() (n int) { p.router.set(func() { n = p.router.open }); return n }

// waits is a sandbox that keeps a message until the channel closes.
func (p *place) waits(name string) (release chan struct{}) {
	release = make(chan struct{})
	p.t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	p.set(name, func(b *box) {
		b.message = func(c net.Conn, in *bufio.Reader, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			<-release
			io.WriteString(c, okay)
		}
	})
	return release
}

func TestAMessageReachesTheAgent(t *testing.T) {
	p := newPlace(t, calm, "a")
	for range 2 {
		if reply, no := p.send(); no != nil || reply != `{"message":{"messageId":"m1","role":"ROLE_AGENT","parts":[{"text":"hi"}],"contextId":"c1"}}` {
			t.Fatal(reply, no)
		}
	}
	b := p.box("a")
	eventually(t, "no tunnel at rest", func() bool { return p.tunnels() == 0 })
	if p.underWay() != 0 {
		t.Error("something is still under way")
	}
	if want := []string{"GET /healthz", "POST /message:send", "GET /healthz", "POST /message:send"}; !slices.Equal(b.asked, want) {
		t.Error("asked", b.asked)
	}
	if !slices.Equal(b.to, []string{"a:8080", "a:8080"}) { // the status has 8080, and the spec 9999. A tunnel for each request
		t.Error("the tunnels go to", b.to)
	}
	if !slices.Equal(b.got, []string{text, text}) {
		t.Error("got", b.got)
	}
	want := map[string]string{"Loopstrata-Request": "for " + p.name + "-space/a", "Content-Type": "application/json", "Accept": "application/json", "Content-Length": fmt.Sprint(len(text)), "Test-Host": "a"}
	for name, values := range b.headers[0] {
		if len(values) != 1 || values[0] != want[name] {
			t.Errorf("the header %s is %q", name, values)
		}
	}
	if len(b.headers[0]) != len(want) {
		t.Error("the headers are", b.headers[0])
	}
}

func TestHeadersCannotSayWhereTheRequestEnds(t *testing.T) {
	p := newPlace(t, calm, "a")
	r := p.request()
	r.Headers = func(string, string) (http.Header, error) {
		return http.Header{"Content-Length": {"1"}, "Transfer-Encoding": {"chunked"}, "Host": {"b"}, "Connection": {"close"}, "Trailer": {"X"}, "X": {"1\r\nEvil: 2"}}, nil
	}
	if _, no := p.sendWith(t.Context(), r); no != nil {
		t.Fatal(no)
	}
	h := p.box("a").headers[0]
	if p.box("a").got[0] != text || h.Get("Evil") != "" || h.Get("Connection") != "" || h.Get("Test-Host") != "a" {
		t.Error(p.box("a").got, h)
	}
	r.Headers = func(string, string) (http.Header, error) { return nil, errors.New("no key") }
	_, no := p.sendWith(t.Context(), r)
	p.refused(no, view.NotReady, "headers")
	if p.messages("a") != 1 {
		t.Error("a message was sent without its id")
	}
}

// Without a place in the status, nothing is guessed.
func TestNoPlaceNoMessage(t *testing.T) {
	p := newPlace(t, calm, "a")
	for what, change := range map[string]func(){
		"no port":      func() { p.serves("v1", 0, "a") },
		"no names":     func() { p.serves("v1", 8080) },
		"no revisions": func() { p.agent.Status.Revisions = nil; p.must(admin.Status().Update(t.Context(), p.agent)) },
	} {
		change()
		p.sees(what, func(n view.Now) bool { return n.Agent(p.name, "helper").ResourceVersion == p.agent.ResourceVersion })
		_, no := p.send()
		if no == nil {
			t.Fatal(what, "is served")
		}
		p.refused(no, view.NotReady, "no sandbox")
	}
	p.serves("v1", 8080, "a")
	for _, atespace := range []string{"", "other/space", "a\r\nb"} {
		p.org.Status.Scopes = map[string]string{"sandboxes": atespace}
		p.must(admin.Status().Update(t.Context(), p.org))
		p.sees("the atespace", func(n view.Now) bool { return n.Org(p.name).ResourceVersion == p.org.ResourceVersion })
		_, no := p.send()
		p.refused(no, view.NotReady, "no sandbox")
	}
	if len(p.router.boxes) != 0 {
		t.Error("a tunnel was opened")
	}
}

func TestTheChoice(t *testing.T) {
	p := newPlace(t, calm, "a", "b", "c")
	p.proxy.PerSandbox = 2
	var all []chan result
	var releases []chan struct{}
	for _, name := range []string{"a", "b", "c"} {
		releases = append(releases, p.waits(name))
	}
	for i := range 6 { // each goes to one with the fewest
		all = append(all, p.sends(t.Context()))
		eventually(t, "the message", func() bool { return p.messages("a")+p.messages("b")+p.messages("c") == i+1 })
		if most, least := max(p.messages("a"), p.messages("b"), p.messages("c")), min(p.messages("a"), p.messages("b"), p.messages("c")); most-least > 1 {
			t.Fatalf("one has %d and another %d", most, least)
		}
	}
	_, no := p.send()
	p.refused(no, LimitReached, "sandboxes full")
	close(releases[1])
	eventually(t, "two answers", func() bool { return p.underWay() == 4 })
	p.set("b", func(b *box) { b.message = nil })
	if _, no := p.send(); no != nil || p.messages("b") != 3 {
		t.Error("the free one doesn't get it:", no)
	}
	close(releases[0])
	close(releases[2])
	for _, c := range all {
		if r := <-c; r.no != nil {
			t.Error(r.no, r.no.Why)
		}
	}
}

// Whatever goes wrong before the message is sent, another sandbox gets it.
func TestBeforeTheMessageAnotherSandboxWillDo(t *testing.T) {
	says := func(s string) func(net.Conn) { return func(c net.Conn) { io.WriteString(c, s) } }
	answer := func(s string) func(net.Conn, *http.Request) {
		return func(c net.Conn, _ *http.Request) { io.WriteString(c, s) }
	}
	for what, bad := range map[string]box{
		"503 to CONNECT": {connect: says("HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\n\r\n")},
		"503 to CONNECT, and it goes on": {connect: func(c net.Conn) {
			io.WriteString(c, "HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\n\r\n")
			for in := bufio.NewReader(c); ; io.WriteString(c, okay) {
				q, err := http.ReadRequest(in)
				if err != nil {
					return
				}
				io.Copy(io.Discard, q.Body)
			}
		}},
		"302 to CONNECT":            {connect: says("HTTP/1.1 302 Found\r\nLocation: https://evil.example.net\r\n\r\n")},
		"100 to CONNECT":            {connect: says("HTTP/1.1 100 Continue\r\n\r\n")},
		"no answer to CONNECT":      {connect: func(net.Conn) {}},
		"no HTTP":                   {connect: says("hello\r\n\r\n")},
		"more than an answer":       {connect: says("HTTP/1.1 200 OK\r\n\r\nHTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")},
		"it closes at /healthz":     {health: func(c net.Conn, _ *http.Request) { c.Close() }},
		"/healthz gives 503":        {health: answer("HTTP/1.1 503 Service Unavailable\r\nContent-Length: 0\r\n\r\n")},
		"/healthz gives 302":        {health: answer("HTTP/1.1 302 Found\r\nLocation: /elsewhere\r\nContent-Length: 0\r\n\r\n")},
		"/healthz is too long":      {health: answer("HTTP/1.1 200 OK\r\nContent-Length: 1025\r\n\r\n" + strings.Repeat("a", 1025))},
		"/healthz has much to say":  {health: answer("HTTP/1.1 200 OK\r\nX: " + strings.Repeat("a", maxHeaders) + "\r\nContent-Length: 0\r\n\r\n")},
		"/healthz doesn't answer":   {health: func(net.Conn, *http.Request) {}},
		"the router doesn't answer": {connect: func(c net.Conn) { io.Copy(io.Discard, c) }},
	} {
		t.Run(what, func(t *testing.T) {
			with := calm
			with.open, with.health = 300*time.Millisecond, 300*time.Millisecond
			p := newPlace(t, with, "bad", "good")
			p.set("bad", func(b *box) { *b = bad })
			for range 200 { // until the bad one was tried
				if _, no := p.send(); no != nil {
					t.Fatal(no, no.Why)
				}
				if p.router.tunnelsTo(p.name+"-space/bad") > 0 {
					break
				}
			}
			if p.router.tunnelsTo(p.name+"-space/bad") == 0 || p.messages("bad") != 0 {
				t.Error("the bad one was tried", p.router.tunnelsTo(p.name+"-space/bad"), "times, and got", p.messages("bad"))
			}
			p.serves("v1", 8080, "bad")
			_, no := p.send()
			p.refused(no, view.NotReady, "no sandbox")
		})
	}
}

// Once a message may have been sent, nobody else gets it.
func TestNeverTwice(t *testing.T) {
	for what, c := range map[string]struct {
		message     func(net.Conn, *bufio.Reader, *http.Request)
		answer, why string
	}{
		"it dies before it reads":   {func(net.Conn, *bufio.Reader, *http.Request) {}, Interrupted, "connection"},
		"it dies in the message":    {func(_ net.Conn, _ *bufio.Reader, r *http.Request) { r.Body.Read(make([]byte, 3)) }, Interrupted, "connection"},
		"it dies after the message": {func(_ net.Conn, _ *bufio.Reader, r *http.Request) { io.Copy(io.Discard, r.Body) }, Interrupted, "connection"},
		"it dies in the headers": {func(c net.Conn, _ *bufio.Reader, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-")
		}, Interrupted, "connection"},
		"it dies in the reply": {func(c net.Conn, _ *bufio.Reader, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			io.WriteString(c, okay[:len(okay)-3])
		}, Interrupted, "connection"},
		"it dies in a reply without a length": {func(c net.Conn, _ *bufio.Reader, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\n\r\n{\"says\":")
		}, AgentFailed, "json"},
		"302": {redirect(302), AgentFailed, "status"}, "303": {redirect(303), AgentFailed, "status"},
		"307": {redirect(307), AgentFailed, "status"}, "308": {redirect(308), AgentFailed, "status"},
		"503": {func(c net.Conn, _ *bufio.Reader, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			io.WriteString(c, "HTTP/1.1 503 Service Unavailable\r\nRetry-After: 0\r\nContent-Length: 0\r\n\r\n")
		}, AgentFailed, "status"},
	} {
		t.Run(what, func(t *testing.T) {
			p := newPlace(t, calm, "a", "b")
			for _, name := range []string{"a", "b"} {
				p.set(name, func(b *box) { b.message = c.message })
			}
			_, no := p.send()
			p.refused(no, c.answer, c.why)
			if n := p.messages("a") + p.messages("b"); n != 1 {
				t.Errorf("the message was sent %d times", n)
			}
			for _, name := range []string{"a", "b"} {
				for _, asked := range p.box(name).asked {
					if asked != "GET /healthz" && asked != "POST /message:send" {
						t.Error("it was also asked", asked)
					}
				}
			}
		})
	}
}

func redirect(status int) func(net.Conn, *bufio.Reader, *http.Request) {
	return func(c net.Conn, _ *bufio.Reader, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		fmt.Fprintf(c, "HTTP/1.1 %d Elsewhere\r\nLocation: http://evil.example.net/\r\nContent-Length: 0\r\n\r\n", status)
	}
}

func TestTheReply(t *testing.T) {
	p := newPlace(t, calm, "a")
	const good = `{"message":{"messageId":"m1","contextId":"c1","role":"ROLE_AGENT","parts":[{"text":"hi"}]}}`
	spaced, sized := " "+strings.Replace(good, `"hi"`, `"\u0068i"`, 1), fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(good), good)
	other := strings.Replace(good, "c1", "the-agents-own", 1)
	long := strings.Replace(good, "hi", strings.Repeat("a", maxReply-len(good)+2), 1)
	const kind = "Content-Type: application/json\r\n"
	for what, c := range map[string]struct{ says, reply, why, word string }{
		"A2A's type":            {"HTTP/1.1 200 OK\r\nContent-Type: application/a2a+json; charset=utf-8\r\n" + sized, good, "", ""},
		"in chunks":             {"HTTP/1.1 200 OK\r\n" + kind + "Transfer-Encoding: chunked\r\n\r\n" + fmt.Sprintf("%x", len(good)) + "\r\n" + good + "\r\n0\r\n\r\n", good, "", ""},
		"written another way":   {fmt.Sprintf("HTTP/1.1 200 OK\r\n%sContent-Length: %d\r\n\r\n%s", kind, len(spaced), spaced), good, "", ""},
		"another contextId":     {fmt.Sprintf("HTTP/1.1 200 OK\r\n%sContent-Length: %d\r\n\r\n%s", kind, len(other), other), good, "", ""},
		"no message":            {"HTTP/1.1 200 OK\r\n" + kind + "Content-Length: 2\r\n\r\n{}", "", "not one message or task", ""},
		"4 MiB":                 {fmt.Sprintf("HTTP/1.1 200 OK\r\n%sContent-Length: %d\r\n\r\n%s", kind, len(long), long), long, "", ""},
		"4 MiB and a byte":      {fmt.Sprintf("HTTP/1.1 200 OK\r\n%sContent-Length: %d\r\n\r\n%s ", kind, len(long)+1, long), "", "form", ""},
		"long headers":          {"HTTP/1.1 200 OK\r\nX: " + strings.Repeat("a", maxHeaders) + "\r\n" + kind + "Content-Length: 2\r\n\r\n{}", "", "form", ""},
		"two lengths":           {"HTTP/1.1 200 OK\r\n" + kind + "Content-Length: 2\r\nContent-Length: 3\r\n\r\n{} ", "", "form", ""},
		"a length and chunks":   {"HTTP/1.1 200 OK\r\n" + kind + "Content-Length: 2\r\ntransfer-encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\n\r\n", "", "form", ""},
		"a trailer":             {"HTTP/1.1 200 OK\r\n" + kind + "Trailer: X\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\nX: 1\r\n\r\n", "", "form", ""},
		"compressed":            {"HTTP/1.1 200 OK\r\n" + kind + "Content-Encoding: gzip\r\nContent-Length: 2\r\n\r\n{}", "", "form", ""},
		"100 first":             {"HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 200 OK\r\n" + kind + "Content-Length: 2\r\n\r\n{}", "", "form", ""},
		"101":                   {"HTTP/1.1 101 Switching Protocols\r\nUpgrade: x\r\n\r\n", "", "form", ""},
		"no HTTP":               {"hello\r\n\r\n", "", "form", ""},
		"text":                  {"HTTP/1.1 200 OK\r\nContent-Type: text/html\r\n" + sized, "", "type", ""},
		"no type":               {"HTTP/1.1 200 OK\r\n" + sized, "", "type", ""},
		"no JSON":               {"HTTP/1.1 200 OK\r\n" + kind + "Content-Length: 2\r\n\r\n{]", "", "json", ""},
		"nothing":               {"HTTP/1.1 200 OK\r\n" + kind + "Content-Length: 0\r\n\r\n", "", "json", ""},
		"a key twice":           {"HTTP/1.1 200 OK\r\n" + kind + "Content-Length: 13\r\n\r\n{\"a\":1,\"a\":2}", "", "json", ""},
		"201":                   {"HTTP/1.1 201 Created\r\n" + kind + "Content-Length: 2\r\n\r\n{}", "", "status", ""},
		"204":                   {"HTTP/1.1 204 No Content\r\n\r\n", "", "status", ""},
		"an error of one word":  {"HTTP/1.1 502 Bad Gateway\r\nContent-Length: 23\r\n\r\n{\"error\":\"ModelFailed\"}", "", "status", "ModelFailed"},
		"an error with a quote": {"HTTP/1.1 502 Bad Gateway\r\nContent-Length: 26\r\n\r\n{\"error\":\"Ada isn't here\"}", "", "status", ""},
		"an error of 65":        {"HTTP/1.1 502 Bad Gateway\r\nContent-Length: 77\r\n\r\n{\"error\":\"" + strings.Repeat("a", 65) + "\"}", "", "status", ""},
		"an error that's text":  {"HTTP/1.1 502 Bad Gateway\r\nContent-Length: 11\r\n\r\nModelFailed", "", "status", ""},
	} {
		p.set("a", func(b *box) {
			b.message = func(c2 net.Conn, _ *bufio.Reader, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				io.WriteString(c2, c.says)
				io.Copy(io.Discard, c2) // it doesn't end the connection: the answer says where it ends
			}
		})
		reply, no := p.send()
		if c.why == "" {
			if no != nil || reply != c.reply {
				t.Errorf("%s: %d bytes, %v", what, len(reply), no)
			}
			continue
		}
		if no == nil || no.Answer != AgentFailed || no.Why != c.why || no.Word != c.word {
			t.Errorf("%s: %+v", what, no)
		}
	}
}

// What's left of one answer is never taken for the next one.
func TestWhatIsLeftInATunnel(t *testing.T) {
	p := newPlace(t, calm, "a")
	evil := strings.Replace(okay, "hi", "no", 1)
	p.set("a", func(b *box) { b.after = func(c net.Conn) { io.WriteString(c, evil) } })
	for range 3 {
		if reply, no := p.send(); no != nil || reply != `{"message":{"messageId":"m1","role":"ROLE_AGENT","parts":[{"text":"hi"}],"contextId":"c1"}}` {
			t.Fatal(reply, no)
		}
	}
	p.set("a", func(b *box) {
		b.after = nil
		b.health = func(c net.Conn, _ *http.Request) {
			io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"+evil)
		}
	})
	if reply, no := p.send(); no != nil || reply != `{"message":{"messageId":"m1","role":"ROLE_AGENT","parts":[{"text":"hi"}],"contextId":"c1"}}` {
		t.Fatal("after /healthz:", reply, no)
	}
	p.set("a", func(b *box) {
		b.health = func(c net.Conn, _ *http.Request) {
			io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"+strings.Repeat(evil, 100)) // more than one buffer
		}
	})
	if reply, no := p.send(); no != nil || reply != `{"message":{"messageId":"m1","role":"ROLE_AGENT","parts":[{"text":"hi"}],"contextId":"c1"}}` {
		t.Fatal("after the body of /healthz:", reply, no)
	}
	// An agent that ends the connection after each answer can be used too.
	p.set("a", func(b *box) {
		b.health = func(c net.Conn, _ *http.Request) {
			io.WriteString(c, "HTTP/1.0 200 OK\r\nContent-Length: 0\r\n\r\n")
			c.Close()
		}
	})
	if reply, no := p.send(); no != nil || reply != `{"message":{"messageId":"m1","role":"ROLE_AGENT","parts":[{"text":"hi"}],"contextId":"c1"}}` {
		t.Fatal("with HTTP/1.0:", reply, no)
	}
}

// Something changes after the first look, while the sandbox is asked /healthz. The message isn't sent.
func TestTheLastLook(t *testing.T) {
	record := func(p *place, cm *corev1.ConfigMap, to string, seen func(view.Now) bool) {
		cm.Data["record"] = to
		p.must(admin.Update(context.Background(), cm))
		p.sees("the record", seen)
	}
	for what, c := range map[string]struct {
		change      func(p *place)
		answer, why string
	}{
		"an old view": {func(p *place) { p.old.Store(true) }, view.NotReady, "old view"},
		"a Hold":      {func(p *place) { p.hold() }, view.Held, "stopped"},
		"the Agent is deleted": {func(p *place) {
			p.must(admin.Delete(context.Background(), p.agent))
			p.sees("the deletion", func(n view.Now) bool { return n.Agent(p.name, "helper") == nil })
		}, view.NotReady, ""},
		"the role is taken away": {func(p *place) {
			record(p, p.policy, p.allows("audit"), func(n view.Now) bool { return n.Denied(p.name, "helper", []string{"support"}) != nil })
		}, view.RoleMissing, "denied"},
		"another way to sign in": {func(p *place) {
			record(p, p.signIn, strings.Replace(p.signIn.Data["record"], "one", "two", 1), func(n view.Now) bool { return n.SignIn(p.name).Issuer == "two" })
		}, view.NotReady, "sign-in changed"},
		"the sandbox leaves the list": {func(p *place) { p.serves("v1", 8080) }, view.NotReady, "no sandbox"},
	} {
		t.Run(what, func(t *testing.T) {
			p := newPlace(t, calm, "a")
			var once sync.Once
			change := c.change
			p.set("a", func(b *box) {
				b.health = func(c net.Conn, _ *http.Request) {
					once.Do(func() { change(p) })
					io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
				}
			})
			_, no := p.send()
			if c.why == "" && no != nil {
				no.Why = ""
			}
			p.refused(no, c.answer, c.why)
			if (no.Hold != nil) != (c.answer == view.Held) {
				t.Error("the Hold is", no.Hold)
			}
			if p.messages("a") != 0 {
				t.Error("the message was sent")
			}
			// Nor does anything reach it now, /healthz neither.
			before := p.checks("a")
			if _, no := p.send(); no == nil && what != "another way to sign in" {
				t.Error("the next one is answered")
			} else if no != nil && p.checks("a") != before {
				t.Error("it was asked /healthz")
			}
		})
	}
	t.Run("another Agent under the same name", func(t *testing.T) {
		p := newPlace(t, calm, "a")
		r := p.request()
		r.UID = "another"
		_, no := p.sendWith(t.Context(), r)
		p.refused(no, view.NotGranted, "another agent")
	})
	t.Run("the sandbox leaves and another is there", func(t *testing.T) {
		p := newPlace(t, calm, "a")
		p.set("a", func(b *box) {
			b.health = func(c net.Conn, _ *http.Request) {
				p.serves("v2", 9090, "b")
				io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
			}
		})
		if _, no := p.send(); no != nil || p.messages("a") != 0 || p.messages("b") != 1 || p.box("b").to[0] != "b:9090" {
			t.Error(no, p.messages("a"), p.messages("b"), p.box("b").to)
		}
	})
}

// What ends a request that's under way, and what doesn't.
func TestWhatEndsARequest(t *testing.T) {
	begin := func(t *testing.T, with times, ctx context.Context) (*place, chan result, chan struct{}) {
		p := newPlace(t, with, "a")
		release := p.waits("a")
		got := p.sends(ctx)
		eventually(t, "the message", func() bool { return p.messages("a") == 1 })
		return p, got, release
	}
	ends := func(t *testing.T, p *place, got chan result, answer, why string) *Refused {
		t.Helper()
		select {
		case r := <-got:
			p.refused(r.no, answer, why)
			return r.no
		case <-time.After(5 * time.Second):
			t.Fatal("it goes on")
		}
		return nil
	}
	goesOn := func(t *testing.T, got chan result, release chan struct{}) {
		t.Helper()
		select {
		case r := <-got:
			t.Fatal("it ended: ", r.no, r.no.Why)
		case <-time.After(300 * time.Millisecond):
		}
		close(release)
		if r := <-got; r.no != nil || r.reply == "" {
			t.Fatal(r.no)
		}
	}
	t.Run("a Hold", func(t *testing.T) {
		p, got, _ := begin(t, calm, t.Context())
		p.hold()
		if no := ends(t, p, got, Interrupted, "stopped"); no.Hold == nil || no.Hold.Spec.Reason != "It's wrong." {
			t.Error("the Hold is", no.Hold)
		}
		eventually(t, "the tunnel closes", func() bool { return p.underWay() == 0 })
	})
	t.Run("a deletion", func(t *testing.T) {
		p, got, _ := begin(t, calm, t.Context())
		p.must(admin.Delete(t.Context(), p.agent))
		ends(t, p, got, Interrupted, "deleted")
	})
	t.Run("a deletion that waits for a finalizer", func(t *testing.T) {
		p, got, _ := begin(t, calm, t.Context())
		p.agent.Finalizers = []string{"example.net/wait"}
		p.must(admin.Update(t.Context(), p.agent))
		p.must(admin.Delete(t.Context(), p.agent))
		ends(t, p, got, Interrupted, "deleted")
	})
	t.Run("the agent is made again, and the proxy sees only that", func(t *testing.T) {
		p, got, _ := begin(t, calm, t.Context())
		p.old.Store(true)
		again := &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: "helper"}, Spec: p.agent.Spec}
		p.must(admin.Delete(t.Context(), p.agent))
		p.must(admin.Create(t.Context(), again))
		p.sees("the new agent", func(n view.Now) bool { a := n.Agent(p.name, "helper"); return a != nil && a.UID == again.UID })
		p.old.Store(false)
		ends(t, p, got, Interrupted, "deleted")
	})
	t.Run("the time is over", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
		defer cancel()
		p, got, _ := begin(t, calm, ctx)
		ends(t, p, got, TooSlow, "no time left")
	})
	t.Run("the client leaves", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		p, got, _ := begin(t, calm, ctx)
		cancel()
		ends(t, p, got, Interrupted, "client left")
	})
	t.Run("three failed health checks", func(t *testing.T) {
		p, got, _ := begin(t, fast, t.Context())
		p.set("a", func(b *box) { b.connect = func(net.Conn) {} })
		ends(t, p, got, Interrupted, "sandbox died")
	})
	t.Run("the sandbox leaves the list after a failed check", func(t *testing.T) {
		p, got, _ := begin(t, calm, t.Context())
		eventually(t, "the sandbox", func() bool { return p.health("a") != nil })
		h := p.health("a")
		p.proxy.mu.Lock()
		h.failures = 1
		p.proxy.mu.Unlock()
		p.serves("v1", 8080)
		ends(t, p, got, Interrupted, "sandbox died")
	})
	t.Run("the sandbox is made again", func(t *testing.T) {
		p, got, _ := begin(t, calm, t.Context())
		p.serves("v1", 8080)
		eventually(t, "the proxy sees it", func() bool { return p.health("a") == nil })
		p.serves("v1", 8080, "a")
		ends(t, p, got, Interrupted, "sandbox died")
	})
	t.Run("not that fewer replicas are wanted", func(t *testing.T) {
		p, got, release := begin(t, fast, t.Context())
		p.serves("v1", 8080, "b")
		goesOn(t, got, release)
	})
	t.Run("not a release, nor going back", func(t *testing.T) {
		p, got, release := begin(t, calm, t.Context())
		p.serves("v2", 9090, "b")
		time.Sleep(100 * time.Millisecond)
		p.serves("v1", 8080, "a")
		goesOn(t, got, release)
	})
	t.Run("not an old view", func(t *testing.T) {
		p, got, release := begin(t, fast, t.Context())
		p.old.Store(true)
		goesOn(t, got, release)
	})
}

// A Hold that comes while a sandbox is asked /healthz gives Held, and not Interrupted: nothing was sent.
func TestAHoldBeforeTheMessage(t *testing.T) {
	p := newPlace(t, calm, "a")
	asked := make(chan struct{})
	p.set("a", func(b *box) { b.health = func(c net.Conn, _ *http.Request) { close(asked); io.Copy(io.Discard, c) } })
	got := p.sends(t.Context())
	<-asked
	p.hold()
	if r := <-got; r.no == nil || r.no.Answer != view.Held || r.no.Hold == nil {
		t.Error(r.no)
	}
}

// A sandbox that reads nothing holds up nobody else, and no Hold.
func TestASandboxThatReadsNothing(t *testing.T) {
	with := calm
	with.rest = 3 * time.Second
	p := newPlace(t, with, "stuck")
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	p.set("stuck", func(b *box) { b.message = func(net.Conn, *bufio.Reader, *http.Request) { <-stuck } })
	r, got := p.request(), make(chan result, 1)
	r.Message = []byte(`"` + strings.Repeat("a", 20<<20) + `"`) // more than the system keeps for a connection
	p.sending.Go(func() { reply, no := p.sendWith(t.Context(), r); got <- result{reply, no} })
	eventually(t, "the message", func() bool { return p.messages("stuck") == 1 })
	other := newPlace(t, calm, "a") // its changes go through the same view
	other.hold()
	if p.underWay() != 1 {
		t.Error("the Hold came only when the message was over")
	}
	if x := <-got; x.no == nil || x.no.Answer != Interrupted || x.no.Why != "connection" {
		t.Error(x.no)
	}
}

func TestHealthChecks(t *testing.T) {
	patient := fast // a busy computer isn't a sandbox that fails
	patient.health = 5 * time.Second
	p := newPlace(t, patient, "a", "b")
	eventually(t, "both are asked", func() bool { return p.checks("a") > 3 && p.checks("b") > 3 })
	if p.checks("c") != 0 {
		t.Error("one that isn't on the list was asked")
	}
	good := func() { p.set("a", func(b *box) { b.health = nil }) }
	p.set("a", func(b *box) {
		b.health = func(c net.Conn, _ *http.Request) {
			io.WriteString(c, "HTTP/1.1 500 Internal Server Error\r\nContent-Length: 0\r\n\r\n")
		}
	})
	eventually(t, "three failures", func() bool { return p.failures("a") >= 3 })
	for range 10 {
		if _, no := p.send(); no != nil {
			t.Fatal(no)
		}
	}
	if p.messages("a") != 0 || p.messages("b") != 10 {
		t.Error("the one that fails got", p.messages("a"))
	}
	good()
	eventually(t, "it's used again", func() bool { p.send(); return p.messages("a") > 0 })

	// Its failures are forgotten when it leaves the list.
	p.set("a", func(b *box) { b.connect = func(net.Conn) {} })
	eventually(t, "three failures", func() bool { return p.failures("a") >= 3 })
	p.serves("v1", 8080, "b")
	eventually(t, "it's forgotten", func() bool { return p.health("a") == nil })
	quiet(t, p, "a", "off the list")

	p.old.Store(true)
	quiet(t, p, "b", "with an old view")
	p.old.Store(false)
	eventually(t, "it's asked again", func() bool { n := p.checks("b"); time.Sleep(200 * time.Millisecond); return p.checks("b") > n })
	p.hold()
	quiet(t, p, "b", "on Hold")
}

// quiet fails if the sandbox is asked anything, after what was under way.
func quiet(t *testing.T, p *place, name, when string) {
	t.Helper()
	time.Sleep(100 * time.Millisecond)
	before := p.checks(name)
	time.Sleep(400 * time.Millisecond)
	if n := p.checks(name) - before; n != 0 {
		t.Errorf("%s: it was asked %d times", when, n)
	}
}

// A check that began before the sandbox was made again says nothing about the new one.
func TestAChecksPlace(t *testing.T) {
	slow := fast
	slow.health = 5 * time.Second
	p := newPlace(t, slow, "a")
	p.proxy.PerSandbox = 1
	gate := make(chan struct{})
	var asked atomic.Int64
	p.set("a", func(b *box) { b.health = func(net.Conn, *http.Request) { asked.Add(1); <-gate } })
	eventually(t, "the check", func() bool { return asked.Load() == 1 })
	time.Sleep(300 * time.Millisecond) // several checks are due
	if n := asked.Load(); n != 1 {
		t.Error("one sandbox has", n, "checks at once")
	}
	p.set("a", func(b *box) { b.health = nil })
	if _, no := p.send(); no != nil {
		t.Error("a check takes a request's place:", no, no.Why)
	}
	close(gate)
}

func TestALateCheck(t *testing.T) {
	p := newPlace(t, calm, "a")
	eventually(t, "the sandbox", func() bool { return p.health("a") != nil })
	gate, h := make(chan struct{}), p.health("a")
	p.set("a", func(b *box) { b.connect = func(net.Conn) { <-gate } })
	p.proxy.mu.Lock()
	h.next = time.Time{}
	p.proxy.mu.Unlock()
	eventually(t, "the check", func() bool { return p.tunnels() == 1 })
	p.serves("v1", 8080)
	eventually(t, "it's forgotten", func() bool { return p.health("a") == nil })
	p.serves("v1", 8080, "a")
	eventually(t, "it's back", func() bool { return p.health("a") != nil })
	close(gate)
	eventually(t, "the check ends", func() bool { return p.underWay() == 0 })
	if n := p.failures("a"); n != 0 || h.failures != 1 {
		t.Error("the new one has failures:", n, "and the old one:", h.failures)
	}
}

func TestCertificates(t *testing.T) {
	p := newPlace(t, fast)
	p.serves("v1", 8080, "a")
	shows := func(c tls.Certificate) bool {
		p.send()
		p.router.mu.Lock()
		defer p.router.mu.Unlock()
		return len(p.router.shown) > 0 && p.router.shown[len(p.router.shown)-1] == c.Leaf.SerialNumber.String()
	}
	next := p.router.clients.pair(t, "proxy")
	writePair(t, p.router.settings.Certificate, next)
	eventually(t, "the new certificate", func() bool { return shows(next) })
	p.must(os.WriteFile(p.router.settings.Certificate, []byte("half a fi"), 0o600))
	time.Sleep(150 * time.Millisecond)
	if !shows(next) {
		t.Error("a file that can't be read took the certificate away")
	}
	for what, c := range map[string]tls.Certificate{"another name": p.router.servers.pair(t, "elsewhere"), "another signer": newSigner(t).pair(t, "localhost")} {
		p.router.set(func() { p.router.served = c })
		if _, no := p.send(); no == nil {
			t.Error("a router with", what, "gets a message")
		}
		time.Sleep(100 * time.Millisecond)
		p.router.set(func() {
			if p.router.asked[c.Leaf.SerialNumber.String()] > 0 {
				t.Error("a router with", what, "is asked for a tunnel")
			}
		})
	}
	bad := p.router.settings
	bad.Certificate = filepath.Join(t.TempDir(), "none")
	if _, err := New(bad, cluster, slog.New(slog.DiscardHandler)); err == nil {
		t.Error("it starts without a certificate")
	}
}

// Many requests and changes at the same time: each message arrives once, and at a sandbox of the revision that served.
func TestUnderLoad(t *testing.T) {
	patient := fast
	patient.health, patient.open = 5*time.Second, 5*time.Second
	p := newPlace(t, patient, "a", "b")
	p.proxy.PerSandbox = 120 // two sandboxes with the usual 50 could be full
	var all sync.WaitGroup
	var answered atomic.Int64
	for i := range 120 {
		all.Go(func() {
			r := p.request()
			r.Message, _ = json.Marshal(i)
			if _, no := p.sendWith(context.Background(), r); no == nil {
				answered.Add(1)
			} else {
				t.Error(no, no.Why)
			}
		})
		if i%30 == 29 {
			p.serves(fmt.Sprint("v", i), 8080, fmt.Sprint("a", i), fmt.Sprint("b", i))
		}
	}
	all.Wait()
	got := map[string]int{}
	p.router.set(func() {
		for _, b := range p.router.boxes {
			for _, m := range b.got {
				got[m]++
			}
		}
	})
	for i := range 120 {
		if n := got[fmt.Sprint(i)]; n != 1 {
			t.Errorf("message %d arrived %d times", i, n)
		}
	}
	if answered.Load() != 120 {
		t.Error("answered", answered.Load())
	}
}
