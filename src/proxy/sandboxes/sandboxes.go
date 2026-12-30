// Package sandboxes sends messages to agents: it chooses a sandbox, asks if it answers, and sends the message once. It goes through Substrate's
// router. docs/AGENT-PROXY.md#choosing-a-sandbox has the design.
package sandboxes

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/proxy/message"
	"loopstrata.org/proxy/view"
)

const (
	maxReply    = 4 << 20
	maxHealth   = 1 << 10
	maxFailures = 3 // of health checks, one after another. Then the sandbox gets no message
)

// The answers that this package adds to those of the view. docs/AGENT-PROXY.md#what-it-answers-when-it-refuses
const (
	LimitReached = "LimitReached"
	// With these, the message was sent, so the agent may have acted.
	Interrupted = "Interrupted"
	TooSlow     = "TooSlow"
	AgentFailed = "AgentFailed"
)

// Settings are docs/AGENT-PROXY.md#settings.
type Settings struct {
	Router      string // its address for tunnels, as host:port. The host is the name in its certificate
	Certificate string // a file with this pod's certificate and its key. It's read again when it's replaced
	Authorities string // a file with those that sign the router's certificate. It's read again too
	PerSandbox  int    // the most requests under way at one sandbox. 50 if zero
}

// times are the package's own. They aren't settings: only tests have others.
type times struct {
	open   time.Duration // a tunnel opens
	health time.Duration // a sandbox answers /healthz
	first  time.Duration // a request's headers are written
	rest   time.Duration // the message is written
	every  time.Duration // a sandbox is asked /healthz
	look   time.Duration // Run looks at what's under way, and which check is due
	files  time.Duration // the certificates are read again
}

var usual = times{open: 5 * time.Second, health: 5 * time.Second, first: time.Second, rest: 30 * time.Second,
	every: 15 * time.Second, look: time.Second, files: time.Minute}

// Request is a message that passed every check, and for whom. The last look checks again what can change.
type Request struct {
	Org, Agent string
	UID        types.UID    // the Agent's, as it was when the token was checked
	SignIn     *view.SignIn // by which the token was checked
	Roles      []string     // the user's
	Message    []byte       // from message.Read
	Context    string       // the user's contextId, from there too. The agent has another
	// Headers gives those for the agent. The request's id in them is for this sandbox only.
	Headers func(atespace, sandbox string) (http.Header, error)
}

// Refused is the answer when there's no reply.
type Refused struct {
	Answer string         // one of the names above, or of the view's
	Hold   *v1alpha1.Hold // that stopped the request, if one did
	Word   string         // the agent's own error, if it was one word. For AgentFailed
	// Why is what happened, for a metric and for tests. It's one of a few fixed words, and holds nothing of the message or the reply.
	Why string
}

func (r *Refused) Error() string { return r.Answer }

// target is a sandbox of the revision that serves. Another revision, port or Agent makes another target, also with the same name.
type target struct {
	org, agent, atespace, template, name string
	uid                                  types.UID
	port                                 int64
}

// work is a request or a health check that's under way.
type work struct {
	target
	check *health // where a check's result goes. Nil for a request
	left  bool    // its sandbox's name was off the list
	sent  bool    // the whole message is written, so nothing more is sent
	stop  context.CancelCauseFunc
}

// health is what the regular checks of a sandbox say.
type health struct {
	failures int       // since the last good answer
	since    time.Time // the check that was the first of them began
	next     time.Time
	asking   bool
}

// Sandboxes is safe for use by several goroutines. Make it with New, and Run it.
type Sandboxes struct {
	Settings
	times
	log *slog.Logger
	// look is the view's Look. What's done in it holds the view's lock, so nothing is written to a sandbox there.
	look func(func(view.Now) error) error
	// age and staysOld are the view's too.
	age      func() time.Duration
	staysOld func() bool
	tls      atomic.Pointer[tls.Config]

	mu       sync.Mutex // taken in a Look, and never the other way round
	underWay map[*work]bool
	health   map[target]*health
}

func New(s Settings, v *view.View, log *slog.Logger) (*Sandboxes, error) {
	if s.PerSandbox == 0 {
		s.PerSandbox = 50
	}
	b := &Sandboxes{Settings: s, times: usual, log: log, look: v.Look, age: v.Age, staysOld: v.StaysOld, underWay: map[*work]bool{}, health: map[target]*health{}}
	return b, b.readFiles()
}

