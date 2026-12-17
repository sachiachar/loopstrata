package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hpke"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// substrate plays the two parts of Substrate that the broker relies on: the issuer of sandboxes' tokens, and the egress gateway that adds
// one. It's written from Substrate 1.0.1's docs (actor-jwts.md, egress-credential-injection.md), so it shows that the broker agrees with
// them, and not that Substrate does.
type substrate struct {
	issuer *httptest.Server
	key    *ecdsa.PrivateKey
	asked  atomic.Int64 // how often its keys were fetched
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func newSubstrate(t testing.TB) *substrate {
	s := &substrate{}
	s.key, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, 200, map[string]any{"issuer": s.issuer.URL, "jwks_uri": s.issuer.URL + "/openid/v1/jwks"})
	})
	mux.HandleFunc("/openid/v1/jwks", func(w http.ResponseWriter, _ *http.Request) {
		s.asked.Add(1)
		answer(w, 200, map[string]any{"keys": []any{map[string]string{"kty": "EC", "crv": "P-256", "alg": "ES256", "use": "sig", "kid": "one",
			"x": b64(s.key.X.FillBytes(make([]byte, 32))), "y": b64(s.key.Y.FillBytes(make([]byte, 32)))}}})
	})
	s.issuer = httptest.NewTLSServer(mux)
	t.Cleanup(s.issuer.Close)
	return s
}

func (s *substrate) claims(sandbox string) map[string]any {
	now := time.Now().Unix()
	return map[string]any{"iss": s.issuer.URL, "sub": "actor/" + sandbox, "aud": []string{"loopstrata-broker"}, "iat": now, "nbf": now - 300, "exp": now + 900}
}

func (s *substrate) sign(claims map[string]any, header map[string]string) string {
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(claims)
	text := b64(h) + "." + b64(c)
	digest := sha256.Sum256([]byte(text))
	r, sig, _ := ecdsa.Sign(rand.Reader, s.key, digest[:])
	return text + "." + b64(append(r.FillBytes(make([]byte, 32)), sig.FillBytes(make([]byte, 32))...))
}

func (s *substrate) token(sandbox string) string {
	return s.sign(s.claims(sandbox), map[string]string{"alg": "ES256", "kid": "one", "typ": "JWT"})
}

// egress is the way out of one sandbox: it replaces the header if the call has it, whatever is in it.
func (s *substrate) egress(t testing.TB, sandbox, to string) string {
	target, _ := url.Parse(to)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = 4096
	proxy := &httputil.ReverseProxy{FlushInterval: -1, Transport: transport, Rewrite: func(p *httputil.ProxyRequest) {
		p.SetURL(target)
		if _, sent := p.In.Header["Authorization"]; sent {
			p.Out.Header.Set("Authorization", "Bearer "+s.token(sandbox))
		}
	}}
	g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NewResponseController(w).EnableFullDuplex()
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(g.Close)
	return g.URL
}

type world struct {
	*substrate
	broker, upstream string
	public           hpke.PublicKey
	b                *broker
}

