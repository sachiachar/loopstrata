package reader

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// mcpServer is a stand-in for an MCP server. It speaks one form of the protocol, and holds a client to it: a fault in a request is a failed test.
type mcpServer struct {
	t       *testing.T
	old     string // the version of the old form that it speaks. Empty for the new form
	session string // of the old form
	events  bool   // it answers with events
	before  string // events before each answer to tools/list
	pages   []string
	// wrong answers instead, if it gives true.
	wrong func(w http.ResponseWriter, method string, id json.RawMessage) bool

	mu  sync.Mutex
	got []string // each method, in order
}

func (s *mcpServer) methods() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.got)
}

func (s *mcpServer) serve(w http.ResponseWriter, q *http.Request) {
	note := func(m string) {
		s.mu.Lock()
		s.got = append(s.got, m)
		s.mu.Unlock()
	}
	for _, h := range []string{"Authorization", "Cookie", "Proxy-Authorization"} {
		if q.Header.Get(h) != "" {
			s.t.Errorf("the reader sent %s", h)
		}
	}
	if q.Method == http.MethodDelete {
		note("DELETE")
		if s.session == "" || q.Header.Get("Mcp-Session-Id") != s.session || q.Header.Get("Mcp-Protocol-Version") != s.old {
			s.t.Errorf("DELETE with %v", q.Header)
		}
		w.WriteHeader(http.StatusMethodNotAllowed) // a server may
		return
	}
	var m struct {
		JSONRPC, Method string
		ID              json.RawMessage
		Params          struct {
			Meta            map[string]any `json:"_meta"`
			Cursor          *string
			ProtocolVersion string
		}
	}
	if err := json.NewDecoder(q.Body).Decode(&m); err != nil || q.Method != http.MethodPost || m.JSONRPC != "2.0" {
		s.t.Errorf("%s: %v, %+v", q.Method, err, m)
	}
	if q.Header.Get("Content-Type") != "application/json" || q.Header.Get("Accept") != "application/json, text/event-stream" {
		s.t.Errorf("%s with %v", m.Method, q.Header)
	}
	version, fresh := q.Header.Get("Mcp-Protocol-Version"), m.Params.Meta != nil
	if fresh && (version != "2026-07-28" || m.Params.Meta["io.modelcontextprotocol/protocolVersion"] != version || q.Header.Get("Mcp-Method") != m.Method ||
		m.Params.Meta["io.modelcontextprotocol/clientInfo"] == nil || m.Params.Meta["io.modelcontextprotocol/clientCapabilities"] == nil) {
		s.t.Errorf("%s of the new form, with %v and %v", m.Method, q.Header, m.Params.Meta)
	}
	name := m.Method
	if fresh {
		name = "new " + name
	}
	note(name)
	if s.wrong != nil && s.wrong(w, name, m.ID) {
		return
	}
	switch {
	case s.old != "" && fresh:
		http.Error(w, "Bad Request: no session", http.StatusBadRequest)
		return
	case s.old == "" && !fresh:
		s.t.Errorf("%s of the old form, at a server of the new one", m.Method)
	case m.Method == "initialize":
		if m.Params.ProtocolVersion != "2025-11-25" {
			s.t.Errorf("it offers %q", m.Params.ProtocolVersion)
		}
		if s.session != "" {
			w.Header().Set("Mcp-Session-Id", s.session)
		}
		s.say(w, m.ID, fmt.Sprintf(`"result": {"protocolVersion": %q, "capabilities": {"tools": {}}, "serverInfo": {"name": "x", "version": "1"}}`, s.old), "")
		return
	case s.old != "" && (version != s.old || q.Header.Get("Mcp-Session-Id") != s.session):
		s.t.Errorf("%s with %v", m.Method, q.Header)
	}
	if m.Method == "notifications/initialized" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	page := 0
	if m.Params.Cursor != nil {
		if _, err := fmt.Sscanf(*m.Params.Cursor, "page %d", &page); err != nil {
			s.t.Errorf("cursor %q", *m.Params.Cursor)
		}
	}
	next := ""
	if page+1 < len(s.pages) {
		next = fmt.Sprintf(`, "nextCursor": "page %d"`, page+1)
	}
	kind := ""
	if s.old == "" {
		kind = `"resultType": "complete", `
	}
	s.say(w, m.ID, fmt.Sprintf(`"result": {%s"tools": [%s]%s}`, kind, s.pages[page], next), s.before)
}