// Run asks the sandboxes if they answer, and ends requests that can't end well, until the context ends.
func (b *Sandboxes) Run(ctx context.Context) {
	var all sync.WaitGroup
	defer all.Wait()
	look, files := time.NewTicker(b.times.look), time.NewTicker(b.times.files)
	defer look.Stop()
	defer files.Stop()
	for {
		select {
		case <-look.C:
			for w, ctx := range b.round(ctx) {
				all.Go(func() { b.check(ctx, w) })
			}
		case <-files.C:
			if err := b.readFiles(); err != nil {
				b.log.Error("the certificates for the router can't be read, so the old ones stay", "error", err)
			}
		case <-ctx.Done():
			return
		}
	}
}

// current is the sandboxes that get users' messages. There are none if the status doesn't say where they are: nothing is guessed from the spec.
func current(n view.Now, org, agent string) (out []target) {
	o, a := n.Org(org), n.Agent(org, agent)
	if o == nil || a == nil || a.Status.Revisions == nil || a.Status.Revisions.Current == nil {
		return nil
	}
	r, atespace := a.Status.Revisions.Current, o.Status.Scopes["sandboxes"]
	if r.Port == 0 || len(validation.IsDNS1123Label(atespace)) > 0 {
		return nil
	}
	for _, name := range r.Sandboxes {
		out = append(out, target{org: org, agent: agent, atespace: atespace, template: r.Template, name: name, uid: a.UID, port: r.Port})
	}
	return out
}

// errGone is for a sandbox that left the list. Another one may do.
var errGone = errors.New("the sandbox isn't on the list")

// may is the last look at the sandbox: nothing stops the agent, and the sandbox is on the list.
func may(n view.Now, t target) error {
	if s := n.Stopped(t.org, t.agent); s != nil {
		return &Refused{Answer: s.Answer, Hold: s.Hold, Why: "stopped"}
	}
	if !slices.Contains(current(n, t.org, t.agent), t) {
		return errGone
	}
	return nil
}

// may is the last look at the user: the same Agent, the same way to sign in, and a policy that still allows it.
func (r *Request) may(n view.Now) error {
	if s := n.Stopped(r.Org, r.Agent); s != nil {
		return &Refused{Answer: s.Answer, Hold: s.Hold, Why: "stopped"}
	}
	if s := n.SignIn(r.Org); s == nil || !reflect.DeepEqual(s, r.SignIn) {
		return &Refused{Answer: view.NotReady, Why: "sign-in changed"}
	}
	if n.Agent(r.Org, r.Agent).UID != r.UID {
		return &Refused{Answer: view.NotGranted, Why: "another agent"}
	}
	if d := n.Denied(r.Org, r.Agent, r.Roles); d != nil {
		return &Refused{Answer: d.Answer, Why: "denied"}
	}
	return nil
}

// Send gives the agent's reply, which is JSON. The error is a *Refused. The context ends when the longest request is over, or the client left.
//
// Once anything of the message is written, no other sandbox gets it.
func (b *Sandboxes) Send(ctx context.Context, r Request) ([]byte, error) {
	tried := map[target]bool{}
	for {
		w, ctx, err := b.choose(ctx, &r, tried)
		if err != nil {
			return nil, err
		}
		reply, err := b.try(ctx, w, &r)
		b.end(w)
		if !errors.Is(err, errNext) {
			return reply, err
		}
		tried[w.target] = true
	}
}

// choose takes a place at the sandbox with the fewest requests under way from here.
func (b *Sandboxes) choose(ctx context.Context, r *Request, tried map[target]bool) (w *work, with context.Context, err error) {
	if ctx.Err() != nil {
		return nil, nil, &Refused{Answer: view.NotReady, Why: "no time left"}
	}
	err = b.look(func(n view.Now) error {
		if err := r.may(n); err != nil {
			return err
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		busy := map[target]int{}
		for w := range b.underWay {
			if w.check == nil {
				busy[w.target]++
			}
		}
		var free []target
		full := false
		for _, t := range current(n, r.Org, r.Agent) {
			switch h := b.health[t]; {
			case tried[t] || h != nil && h.failures >= maxFailures:
			case busy[t] >= b.PerSandbox:
				full = true
			default:
				free = append(free, t)
			}
		}
		if len(free) == 0 && full {
			return &Refused{Answer: LimitReached, Why: "sandboxes full"}
		} else if len(free) == 0 {
			return &Refused{Answer: view.NotReady, Why: "no sandbox"}
		}
		rand.Shuffle(len(free), func(i, j int) { free[i], free[j] = free[j], free[i] })
		w, with = b.begin(ctx, slices.MinFunc(free, func(x, y target) int { return busy[x] - busy[y] }), nil)
		return nil
	})
	return w, with, refused(err)
}

// refused is what a Look says, as an answer.
func refused(err error) error {
	if errors.Is(err, view.ErrOld) {
		return &Refused{Answer: view.NotReady, Why: "old view"}
	}
	return err
}

// begin counts work as under way. It's called in a Look and with the lock. So a Hold finds either the work, or the work finds the Hold.
func (b *Sandboxes) begin(ctx context.Context, t target, check *health) (*work, context.Context) {
	ctx, stop := context.WithCancelCause(ctx)
	w := &work{target: t, check: check, stop: stop}
	b.underWay[w] = true
	return w, ctx
}

func (b *Sandboxes) end(w *work) {
	w.stop(nil)
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.underWay, w)
}