func newWorld(t testing.TB) *world {
	w := &world{substrate: newSubstrate(t)}
	dir := t.TempDir()
	if err := writeKeys(filepath.Join(dir, "key"), filepath.Join(dir, "pub")); err != nil {
		t.Fatal(err)
	}
	private, err := readPrivate(filepath.Join(dir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	if w.public, err = readPublic(filepath.Join(dir, "pub")); err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(upstream())
	t.Cleanup(up.Close)
	target, _ := url.Parse(up.URL)
	w.b = &broker{proofs: &verifier{issuer: w.issuer.URL, audience: "loopstrata-broker", client: w.issuer.Client()}, key: private, replica: "one", to: map[string]*url.URL{"model": target, "mcp": target}}
	server := httptest.NewServer(w.b.handler())
	t.Cleanup(server.Close)
	w.broker, w.upstream = server.URL, up.URL
	return w
}

func (w *world) id(t testing.TB, sandbox string, ttl time.Duration) string {
	id, err := sealID(w.public, requestID{Sandbox: sandbox, User: "ada", Expires: time.Now().Add(ttl).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// asks one of the agent's tests, as it would run in the sandbox `acme/one`.
func (w *world) asks(t *testing.T, test string, q url.Values) string {
	a := httptest.NewServer(newAgent(w.egress(t, "acme/one", w.broker), w.egress(t, "acme/one", w.upstream)).handler())
	defer a.Close()
	got, err := http.Get(a.URL + test + "?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer got.Body.Close()
	text, _ := io.ReadAll(got.Body)
	return string(text)
}

func TestTheAgentsTestsPass(t *testing.T) {
	w := newWorld(t)
	mine := w.id(t, "acme/one", time.Hour)
	for test, q := range map[string]url.Values{
		"/proof":   {"me": {"acme/one"}, "other": {"acme/two"}, "id": {mine}, "otherid": {w.id(t, "acme/two", time.Hour)}, "expired": {w.id(t, "acme/one", -time.Second)}},
		"/streams": {"id": {mine}, "silence": {"1s"}},
		"/load":    {"id": {mine}, "streams": {"50"}, "calls": {"20"}, "watch": {"0s"}, "hold": {"2s"}, "most": {"1s"}},
	} {
		out := w.asks(t, test, q)
		if !strings.Contains(out, "\nPASSED") || strings.Contains(out, "not tested") {
			t.Errorf("%s:\n%s", test, out)
		}
	}
	if w.b.open.Load() != 0 {
		t.Errorf("%d calls are still counted as open", w.b.open.Load())
	}
}

// The agent's tests must be able to fail: with an egress gateway that adds nothing, adds the other's name, or holds an answer back.
func TestTheAgentsTestsFailWhenTheyShould(t *testing.T) {
	w := newWorld(t)
	q := url.Values{"me": {"acme/one"}, "other": {"acme/two"}, "id": {w.id(t, "acme/one", time.Hour)}, "silence": {"3s"}}
	target, _ := url.Parse(w.broker)
	late := httputil.NewSingleHostReverseProxy(target)
	late.FlushInterval = time.Hour
	late.ModifyResponse = func(r *http.Response) error {
		if r.Header.Get("Content-Type") == "text/event-stream" { // which Go's proxy would pass on at once
			all, err := io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(all)))
			return err
		}
		return nil
	}
	lateServer := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+w.token("acme/one"))
		late.ServeHTTP(rw, r)
	}))
	defer lateServer.Close()
	for name, c := range map[string]struct{ broker, test string }{
		"adds nothing": {w.broker, "/proof"}, "adds the other's": {w.egress(t, "acme/two", w.broker), "/proof"}, "holds back": {lateServer.URL, "/streams"},
	} {
		a := httptest.NewServer(newAgent(c.broker, w.upstream).handler())
		got, err := http.Get(a.URL + c.test + "?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(got.Body)
		got.Body.Close()
		a.Close()
		if !strings.Contains(string(text), "\nFAILED") {
			t.Errorf("%s: it passed:\n%s", name, text)
		}
	}
}

func TestProofsThatAreRefused(t *testing.T) {
	w := newWorld(t)
	normal := map[string]string{"alg": "ES256", "kid": "one", "typ": "JWT"}
	with := func(name string, value any) string {
		c := w.claims("acme/one")
		if c[name] = value; value == nil {
			delete(c, name)
		}
		return w.sign(c, normal)
	}
	good := w.token("acme/one")
	dot := strings.LastIndex(good, ".")
	other := newSubstrate(t)
	stranger := other.sign(w.claims("acme/one"), normal)
	for name, header := range map[string][]string{
		"none":                       nil,
		"the placeholder":            {"Bearer none"},
		"another scheme":             {"Basic " + good},
		"two of them":                {"Bearer " + good, "Bearer " + good},
		"no signature":               {"Bearer " + good[:dot+1]},
		"a changed signature":        {"Bearer " + good[:dot+1] + b64(make([]byte, 64))},
		"alg none":                   {"Bearer " + w.sign(w.claims("acme/one"), map[string]string{"alg": "none", "kid": "one"})},
		"alg HS256":                  {"Bearer " + w.sign(w.claims("acme/one"), map[string]string{"alg": "HS256", "kid": "one"})},
		"another's key":              {"Bearer " + stranger},
		"another issuer":             {"Bearer " + with("iss", "https://idp.example.net")},
		"another audience":           {"Bearer " + with("aud", []string{"somebody-else"})},
		"expired":                    {"Bearer " + with("exp", time.Now().Unix()-1)},
		"no expiry":                  {"Bearer " + with("exp", nil)},
		"not valid yet":              {"Bearer " + with("nbf", time.Now().Unix()+60)},
		"a worker, for the sandbox":  {"Bearer " + with("sub", "worker-for-actor/acme/one")},
		"a name with too many parts": {"Bearer " + with("sub", "actor/acme/one/two")},
	} {
		r := httptest.NewRequest("GET", "/whoami", nil)
		r.Header["Authorization"] = header
		if sandbox, err := w.b.proofs.sandbox(r, time.Now()); err == nil {
			t.Errorf("%s: accepted as %s", name, sandbox)
		}
	}
	r := httptest.NewRequest("GET", "/whoami", nil)
	r.Header.Set("Authorization", "Bearer "+good)
	if name, err := w.b.proofs.sandbox(r, time.Now()); name != "acme/one" || err != nil {
		t.Errorf("a good one: %q, %v", name, err)
	}
}

func TestAnRSAKeyWorksToo(t *testing.T) {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	v := &verifier{issuer: "https://i", audience: "b", keys: map[string]crypto.PublicKey{"r": &k.PublicKey}}
	text := b64([]byte(`{"alg":"RS256","kid":"r"}`)) + "." + b64([]byte(`{"iss":"https://i","aud":["b"],"sub":"actor/acme/one","exp":100}`))
	digest := sha256.Sum256([]byte(text))
	signature, _ := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, digest[:])
	if name, err := v.check(text+"."+b64(signature), time.Unix(50, 0)); name != "acme/one" || err != nil {
		t.Errorf("a good one: %q, %v", name, err)
	}
	signature[0]++
	if _, err := v.check(text+"."+b64(signature), time.Unix(50, 0)); err == nil {
		t.Error("a changed signature was accepted")
	}
}

