package serve

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/proxy/message"
	"loopstrata.org/proxy/sandboxes"
	"loopstrata.org/proxy/view"
)

// refusal is an answer without a reply. docs/AGENT-PROXY.md#what-it-answers-when-it-refuses
type refusal struct {
	answer string
	hold   *v1alpha1.Hold
	word   string // the agent's own error
	why    string // for the log. One of a few fixed words
	wait   time.Duration
}

const (
	notSignedIn = "NotSignedIn"
	// The next four aren't in the table of refusals: they say that there's nothing at this address.
	notFound        = "NotFound"
	unsupported     = "UnsupportedOperation"
	taskNotFound    = "TaskNotFound"
	versionNotKnown = "VersionNotSupported"
)

// kind is how an answer looks. The last three of the table mean that the message was sent, and their text says so.
type kind struct {
	code     int
	status   string // Google's name for the code, as A2A has it
	reason   string
	a2a      bool // the reason is A2A's, and not ours
	decision bool // about a right, so it's in the decision log
	text     string
}

const acted = " The message was sent, so the agent may have acted."

var kinds = map[string]kind{
	notSignedIn:            {401, "UNAUTHENTICATED", "NOT_SIGNED_IN", false, true, "This needs a valid token of a user, for this agent."},
	view.NotGranted:        {403, "PERMISSION_DENIED", "NOT_GRANTED", false, true, "The policy in force doesn't name this agent."},
	view.RoleMissing:       {403, "PERMISSION_DENIED", "ROLE_MISSING", false, true, "None of your roles may use this agent."},
	view.Held:              {403, "PERMISSION_DENIED", "HELD", false, true, "This agent is stopped."},
	sandboxes.LimitReached: {429, "RESOURCE_EXHAUSTED", "LIMIT_REACHED", false, true, "There are too many requests. Try again later."},
	message.BadMessage:     {400, "INVALID_ARGUMENT", "BAD_MESSAGE", false, false, "The message isn't as it must be."},
	message.TooLarge:       {413, "INVALID_ARGUMENT", "TOO_LARGE", false, false, "The message is too large."},
	view.NotReady:          {503, "UNAVAILABLE", "NOT_READY", false, false, "The agent isn't ready. The message wasn't sent."},
	sandboxes.Interrupted:  {502, "INTERNAL", "INTERRUPTED", false, false, "The request ended before the reply came." + acted},
	sandboxes.TooSlow:      {504, "DEADLINE_EXCEEDED", "TOO_SLOW", false, false, "The agent took too long." + acted},
	sandboxes.AgentFailed:  {502, "INTERNAL", "AGENT_FAILED", false, false, "The agent gave no good reply." + acted},
	notFound:               {404, "NOT_FOUND", "NOT_FOUND", false, false, "There's nothing at this address."},
	unsupported:            {400, "UNIMPLEMENTED", "UNSUPPORTED_OPERATION", true, false, "This agent doesn't support the operation."},
	taskNotFound:           {404, "NOT_FOUND", "TASK_NOT_FOUND", true, false, "This agent keeps no tasks."},
	versionNotKnown:        {400, "UNIMPLEMENTED", "VERSION_NOT_SUPPORTED", true, false, "This needs the header A2A-Version: 1.0."},
}

// write sends the refusal in A2A's form.
func (r *refusal) write(w http.ResponseWriter) (status, size int) {
	k := kinds[r.answer]
	more := map[string]string{}
	if r.hold != nil {
		more["holdReason"] = r.hold.Spec.Reason
	}
	if r.word != "" {
		more["agentError"] = r.word
	}
	domain := "loopstrata.org"
	if k.a2a {
		domain = "a2a-protocol.org"
	}
	if k.code == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	if k.code == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int((r.wait+time.Second-1)/time.Second))))
	}
	return k.code, writeJSON(w, k.code, map[string]any{"error": map[string]any{"code": k.code, "status": k.status, "message": k.text,
		"details": []any{map[string]any{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": k.reason, "domain": domain, "metadata": more}}}})
}

func writeJSON(w http.ResponseWriter, status int, v any) int {
	b, _ := json.Marshal(v)
	return writeBody(w, status, b)
}

func writeBody(w http.ResponseWriter, status int, b []byte) int {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	n, _ := w.Write(b)
	return n
}
