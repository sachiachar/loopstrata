package reader

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"loopstrata.org/controller/checks"
)

// The fuzz tests of what an Org's team, or a server that it names, writes. fuzz.yaml runs them for some minutes each night. Without -fuzz, they
// try only the examples here and in testdata/fuzz.

// Whatever a document is: a copy of it passes the controller's own check, its server is one of those that the reader checks first, and the same
// document gives the same copy.
//
// Rule: docs/CONTROLLER.md#the-trimmed-copy
// Rule: docs/VULNERABILITIES.md#flaws-in-our-own-code
func FuzzDocument(f *testing.F) {
	const at = "https://docs.example.net/openapi.json?token=secret"
	f.Add(orders, "get_order")
	f.Add(openapi("", "x"), "x")
	f.Add(openapi(`"servers": [{"url": "https://api.example.net/{v}", "variables": {"v": {"default": "v2", "enum": ["v1", "v2"]}}}],`, "x"), "x")
	f.Add(`{"openapi": "3.0.3", "paths": {"/x": {"get": {"operationId": "x", "parameters": [{"$ref": "#/components/parameters/a~1b"}]}}}, "components": {"parameters": {"a/b": {"in": "header", "name": "X-P"}}}}`, "x")
	f.Add("openapi: 3.0.3\ninfo: {title: 1, version: 1.50}\npaths:\n  /x: &a\n    get: {operationId: x, servers: [{url: ../v1}]}\n  /y: {parameters: []}\n", "x")
	f.Fuzz(func(t *testing.T, document, operation string) {
		ctx, cancel := context.WithTimeout(t.Context(), longest)
		defer cancel()
		from, err := url.Parse(at)
		if err != nil {
			t.Fatal(err)
		}
		copied := func() (trimmed, []string, []string, bool) {
			s, servers, err := parse(ctx, []byte(document), from)
			if err != nil {
				return trimmed{}, nil, nil, false
			}
			var found []string
			if s.has(operation) {
				found = []string{operation}
			}
			c, err := trim(ctx, s, from, found)
			return c, servers, found, err == nil
		}
		c, servers, found, ok := copied()
		if !ok {
			return
		}
		if again, _, _, ok := copied(); !ok || !bytes.Equal(again.document, c.document) || again.hash != c.hash {
			t.Errorf("%q gives two copies", document)
		}
		if root := "https://docs.example.net/"; c.server != root && !slices.Contains(servers, c.server) {
			t.Errorf("%q: the server %q is none that the reader checks", document, c.server)
		}
		if len(servers) == 0 {
			servers = []string{c.server}
		}
		for _, s := range servers {
			if checks.AddressError(s, "acme") != "" {
				return // the reader refuses the document before it makes a copy
			}
		}
		if !recheck(ctx, c.document, c.server, "acme", found) {
			t.Errorf("%q: the controller refuses the copy %q", document, c.document)
		}
	})
}

// Whatever an MCP server answers: the read ends soon, and finds only tools that were asked for. A list in JSON and the same list as an event are
// read in the same way.
//
// Rule: docs/CONTROLLER.md#the-tools-of-an-mcp-server
// Rule: docs/VULNERABILITIES.md#flaws-in-our-own-code
func FuzzTools(f *testing.F) {
	const (
		both = `{"jsonrpc": "2.0", "id": $id, "result": {"protocolVersion": "2025-06-18", "resultType": "complete", "tools": [{"name": "a"}, {"name": "c"}]}}`
		old  = `{"jsonrpc": "2.0", "id": $id, "error": {"code": -32022, "data": {"supported": ["2025-11-25"]}}}`
	)
	for _, kind := range []string{"application/json", "text/event-stream"} {
		f.Add(200, kind, both, both)
		f.Add(400, kind, old, both)
		f.Add(200, kind, old, both)
		f.Add(200, kind, `{"jsonrpc": "2.0", "id": $id, "result": {"tools": [{"name": "b"}], "nextCursor": "2"}}`, both)
		f.Add(200, kind, `{"jsonrpc": "2.0", "id": $id, "result": {"tools": [{"name": "a"}, {"name": "a"}]}}`, "")
	}
	f.Add(200, "text/event-stream", ": hello\r\n\r\nevent: message\r\ndata: "+both+"\r\n\r\n", both)
	f.Fuzz(func(t *testing.T, status int, kind, first, then string) {
		if status < 200 || status > 599 || strings.ContainsAny(kind, "\r\n") {
			return // no such answer
		}
		asked := []string{"a", "b"}
		answer := toolsFrom(t, status, kind, first, then)
		for _, name := range answer.Found {
			if !slices.Contains(asked, name) {
				t.Errorf("%q, %q: it found %q", first, then, name)
			}
		}
		if answer.Document != nil || answer.Server != "" || answer.Hash != "" {
			t.Errorf("%q, %q: a list of tools has a copy", first, then)
		}
		if kind == "application/json" && !strings.ContainsAny(first+then, "\r\n") {
			event := func(s string) string { return "data: " + s + "\n\n" }
			if status != http.StatusOK { // the answer to the first request is read as JSON then, whatever it is
				event = func(s string) string { return s }
			}
			got := toolsFrom(t, status, "text/event-stream", event(first), "data: "+then+"\n\n")
			if !slices.Equal(got.Found, answer.Found) || got.Unread != answer.Unread || got.Refused != answer.Refused {
				t.Errorf("%q, %q: %+v in JSON, and %+v as events", first, then, answer, got)
			}
		}
	})
}

// toolsFrom asks for the tools a and b of a server that gives one answer to the first request, and another to each that follows, with the status
// 200. $id in an answer is the request's id. The connection is in memory.
func toolsFrom(t *testing.T, status int, kind, first, then string) Answer {
	t.Helper()
	requests := 0 // the reader sends one after another
	r := New(nil, nil)
	r.dial = func(context.Context, string, string) (net.Conn, error) {
		requests++
		code, body := http.StatusOK, then
		if requests == 1 {
			code, body = status, first
		}
		near, far := net.Pipe()
		go func() {
			defer far.Close()
			q, err := http.ReadRequest(bufio.NewReader(far))
			if err != nil {
				return
			}
			var m struct{ ID json.RawMessage }
			_ = json.NewDecoder(q.Body).Decode(&m) // the request that ends a session has no body
			body := strings.ReplaceAll(body, "$id", string(m.ID))
			a := http.Response{StatusCode: code, ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{"Content-Type": {kind}},
				Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
			_ = a.Write(far) // the reader can close the connection before the end
		}()
		return near, nil
	}
	at, err := url.Parse("http://tools.acme.svc/mcp")
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	answer := r.answer(t.Context(), Question{Operations: []string{"a", "b"}}, func(ctx context.Context, q Question) (Answer, error) {
		return r.toolsAt(ctx, q, at, netip.MustParseAddr("10.0.0.1"))
	})
	if took := time.Since(began); took > longest/2 {
		t.Errorf("%q, %q took %s", first, then, took)
	}
	return answer
}