func TestMadeUpKeysDontOverloadTheIssuer(t *testing.T) {
	w := newWorld(t)
	for range 50 {
		w.b.proofs.check(w.sign(w.claims("acme/one"), map[string]string{"alg": "ES256", "kid": "made-up"}), time.Now())
	}
	if n := w.asked.Load(); n != 1 {
		t.Errorf("it was asked %d times", n)
	}
}

func TestIDsThatAreRefused(t *testing.T) {
	w := newWorld(t)
	good := w.id(t, "acme/one", time.Hour)
	changed := []byte(good)
	if changed[len(changed)/2]++; changed[len(changed)/2] > 'z' {
		changed[len(changed)/2] = 'A'
	}
	for expected, id := range map[string]string{"NoID": "", "BadID": string(changed), "OtherSandbox": w.id(t, "acme/two", time.Hour), "ExpiredID": w.id(t, "acme/one", 0)} {
		if _, err := openID(w.b.key, id, "acme/one", time.Now()); err == nil || err.Error() != expected {
			t.Errorf("%s: %v", expected, err)
		}
	}
	if got, err := openID(w.b.key, good, "acme/one", time.Now()); err != nil || got.User != "ada" {
		t.Errorf("a good one: %v, %v", got, err)
	}
	if strings.Contains(good, b64([]byte("ada"))) {
		t.Error("the id shows the user")
	}
}

func TestKeysAreNeverReplaced(t *testing.T) {
	dir := t.TempDir()
	private, public := filepath.Join(dir, "key"), filepath.Join(dir, "pub")
	if err := writeKeys(private, public); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(private)
	if writeKeys(private, public) == nil {
		t.Error("it wrote over a key")
	}
	if after, _ := os.ReadFile(private); string(after) != string(before) {
		t.Error("the key changed")
	}
	if info, _ := os.Stat(private); info.Mode().Perm() != 0o600 {
		t.Errorf("others may read the key: %v", info.Mode())
	}
}

// An answer can begin while the end of the question is still being read. Without full duplex, Go's server then closes the question, and about
// one answer in a thousand was cut off.
func TestNoAnswerIsCutOffWhenItBegins(t *testing.T) {
	w := newWorld(t)
	a, id := newAgent(w.egress(t, "acme/one", w.broker), ""), w.id(t, "acme/one", time.Hour)
	var lost atomic.Int64
	var all sync.WaitGroup
	for range 100 {
		all.Go(func() {
			for range 200 {
				s, err := a.open(a.broker+"/mcp/tool?silence=1ms", id, `{"jsonrpc":"2.0","id":1,"method":"tools/call"}`, 10*time.Second)
				if err != nil {
					lost.Add(1)
					continue
				}
				if !s.until("last") {
					lost.Add(1)
				}
				s.close()
			}
		})
	}
	all.Wait()
	if n := lost.Load(); n > 0 {
		t.Errorf("%d of 20000 answers were cut off", n)
	}
}
