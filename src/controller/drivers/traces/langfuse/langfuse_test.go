package langfuse

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/testlog"
)

// The stand-in for Langfuse answers as 4.101.0 did, also where it refuses. try/ has the test with the real one.

const (
	public = "pk-lf-public"
	secret = "sk-lf-hidden"
	words  = "secret words"
	uid    = "816f80cd-571f-4fa3-8a27-9d4c5722738c"
)

var acme = drivers.Org{Name: "acme", UID: uid}

type standIn struct {
	mu       sync.Mutex
	projects []string
	reads    bool // the key has all rights
	calls    []*http.Request
	// instead answers a path in its place, if it gives true.
	instead func(w http.ResponseWriter, r *http.Request) bool
}

func (s *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, r)
	if s.instead != nil && s.instead(w, r) {
		return
	}
	answer := func(status int, what any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(what)
	}
	_, key, _ := r.BasicAuth() // Langfuse doesn't compare the public key
	switch path := strings.TrimPrefix(r.URL.Path, "/base"); {
	case key != secret:
		answer(401, map[string]string{"message": words})
	case path == "/api/public/projects":
		data := []map[string]any{}
		for _, id := range s.projects {
			data = append(data, map[string]any{"id": id, "name": "acme", "organization": map[string]string{"id": "o", "name": "o"}, "metadata": map[string]any{}})
		}
		answer(200, map[string]any{"data": data})
	case path == "/api/public/v2/observations" && s.reads:
		answer(200, map[string]any{"data": []any{}, "meta": map[string]any{}})
	case path == "/api/public/v2/observations":
		answer(403, map[string]string{"message": `Access denied. The "traces:read" permission is required to access this resource.`, "error": "ForbiddenError"})
	default:
		answer(404, map[string]string{"message": words})
	}
}

func start(t *testing.T) (*standIn, *Driver, drivers.Provider) {
	t.Helper()
	s := &standIn{projects: []string{"acme-" + uid}}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	return s, New(), provider(server.URL, "127.0.0.1", public, secret)
}

func provider(address, hosts, public, secret string) drivers.Provider {
	return drivers.Provider{Name: "tracing", URL: address, Credential: drivers.NewCredential(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "tracing", Annotations: map[string]string{drivers.HostsAnnotation: hosts}},
		Data:       map[string][]byte{"public-key": []byte(public), "secret-key": []byte(secret)}})}
}

// fails wants an *Error with this reason. It never shows a key, or Langfuse's own words.
func fails(t *testing.T, err error, reason string, again bool, says string) {
	t.Helper()
	e, ok := errors.AsType[*drivers.Error](err)
	if !ok || e.Reason != reason || e.Again != again || !strings.Contains(e.Message, says) {
		t.Errorf("it's %v, and not %s (again: %v) with %q", err, reason, again, says)
	}
	if err != nil {
		for _, hidden := range []string{secret, public, words, base64.StdEncoding.EncodeToString([]byte(public + ":" + secret))} {
			if strings.Contains(err.Error(), hidden) {
				t.Errorf("it shows %q: %v", hidden, err)
			}
		}
	}
}

// An Org gets the key of its own project, as the header that Langfuse takes. The driver only reads, asks for no real traces, and never
// prints the key.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestAnOrgsProject(t *testing.T) {
	s, d, p := start(t)
	if err := d.Check(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	got, err := d.KeepProject(t.Context(), p, acme)
	if err != nil || got.ID != "acme-"+uid || got.Host != "127.0.0.1" || !got.WriteOnly {
		t.Fatalf("%+v, %v", got, err)
	}
	if want := "Basic " + base64.StdEncoding.EncodeToString([]byte(public+":"+secret)); len(got.Headers) != 1 || got.Headers["Authorization"] != want {
		t.Error("the header isn't what Langfuse takes")
	}
	text, _ := json.Marshal(got)
	if all := fmt.Sprintf("%v %+v %#v %s", got, got, got, text); strings.Contains(all, base64.StdEncoding.EncodeToString([]byte(secret))[:8]) || strings.Contains(all, got.Headers["Authorization"]) {
		t.Error("printed, a project shows its key")
	}
	// It only reads, and for a day that has nobody's traces.
	for _, r := range s.calls {
		if r.Method != http.MethodGet {
			t.Errorf("it calls %s %s", r.Method, r.URL.Path)
		}
		if q := r.URL.Query(); strings.HasSuffix(r.URL.Path, "/observations") && (!strings.HasPrefix(q.Get("fromStartTime"), "2000-") || !strings.HasPrefix(q.Get("toStartTime"), "2000-") || q.Get("limit") != "1") {
			t.Errorf("it asks for %v", q)
		}
	}
}

// A Langfuse whose address has a path works, with and without a slash at the end.
func TestALangfuseBehindAPath(t *testing.T) {
	_, d, p := start(t)
	for _, end := range []string{"/base", "/base/"} {
		q := p
		q.URL += end
		if got, err := d.KeepProject(t.Context(), q, acme); err != nil || !got.WriteOnly {
			t.Errorf("%s: %+v, %v", end, got, err)
		}
	}
}