// errNext is for a sandbox that can't be used. The message wasn't sent, so another one may get it.
var errNext = errors.New("take another sandbox")

// try sends the message to one sandbox, if that answers.
func (b *Sandboxes) try(ctx context.Context, w *work, r *Request) ([]byte, error) {
	unsent := func(err error) error {
		var no *Refused
		var why *Refused
		switch {
		case errors.As(err, &no):
			return no
		case errors.As(context.Cause(ctx), &why) && why.Hold != nil:
			return &Refused{Answer: view.Held, Hold: why.Hold, Why: why.Why}
		case errors.As(context.Cause(ctx), &why):
			return &Refused{Answer: view.NotReady, Why: why.Why}
		case ctx.Err() != nil:
			return &Refused{Answer: view.NotReady, Why: "no time left"}
		}
		return errNext
	}
	t, err := b.answers(ctx, w)
	if err != nil {
		return nil, unsent(err)
	}
	defer t.Close()
	headers, err := r.Headers(w.atespace, w.name)
	if err != nil {
		return nil, &Refused{Answer: view.NotReady, Why: "headers"}
	}
	headers = headers.Clone()
	headers.Set("Content-Type", "application/json")
	headers.Set("Accept", "application/json")
	sent, err := b.write(t, w, r.may, http.MethodPost, "/message:send", headers, r.Message)
	if !sent {
		return nil, unsent(err)
	}
	var got *reply
	if err == nil {
		b.mu.Lock()
		w.sent = true
		b.mu.Unlock()
		got, err = t.read(maxReply)
	}
	var why *Refused
	switch {
	case err == nil && got.status == http.StatusOK && !message.IsJSON(got.header.Values("Content-Type")):
		return nil, &Refused{Answer: AgentFailed, Why: "type"}
	case err == nil && got.status == http.StatusOK:
		// The user gets our text, and never the agent's.
		text, err := message.Reply(got.body, r.Context)
		if no, bad := errors.AsType[*message.Refused](err); bad {
			return nil, &Refused{Answer: AgentFailed, Why: no.Why}
		}
		return text, err
	case err == nil:
		return nil, &Refused{Answer: AgentFailed, Word: word(got.body), Why: "status"}
	case errors.Is(err, errForm):
		return nil, &Refused{Answer: AgentFailed, Why: "form"}
	case errors.As(context.Cause(ctx), &why):
		return nil, &Refused{Answer: Interrupted, Hold: why.Hold, Why: why.Why}
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, &Refused{Answer: TooSlow, Why: "no time left"}
	case ctx.Err() != nil:
		return nil, &Refused{Answer: Interrupted, Why: "client left"}
	}
	return nil, &Refused{Answer: Interrupted, Why: "connection"}
}

var oneWord = regexp.MustCompile(`^[A-Za-z0-9]{1,64}$`)

// word is the agent's error, if it's {"error": "<one word>"}. Any other text could come from the router, or quote what somebody said.
func word(body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil || !oneWord.MatchString(e.Error) {
		return ""
	}
	return e.Error
}

// answers gives a tunnel to a sandbox that has just answered /healthz. The router opens a tunnel before it looks for the sandbox, so an open
// one proves nothing. /healthz can be asked again without harm, and a message can't.
func (b *Sandboxes) answers(ctx context.Context, w *work) (*tunnel, error) {
	t, err := b.open(ctx, w.target)
	if err != nil {
		return nil, err
	}
	t.SetReadDeadline(time.Now().Add(b.times.health))
	if _, err = b.write(t, w, nil, http.MethodGet, "/healthz", nil, nil); err == nil {
		var got *reply
		if got, err = t.read(maxHealth); err == nil && got.status != http.StatusOK {
			err = errors.New("/healthz isn't 200")
		} else if err == nil && got.last {
			// What's left in there could be taken for the reply. A new tunnel will do: the sandbox has answered.
			t.Close()
			return b.open(ctx, w.target)
		}
	}
	if err != nil {
		t.Close()
		return nil, err
	}
	t.SetReadDeadline(time.Time{})
	return t, nil
}

