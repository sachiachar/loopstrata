package serve

import (
	"encoding/json/v2"
	"errors"
	"net/http"
	"time"

	"loopstrata.org/broker/exchange"
)

// refusal is an answer that isn't the gateway's. docs/IDENTITY-BROKER.md#what-it-answers-when-it-refuses
type refusal struct {
	answer string
	why    string // for the logs only. One of a few fixed words
}

const (
	notSignedIn  = exchange.NotSignedIn // each failure of the proof or the id. The agent never learns which
	held         = "Held"
	notGranted   = "NotGranted"
	limitReached = exchange.LimitReached
	notReady     = exchange.NotReady
	notRecorded  = "NotRecorded"
	noAnswer     = "NoAnswer"
	badRequest   = "BadRequest"
	badMethod    = "MethodNotAllowed"
	notFound     = "NotFound"
	tooLarge     = "TooLarge"
)

var codes = map[string]int{notSignedIn: 403, held: 403, notGranted: 403, limitReached: 429, notReady: 503, notRecorded: 503, noAnswer: 502,
	badRequest: 400, badMethod: 405, notFound: 404, tooLarge: 413}

// decisions are those about a right, for the decision log.
var decisions = map[string]bool{notSignedIn: true, held: true, notGranted: true, limitReached: true}

func refusalOf(err error) *refusal {
	if e, ok := errors.AsType[*exchange.Refused](err); ok {
		return &refusal{e.Answer, e.Why}
	}
	return &refusal{noAnswer, "the call ended"} // the id expired, or the agent went away
}

func (r *refusal) name() string {
	if r == nil {
		return ""
	}
	return r.answer
}

func (r *refusal) reason() string {
	if r == nil {
		return ""
	}
	return r.why
}

func (r *refusal) write(w http.ResponseWriter) int {
	code := codes[r.answer]
	w.Header().Set("Content-Type", "application/json")
	if code == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", "1")
	}
	if r.answer == badMethod {
		w.Header().Set("Allow", "POST")
	}
	w.WriteHeader(code)
	w.Write([]byte(`{"error":"` + r.answer + `"}`))
	return code
}

// decided writes an entry of the decision log, if the refusal is about a right.
func (s *Server) decided(c *call, no *refusal) {
	if !decisions[no.answer] {
		return
	}
	e := struct {
		Log      string    `json:"log"`
		Time     time.Time `json:"time"`
		Org      string    `json:"org,omitempty"`
		Agent    string    `json:"agent,omitempty"`
		User     string    `json:"user,omitempty"`
		Model    string    `json:"model,omitempty"`
		Sandbox  string    `json:"sandbox,omitempty"`
		Decision string    `json:"decision"`
		Reason   string    `json:"reason"`
		Why      string    `json:"why"`
		Policy   string    `json:"policy,omitempty"`
		Trace    string    `json:"trace,omitempty"`
		Count    int       `json:"count"`
	}{Log: "decision", Time: time.Now().UTC(), Sandbox: name(c.sandbox), Model: c.model, Decision: "refused", Reason: no.answer, Why: no.why, Trace: c.trace(), Count: 1}
	if c.agent != nil { // the proof is good
		e.Org = c.agent.Org.Org
	}
	if no.answer != notSignedIn {
		e.Agent, e.User, e.Policy = c.agent.Name, c.user, c.id.Policy
	}
	b, err := json.Marshal(e)
	if err == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		_, err = s.Decisions.Write(append(b, '\n'))
	}
	if err != nil {
		s.Log.Error("the decision log can't be written", "error", err)
	}
}