// A key is refused if its project's id doesn't have the Org's name and uid. This includes an earlier Org with that name. The message
// doesn't name the other project.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
// Rule: SECURITY.md#what-counts
func TestAProjectThatIsntTheOrgs(t *testing.T) {
	s, d, p := start(t)
	for _, id := range []string{
		"acme", "cm1a2b3c4d", "acme-", "acme-816f80cd", "globex-" + uid, uid, "acme-" + uid + "x", "ACME-" + uid,
		"acme-00000000-0000-0000-0000-000000000000", // an earlier Org of that name
	} {
		s.projects = []string{id}
		got, err := d.KeepProject(t.Context(), p, acme)
		fails(t, err, "NotOurs", false, "acme-"+uid)
		if got.Headers != nil || got.ID != "" {
			t.Errorf("%s: it gives the key", id)
		}
		if strings.Contains(err.Error(), id) && !strings.Contains("acme-"+uid, id) {
			t.Errorf("it names another's project: %v", err)
		}
	}
	s.projects = []string{"acme-"}
	_, err := d.KeepProject(t.Context(), p, drivers.Org{Name: "acme"})
	fails(t, err, "NotOurs", false, "")
}

// A key that's for no project, or for more than one, is refused.
func TestAKeyThatIsntForOneProject(t *testing.T) {
	s, d, p := start(t)
	for _, ids := range [][]string{{}, {"acme-" + uid, "globex"}, {""}} {
		s.projects = ids
		fails(t, d.Check(t.Context(), p), "Refused", false, "isn't for one project")
		_, err := d.KeepProject(t.Context(), p, acme)
		fails(t, err, "Refused", false, "isn't for one project")
	}
}

// Only Langfuse's own refusal, for want of the right to read, shows that a key can't read.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestWhatShowsThatAKeyOnlyWrites(t *testing.T) {
	s, d, p := start(t)
	s.reads = true
	_, err := d.KeepProject(t.Context(), p, acme)
	fails(t, err, "Refused", false, "doesn't take new traces") // the stand-in has no such path
	// The rest of Langfuse answers as a key that can read gets it. So only that refusal can give the key.
	rest := func(w http.ResponseWriter) bool { w.WriteHeader(200); _, _ = w.Write([]byte("{}")); return true }
	for what, c := range map[string]struct {
		status int
		body   string
	}{
		"turned off":              {404, `{"message":"The observations v2 API is only available in a Langfuse v4 write mode."}`},
		"another reason":          {403, `{"message":"This key names no project"}`},
		"a proxy in front":        {403, `<html>traces:read</html>`},
		"an empty refusal":        {403, ``},
		"a wrong question":        {400, `{"message":"traces:read"}`},
		"yes, and what it is for": {200, `{"message":"traces:read"}`},
	} {
		s.instead = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path == projects {
				return false
			}
			if !strings.HasSuffix(r.URL.Path, "/observations") {
				return rest(w)
			}
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
			return true
		}
		got, err := d.KeepProject(t.Context(), p, acme)
		if fails(t, err, "KeyCanRead", false, "GET /api/public/health"); got.WriteOnly || got.Headers != nil {
			t.Errorf("%s: it gives the key", what)
		}
	}
}

// Each bad answer of Langfuse gives the right reason. The driver tries again if Langfuse is busy or down, and refuses a wrong address.
// The Org gets no key if one of the two calls fails.
func TestWhatLangfuseAnswers(t *testing.T) {
	s, d, p := start(t)
	for what, c := range map[string]struct {
		status int
		body   string
		reason string
		again  bool
		says   string
	}{
		"slow down":     {429, words, "NoAnswer", true, "429"},
		"broken":        {500, words, "NoAnswer", true, "500"},
		"down":          {503, words, "NoAnswer", true, "503"},
		"moved":         {307, words, "Refused", false, "another address"},
		"another path":  {404, words, "Refused", false, "path"},
		"refused":       {403, words, "Refused", false, "403"},
		"another thing": {200, "<html>" + words, "Refused", false, "isn't Langfuse"},
		"no data":       {200, `{"x":"` + words + `"}`, "Refused", false, "isn't Langfuse"},
		"too long":      {200, strings.Repeat(" ", longestAnswer+1), "Refused", false, "too long"},
	} {
		t.Run(what, func(t *testing.T) {
			s.instead = func(w http.ResponseWriter, _ *http.Request) bool {
				w.Header().Set("Location", "/elsewhere")
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
				return true
			}
			s.calls = nil
			fails(t, d.Check(t.Context(), p), c.reason, c.again, c.says)
			if len(s.calls) != 1 {
				t.Errorf("%d calls", len(s.calls))
			}
		})
	}
	// Each of the two calls can fail.
	s.instead = func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.URL.Path == projects:
			return false
		case strings.HasSuffix(r.URL.Path, "/observations"): // its database is down, and all else answers
			w.WriteHeader(502)
		}
		return true
	}
	got, err := d.KeepProject(t.Context(), p, acme)
	if fails(t, err, "NoAnswer", true, "502"); got.Headers != nil || got.WriteOnly {
		t.Error("it gives the key")
	}
}

