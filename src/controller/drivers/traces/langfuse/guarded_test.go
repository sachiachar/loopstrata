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

// A key that can read, and a gateway in front of Langfuse. Langfuse is at 127.0.0.1, and the gateway at localhost: two hosts for the driver.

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

func onlyNewTraces(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == newTraces
}

// behind is a Langfuse whose key can read, behind a gateway that lets only new traces through.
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
	g := &gateway{lets: onlyNewTraces, to: httputil.NewSingleHostReverseProxy(inside)}
	server := httptest.NewServer(g)
	t.Cleanup(server.Close)
	q := provider(strings.Replace(server.URL, "127.0.0.1", "localhost", 1), "127.0.0.1, localhost", public, secret)
	q.Config = map[string]any{"checkUrl": p.URL}
	return s, g, d, q
}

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
	if len(g.calls) > 0 {
		t.Errorf("it asks the gateway whose project it is: %v", g.calls)
	}
	got, err := d.KeepProject(t.Context(), p, acme)
	if err != nil || !got.WriteOnly || !got.ByAddress || got.ID != "acme-"+uid || got.Host != "localhost" || !strings.HasPrefix(got.Address, p.URL) {
		t.Fatalf("%+v, %v", got, err)
	}
	if len(g.calls) != len(others)+2 { // with the empty trace, and the one with another Host
		t.Errorf("it tries %v", g.calls)
	}
	if hosts := d.Hosts(p); len(hosts) != 1 || hosts[0] != "127.0.0.1" {
		t.Errorf("its Secret must name %v", hosts)
	}
}

func TestAnAddressThatLetsMoreThrough(t *testing.T) {
	_, g, d, p := behind(t)
	inside, _ := url.Parse(p.Config["checkUrl"].(string))
	is := func(method, path string) func(*http.Request) bool {
		return func(r *http.Request) bool { return r.Method == method && r.URL.Path == path }
	}
	for what, c := range map[string]struct {
		lets func(*http.Request) bool
		says string
	}{
		"all":                      {func(*http.Request) bool { return true }, "GET " + observations},
		"reads of traces":          {is("GET", observations), "GET " + observations},
		"the project":              {is("GET", "/api/public/projects"), "GET /api/public/projects"},
		"its health":               {is("GET", "/api/public/health"), "GET /api/public/health"},
		"the older way to send":    {is("POST", "/api/public/ingestion"), "POST /api/public/ingestion"},
		"MCP, which reads by POST": {is("POST", "/api/public/mcp"), "POST /api/public/mcp"},
		"each POST":                {func(r *http.Request) bool { return r.Method == http.MethodPost }, "POST /api/public/ingestion"},
		"the start of the path":    {func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, newTraces) }, "GET " + newTraces + "/../../../v2/observations"},
		"that start, with POST": {func(r *http.Request) bool {
			return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, newTraces)
		}, "POST " + newTraces + "/../../../ingestion"},
		"all for Langfuse's name": {func(r *http.Request) bool { return r.Host == inside.Host }, "with checkUrl's host in its Host header"},
	} {
		t.Run(what, func(t *testing.T) {
			g.lets = func(r *http.Request) bool { return onlyNewTraces(r) || c.lets(r) }
			got, err := d.KeepProject(t.Context(), p, acme)
			fails(t, err, "KeyCanRead", false, c.says)
			if got.Headers != nil || got.WriteOnly {
				t.Error("it gives the key")
			}
		})
	}
}

// Only a clear no counts as one.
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
			if onlyNewTraces(r) {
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
		if onlyNewTraces(r) || strings.HasSuffix(r.URL.Path, "/mcp") {
			to.ServeHTTP(w, r)
			return
		}
		w.WriteHeader(503)
	})
	_, err := d.KeepProject(t.Context(), p, acme)
	fails(t, err, "KeyCanRead", false, "POST /api/public/mcp")

	// A gateway without a route refuses all. That proves nothing.
	g.to, g.lets, g.calls = to, func(*http.Request) bool { return false }, nil
	_, err = d.KeepProject(t.Context(), p, acme)
	fails(t, err, "Refused", false, "doesn't take new traces")
	if len(g.calls) != 1 {
		t.Errorf("it goes on: %v", g.calls)
	}

	// Another's project is refused before the gateway gets a call.
	g.lets, g.calls, s.projects = onlyNewTraces, nil, []string{"globex-" + uid}
	_, err = d.KeepProject(t.Context(), p, acme)
	fails(t, err, "NotOurs", false, "")
	if len(g.calls) > 0 {
		t.Errorf("it calls the gateway: %v", g.calls)
	}
}

func TestAKeyThatOnlyWritesNeedsNoGateway(t *testing.T) {
	s, g, d, p := behind(t)
	s.reads = false
	g.lets = func(*http.Request) bool { return true }
	got, err := d.KeepProject(t.Context(), p, acme)
	if err != nil || !got.WriteOnly || got.ByAddress || len(g.calls) > 0 {
		t.Errorf("%+v, %v, %v", got, err, g.calls)
	}
}

func TestACheckURLThatProvesNothing(t *testing.T) {
	s, g, d, p := behind(t)
	was := p.Config["checkUrl"].(string)
	for what, address := range map[string]string{
		"the same":     p.URL,
		"another port": "http://localhost:1",
		"capitals":     "http://LOCALHOST:1",
		"a dot":        "http://localhost.:1",
		"another path": p.URL + "/x",
	} {
		p.Config["checkUrl"] = address
		_, err := d.KeepProject(t.Context(), p, acme)
		if fails(t, err, "Refused", false, "same host"); len(s.calls)+len(g.calls) > 0 {
			t.Errorf("%s: it sent the key", what)
		}
	}
	p.Config["checkUrl"] = "http://a b"
	_, err := d.KeepProject(t.Context(), p, acme)
	fails(t, err, "Refused", false, "can't be read")
	if hosts := d.Hosts(p); len(hosts) != 1 || hosts[0] != "" {
		t.Errorf("a Secret can name %v", hosts)
	}

	// The Secret must name both hosts.
	for _, only := range []string{"localhost", "127.0.0.1"} {
		q := provider(p.URL, only, public, secret)
		q.Config = map[string]any{"checkUrl": was}
		g.calls = nil
		_, err := d.KeepProject(t.Context(), q, acme)
		if fails(t, err, "HostNotAllowed", false, ""); len(g.calls) > 0 {
			t.Errorf("with %s only, the gateway got the key", only)
		}
	}
}
