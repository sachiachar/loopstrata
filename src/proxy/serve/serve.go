// Package serve is the path of a user's request. docs/AGENT-PROXY.md#the-path-of-a-request has the design, and its steps have numbers here.
package serve

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/proxy/message"
	"loopstrata.org/proxy/metrics"
	"loopstrata.org/proxy/sandboxes"
	"loopstrata.org/proxy/tokens"
	"loopstrata.org/proxy/view"
	"loopstrata.org/requestid"
)

const (
	version = "1.0" // of A2A
	// MaxLongest is the longest request at most: Substrate's router ends a tunnel after 5 minutes without a byte.
	MaxLongest = 5 * time.Minute
)

// Settings are docs/AGENT-PROXY.md#settings.
type Settings struct {
	Host       string // the users' name for the proxy, and a port if it isn't 443
	Longest    time.Duration
	PerUser    int // requests under way, for each user and agent
	PerMinute  int // and in a minute
	PerReplica int // requests under way
}

// Good says whether it can start with these.
func (s Settings) Good() error {
	switch {
	case s.Host == "" || strings.ContainsAny(s.Host, "/@?# "):
		return errors.New("the host for users is a name, and a port if it needs one")
	case s.Longest < time.Second || s.Longest > MaxLongest:
		return fmt.Errorf("the longest request takes %s at most", MaxLongest)
	case s.PerUser < 1 || s.PerMinute < 1 || s.PerReplica < 1:
		return errors.New("each limit is at least 1")
	}
	return nil
}

// Asks is for whom a request's id is.
type Asks struct {
	Sandbox    string // <atespace>/<name>
	Token      string // the user's
	Trace      string
	Expires    time.Time
	Org, Agent string // the uids
	Policy     string // the hash of the policy by which the role was checked
}

// Server answers users. Look, Check and Send are those of the packages view, tokens and sandboxes.
type Server struct {
	Settings
	Look  func(func(view.Now) error) error
	Check func(*http.Request, *view.SignIn, string) (*tokens.User, error)
	Send  func(context.Context, sandboxes.Request) ([]byte, error)
	// ID makes the request's id: docs/AGENT-PROXY.md#the-requests-id. If it can't, no message is sent, since the agent couldn't act for the user.
	ID func(Asks) (string, error)
	// Context gives the contextId that the agent gets for the user's own: that of message.Contexts. org and agent are the uids.
	Context func(org, agent, user, context string) string
	Log     *slog.Logger
	// Decisions gets the decision log: docs/AGENT-PROXY.md#the-decision-log.
	Decisions io.Writer
	Metrics   *metrics.Metrics // nil in some tests

	receive time.Duration // how long the whole message may take. 30 seconds if zero: only tests have another
	once    sync.Once
	limits  *limits
	mu      sync.Mutex // one entry of the decision log at a time
}

// request is what's known of one so far.
type request struct {
	org, agent, rest string // from the address
	operation        string // for the decision log. Empty for an address that has nothing
	trace            string
	began            time.Time
	user             *tokens.User
	policy           string // the hash of the policy in force
	known            bool   // there is such an Org
	size             int    // the message's
	sandbox          string
	added            time.Duration // until its id was sealed for a sandbox. Zero if it never was
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.once.Do(func() {
		if s.limits = newLimits(s.Settings); s.receive == 0 {
			s.receive = 30 * time.Second
		}
	})
	q := &request{trace: newID(16), began: time.Now()}
	for name, value := range map[string]string{"Loopstrata-Trace": q.trace, "X-Content-Type-Options": "nosniff", "Cache-Control": "no-store"} {
		w.Header().Set(name, value)
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.Longest)
	defer cancel()
	// Go reads what's left of a message that's refused. That must end too.
	http.NewResponseController(w).SetReadDeadline(q.began.Add(s.receive))
	http.NewResponseController(w).SetWriteDeadline(q.began.Add(s.Longest + 30*time.Second))

	reply, no := s.answer(ctx, w, r, q)
	status, size := http.StatusOK, 0
	why := ""
	if no != nil {
		s.decided(q, no)
		status, size = no.write(w)
		why = no.why
	} else {
		size = writeBody(w, status, reply)
	}
	org, agent := "", ""
	if q.known {
		org = q.org
	}
	if q.user != nil {
		agent = q.agent
	}
	took := time.Since(q.began)
	s.Metrics.Ended(org, agent, q.operation, name(no), took, q.added)
	s.Log.Info("a request", "org", org, "agent", agent, "sandbox", q.sandbox, "trace", q.trace, "status", status, "answer", name(no), "why", why,
		"took", took.Round(time.Millisecond).String(), "received", q.size, "sent", size)
}

