// Package serve is the path of an agent's call. docs/IDENTITY-BROKER.md#the-order-of-the-checks has the design, and its steps have numbers here.
package serve

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"loopstrata.org/broker/exchange"
	"loopstrata.org/broker/metrics"
	"loopstrata.org/broker/proof"
	"loopstrata.org/broker/view"
	"loopstrata.org/controller/routes"
	"loopstrata.org/requestid"
)

// Settings are docs/IDENTITY-BROKER.md#limits.
type Settings struct {
	PerSandbox int   // calls under way
	PerReplica int   // calls under way
	Memory     int64 // for the bodies of all calls under way, in bytes. An Org gets half of it if there are several
	Body       int64 // the largest one
}

// Good says whether it can start with these.
func (s Settings) Good() error {
	if s.PerSandbox < 1 || s.PerReplica < 1 || s.Body < 1 || s.Memory/2 < s.Body {
		return errors.New("each limit is at least 1, and the memory has room for two of the largest bodies")
	}
	return nil
}

// The paths of MODEL_URL and MCP_URL.
const (
	modelPath = "/model/"
	toolPath  = "/mcp"
)

// Server answers agents. The functions are those of the other packages.
type Server struct {
	Settings
	Look  func(func(view.Now)) error
	Proof func(ctx context.Context, token string) (proof.Sandbox, string)
	Open  func(text string, by requestid.Caller, now time.Time) (*requestid.ID, error)
	User  func(exchange.For) (string, error)
	Token func(context.Context, exchange.For) (string, error)
	// Gateways calls them. It follows no redirect, uses no proxy, and asks for no compression.
	Gateways http.RoundTripper
	Log      *slog.Logger
	// Decisions gets the decision log: docs/DRIVERS.md#the-decision-log.
	Decisions io.Writer
	Metrics   *metrics.Metrics // nil in some tests

	receive time.Duration // how long a whole body may take. 30 seconds if zero: only tests have another
	once    sync.Once
	limits  *limits
	mu      sync.Mutex // one entry of the decision log at a time
}

// call is what's known of one so far.
type call struct {
	began   time.Time
	sandbox proof.Sandbox // empty without a good proof
	agent   *view.Agent
	id      *requestid.ID // nil until it's good
	user    string
	parent  string // the traceparent for the gateway
	gateway string // models or tools, by the path
	model   string
	body    []byte
	added   time.Duration // until it was sent to the gateway. Zero if it never was
	sent    int64
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.once.Do(func() {
		if s.limits = newLimits(s.Settings); s.receive == 0 {
			s.receive = 30 * time.Second
		}
	})
	c := &call{began: time.Now()}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	conn := http.NewResponseController(w)
	conn.SetReadDeadline(c.began.Add(s.receive))
	conn.SetWriteDeadline(c.began.Add(s.receive + 30*time.Second)) // until the id says how long the call may take

	status, no := s.pass(w, r, c)
	if no != nil {
		s.decided(c, no)
		status = no.write(w)
	}
	took := time.Since(c.began)
	org, agent := "", ""
	if c.agent != nil {
		org, agent = c.agent.Org.Org, c.agent.Name
	}
	s.Metrics.Ended(metrics.Call{Org: org, Agent: agent, Gateway: c.gateway, Answer: no.name(), Why: no.reason(), Status: status, Took: took, Added: c.added})
	s.Log.Info("a call", "sandbox", name(c.sandbox), "trace", c.trace(), "model", c.model, "status", status, "answer", no.name(), "why", no.reason(),
		"took", took.Round(time.Millisecond).String(), "received", len(c.body), "sent", c.sent)
	if no == nil && status == 0 { // the answer broke off. The agent must see that, and not take it for the end
		panic(http.ErrAbortHandler)
	}
}

func name(s proof.Sandbox) string {
	if s.Name == "" {
		return ""
	}
	return s.String()
}

func (c *call) trace() string {
	if c.id == nil {
		return ""
	}
	return c.id.Trace
}