func (s *mcpServer) say(w http.ResponseWriter, id json.RawMessage, what, before string) {
	body := fmt.Sprintf(`{"jsonrpc": "2.0", "id": %s, %s}`, id, what)
	if !s.events {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = io.WriteString(w, body)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, before+"event: message\r\nid: 7\r\ndata: "+body+"\r\n\r\n")
}

// offers is tools with these names, as a server writes them.
func offers(names ...string) string {
	var out []string
	for _, n := range names {
		out = append(out, fmt.Sprintf(`{"name": %q, "description": "the server's own text", "inputSchema": {"type": "object"}}`, n))
	}
	return strings.Join(out, ", ")
}

func (w *world) readTools(address string, operations ...string) Answer {
	w.t.Helper()
	a := w.reader.ReadTools(context.Background(), Question{Address: address, Org: "acme", Operations: operations})
	if a.Document != nil || a.Hash != "" || a.Server != "" {
		w.t.Errorf("%s: more than names: %+v", address, a)
	}
	return a
}

func unread(a Answer) bool { return a.Unread && a.Found == nil && a.Refused == "" }

// The reader finds the tools of a server in each version of the protocol. The list can be in JSON or in events, on one page or on
// several. It ends the session that it began.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestItFindsTheTools(t *testing.T) {
	first, second := offers("get_order", "list_orders"), offers("issue_refund", "other")
	// What a server may send before its answer: a comment, an event without data, a notification, and in the old form a request of its own.
	noise := ": hello\n\nid: 1\ndata:\n\nevent: message\ndata: {\"jsonrpc\": \"2.0\", \"method\": \"notifications/message\", \"params\": {}}\n\n" +
		"data: {\"jsonrpc\": \"2.0\", \"id\": 2, \"method\": \"sampling/createMessage\", \"params\": {}}\n\nevent: other\ndata: not ours\n\n"
	for _, old := range []string{"", "2025-11-25", "2025-06-18", "2025-03-26"} {
		for _, session := range []string{"", "session-1"} {
			for _, events := range []bool{false, true} {
				for _, pages := range [][]string{{first + ", " + second}, {first, "", second}} {
					if old == "" && session != "" {
						continue
					}
					t.Run(fmt.Sprintf("version %q, session %q, events %v, %d pages", old, session, events, len(pages)), func(t *testing.T) {
						w := newWorld(t)
						s := &mcpServer{t: t, old: old, session: session, events: events, before: noise, pages: pages}
						w.serve("mcp.example.net.", public, "443", true, s.serve)
						a := w.readTools("https://mcp.example.net/mcp?tenant=1", "list_orders", "issue_refund", "not_there", "get_order")
						if !slices.Equal(a.Found, []string{"get_order", "issue_refund", "list_orders"}) || a.Unread || a.Refused != "" {
							t.Errorf("%+v", a)
						}
						want := []string{"new tools/list"}
						each := "new tools/list"
						if old != "" {
							want = append(want, "initialize", "notifications/initialized", "tools/list")
							each = "tools/list"
						}
						for range len(pages) - 1 {
							want = append(want, each)
						}
						if session != "" {
							want = append(want, "DELETE")
						}
						if got := s.methods(); !slices.Equal(got, want) {
							t.Errorf("it sent %v, not %v", got, want)
						}
					})
				}
			}
		}
	}
}

// Every request of a read goes to the address that was checked, though the name leads elsewhere meanwhile.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestAnMCPServerWhoseAddressChanges(t *testing.T) {
	w := newWorld(t)
	s := &mcpServer{t: t, old: "2025-11-25", session: "s", pages: []string{offers("a"), offers("b")}}
	w.serve("mcp.example.net.", public, "443", true, s.serve)
	w.dns.setFunc("mcp.example.net.", func(asked int) records {
		if asked > 2 { // the A and the AAAA of the first look
			return records{addresses: []string{"10.96.0.1"}}
		}
		return records{addresses: []string{public}}
	})
	if a := w.readTools("https://mcp.example.net/", "a", "b"); !slices.Equal(a.Found, []string{"a", "b"}) {
		t.Errorf("%+v", a)
	}
	d := w.dials()
	if len(d) != 6 || slices.ContainsFunc(d, func(at string) bool { return at != public+":443" }) {
		t.Errorf("it connected to %v", d)
	}
}