func name(no *refusal) string {
	if no == nil {
		return ""
	}
	return no.answer
}

// answer takes the steps, one after another. Nothing before step 2 tells the caller which Orgs and agents there are.
func (s *Server) answer(ctx context.Context, w http.ResponseWriter, r *http.Request, q *request) ([]byte, *refusal) {
	q.parse(r)

	// 1. A fresh view.
	var how *view.SignIn
	var agent *v1alpha1.Agent
	several := false
	if err := s.Look(func(n view.Now) error {
		if o := n.Org(q.org); o != nil {
			q.known, how, agent, several = true, n.SignIn(q.org), n.Agent(q.org, q.agent), n.Orgs() > 1
		}
		return nil
	}); err != nil {
		return nil, &refusal{answer: view.NotReady, why: "old view"}
	}

	// 2. The token.
	audience := ""
	if agent != nil {
		audience = agent.Status.Audience
	}
	user, err := s.Check(r, how, audience)
	if err != nil {
		no := &refusal{answer: notSignedIn}
		if e, ok := errors.AsType[*tokens.NotSignedIn](err); ok {
			no.why = e.Why
		}
		return nil, no
	}
	q.user = user

	// 3. The limits.
	done, wait := s.limits.take(caller{q.org, q.agent, user.ID}, several, time.Now())
	if done == nil {
		return nil, &refusal{answer: sandboxes.LimitReached, why: "user or replica", wait: wait}
	}
	defer done()
	defer s.Metrics.Begins(q.org)()

	// 4. The role. 5. A Hold. The agent is the one that the token was checked for.
	var no *refusal
	var org types.UID
	if err := s.Look(func(n view.Now) error {
		if p := n.Policy(q.org); p != nil {
			q.policy = p.Hash
		}
		o, a := n.Org(q.org), n.Agent(q.org, q.agent)
		if a == nil || a.UID != agent.UID {
			no = &refusal{answer: view.NotReady, why: "deleted"}
		} else if d := n.Denied(q.org, q.agent, user.Roles); d != nil {
			no = &refusal{answer: d.Answer, why: "policy"}
		} else if d := n.Stopped(q.org, q.agent); d != nil {
			no = &refusal{answer: d.Answer, hold: d.Hold, why: "stopped"}
		} else if a.Spec.Archetype != "service" {
			no = &refusal{answer: view.NotReady, why: "archetype"}
		} else if number(a) == 0 {
			no = &refusal{answer: view.NotReady, why: "no revision"}
		} else if q.operation == send && o.Spec.Audit != nil {
			no = &refusal{answer: view.NotReady, why: "audit"} // 7. there's no audit service yet
		}
		agent = a
		if o != nil {
			org = o.UID
		}
		return nil
	}); err != nil {
		return nil, &refusal{answer: view.NotReady, why: "old view"}
	} else if no != nil {
		return nil, no
	}

	if q.operation == readCard {
		b, err := cardText(agent, "https://"+s.Host+"/"+q.org+"/"+q.agent, how.Issuer)
		if err != nil {
			return nil, &refusal{answer: view.NotReady, why: "card"}
		}
		return b, nil
	}
	if no := nothingHere(r, q); no != nil {
		return nil, no
	}

	// 6. The message.
	text, conversation, err := message.Read(r, func(own string) string { return s.Context(string(org), string(agent.UID), user.ID, own) })
	if err != nil {
		no := &refusal{answer: message.BadMessage}
		if e, ok := errors.AsType[*message.Refused](err); ok {
			no.answer, no.why = e.Answer, e.Why
		}
		return nil, no
	}
	q.size = len(text)

	// 8. to 10. are in Send, and so is the last look.
	expires := q.began.Add(s.Longest)
	reply, err := s.Send(ctx, sandboxes.Request{Org: q.org, Agent: q.agent, UID: agent.UID, SignIn: how, Roles: user.Roles, Message: text, Context: conversation,
		Headers: func(atespace, sandbox string) (http.Header, error) {
			q.sandbox, q.added = sandbox, time.Since(q.began)
			id, err := s.ID(Asks{Sandbox: atespace + "/" + sandbox, Token: user.Token, Trace: q.trace, Expires: expires, Org: string(org), Agent: string(agent.UID), Policy: q.policy})
			if err != nil {
				return nil, err
			}
			h := http.Header{requestid.Header: {id}, "Traceparent": {"00-" + q.trace + "-" + newID(8) + "-01"}, "A2a-Version": {version},
				// Without this, Envoy in Substrate's router ends 99 of 100 traceparents with 00, by its own sampling. Then the agent sends no traces.
				"X-Client-Trace-Id": {q.trace}}
			if l := r.Header.Get("Accept-Language"); l != "" && len(l) <= maxLanguage {
				h.Set("Accept-Language", l)
			}
			return h, nil
		}})
	if err != nil {
		no := &refusal{answer: view.NotReady}
		if e, ok := errors.AsType[*sandboxes.Refused](err); ok {
			no = &refusal{answer: e.Answer, hold: e.Hold, word: e.Word, why: e.Why}
		}
		return nil, no
	}
	return reply, nil
}