// pass takes the steps, one after another. The status is the gateway's, or 0 if its answer broke off.
func (s *Server) pass(w http.ResponseWriter, r *http.Request, c *call) (int, *refusal) {
	// 1. The form: nothing here needs a key.
	path := r.URL.EscapedPath()
	tools := path == toolPath
	wants, isModel := strings.CutPrefix(path, modelPath)
	if !tools && !isModel {
		return 0, &refusal{notFound, "path"}
	}
	c.gateway = "models"
	if tools {
		c.gateway = "tools"
	}
	if r.Method != http.MethodPost && !(tools && (r.Method == http.MethodGet || r.Method == http.MethodDelete)) {
		return 0, &refusal{badMethod, "method"}
	}
	if why := wrongHeaders(r); why != "" || r.URL.RawQuery != "" {
		return 0, &refusal{badRequest, why}
	}
	sent, ok := secret(r.Header, "Authorization", proofSize)
	token, bearer := strings.CutPrefix(sent, "Bearer ")
	if !ok || !bearer {
		return 0, &refusal{notSignedIn, "no proof"}
	}
	text, ok := secret(r.Header, requestid.Header, idSize)
	if !ok {
		return 0, &refusal{notSignedIn, "no id"}
	}

	// 2. The proof: which sandbox calls.
	box, why := s.Proof(r.Context(), token)
	if why != "" {
		return 0, &refusal{notSignedIn, why}
	}
	c.sandbox = box

	// 3. The view: whose sandbox that is.
	several := false
	if err := s.Look(func(n view.Now) { c.agent, several = n.Find(box), n.Orgs() > 1 }); err != nil {
		return 0, &refusal{notReady, "old view"}
	}
	if c.agent == nil {
		return 0, &refusal{notSignedIn, "sandbox"}
	}
	org := c.agent.Org

	// 4. The id: its signature first, then what's sealed in it.
	id, err := s.Open(text, requestid.Caller{Sandbox: box.String(), Org: string(org.OrgUID), Agent: string(c.agent.Agent.UID)}, time.Now())
	if err != nil {
		no := &refusal{notSignedIn, "id"}
		if e, ok := errors.AsType[*requestid.Refused](err); ok {
			no.why = "id's " + e.Why
		}
		return 0, no
	}
	wanted := exchange.For{Org: org.Org, Agent: c.agent.Name, OrgUID: org.OrgUID, UID: c.agent.Agent.UID, Token: id.Token, Expires: time.Unix(id.Expires, 0),
		Issuer: org.Issuer, User: org.User, Audience: c.agent.Agent.Audience, Credential: c.agent.Credential}
	user, err := s.User(wanted)
	if err != nil {
		return 0, refusalOf(err)
	}
	c.id, c.user = id, user
	if c.parent, ok = traceparent(r.Header, id.Trace); !ok {
		return 0, &refusal{badRequest, "trace"}
	}

	// 5. A Hold, and the audit.
	if no := s.stopped(c); no != nil {
		return 0, no
	}
	if org.Audit {
		return 0, &refusal{notRecorded, "no audit service"}
	}

	// 6. The limits. From here on, the call ends when its id does.
	done := s.limits.take(org.Org, box.String(), several)
	if done == nil {
		return 0, &refusal{limitReached, "calls"}
	}
	defer done()
	defer s.Metrics.Begins(org.Org)()
	ctx, cancel := context.WithDeadline(r.Context(), wanted.Expires)
	defer cancel()
	conn := http.NewResponseController(w)
	conn.SetWriteDeadline(wanted.Expires.Add(5 * time.Second))

	// 7. The body, and where the call goes.
	free, no := s.read(w, r, c, several)
	if no != nil {
		return 0, no
	}
	defer free()                      // not before the answer ends: until then the request to the gateway can hold the body
	conn.SetReadDeadline(time.Time{}) // Go goes on reading, to see if the agent goes away
	to, calls := "", false
	if tools {
		if org.Tools == nil {
			return 0, &refusal{notReady, "no tool gateway"}
		}
		wanted.Gateway, to = org.Tools.Gateway, org.Tools.URL
		if calls, ok = toolCall(r.Method, c.body); !ok {
			return 0, &refusal{badRequest, "body"}
		}
	} else {
		if org.Models == nil {
			return 0, &refusal{notReady, "no model gateway"}
		}
		if c.model, ok = modelOf(c.body); !ok {
			return 0, &refusal{badRequest, "model"}
		}
		m, there := org.Models.Models[c.model]
		if !there { // no agent of the Org has it, so no gateway serves it. The gateway decides about the others
			return 0, &refusal{notGranted, "model"}
		}
		if wants != m.Call && wants != "v1/"+m.Call {
			return 0, &refusal{notFound, "path"}
		}
		wanted.Gateway, to = org.Models.Gateway, m.URL
	}

	// 8. The token.
	with, err := s.Token(ctx, wanted)
	if err != nil {
		return 0, refusalOf(err)
	}

	// 9. The last look: the exchange took a while.
	if no := s.stopped(c); no != nil {
		return 0, no
	}
	return s.forward(ctx, w, r, c, to, with, calls)
}

