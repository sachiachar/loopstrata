package proof

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

type issuer struct {
	*httptest.Server
	mu    sync.Mutex
	keys  []any // as they are in the answer
	down  bool
	wait  chan struct{} // an answer waits for it
	asked atomic.Int32
}

func started(t *testing.T, keys ...any) (*issuer, *Checker, *time.Time) {
	t.Helper()
	i := &issuer{keys: keys}
	i.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "configuration") {
			i.asked.Add(1)
			fmt.Fprintf(w, `{"issuer": %q, "jwks_uri": %q}`, i.URL, i.URL+"/keys")
			return
		}
		i.mu.Lock()
		keys, down, wait := i.keys, i.down, i.wait
		i.mu.Unlock()
		if wait != nil {
			<-wait
		}
		if down {
			w.WriteHeader(500)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	}))
	t.Cleanup(i.Close)
	c, err := New(i.URL, "us", i.Client(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	c.now = func() time.Time { return now }
	return i, c, &now
}

func ec() *ecdsa.PrivateKey { k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader); return k }

func public(name string, k any) jose.JSONWebKey {
	return jose.JSONWebKey{Key: k, KeyID: name, Use: "sig"}
}

func (i *issuer) token(t *testing.T, name string, a jose.SignatureAlgorithm, key any) string {
	t.Helper()
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: a, Key: jose.JSONWebKey{Key: key, KeyID: name}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	text, err := jwt.Signed(s).Claims(map[string]any{"iss": i.URL, "sub": "actor/acme/helper--v1", "aud": []string{"us"}, "exp": time.Now().Add(24 * time.Hour).Unix()}).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestTheKeys(t *testing.T) {
	good, big := ec(), must(rsa.GenerateKey(rand.Reader, 2048))
	small := []byte("a shared secret, which is long enough")
	i, c, _ := started(t, public("ec", good.Public()), public("rsa", big.Public()), jose.JSONWebKey{Key: small, KeyID: "shared"},
		jose.JSONWebKey{Key: ec().Public(), KeyID: "sealing", Use: "enc"}, map[string]any{"kty": "of-a-new-kind", "kid": "new"})
	for what, c2 := range map[string]struct{ token, why string }{
		"EC":                    {i.token(t, "ec", jose.ES256, good), ""},
		"RSA":                   {i.token(t, "rsa", jose.RS256, big), ""},
		"another's key":         {i.token(t, "ec", jose.ES256, ec()), "proof's signature"},
		"the other key's name":  {i.token(t, "rsa", jose.ES256, good), "proof's signature"},
		"a shared secret":       {i.token(t, "shared", jose.HS256, small), "proof's form"},
		"an unknown key":        {i.token(t, "other", jose.ES256, good), "proof's key"},
		"no key's name":         {i.token(t, "", jose.ES256, good), "proof's form"},
		"a key that isn't good": {i.token(t, "sealing", jose.ES256, good), "proof's key"},
		"another algorithm":     {i.token(t, "rsa", jose.PS256, big), "proof's form"},
	} {
		s, why := c.Check(t.Context(), c2.token)
		if why != c2.why || (why == "") != (s == Sandbox{"acme", "helper--v1"}) {
			t.Errorf("%s: %q, %v", what, why, s)
		}
	}
	if n := i.asked.Load(); n != 1 {
		t.Errorf("the issuer was asked %d times: made-up tokens overload it", n)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestANewKeyAndOneThatGoes(t *testing.T) {
	first, second := ec(), ec()
	i, c, now := started(t, public("first", first.Public()))
	check := func(name string, k *ecdsa.PrivateKey, want string) {
		t.Helper()
		if _, why := c.Check(t.Context(), i.token(t, name, jose.ES256, k)); why != want {
			t.Errorf("%s: %q, and not %q", name, why, want)
		}
	}
	check("first", first, "")
	i.mu.Lock()
	i.keys = []any{public("second", second.Public())}
	i.mu.Unlock()
	check("second", second, "proof's key") // it's too early to ask again
	check("first", first, "")
	*now = now.Add(readAgain)
	check("second", second, "")
	check("first", first, "proof's key")
	// The issuer is down: the keys count for an hour.
	i.mu.Lock()
	i.down = true
	i.mu.Unlock()
	*now = now.Add(59 * time.Minute)
	check("second", second, "")
	*now = now.Add(2 * time.Minute)
	if c.Ready() {
		t.Error("it's ready with keys of more than an hour ago")
	}
	check("second", second, "proof's key")
}

// While the keys are read again, calls with a known key go on. Those that wait ask only once.
func TestAReadingDelaysOnlyWhatNeedsIt(t *testing.T) {
	known, new := ec(), ec()
	i, c, now := started(t, public("known", known.Public()))
	if _, why := c.Check(t.Context(), i.token(t, "known", jose.ES256, known)); why != "" {
		t.Fatal(why)
	}
	*now = now.Add(readAgain)
	gate := make(chan struct{})
	i.mu.Lock()
	i.wait, i.keys = gate, append(i.keys, public("new", new.Public()))
	i.mu.Unlock()
	fresh, old := i.token(t, "new", jose.ES256, new), i.token(t, "known", jose.ES256, known)
	var waiting sync.WaitGroup
	for range 20 {
		waiting.Go(func() {
			if _, why := c.Check(t.Context(), fresh); why != "" {
				t.Error(why)
			}
		})
	}
	for i.asked.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	done := make(chan string)
	go func() { _, why := c.Check(t.Context(), old); done <- why }()
	select {
	case why := <-done:
		if why != "" {
			t.Error(why)
		}
	case <-time.After(3 * time.Second):
		t.Error("a call with a known key waits for the issuer")
	}
	close(gate)
	waiting.Wait()
	if n := i.asked.Load(); n != 2 {
		t.Errorf("the issuer was asked %d times", n)
	}
}

func TestSettings(t *testing.T) {
	for _, bad := range [][2]string{{"http://idp.example.net", "us"}, {"idp", "us"}, {"https://idp.example.net", ""}} {
		if _, err := New(bad[0], bad[1], http.DefaultClient, nil); err == nil {
			t.Errorf("%v is taken", bad)
		}
	}
}