const (
	send        = "message:send"
	readCard    = "card"
	maxLanguage = 256
)

// label is the form of an Org's name and an Agent's. So no other spelling of an address reaches one, such as with %2F, "..", or two slashes.
var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// parse takes the address apart. A bad one names no Org, so no token is good for it.
func (q *request) parse(r *http.Request) {
	parts := strings.SplitN(r.URL.EscapedPath(), "/", 4)
	if len(parts) != 4 || parts[0] != "" || !label.MatchString(parts[1]) || !label.MatchString(parts[2]) {
		return
	}
	q.org, q.agent, q.rest = parts[1], parts[2], parts[3]
	switch r.Method + " " + q.rest {
	case "POST message:send":
		q.operation = send
	case "GET .well-known/agent-card.json":
		q.operation = readCard
	}
}

// nothingHere is the answer to all that isn't a message in A2A 1.0.
func nothingHere(r *http.Request, q *request) *refusal {
	tasks := q.rest == "tasks" && r.Method == http.MethodGet
	task := strings.HasPrefix(q.rest, "tasks/") && len(q.rest) > len("tasks/")
	stream := q.rest == "message:stream" && r.Method == http.MethodPost
	extended := q.rest == "extendedAgentCard" && r.Method == http.MethodGet
	if q.operation != send && !tasks && !task && !stream && !extended {
		return &refusal{answer: notFound}
	}
	named := r.Header.Values("A2A-Version")
	if len(named) == 0 {
		named = r.URL.Query()["A2A-Version"] // A2A allows this too
	}
	switch {
	case len(named) != 1 || named[0] != version:
		return &refusal{answer: versionNotKnown}
	case task:
		return &refusal{answer: taskNotFound}
	case q.operation != send:
		return &refusal{answer: unsupported}
	}
	return nil
}

// decided writes an entry of the decision log, if the refusal is about a right.
func (s *Server) decided(q *request, no *refusal) {
	if !kinds[no.answer].decision {
		return
	}
	e := struct {
		Log       string    `json:"log"`
		Time      time.Time `json:"time"`
		Org       string    `json:"org,omitempty"`
		Agent     string    `json:"agent,omitempty"`
		User      string    `json:"user,omitempty"`
		Operation string    `json:"operation,omitempty"`
		Decision  string    `json:"decision"`
		Reason    string    `json:"reason"`
		Policy    string    `json:"policy,omitempty"`
		Trace     string    `json:"trace"`
		Count     int       `json:"count"`
	}{Log: "decision", Time: time.Now().UTC(), Operation: q.operation, Decision: "refused", Reason: no.answer, Policy: q.policy, Trace: q.trace, Count: 1}
	if q.known {
		e.Org = q.org
	}
	if q.user != nil { // without a good token, nothing in the address can be trusted
		e.Agent, e.User = q.agent, q.user.ID
	}
	b, _ := json.Marshal(e)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.Decisions.Write(append(b, '\n')); err != nil {
		s.Log.Error("the decision log can't be written", "error", err)
	}
}

func newID(size int) string {
	b := make([]byte, size)
	rand.Read(b) // it never fails
	return hex.EncodeToString(b)
}