// stopped says why the agent may make no call now. It's nil if nothing stops it.
func (s *Server) stopped(c *call) (no *refusal) {
	if err := s.Look(func(n view.Now) {
		if now := n.Find(c.sandbox); now == nil || now.Agent != c.agent.Agent || now.Org.OrgUID != c.agent.Org.OrgUID || now.Org.Audit != c.agent.Org.Audit {
			no = &refusal{notSignedIn, "agent changed"}
		} else if n.Held(c.agent.Org.Org, c.agent.Name, c.id.Eval == "candidate") {
			no = &refusal{held, "hold"}
		}
	}); err != nil {
		return &refusal{notReady, "old view"}
	}
	return no
}

// read takes the whole body, since the broker must know the model or the method before it sends anything. free gives its memory back.
func (s *Server) read(w http.ResponseWriter, r *http.Request, c *call, several bool) (free func(), _ *refusal) {
	if r.Method != http.MethodPost {
		if r.ContentLength != 0 {
			return nil, &refusal{badRequest, "body"}
		}
		return func() {}, nil
	}
	size := r.ContentLength
	if size > s.Body {
		return nil, &refusal{tooLarge, "body"}
	}
	if size < 0 {
		size = s.Body
	}
	if free = s.limits.hold(c.agent.Org.Org, size, several); free == nil {
		return nil, &refusal{limitReached, "memory"}
	}
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.Body))
	if err != nil {
		free()
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return nil, &refusal{tooLarge, "body"}
		}
		return nil, &refusal{badRequest, "body"}
	}
	c.body = b
	return free, nil
}

// modelName is a Model's name: a DNS label.
var modelName = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)

// modelOf is the Model that a call names. The body must be one JSON object without two members of the same name: the gateway could take the other one.
func modelOf(body []byte) (string, bool) {
	var b struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &b) != nil || !modelName.MatchString(b.Model) {
		return "", false
	}
	return b.Model, true
}

// toolCall says whether a request calls a tool. A list of requests, which old versions of MCP had, is refused.
func toolCall(method string, body []byte) (calls, ok bool) {
	if method != http.MethodPost {
		return false, true
	}
	var b struct {
		Method string `json:"method"`
	}
	if !isObject(body) || json.Unmarshal(body, &b) != nil {
		return false, false
	}
	return b.Method == "tools/call", true // without a method, it's an answer to the server
}

func isObject(body []byte) bool { return jsontext.Value(body).Kind() == '{' }

// forward makes a new request to the gateway, and passes its answer on as it comes.
func (s *Server) forward(ctx context.Context, w http.ResponseWriter, r *http.Request, c *call, to, token string, calls bool) (int, *refusal) {
	u, err := routes.Address(to)
	if err != nil {
		return 0, &refusal{notReady, "gateway's address"}
	}
	var body io.Reader
	if r.Method == http.MethodPost {
		body = bytes.NewReader(c.body)
	}
	out, err := http.NewRequestWithContext(ctx, r.Method, u.String(), body)
	if err != nil {
		return 0, &refusal{notReady, "gateway's address"}
	}
	for _, name := range passed {
		if v := r.Header.Values(name); len(v) > 0 {
			out.Header[http.CanonicalHeaderKey(name)] = v
		}
	}
	out.Header.Set("Authorization", "Bearer "+token)
	out.Header.Set("Traceparent", c.parent)
	out.Header.Set("User-Agent", "loopstrata-broker")
	if calls {
		out.Header.Set(ToolCall, "true")
	}
	c.added = time.Since(c.began)
	a, err := s.Gateways.RoundTrip(out)
	if err != nil {
		return 0, &refusal{noAnswer, "no answer"} // not the error: it has the address
	}
	defer a.Body.Close()
	if a.StatusCode < 200 || a.StatusCode >= 300 && a.StatusCode < 400 {
		return 0, &refusal{noAnswer, "a redirect"}
	}
	for _, name := range answered {
		if v := a.Header.Values(name); len(v) == 1 {
			w.Header().Set(name, v[0])
		}
	}
	w.WriteHeader(a.StatusCode)
	conn := http.NewResponseController(w)
	conn.Flush() // the headers, also if the first piece takes long
	piece := make([]byte, 32<<10)
	for {
		n, err := a.Body.Read(piece)
		if n > 0 {
			m, wrong := w.Write(piece[:n])
			c.sent += int64(m)
			if wrong != nil || conn.Flush() != nil {
				return 0, nil
			}
		}
		if err == io.EOF {
			return a.StatusCode, nil
		} else if err != nil {
			return 0, nil
		}
	}
}