// write is the only function that sends a request to a sandbox. It takes the last look, and then writes at once. It says whether anything may
// have been sent. It holds no lock while it writes: a sandbox that reads nothing stops nobody else. The work is under way until it ends, so
// whoever asks if a Hold has stopped everything still finds it.
func (b *Sandboxes) write(t *tunnel, w *work, user func(view.Now) error, method, path string, headers http.Header, body []byte) (sent bool, err error) {
	head := head(method, path, w.name, headers, len(body))
	if err := b.look(func(n view.Now) error {
		if user != nil {
			if err := user(n); err != nil {
				return err
			}
		}
		return may(n, w.target)
	}); err != nil {
		return false, refused(err)
	}
	t.SetWriteDeadline(time.Now().Add(b.times.first))
	if _, err := t.Write(head); err != nil {
		return true, err
	}
	t.SetWriteDeadline(time.Now().Add(b.times.rest))
	_, err = t.Write(body)
	return true, err
}

// round ends requests that can't end well, and gives the health checks that are due. With an old view it does neither.
func (b *Sandboxes) round(ctx context.Context) map[*work]context.Context {
	due, now := map[*work]context.Context{}, time.Now()
	b.look(func(n view.Now) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		listed := map[target]bool{}
		for a := range n.Agents() {
			stopped := n.Stopped(a.Namespace, a.Name) != nil
			for _, t := range current(n, a.Namespace, a.Name) {
				listed[t] = true
				h := b.health[t]
				if h == nil {
					h = &health{next: now.Add(rand.N(b.times.every))} // the controller has just seen it answer
					b.health[t] = h
				}
				if !stopped && !h.asking && !now.Before(h.next) {
					h.asking, h.next = true, now.Add(b.times.every)
					w, ctx := b.begin(ctx, t, h)
					due[w] = ctx
				}
			}
		}
		for w := range b.underWay {
			if why := b.over(n, w, listed[w.target]); why != nil && w.check == nil {
				w.stop(why)
			}
		}
		for t := range b.health {
			if !listed[t] {
				delete(b.health, t) // the next sandbox with that name is another one
			}
		}
		return nil
	})
	return due
}

// over says why a request can't end well. It's nil if it can.
//
// The status doesn't say why a sandbox left the list. After a release, or with fewer replicas, it still answers what it has. So that alone ends
// nothing.
func (b *Sandboxes) over(n view.Now, w *work, listed bool) error {
	o, a := n.Org(w.org), n.Agent(w.org, w.agent)
	if s := n.Stopped(w.org, w.agent); s != nil && s.Hold != nil {
		return &Refused{Hold: s.Hold, Why: "stopped"}
	}
	if o == nil || a == nil || o.DeletionTimestamp != nil || a.DeletionTimestamp != nil || a.UID != w.uid {
		return &Refused{Why: "deleted"}
	}
	h := b.health[w.target]
	if h != nil && h.failures >= maxFailures {
		return &Refused{Why: "sandbox died"}
	}
	if listed {
		if w.left {
			return &Refused{Why: "sandbox died"} // this one was made again under the same name
		}
		return nil
	}
	if r := a.Status.Revisions; r != nil && r.Current != nil && r.Current.Template == w.template {
		w.left = true
		if h != nil && h.failures > 0 {
			return &Refused{Why: "sandbox died"}
		}
	}
	return nil
}

// check asks a sandbox if it answers, and keeps the result.
func (b *Sandboxes) check(ctx context.Context, w *work) {
	defer b.end(w)
	began := time.Now()
	t, err := b.answers(ctx, w)
	if err == nil {
		t.Close()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	h := w.check // if the sandbox left the list, nobody reads this any more
	h.asking = false
	var no *Refused
	switch {
	case err == nil:
		if h.failures >= maxFailures {
			b.log.Info("a sandbox answers again", "org", w.org, "agent", w.agent, "sandbox", w.name)
		}
		h.failures = 0
	case ctx.Err() != nil || errors.Is(err, errGone) || errors.As(err, &no): // it wasn't asked
	default:
		if h.failures == 0 {
			h.since = began
		}
		if h.failures++; h.failures == maxFailures {
			b.log.Warn("a sandbox doesn't answer, so it gets no messages", "org", w.org, "agent", w.agent, "sandbox", w.name)
		}
	}
}
