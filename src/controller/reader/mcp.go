package reader

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// This asks an MCP server which tools it offers (tools/list). It keeps every rule of a read of a document: the check of the address, one IP
// address for all requests, no redirect, no proxy, no credential, and 10 seconds and 5 MiB for the whole read. Only names that were asked for
// go further, and nothing that the server wrote.
//
// The protocol has two forms, and the reader speaks both, over Streamable HTTP only:
//   - since version 2026-07-28, one request is enough;
//   - up to 2025-11-25, a client first sends `initialize` and a notification, and can get a session.
//
// The reader tries the first. An error that isn't one of the new form's own shows a server of the old form.
// https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http#backward-compatibility

// modern is the version of the new form. legacy are those of the old one, with the newest first: `initialize` offers that one. Version 2024-11-05
// has another transport, which the reader doesn't speak.
const modern = "2026-07-28"

var legacy = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

// The errors by which a server shows that it speaks the new form.
const (
	headerMismatch     = -32020
	missingCapability  = -32021
	unsupportedVersion = -32022
	methodNotFound     = -32601 // with the status 404 only: servers of the old form use this code too
)

const (
	mostPages   = 64          // the most pages of a list
	mostSession = 1 << 10     // the most bytes of a session's id: it goes back with each request
	longestEnd  = time.Second // for the request that ends a session
)

// ReadTools answers which of the question's operations are tools of the MCP server at its address. It takes 10 seconds at most.
func (r *Reader) ReadTools(ctx context.Context, q Question) Answer {
	return r.answer(ctx, q, r.readTools)
}

func (r *Reader) readTools(ctx context.Context, q Question) (Answer, error) {
	none := Answer{}
	at, ip, err := r.check(ctx, q.Address, q.Org, "address")
	if err != nil {
		return none, err
	}
	return r.toolsAt(ctx, q, at, ip)
}

// toolsAt is readTools for an address that was checked.
func (r *Reader) toolsAt(ctx context.Context, q Question, at *url.URL, ip netip.Addr) (Answer, error) {
	none := Answer{}
	t := &talk{r: r, at: at, ip: ip, left: largest}
	names, err := t.tools(ctx)
	if err != nil {
		return none, errUnread
	}
	offered := map[string]int{}
	for _, n := range names {
		offered[n]++
	}
	var found []string
	for _, o := range q.Operations {
		if offered[o] > 1 { // nobody could tell which one was approved
			return none, refusal{which: "tools", why: "duplicate", operation: o}
		}
		if offered[o] == 1 && !slices.Contains(found, o) {
			found = append(found, o)
		}
	}
	slices.Sort(found)
	return Answer{Found: found}, nil
}

// talk is the requests of one read, to one IP address.
type talk struct {
	r       *Reader
	at      *url.URL
	ip      netip.Addr
	left    int64  // the bytes that the server may still send, in all answers together
	id      int    // of the last request
	version string // of the old form, once it's agreed. Empty for the new form
	session string // of the old form, if the server gave one
}

// message is a JSON-RPC message from the server.
type message struct {
	version, method string
	id              json.RawMessage
	result          json.RawMessage
	failed          *failure
}

type failure struct {
	code      int
	supported []string // for unsupportedVersion
}

func (m *message) UnmarshalJSON(b []byte) error {
	return exactly(b, map[string]any{"jsonrpc": &m.version, "method": &m.method, "id": &m.id, "result": &m.result, "error": &m.failed})
}

func (f *failure) UnmarshalJSON(b []byte) error {
	var data json.RawMessage
	if err := exactly(b, map[string]any{"code": &f.code, "data": &data}); err != nil {
		return err
	}
	// Other errors can have anything here.
	if f.code == unsupportedVersion && exactly(data, map[string]any{"supported": &f.supported}) != nil {
		f.supported = nil
	}
	return nil
}

// page is one answer to tools/list.
type page struct {
	kind  *string // resultType, of the new form
	tools []tool
	next  *string // an empty one is a cursor too
}

type tool struct{ name *string }

