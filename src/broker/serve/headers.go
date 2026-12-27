package serve

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/requestid"
)

const (
	proofSize  = 8 << 10  // of Authorization
	idSize     = 12 << 10 // of the request's id
	headerSize = 4 << 10  // of each header that's passed on

	// ToolCall tells the tool gateway that a request calls a tool, and may take long. The broker reads that in the body. An agent can't send it.
	ToolCall = drivers.ToolCallHeader
)

// passed is what a gateway gets of an agent's headers, besides what the broker writes. A request to a gateway is a new one, so nothing else of the
// call reaches it.
var passed = []string{"Content-Type", "Accept", "Mcp-Session-Id", "Mcp-Protocol-Version", "Mcp-Method", "Mcp-Name", "Last-Event-ID"}

// answered is what an agent gets of a gateway's.
var answered = []string{"Content-Type", "Mcp-Session-Id", "Retry-After"}

// secret gives the one value of a header that proves something. Two values, or one with a comma, could mean two things to two readers.
func secret(h http.Header, name string, most int) (string, bool) {
	v := h.Values(name)
	if len(v) != 1 || v[0] == "" || len(v[0]) > most || !visible(v[0]) || strings.Contains(v[0], ",") {
		return "", false
	}
	return v[0], true
}

// visible says whether a text has only ASCII's visible characters and spaces.
func visible(s string) bool {
	return !strings.ContainsFunc(s, func(c rune) bool { return c < ' ' || c > '~' })
}

// wrongHeaders says what's wrong with the headers besides the two that prove something. What isn't named here doesn't matter: nobody reads it, and
// it isn't passed on. Substrate's egress gateway is an Envoy, and adds headers of its own, such as X-Forwarded-Proto.
func wrongHeaders(r *http.Request) string {
	if r.Header.Get("Upgrade") != "" {
		return "upgrade"
	}
	for name := range r.Header {
		if strings.HasPrefix(name, "Loopstrata-") && name != requestid.Header {
			return "a header of ours"
		}
	}
	for _, name := range passed {
		if v := r.Header.Values(name); len(v) > 1 && name != "Accept" || len(strings.Join(v, ", ")) > headerSize || !visible(strings.Join(v, "")) {
			return "a header's form"
		}
	}
	return ""
}

var trace = regexp.MustCompile(`^00-([0-9a-f]{32})-([0-9a-f]{16})-[0-9a-f]{2}$`)

// traceparent is the agent's own, if it's of the request's trace. Without one, the broker makes one, so that the gateway's part is in that trace too.
func traceparent(h http.Header, of string) (string, bool) {
	v := h.Values("Traceparent")
	if len(v) == 0 {
		b := make([]byte, 8)
		rand.Read(b) // it never fails
		return "00-" + of + "-" + hex.EncodeToString(b) + "-01", true
	}
	m := trace.FindStringSubmatch(v[0])
	if len(v) != 1 || m == nil || m[1] != of {
		return "", false
	}
	return v[0], true
}