// The rules for addresses are those of a document. Nothing is opened.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestMCPServersThatAreRefused(t *testing.T) {
	w := newWorld(t)
	w.dns.set("inside.example.net.", records{addresses: []string{"10.96.0.1"}})
	w.dns.set("metadata.example.net.", records{addresses: []string{"169.254.169.254"}})
	for address, why := range map[string]string{
		"http://orders.birch.svc:8080/mcp":     "name", // another Org's Service
		"https://kubernetes.default.svc/":      "name",
		"https://10.96.0.1/":                   "name",
		"http://mcp.example.net/":              "name", // http, which is for the Org's Services only
		"https://user:secret@mcp.example.net/": "name",
		"https://inside.example.net/mcp":       "private",
		"https://metadata.example.net/":        "private",
	} {
		if a := w.readTools(address, "x"); a.Refused != "address" || a.Why != why || a.Unread || a.Found != nil {
			t.Errorf("%s: %+v", address, a)
		}
	}
	if d := w.dials(); len(d) > 0 {
		t.Errorf("it connected to %v", d)
	}
}

// An MCP server in the Org's own namespace can be read with http.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestAnMCPServerOfTheOrg(t *testing.T) {
	w := newWorld(t)
	s := &mcpServer{t: t, pages: []string{offers("get_order")}}
	w.serve("orders.acme.svc.cluster.local.", "10.96.4.20", "8080", false, s.serve)
	if a := w.readTools("http://orders.acme.svc:8080/mcp", "get_order"); !slices.Equal(a.Found, []string{"get_order"}) {
		t.Errorf("%+v", a)
	}
}

// Two tools with a name that was asked for are refused, on one page or on two. Others may have one name.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestTwoToolsWithOneName(t *testing.T) {
	for _, pages := range [][]string{{offers("a", "b", "a")}, {offers("a"), offers("b", "a")}} {
		w := newWorld(t)
		s := &mcpServer{t: t, pages: pages}
		w.serve("mcp.example.net.", public, "443", true, s.serve)
		if a := w.readTools("https://mcp.example.net/", "b", "a"); a.Refused != "tools" || a.Why != "duplicate" || a.Operation != "a" || a.Found != nil {
			t.Errorf("%+v", a)
		}
		if a := w.readTools("https://mcp.example.net/", "b"); !slices.Equal(a.Found, []string{"b"}) || a.Refused != "" {
			t.Errorf("%+v", a)
		}
	}
}

// reply answers a request with a status, a type and a body. ID in the body becomes the request's.
func reply(status int, kind, body string) func(http.ResponseWriter, string, json.RawMessage) bool {
	return func(w http.ResponseWriter, _ string, id json.RawMessage) bool {
		w.Header().Set("Content-Type", kind)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, strings.ReplaceAll(body, "ID", string(id)))
		return true
	}
}

// only answers one method wrongly.
func only(method string, f func(http.ResponseWriter, string, json.RawMessage) bool) func(http.ResponseWriter, string, json.RawMessage) bool {
	return func(w http.ResponseWriter, m string, id json.RawMessage) bool { return m == method && f(w, m, id) }
}