func (p *page) UnmarshalJSON(b []byte) error {
	return exactly(b, map[string]any{"resultType": &p.kind, "tools": &p.tools, "nextCursor": &p.next})
}

func (t *tool) UnmarshalJSON(b []byte) error { return exactly(b, map[string]any{"name": &t.name}) }

// tools gives the name of each tool of the server, as often as the server gives it.
func (t *talk) tools(ctx context.Context) ([]string, error) {
	status, m, _, err := t.ask(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	if isLegacy(status, m.failed) {
		defer t.end(ctx)
		if err := t.begin(ctx); err != nil {
			return nil, err
		}
		if status, m, _, err = t.ask(ctx, "tools/list", map[string]any{}); err != nil {
			return nil, err
		}
	}
	var names, cursors []string
	for range mostPages {
		if status != http.StatusOK || m.failed != nil {
			return nil, errUnread
		}
		var p page
		if err := json.Unmarshal(m.result, &p); err != nil || p.tools == nil || p.kind != nil && *p.kind != "complete" {
			return nil, errUnread
		}
		for _, one := range p.tools {
			if one.name == nil {
				return nil, errUnread
			}
			names = append(names, *one.name)
		}
		if p.next == nil {
			return names, nil
		}
		if slices.Contains(cursors, *p.next) { // the pages go in a circle
			return nil, errUnread
		}
		cursors = append(cursors, *p.next)
		if status, m, _, err = t.ask(ctx, "tools/list", map[string]any{"cursor": *p.next}); err != nil {
			return nil, err
		}
	}
	return nil, errUnread
}

// isLegacy is whether an answer to the first request shows a server of the old form.
func isLegacy(status int, f *failure) bool {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests:
		return false // it wants a sign-in, or no more requests. `initialize` changes nothing
	case f == nil:
		return status != http.StatusOK
	case f.code == unsupportedVersion:
		return !slices.Contains(f.supported, modern) && slices.ContainsFunc(f.supported, func(v string) bool { return slices.Contains(legacy, v) })
	case f.code == headerMismatch || f.code == missingCapability || f.code == methodNotFound && status == http.StatusNotFound:
		return false
	}
	return true
}

// begin agrees on a version of the old form, and keeps the session if there's one.
func (t *talk) begin(ctx context.Context) error {
	t.version = legacy[0]
	status, m, header, err := t.ask(ctx, "initialize", map[string]any{
		"protocolVersion": legacy[0], "capabilities": map[string]any{}, "clientInfo": client,
	})
	if err != nil {
		return err
	}
	id := header.Get("Mcp-Session-Id")
	if len(id) > mostSession || bytes.ContainsFunc([]byte(id), func(c rune) bool { return c < 0x21 || c > 0x7e }) {
		return errUnread
	}
	t.session = id
	var agreed string
	if status != http.StatusOK || m.failed != nil || exactly(m.result, map[string]any{"protocolVersion": &agreed}) != nil || !slices.Contains(legacy, agreed) {
		return errUnread
	}
	t.version = agreed
	return t.post(ctx, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, "", func(a *http.Response) error {
		if a.StatusCode < 200 || a.StatusCode > 299 {
			return errUnread
		}
		return nil
	})
}

// end ends the session, if there's one and there's time. A server may refuse this, and nothing depends on it.
func (t *talk) end(ctx context.Context) {
	if t.session == "" || ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, longestEnd)
	defer cancel()
	q, err := http.NewRequestWithContext(ctx, http.MethodDelete, t.at.String(), nil)
	if err != nil {
		return
	}
	t.oldHeaders(q)
	_ = t.r.send(ctx, t.at, t.ip, q, &t.left, func(*http.Response) error { return nil })
}

// client is who the reader says it is.
var client = map[string]any{"name": "loopstrata-reader", "version": "1"}

