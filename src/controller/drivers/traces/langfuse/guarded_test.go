package langfuse

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
	"sync"
	"testing"

	"loopstrata.org/controller/drivers"
)

// A key that can read, and a gateway in front of Langfuse. The driver knows only the gateway.

// gateway leads a call on to Langfuse if lets says so, and answers it with 404 if not.
type gateway struct {
	mu    sync.Mutex
	lets  func(*http.Request) bool
	calls []string
	seen  func(*http.Request, string)
	to    http.Handler
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, r.Method+" "+r.URL.Path)
	if g.seen != nil {
		body, _ := io.ReadAll(r.Body)
		g.seen(r, string(body))
		r.Body = io.NopCloser(strings.NewReader(string(body)))
	}
	if !g.lets(r) {
		http.NotFound(w, r)
		return
	}
	g.to.ServeHTTP(w, r)
}

// onlyTheTwo is the rule that the gateway must have.
func onlyTheTwo(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == newTraces || r.Method == http.MethodGet && r.URL.Path == projects
}

// behind is a Langfuse whose key can read, behind a gateway that lets only the two calls through.
func behind(t *testing.T) (*standIn, *gateway, *Driver, drivers.Provider) {
	t.Helper()
	s, d, p := start(t)
	s.reads = true
	// Langfuse answers these too. A server takes the dots out of a path before it looks at it.
	s.instead = func(w http.ResponseWriter, r *http.Request) bool {
		r.URL.Path = path.Clean(r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "POST /api/public/mcp": // it doesn't know the Host
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"error":"` + words + `","code":-32600}`))
			return true
		case "POST " + newTraces, "GET /api/public/health":
			w.WriteHeader(200)
		case "POST /api/public/ingestion":
			w.WriteHeader(207)
		default:
			return false
		}
		_, _ = w.Write([]byte("{}"))
		return true
	}
	inside, err := url.Parse(p.URL)
	if err != nil {
		t.Fatal(err)
	}
	g := &gateway{lets: onlyTheTwo, to: httputil.NewSingleHostReverseProxy(inside)}
	server := httptest.NewServer(g)
	t.Cleanup(server.Close)
	return s, g, d, provider(server.URL, "127.0.0.1", public, secret)
}

// A key that can read is accepted if the address in front of Langfuse takes new traces and nothing else. The driver tries each other
// call, and sends only empty traces and questions for the year 2000.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestAKeyThatReadsBehindAGateway(t *testing.T) {
	_, g, d, p := behind(t)
	g.seen = func(r *http.Request, body string) {
		if q := r.URL.Query(); strings.HasSuffix(r.URL.Path, "/observations") && (!strings.HasPrefix(q.Get("fromStartTime"), "2000-") || !strings.HasPrefix(q.Get("toStartTime"), "2000-")) {
			t.Errorf("it asks for %v", q)
		}
		if r.Method == http.MethodPost && body != `{"resourceSpans":[]}` && body != `{"batch":[]}` && !strings.Contains(body, `"ping"`) {
			t.Errorf("it sends %s", body)
		}
	}
	if err := d.Check(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	g.calls = nil
	got, err := d.KeepProject(t.Context(), p, acme)
	if err != nil || !got.WriteOnly || !got.ByAddress || got.ID != "acme-"+uid || got.Host != "127.0.0.1" || !strings.HasPrefix(got.Address, p.URL) {
		t.Fatalf("%+v, %v", got, err)
	}
	if len(g.calls) != len(others)+3 { // with the project, the read, and the empty trace
		t.Errorf("it tries %v", g.calls)
	}
}

// If the address lets even one more kind of call through, the key is refused as `KeyCanRead`. The message names that call. The Org
// doesn't get the key.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
// Rule: SECURITY.md#what-counts
func TestAnAddressThatLetsMoreThrough(t *testing.T) {
	_, g, d, p := behind(t)
	here, _ := url.Parse(p.URL)
	is := func(method, path string) func(*http.Request) bool {
		return func(r *http.Request) bool { return r.Method == method && r.URL.Path == path }
	}
	for what, c := range map[string]struct {
		lets func(*http.Request) bool
		says string
	}{
		"all":                      {func(*http.Request) bool { return true }, "GET " + observations},
		"reads of traces":          {is("GET", observations), "GET " + observations},
		"its health":               {is("GET", "/api/public/health"), "GET /api/public/health"},
		"the older way to send":    {is("POST", "/api/public/ingestion"), "POST /api/public/ingestion"},
		"MCP, which reads by POST": {is("POST", "/api/public/mcp"), "POST /api/public/mcp"},
		"each POST":                {func(r *http.Request) bool { return r.Method == http.MethodPost }, "POST /api/public/ingestion"},
		"the start of the path":    {func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, newTraces) }, "GET " + newTraces + "/../../../v2/observations"},
		"that start, with POST": {func(r *http.Request) bool {
			return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, newTraces)
		}, "POST " + newTraces + "/../../../ingestion"},
		"what starts as the project": {func(r *http.Request) bool {
			return r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, projects)
		}, "GET " + projects + "/../v2/observations"},
		"all for every other name": {func(r *http.Request) bool { return r.Host != here.Host }, "with another name in its Host header"},
	} {
		t.Run(what, func(t *testing.T) {
			g.lets = func(r *http.Request) bool { return onlyTheTwo(r) || c.lets(r) }
			got, err := d.KeepProject(t.Context(), p, acme)
			fails(t, err, "KeyCanRead", false, c.says)
			if got.Headers != nil || got.WriteOnly {
				t.Error("it gives the key")
			}
		})
	}
}

// Only a clear no, such as 403 or 404, shows that a call is closed. Any other answer counts as open, and a missing answer is tried
// again.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestWhatAnAddressAnswers(t *testing.T) {
	s, g, d, p := behind(t)
	to := g.to
	for status, reason := range map[int]string{
		403: "", 404: "", 405: "", 421: "",
		200: "KeyCanRead", 204: "KeyCanRead", 400: "KeyCanRead", 401: "KeyCanRead", 302: "KeyCanRead", 406: "KeyCanRead", 415: "KeyCanRead",
		429: "NoAnswer", 500: "NoAnswer", 503: "NoAnswer",
	} {
		g.lets = func(*http.Request) bool { return true }
		g.to = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if onlyTheTwo(r) {
				to.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(status)
		})
		got, err := d.KeepProject(t.Context(), p, acme)
		if reason == "" {
			if err != nil || !got.ByAddress {
				t.Errorf("%d: %+v, %v", status, got, err)
			}
			continue
		}
		fails(t, err, reason, reason == "NoAnswer", "")
	}

	// One that's open counts more than one that gives no answer.
	g.to = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if onlyTheTwo(r) || strings.HasSuffix(r.URL.Path, "/mcp") {
			to.ServeHTTP(w, r)
			return
		}
		w.WriteHeader(503)
	})
	_, err := d.KeepProject(t.Context(), p, acme)
	fails(t, err, "KeyCanRead", false, "POST /api/public/mcp")

	// So also if the gateway refuses all the rest, and has no answer for a read only.
	g.to = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case onlyTheTwo(r) || strings.HasSuffix(r.URL.Path, "/mcp"):
			to.ServeHTTP(w, r)
		case strings.HasSuffix(r.URL.Path, "/observations"):
			w.WriteHeader(503)
		default:
			http.NotFound(w, r)
		}
	})
	_, err = d.KeepProject(t.Context(), p, acme)
	fails(t, err, "KeyCanRead", false, "POST /api/public/mcp")

	// A gateway without a route refuses all. That proves nothing.
	g.to, g.lets, g.calls = to, func(*http.Request) bool { return false }, nil
	_, err = d.KeepProject(t.Context(), p, acme)
	fails(t, err, "Refused", false, "must let that call through")
	if len(g.calls) != 1 {
		t.Errorf("it goes on: %v", g.calls)
	}

	// Nor does one that says whose project it is, and takes no traces.
	g.lets, g.calls = func(r *http.Request) bool { return r.URL.Path == projects }, nil
	_, err = d.KeepProject(t.Context(), p, acme)
	fails(t, err, "Refused", false, "doesn't take new traces")
	if len(g.calls) != 3 {
		t.Errorf("it goes on: %v", g.calls)
	}

	// Another's project is refused before anything else is tried.
	g.lets, g.calls, s.projects = onlyTheTwo, nil, []string{"globex-" + uid}
	_, err = d.KeepProject(t.Context(), p, acme)
	fails(t, err, "NotOurs", false, "")
	if len(g.calls) != 1 {
		t.Errorf("it goes on: %v", g.calls)
	}
}

// A key that can only write is accepted without a gateway, and two calls show it. Behind a gateway it's accepted too.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestAKeyThatOnlyWritesNeedsNoGateway(t *testing.T) {
	s, g, d, p := behind(t)
	s.reads = false
	g.lets = func(*http.Request) bool { return true }
	got, err := d.KeepProject(t.Context(), p, acme)
	if err != nil || !got.WriteOnly || got.ByAddress || len(g.calls) != 2 {
		t.Errorf("%+v, %v, %v", got, err, g.calls)
	}
	// Behind a gateway, that key is as good: the gateway's refusal hides Langfuse's, and the driver tries the rest.
	g.lets = onlyTheTwo
	if got, err := d.KeepProject(t.Context(), p, acme); err != nil || !got.WriteOnly || !got.ByAddress {
		t.Errorf("%+v, %v", got, err)
	}
}