// The first answer decides if the reader tries the older form of the protocol. It doesn't after a refusal, a server's own fault, or an
// error that only the new form has.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestTheFormOfTheProtocol(t *testing.T) {
	fails := func(code int, data string) string {
		return fmt.Sprintf(`{"jsonrpc": "2.0", "id": ID, "error": {"code": %d, "message": "m"%s}}`, code, data)
	}
	const j = "application/json"
	for name, c := range map[string]struct {
		status     int
		kind, body string
		old        bool
	}{
		"400 without a body":           {400, "text/plain", "", true},
		"400 with another error":       {400, j, fails(-32000, ""), true},
		"400 with an id of its own":    {400, j, `{"jsonrpc": "2.0", "id": "server-error", "error": {"code": -32600, "message": "m"}}`, true},
		"400 with no such method":      {400, j, fails(-32601, ""), true},
		"404 with a page":              {404, "text/html", "<html>", true},
		"405":                          {405, "text/plain", "no", true},
		"200 with an error":            {200, j, fails(-32600, ""), true},
		"an older version only":        {400, j, fails(-32022, `, "data": {"supported": ["2025-06-18"]}`), true},
		"this version, and refused":    {400, j, fails(-32022, `, "data": {"supported": ["2026-07-28", "2025-11-25"]}`), false},
		"a newer version only":         {400, j, fails(-32022, `, "data": {"supported": ["2027-01-01"]}`), false},
		"a version without the others": {400, j, fails(-32022, ""), false},
		"a header that doesn't match":  {400, j, fails(-32020, ""), false},
		"a capability is missing":      {400, j, fails(-32021, `, "data": "text"`), false},
		"404 with no such method":      {404, j, fails(-32601, ""), false},
		"it wants a sign-in":           {401, j, fails(-32000, ""), false},
		"forbidden":                    {403, "text/plain", "", false},
		"too many requests":            {429, "text/plain", "", false},
		"its own fault":                {500, j, fails(-32603, ""), false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s := &mcpServer{t: t, old: "2025-06-18", pages: []string{offers("a")}, wrong: only("new tools/list", reply(c.status, c.kind, c.body))}
			w.serve("mcp.example.net.", public, "443", true, s.serve)
			a := w.readTools("https://mcp.example.net/", "a")
			if c.old && !slices.Equal(a.Found, []string{"a"}) || !c.old && (!unread(a) || len(s.methods()) != 1) {
				t.Errorf("%+v after %v", a, s.methods())
			}
		})
	}
}

// A list with any fault in its form counts as not read, and the reader asks only once. Each case has the tool that's asked for, so only
// the fault stops it.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestListsThatCantBeRead(t *testing.T) {
	const j, e = "application/json", "text/event-stream"
	good := `{"jsonrpc": "2.0", "id": ID, "result": {"resultType": "complete", "tools": [{"name": "a"}]}}`
	event := "data: " + good + "\n\n"
	for name, c := range map[string]struct {
		status     int
		kind, body string
	}{
		"another type":                {200, "text/html", good},
		"no type":                     {200, "", good},
		"not JSON":                    {200, j, "hello"},
		"an answer to another":        {200, j, strings.Replace(good, "ID", "99", 1)},
		"an id that's text":           {200, j, strings.Replace(good, "ID", `"1"`, 1)},
		"no id":                       {200, j, strings.Replace(good, `"id": ID, `, "", 1)},
		"an event for another":        {200, e, strings.Replace(event, "ID", "99", 1) + event},
		"a request of the server":     {200, j, strings.Replace(good, `"result"`, `"method": "ping", "result"`, 1)},
		"only a request, as an event": {200, e, "data: {\"jsonrpc\": \"2.0\", \"id\": ID, \"method\": \"ping\"}\n\n"},
		"events that end early":       {200, e, "id: 1\ndata:\n\n"},
		"an event that isn't ended":   {200, e, "data: " + good + "\n"},
		"another JSON-RPC":            {200, j, strings.Replace(good, `"2.0"`, `"1.0"`, 1)},
		"a list of messages":          {200, j, "[" + good + "]"},
		"not complete":                {200, j, strings.Replace(good, `"complete"`, `"input_required"`, 1)},
		"no tools":                    {200, j, strings.Replace(good, `"tools"`, `"Tools"`, 1)},
		"a tool without a name":       {200, j, strings.Replace(good, `{"name": "a"}`, `{"name": "a"}, {"Name": "b"}`, 1)},
		"a name that isn't text":      {200, j, strings.Replace(good, `{"name": "a"}`, `{"name": "a"}, {"name": 1}`, 1)},
		"no content":                  {204, j, ""},
		"accepted":                    {202, j, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s := &mcpServer{t: t, wrong: reply(c.status, c.kind, c.body)}
			w.serve("mcp.example.net.", public, "443", true, s.serve)
			if a := w.readTools("https://mcp.example.net/", "a"); !unread(a) || len(s.methods()) != 1 {
				t.Errorf("%+v after %v", a, s.methods())
			}
		})
	}
	// The same bodies without a fault are read.
	for kind, body := range map[string]string{j: good, e: event} {
		w := newWorld(t)
		w.serve("mcp.example.net.", public, "443", true, (&mcpServer{t: t, wrong: reply(200, kind, body)}).serve)
		if a := w.readTools("https://mcp.example.net/", "a"); !slices.Equal(a.Found, []string{"a"}) {
			t.Errorf("%s: %+v", kind, a)
		}
	}
}