// ask sends a request, and gives the status and the answer. With a status of 4xx, the answer is empty if it can't be read. Each other status
// than 200 and 4xx is an error, a redirect too.
func (t *talk) ask(ctx context.Context, method string, params map[string]any) (status int, m message, header http.Header, err error) {
	t.id++
	if t.version == "" {
		params["_meta"] = map[string]any{
			"io.modelcontextprotocol/protocolVersion":    modern,
			"io.modelcontextprotocol/clientInfo":         client,
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		}
	}
	err = t.post(ctx, map[string]any{"jsonrpc": "2.0", "id": t.id, "method": method, "params": params}, method, func(a *http.Response) error {
		status, header = a.StatusCode, a.Header
		if status >= 400 && status <= 499 {
			// Only whether it's an error of the new form counts here, so its id doesn't.
			if json.NewDecoder(a.Body).Decode(&m) != nil {
				m = message{}
			}
			return nil
		}
		if status != http.StatusOK {
			return errUnread
		}
		var err error
		m, err = t.answerOf(a)
		return err
	})
	return status, m, header, err
}

// post sends one message.
func (t *talk) post(ctx context.Context, what map[string]any, method string, use func(*http.Response) error) error {
	body, err := json.Marshal(what)
	if err != nil {
		return err
	}
	q, err := http.NewRequestWithContext(ctx, http.MethodPost, t.at.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("Accept", "application/json, text/event-stream")
	switch {
	case t.version == "":
		q.Header.Set("Mcp-Protocol-Version", modern)
		q.Header.Set("Mcp-Method", method)
	case method != "initialize": // that one has the version in its body
		t.oldHeaders(q)
	}
	return t.r.send(ctx, t.at, t.ip, q, &t.left, use)
}

func (t *talk) oldHeaders(q *http.Request) {
	q.Header.Set("Mcp-Protocol-Version", t.version)
	if t.session != "" {
		q.Header.Set("Mcp-Session-Id", t.session)
	}
}

// answerOf finds the answer to the last request, in JSON or in a stream of events.
func (t *talk) answerOf(a *http.Response) (message, error) {
	kind, _, err := mime.ParseMediaType(a.Header.Get("Content-Type"))
	if err != nil {
		return message{}, errUnread
	}
	switch kind {
	case "application/json":
		b, err := io.ReadAll(a.Body)
		if err != nil {
			return message{}, err
		}
		m, ours, err := t.isAnswer(b)
		if err != nil || !ours {
			return message{}, errUnread
		}
		return m, nil
	case "text/event-stream":
		return t.fromEvents(bufio.NewReader(a.Body))
	}
	return message{}, errUnread
}

// isAnswer reads a message, and says whether it's the answer to the last request. An answer to another request is an error. A notification or
// a request of the server is neither: the reader does nothing for a server.
func (t *talk) isAnswer(b []byte) (message, bool, error) {
	var m message
	if err := json.Unmarshal(b, &m); err != nil || m.version != "2.0" {
		return message{}, false, errUnread
	}
	if m.method != "" {
		return message{}, false, nil
	}
	if string(m.id) != strconv.Itoa(t.id) {
		return message{}, false, errUnread
	}
	return m, true, nil
}

// fromEvents reads events until one is the answer. What the server sends after it isn't read. The reader doesn't come back for an answer when
// a server ends the stream early, as version 2025-11-25 lets it do.
func (t *talk) fromEvents(from *bufio.Reader) (message, error) {
	var data []byte
	event := ""
	for {
		line, err := from.ReadBytes('\n')
		if err != nil {
			return message{}, err
		}
		line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r"))
		if len(line) > 0 {
			field, value, _ := bytes.Cut(line, []byte(":")) // a comment has an empty field
			value = bytes.TrimPrefix(value, []byte(" "))
			switch string(field) {
			case "data":
				data = append(append(data, value...), '\n')
			case "event":
				event = string(value)
			}
			continue
		}
		// An empty line ends an event. One without data only keeps the connection open, or gives an id.
		if len(bytes.TrimSpace(data)) > 0 && (event == "" || event == "message") {
			if m, ours, err := t.isAnswer(data); err != nil || ours {
				return m, err
			}
		}
		data, event = nil, ""
	}
}