// Nothing is sent if the Secret doesn't name Langfuse's host, or if a part of the key is missing. The driver uses no proxy, since no
// Secret names one.
//
// Rule: docs/CONTROLLER.md#where-a-secret-may-be-sent
func TestTheKeyGoesOnlyWhereItMay(t *testing.T) {
	s, d, p := start(t)
	fails(t, d.Check(t.Context(), provider(p.URL, "langfuse.example.net", public, secret)), "HostNotAllowed", false, "127.0.0.1")
	fails(t, d.Check(t.Context(), provider(p.URL, "127.0.0.1", public, "")), "CredentialMissing", false, "secret-key")
	fails(t, d.Check(t.Context(), provider("http://a b", "127.0.0.1", public, secret)), "Refused", false, "url")
	if len(s.calls) > 0 {
		t.Errorf("it sent %d calls", len(s.calls))
	}
	fails(t, d.Check(t.Context(), provider(p.URL, "127.0.0.1", public, secret+"\n")), "Refused", false, "line break")
	if d.client.Transport.(*http.Transport).Proxy != nil {
		t.Error("it can use a proxy, which no Secret names")
	}
	if hosts := d.Hosts(p); len(hosts) > 0 {
		t.Errorf("it names %v", hosts)
	}
}

// A Langfuse that hangs or is down doesn't hold up the controller. The call ends in time, and is tried again.
func TestACallEnds(t *testing.T) {
	s, d, p := start(t)
	free := make(chan struct{})
	s.instead = func(http.ResponseWriter, *http.Request) bool { <-free; return true }
	t.Cleanup(func() { close(free) }) // before the server closes, which waits for its calls
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	begin := time.Now()
	fails(t, d.Check(ctx, p), "NoAnswer", true, "no answer")
	if took := time.Since(begin); took > 2*time.Second {
		t.Errorf("it took %s", took)
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	fails(t, d.Check(t.Context(), provider(gone.URL, "127.0.0.1", public, secret)), "NoAnswer", true, "no answer")
}

// A certificate that nobody trusts is refused. With a trusted one, the same server works.
func TestACertificateThatIsntTrusted(t *testing.T) {
	server := httptest.NewTLSServer(&standIn{projects: []string{"acme-" + uid}})
	defer server.Close()
	server.Config.ErrorLog = nil
	fails(t, New().Check(t.Context(), provider(server.URL, "127.0.0.1", public, secret)), "Refused", false, "certificate")

	d := New()
	d.client.Transport.(*http.Transport).TLSClientConfig.RootCAs = server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	if err := d.Check(t.Context(), provider(server.URL, "127.0.0.1", public, secret)); err != nil {
		t.Error(err)
	}
}

// Langfuse 4.101.0 takes a project's id as the user, and then a key of an organization answers just as one of that project that can't read. But
// it can make keys. That was read in its code.
func TestAKeyOfAnOrganizationThatNamesTheProject(t *testing.T) {
	s, d, p := start(t)
	for _, c := range [][2]string{{"acme-" + uid, secret}, {secret, secret}, {public, "acme-" + uid}, {"", secret}} {
		_, err := d.KeepProject(t.Context(), provider(p.URL, "127.0.0.1", c[0], c[1]), acme)
		reason := "Refused"
		if c[0] == "" {
			reason = "CredentialMissing"
		}
		fails(t, err, reason, false, "public-key")
	}
	if len(s.calls) > 0 {
		t.Error("it sent such a key")
	}
}

// A user, a password or a query in the url isn't sent to Langfuse.
func TestAnAddressWithMoreInIt(t *testing.T) {
	s, d, p := start(t)
	u, _ := url.Parse(p.URL)
	u.User, u.RawQuery = url.UserPassword("a", words), "x="+words
	p.URL = u.String()
	if err := d.Check(t.Context(), p); err != nil {
		t.Error(err)
	}
	if slices.ContainsFunc(s.calls, func(r *http.Request) bool { return r.URL.RawQuery != "" }) {
		t.Error("it sends what somebody put in the url")
	}
}

// With --debug, each call has a line. It has no key, and none of Langfuse's words.
//
// Rule: docs/CONTROLLER.md#to-find-a-fault-in-a-driver
func TestEachCallIsInTheDebugLog(t *testing.T) {
	s, d, p := start(t)
	ctx, lines := testlog.Debug(t.Context())
	if _, err := d.KeepProject(ctx, p, acme); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(lines(), "\n")
	if len(lines()) != len(s.calls) || !strings.Contains(text, "GET /api/public/projects") || !strings.Contains(text, `"answer":200`) {
		t.Errorf("%d calls gave\n%s", len(s.calls), text)
	}
	for _, hidden := range []string{secret, public, words, base64.StdEncoding.EncodeToString([]byte(public + ":" + secret))} {
		if strings.Contains(text, hidden) {
			t.Errorf("it shows %q:\n%s", hidden, text)
		}
	}
}