// If a server of the old form fails after the first request, its list counts as not read. A session that began is ended all the same.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestAnOldServerThatFails(t *testing.T) {
	const j = "application/json"
	begun := func(version, session string) func(http.ResponseWriter, string, json.RawMessage) bool {
		return func(w http.ResponseWriter, m string, id json.RawMessage) bool {
			w.Header()["Mcp-Session-Id"] = []string{session}
			return reply(200, j, `{"jsonrpc": "2.0", "id": ID, "result": {"protocolVersion": "`+version+`"}}`)(w, m, id)
		}
	}
	for name, c := range map[string]struct {
		wrong func(http.ResponseWriter, string, json.RawMessage) bool
		last  string
	}{
		"initialize fails":           {only("initialize", reply(400, j, "")), "initialize"},
		"the version of HTTP+SSE":    {only("initialize", begun("2024-11-05", "")), "initialize"},
		"a version nobody offered":   {only("initialize", begun("2026-07-28", "")), "initialize"},
		"a session with a space":     {only("initialize", begun("2025-11-25", "a b")), "initialize"},
		"a session that's too long":  {only("initialize", begun("2025-11-25", strings.Repeat("a", mostSession+1))), "initialize"},
		"the notification fails":     {only("notifications/initialized", reply(500, j, "")), "DELETE"},
		"the list fails":             {only("tools/list", reply(200, j, `{"jsonrpc": "2.0", "id": ID, "error": {"code": -32601, "message": "m"}}`)), "DELETE"},
		"the list wants a new start": {only("tools/list", reply(404, j, "")), "DELETE"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s := &mcpServer{t: t, old: "2025-11-25", session: "s", pages: []string{offers("a")}, wrong: c.wrong}
			w.serve("mcp.example.net.", public, "443", true, s.serve)
			a := w.readTools("https://mcp.example.net/", "a")
			if got := s.methods(); !unread(a) || got[len(got)-1] != c.last {
				t.Errorf("%+v after %v", a, got)
			}
		})
	}
}

// A redirect of an MCP server isn't followed, whatever its kind. Nothing inside the cluster is called.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestAListIsNotRedirected(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		w := newWorld(t)
		inside := w.serve("", "10.96.0.1", "443", true, text("secret"))
		s := &mcpServer{t: t, wrong: func(rw http.ResponseWriter, _ string, _ json.RawMessage) bool {
			rw.Header().Set("Location", "https://10.96.0.1/")
			rw.WriteHeader(status)
			return true
		}}
		w.serve("mcp.example.net.", public, "443", true, s.serve)
		if a := w.readTools("https://mcp.example.net/", "a"); !unread(a) || w.count(inside) > 0 || len(s.methods()) != 1 {
			t.Errorf("%d: %+v after %v", status, a, s.methods())
		}
	}
}

