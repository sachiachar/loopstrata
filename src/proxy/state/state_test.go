package state

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"k8s.io/client-go/rest"

	"loopstrata.org/proxy/sandboxes"
)

const issuer = "https://kubernetes.default.svc"

// server plays the API server, as far as its public keys go.
type server struct {
	*httptest.Server
	mu    sync.Mutex
	keys  []jose.JSONWebKey
	down  bool
	asked int
}

func (s *server) set(f func()) { s.mu.Lock(); defer s.mu.Unlock(); f() }

func newKey(t *testing.T, name string) jose.JSONWebKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return jose.JSONWebKey{Key: k, KeyID: name}
}

func newServer(t *testing.T, keys ...jose.JSONWebKey) *server {
	s := &server{keys: keys}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.asked++
		switch {
		case s.down:
			http.Error(w, "down", http.StatusServiceUnavailable)
		case r.URL.Path == "/.well-known/openid-configuration":
			// The address of the keys is never asked.
			json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": "https://evil.example.net/keys"})
		case r.URL.Path == "/openid/v1/jwks":
			var set jose.JSONWebKeySet
			for _, k := range s.keys {
				set.Keys = append(set.Keys, k.Public())
			}
			json.NewEncoder(w).Encode(set)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func newCaller(t *testing.T, s *server) *Caller {
	t.Helper()
	c, err := NewCaller(&rest.Config{Host: s.URL}, "loopstrata-system", "controller", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func sign(t *testing.T, k jose.JSONWebKey, claims any) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: k}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(claims)
	signed, err := signer.Sign(b)
	if err != nil {
		t.Fatal(err)
	}
	out, err := signed.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func good() map[string]any {
	now := time.Now().Unix()
	return map[string]any{"iss": issuer, "sub": "system:serviceaccount:loopstrata-system:controller", "aud": []string{Audience}, "iat": now, "nbf": now, "exp": now + 600}
}

func with(name string, value any) map[string]any {
	c := good()
	if c[name] = value; value == nil {
		delete(c, name)
	}
	return c
}

func asks(headers ...string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/state", nil)
	for _, h := range headers {
		r.Header.Add("Authorization", h)
	}
	return r
}

func TestOnlyTheController(t *testing.T) {
	k := newKey(t, "one")
	c := newCaller(t, newServer(t, k))
	token := sign(t, k, good())
	if why := c.Is(asks("Bearer " + token)); why != "key" {
		t.Error("before any key is read:", why)
	}
	if err := c.readKeys(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	part := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	claims, _ := json.Marshal(good())
	unsigned := part(`{"alg":"none","kid":"one"}`) + "." + part(string(claims)) + "."
	shared := part(`{"alg":"HS256","kid":"one"}`) + "." + part(string(claims)) + "." + part("signature")
	for name, x := range map[string]struct {
		r   *http.Request
		why string
	}{
		"good":                     {asks("Bearer " + token), ""},
		"good, in lower case":      {asks("bearer " + token), ""},
		"no token":                 {asks(), "place"},
		"two":                      {asks("Bearer "+token, "Bearer "+token), "place"},
		"another scheme":           {asks("Basic " + token), "place"},
		"an empty one":             {asks("Bearer "), "place"},
		"too long":                 {asks("Bearer " + strings.Repeat("a", maxToken+1)), "size"},
		"no token at all":          {asks("Bearer hello"), "form"},
		"without a signature":      {asks("Bearer " + unsigned), "form"},
		"with a shared secret":     {asks("Bearer " + shared), "form"},
		"an unknown key":           {asks("Bearer " + sign(t, newKey(t, "two"), good())), "key"},
		"another key of that name": {asks("Bearer " + sign(t, newKey(t, "one"), good())), "signature"},
		"another issuer":           {asks("Bearer " + sign(t, k, with("iss", "https://evil.example.net"))), "issuer"},
		"for the API server":       {asks("Bearer " + sign(t, k, with("aud", []string{issuer}))), "audience"},
		"for nobody":               {asks("Bearer " + sign(t, k, with("aud", nil))), "audience"},
		"another account":          {asks("Bearer " + sign(t, k, with("sub", "system:serviceaccount:loopstrata-system:reader"))), "account"},
		"another namespace":        {asks("Bearer " + sign(t, k, with("sub", "system:serviceaccount:acme:controller"))), "account"},
		"ended":                    {asks("Bearer " + sign(t, k, with("exp", now-61))), "time"},
		"without an end":           {asks("Bearer " + sign(t, k, with("exp", nil))), "time"},
		"not yet":                  {asks("Bearer " + sign(t, k, with("nbf", now+65))), "time"},
	} {
		if why := c.Is(x.r); why != x.why {
			t.Errorf("%s: %q, and not %q", name, why, x.why)
		}
	}
}

func eventually(t *testing.T, what string, so func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if so() {
			return
		}
	}
	t.Fatal("this never came: ", what)
}

func TestTheKeys(t *testing.T) {
	one, two := newKey(t, "one"), newKey(t, "two")
	s := newServer(t, one)
	c := newCaller(t, s)
	var mu sync.Mutex
	later := time.Duration(0)
	c.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return time.Now().Add(later) }
	c.look = 5 * time.Millisecond
	pass := func(d time.Duration) { mu.Lock(); defer mu.Unlock(); later += d }
	asked := func() (n int) { s.set(func() { n = s.asked }); return n }
	is := func(k jose.JSONWebKey) bool {
		return c.Is(asks("Bearer "+sign(t, k, with("exp", time.Now().Add(100*time.Hour).Unix())))) == ""
	}
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})
	go func() { c.Run(ctx); close(ended) }()
	defer func() { cancel(); <-ended }()
	eventually(t, "the first key", func() bool { return is(one) })

	// A key that's unknown is asked for again, and not more than every 10 seconds.
	s.set(func() { s.keys = []jose.JSONWebKey{one, two} })
	before := asked()
	for range 20 {
		if is(two) {
			t.Fatal("it knows the key before it can")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if asked() != before {
		t.Error("it asked again within 10 seconds")
	}
	pass(readAgain)
	eventually(t, "the second key", func() bool { return is(two) })

	// Cut off, it keeps the last ones.
	s.set(func() { s.down = true })
	pass(50 * time.Hour)
	before = asked()
	eventually(t, "a try that fails", func() bool { return asked() > before })
	if !is(one) || !is(two) {
		t.Error("it forgot the keys when it was cut off")
	}

	// One that's taken away isn't good any more, after 10 minutes at most.
	s.set(func() { s.down, s.keys = false, []jose.JSONWebKey{two} })
	pass(readEvery)
	eventually(t, "the first key is gone", func() bool { return !is(one) })
	if !is(two) {
		t.Error("the other one is gone too")
	}
}

func TestBadAnswersAboutKeys(t *testing.T) {
	k := newKey(t, "one")
	b, _ := json.Marshal(map[string]any{"issuer": issuer, "keys": []jose.JSONWebKey{k.Public()}})
	keys := string(b)
	for name, h := range map[string]http.HandlerFunc{
		"no JSON": func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "hello") },
		"no key": func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"issuer": "`+issuer+`", "keys": []}`)
		},
		"a secret": func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"issuer": "`+issuer+`", "keys": [{"kty": "oct", "kid": "one", "k": "AAAA"}]}`)
		},
		"no issuer": func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"keys": []}`) },
		"a redirect to good keys": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/elsewhere" {
				http.Redirect(w, r, "/elsewhere", http.StatusFound)
				return
			}
			io.WriteString(w, keys)
		},
		"good keys with a 403": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, keys)
		},
	} {
		s := &server{Server: httptest.NewServer(h)}
		if err := newCaller(t, s).readKeys(t.Context()); err == nil {
			t.Error(name, "is taken")
		}
		s.Close()
	}
}

func TestTheAddress(t *testing.T) {
	k := newKey(t, "one")
	c := newCaller(t, newServer(t, k))
	if err := c.readKeys(t.Context()); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	h := Handler("agent-proxy-7c9f-x2x8q", c, func() sandboxes.State {
		return sandboxes.State{Age: 4, Holds: []sandboxes.HoldState{{Org: "acme", Name: "stop", UID: "u"}}, Agents: []sandboxes.AgentState{}}
	}, slog.New(slog.NewTextHandler(&log, nil)))
	token := sign(t, k, good())
	ask := func(method, path string, headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		for _, x := range headers {
			r.Header.Add("Authorization", x)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	want := `{"replica":"agent-proxy-7c9f-x2x8q","age":4,"refusesAll":false,"holds":[{"org":"acme","name":"stop","uid":"u"}],"agents":[]}` + "\n"
	if w := ask("GET", "/state", "Bearer "+token); w.Code != 200 || w.Body.String() != want || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
		t.Error(w.Code, w.Body, w.Header())
	}
	for _, x := range [][2]string{{"POST", "/state"}, {"GET", "/"}, {"GET", "/state/x"}, {"POST", "/acme/helper/message:send"}} {
		if w := ask(x[0], x[1], "Bearer "+token); w.Code < 400 || strings.Contains(w.Body.String(), "acme") {
			t.Error(x, w.Code, w.Body)
		}
		// Who isn't the controller doesn't learn which paths there are.
		if w := ask(x[0], x[1]); w.Code != 401 || w.Body.String() != "NotSignedIn\n" || w.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Error("without a token:", x, w.Code, w.Body)
		}
	}
	stranger := sign(t, k, with("sub", "system:serviceaccount:acme:default"))
	if w := ask("GET", "/state", "Bearer "+stranger); w.Code != 401 || strings.Contains(w.Body.String(), "acme") {
		t.Error("a stranger:", w.Code, w.Body)
	}
	if said := log.String(); !strings.Contains(said, "account") || strings.Contains(said, stranger) || strings.Contains(said, "serviceaccount") {
		t.Error("the log has", said)
	}
}