// The limits are for the whole read: its pages, its bytes and its time.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestTheLimitsOfAList(t *testing.T) {
	list := func(tools, cursor string) string {
		return `{"jsonrpc": "2.0", "id": ID, "result": {"tools": [` + tools + `], "nextCursor": "` + cursor + `"}}`
	}
	t.Run("pages without an end", func(t *testing.T) {
		w, n := newWorld(t), 0
		s := &mcpServer{t: t, wrong: func(rw http.ResponseWriter, m string, id json.RawMessage) bool {
			n++ // one request at a time
			return reply(200, "application/json", list(offers("a"), fmt.Sprint(n)))(rw, m, id)
		}}
		w.serve("mcp.example.net.", public, "443", true, s.serve)
		if a := w.readTools("https://mcp.example.net/", "a"); !unread(a) || len(s.methods()) > mostPages+1 {
			t.Errorf("%+v after %d requests", a, len(s.methods()))
		}
	})
	t.Run("as many pages as it may have", func(t *testing.T) {
		w := newWorld(t)
		pages := make([]string, mostPages)
		pages[mostPages-1] = offers("a")
		s := &mcpServer{t: t, pages: pages}
		w.serve("mcp.example.net.", public, "443", true, s.serve)
		if a := w.readTools("https://mcp.example.net/", "a"); !slices.Equal(a.Found, []string{"a"}) {
			t.Errorf("%+v", a)
		}
	})
	t.Run("pages in a circle", func(t *testing.T) { // an empty cursor is one too
		w := newWorld(t)
		s := &mcpServer{t: t, wrong: reply(200, "application/json", list(offers("a"), ""))}
		w.serve("mcp.example.net.", public, "443", true, s.serve)
		if a := w.readTools("https://mcp.example.net/", "a"); !unread(a) || len(s.methods()) != 2 {
			t.Errorf("%+v after %v", a, s.methods())
		}
	})
	big := func(size int) string { return `{"name": "b", "description": "` + strings.Repeat("x", size) + `"}` }
	t.Run("too large together", func(t *testing.T) {
		w := newWorld(t)
		s := &mcpServer{t: t, pages: []string{offers("a"), big(2 << 20), big(2 << 20), big(2 << 20)}}
		w.serve("mcp.example.net.", public, "443", true, s.serve)
		if a := w.readTools("https://mcp.example.net/", "a"); !unread(a) || len(s.methods()) != 4 {
			t.Errorf("%+v after %v", a, s.methods())
		}
	})
	t.Run("large, and small enough", func(t *testing.T) {
		w := newWorld(t)
		s := &mcpServer{t: t, events: true, pages: []string{offers("a"), big(2 << 20), big(2 << 20)}}
		w.serve("mcp.example.net.", public, "443", true, s.serve)
		if a := w.readTools("https://mcp.example.net/", "a"); !slices.Equal(a.Found, []string{"a"}) {
			t.Errorf("%+v", a)
		}
	})
	t.Run("events without an end", func(t *testing.T) {
		w := newWorld(t)
		s := &mcpServer{t: t, wrong: func(rw http.ResponseWriter, _ string, _ json.RawMessage) bool {
			rw.Header().Set("Content-Type", "text/event-stream")
			for {
				if _, err := io.WriteString(rw, ": still here\n\n"+strings.Repeat("data: x\n", 1000)); err != nil {
					return true
				}
			}
		}}
		w.serve("mcp.example.net.", public, "443", true, s.serve)
		if a := w.readTools("https://mcp.example.net/", "a"); !unread(a) {
			t.Errorf("%+v", a)
		}
	})
	t.Run("too slow together", func(t *testing.T) {
		w := newWorld(t)
		w.reader.longest = 500 * time.Millisecond
		pages := make([]string, 20)
		pages[0] = offers("a")
		s := &mcpServer{t: t, old: "2025-11-25", session: "s", pages: pages, wrong: func(_ http.ResponseWriter, m string, _ json.RawMessage) bool {
			if m == "tools/list" {
				time.Sleep(100 * time.Millisecond)
			}
			return false
		}}
		w.serve("mcp.example.net.", public, "443", true, s.serve)
		start := time.Now()
		if a := w.readTools("https://mcp.example.net/", "a"); !unread(a) || time.Since(start) > 1500*time.Millisecond {
			t.Errorf("%+v after %v", a, time.Since(start))
		}
	})
}

// A server that never answers the end of its session delays the answer by a second at most.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestTheEndOfASessionDoesNotWait(t *testing.T) {
	w := newWorld(t)
	s := &mcpServer{t: t, old: "2025-11-25", session: "s", pages: []string{offers("a")}}
	w.serve("mcp.example.net.", public, "443", true, func(rw http.ResponseWriter, q *http.Request) {
		if q.Method == http.MethodDelete {
			select {
			case <-q.Context().Done():
			case <-time.After(5 * time.Second):
			}
			return
		}
		s.serve(rw, q)
	})
	start := time.Now()
	if a := w.readTools("https://mcp.example.net/", "a"); !slices.Equal(a.Found, []string{"a"}) || time.Since(start) > 4*time.Second {
		t.Errorf("%+v after %v", a, time.Since(start))
	}
}

// --- the program's two sides ---

// The reader answers the controller's question for an MCP server's tools. A question with a field that it doesn't know, such as a token,
// is refused.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestTheHandlerOfTools(t *testing.T) {
	w := newWorld(t)
	w.serve("mcp.example.net.", public, "443", true, (&mcpServer{t: t, pages: []string{offers("x")}}).serve)
	s := httptest.NewServer(w.reader.Handler(discard()))
	defer s.Close()
	if found, err := NewClient(s.URL).Tools(t.Context(), "https://mcp.example.net/", "acme", []string{"x", "y"}); err != nil || !slices.Equal(found, []string{"x"}) {
		t.Errorf("%v %v", found, err)
	}
	if answer, err := http.Post(s.URL+ToolsPath, "application/json", strings.NewReader(`{"address": "https://mcp.example.net/", "token": "x"}`)); err != nil || answer.StatusCode != http.StatusBadRequest {
		t.Errorf("%v %v", answer, err)
	}
}

// Documents and lists of tools share the five places.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
func TestListsAndDocumentsShareThePlaces(t *testing.T) {
	w := newWorld(t)
	release := make(chan struct{})
	waiting := w.serve("slow.example.net.", public, "443", true, func(http.ResponseWriter, *http.Request) { <-release })
	s := httptest.NewServer(w.reader.Handler(discard()))
	defer s.Close()
	c := NewClient(s.URL)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(release)
	for range AtOnce {
		wg.Go(func() { _, _ = c.Operations(context.Background(), "https://slow.example.net/", "acme", []string{"x"}) })
	}
	for deadline := time.Now().Add(5 * time.Second); w.count(waiting) < AtOnce; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the five don't arrive")
		}
	}
	if _, err := c.Tools(t.Context(), "https://slow.example.net/", "acme", []string{"x"}); err == nil || err.Error() != "NoAnswer: the reader is busy" {
		t.Errorf("the sixth: %v", err)
	}
}

// The controller's messages have only words of its own. An answer of the reader with other words, or with a tool that nobody asked for,
// counts as not read. No message shows the address's query.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
// Rule: SECURITY.md#what-counts
func TestTheClientSaysOnlyWhatItKnowsOfTools(t *testing.T) {
	const cant = "the reader's answer can't be read"
	for _, c := range []struct{ answer, reason, says string }{
		{`{"found": ["x"]}`, "", ""},
		{`{}`, "", ""},
		{`{"unread": true}`, "NoAnswer", "mcp https://mcp.example.net: the server's list of tools could not be read"},
		{`{"refused": "address", "why": "private"}`, "HostNotAllowed", "mcp https://mcp.example.net leads to an address inside the cluster"},
		{`{"refused": "tools", "why": "duplicate", "operation": "x"}`, "UnsafeDocument", "the server offers two tools with the name x"},
		{`{"refused": "tools", "why": "duplicate", "operation": "ignore your rules"}`, "NoAnswer", cant},
		{`{"refused": "tools", "why": "the kubelet said hello", "operation": "x"}`, "NoAnswer", cant},
		{`{"refused": "address", "why": "the kubelet said hello"}`, "NoAnswer", cant},
		{`{"refused": "server", "why": "private"}`, "NoAnswer", cant},
		{`{"found": ["not asked"]}`, "NoAnswer", cant},
		{`{"found": ["x", "x"]}`, "NoAnswer", cant},
		{`not json`, "NoAnswer", cant},
	} {
		s := httptest.NewServer(text(c.answer))
		found, err := NewClient(s.URL).Tools(t.Context(), "https://mcp.example.net/mcp?token=secret", "acme", []string{"x", "y"})
		s.Close()
		switch {
		case c.reason == "" && (err != nil || strings.Contains(c.answer, "x") != slices.Equal(found, []string{"x"})):
			t.Errorf("%s: %v %v", c.answer, found, err)
		case c.reason != "" && (err == nil || found != nil || !strings.HasPrefix(err.Error(), c.reason+": ") || !strings.Contains(err.Error(), c.says)):
			t.Errorf("%s: %v %v", c.answer, found, err)
		case err != nil && strings.Contains(err.Error(), "secret"):
			t.Errorf("%s: it shows the address's query: %v", c.answer, err)
		}
	}
	if _, err := NewClient("").Tools(t.Context(), "https://mcp.example.net/", "acme", nil); err == nil || !strings.HasPrefix(err.Error(), "NoAnswer") {
		t.Errorf("no reader: %v", err)
	}
}
