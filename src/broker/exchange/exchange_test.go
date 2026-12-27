package exchange

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/routes"
)

func token(claims map[string]any) string {
	b, _ := json.Marshal(claims)
	return "e30." + base64.RawURLEncoding.EncodeToString(b) + ".c2ln"
}

// provider gives tokens that end at `ends`. An answer waits for gate, if there's one.
type provider struct {
	*httptest.Server
	asked atomic.Int32
	ends  time.Time
	gate  chan struct{}
}

func started(t *testing.T, s Settings) (*provider, *Exchanger, *time.Time) {
	t.Helper()
	p := &provider{ends: time.Now().Add(time.Hour)}
	p.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.asked.Add(1)
		if p.gate != nil {
			<-p.gate
		}
		json.NewEncoder(w).Encode(map[string]string{"access_token": token(map[string]any{"iss": "i", "aud": r.FormValue("scope"), "sub": "ada", "exp": p.ends.Unix()})})
	}))
	t.Cleanup(p.Close)
	x, err := New(s, p.Client(), slog.New(slog.DiscardHandler), func(string, string, time.Duration) {})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	x.now = func() time.Time { return now }
	return p, x, &now
}

func (p *provider) wants(ends time.Duration) For {
	return For{Org: "acme", Agent: "helper", OrgUID: "o", UID: "a", Token: token(map[string]any{"iss": "i", "aud": "helper", "sub": "ada", "exp": time.Now().Add(ends).Unix()}),
		Expires: time.Now().Add(5 * time.Minute), Issuer: "i", User: "claims.sub", Audience: "helper",
		Gateway: routes.Gateway{Audience: "models", Requests: drivers.TokenRequests{Address: p.URL, User: drivers.TokenRequest{TokenIn: "t", Form: map[string]string{"scope": "models"}}}},
		Credential: drivers.NewCredential(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{drivers.HostsAnnotation: "127.0.0.1"}},
			Data: map[string][]byte{"id": []byte("i"), "secret": []byte("s")}})}
}

// A token is kept until the first of these has passed.
func TestHowLongATokenIsKept(t *testing.T) {
	const keep = 4 * time.Minute
	for what, c := range map[string]struct {
		change func(*provider, *For)
		until  time.Duration
	}{
		"the setting":          {func(*provider, *For) {}, keep},
		"the id":               {func(_ *provider, f *For) { f.Expires = time.Now().Add(2 * time.Minute) }, 2 * time.Minute},
		"the user's own token": {func(p *provider, f *For) { *f = p.wants(2 * time.Minute) }, 2 * time.Minute},
		"the new token":        {func(p *provider, _ *For) { p.ends = time.Now().Add(2 * time.Minute) }, 2 * time.Minute},
	} {
		p, x, now := started(t, Settings{Keep: keep, PerMinute: 100})
		f := p.wants(time.Hour)
		c.change(p, &f)
		get := func() { x.Get(context.Background(), f) }
		get()
		*now = now.Add(c.until - 5*time.Second)
		if get(); p.asked.Load() != 1 {
			t.Errorf("%s: %d exchanges before its time", what, p.asked.Load())
		}
		*now = now.Add(10 * time.Second)
		p.ends = now.Add(time.Hour)
		if get(); what != "the user's own token" && p.asked.Load() != 2 {
			t.Errorf("%s: %d exchanges after its time", what, p.asked.Load())
		}
		if _, err := x.User(f); what == "the user's own token" && err == nil {
			t.Error("a user's token that has ended is taken")
		}
	}
}

// A token is only for the same Org, Agent, user's token and gateway.
func TestNobodyGetsAnothersToken(t *testing.T) {
	p, x, _ := started(t, Settings{Keep: time.Minute, PerMinute: 100})
	base := p.wants(time.Hour)
	x.Get(t.Context(), base)
	for what, change := range map[string]func(*For){
		"another Org":   func(f *For) { f.OrgUID = "o2" },
		"another Agent": func(f *For) { f.UID = "a2" },
		"another user":  func(f *For) { f.Token = p.wants(2 * time.Hour).Token },
		"another gateway": func(f *For) {
			f.Gateway.Audience = "tools"
			f.Gateway.Requests.User.Form = map[string]string{"scope": "tools"}
		},
	} {
		f, before := base, p.asked.Load()
		change(&f)
		if _, err := x.Get(t.Context(), f); err != nil {
			t.Errorf("%s: %v", what, err)
		}
		if p.asked.Load() != before+1 {
			t.Errorf("%s gets a token that was there", what)
		}
	}
}

// An exchange that began before a Hold isn't kept after it. Whoever waited for it takes a last look before the call.
func TestAHoldDuringAnExchange(t *testing.T) {
	for _, c := range []struct {
		org, agent string
		drops      bool
	}{{"acme", "helper", true}, {"acme", "", true}, {"acme", "other", false}, {"globex", "", false}} {
		p, x, _ := started(t, Settings{Keep: time.Minute, PerMinute: 100})
		p.gate = make(chan struct{})
		var all sync.WaitGroup
		all.Go(func() { x.Get(context.Background(), p.wants(time.Hour)) })
		for p.asked.Load() == 0 {
			time.Sleep(time.Millisecond)
		}
		x.Drop(c.org, c.agent)
		close(p.gate)
		all.Wait()
		if kept := len(x.kept) == 1; kept == c.drops {
			t.Errorf("a Hold on %s/%s: kept %t", c.org, c.agent, kept)
		}
		x.Drop(c.org, c.agent)
		if kept := len(x.kept) == 1; kept == c.drops {
			t.Errorf("a later Hold on %s/%s: kept %t", c.org, c.agent, kept)
		}
	}
}

// Who gives up doesn't end the exchange for the others.
func TestOneWhoWaitsGoesAway(t *testing.T) {
	p, x, _ := started(t, Settings{Keep: time.Minute, PerMinute: 100})
	p.gate = make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan error)
	go func() { _, err := x.Get(ctx, p.wants(time.Hour)); first <- err }()
	for p.asked.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	second := make(chan error)
	f := p.wants(time.Hour)
	go func() { _, err := x.Get(t.Context(), f); second <- err }()
	cancel()
	if err := <-first; err != context.Canceled {
		t.Error(err)
	}
	close(p.gate)
	if err := <-second; err != nil {
		t.Error(err)
	}
}

func TestTheMinute(t *testing.T) {
	p, x, now := started(t, Settings{PerMinute: 3})
	ask := func(org types.UID) error {
		f := p.wants(time.Hour)
		f.OrgUID = org
		_, err := x.Get(t.Context(), f)
		return err
	}
	for range 3 {
		if err := ask("o"); err != nil {
			t.Fatal(err)
		}
	}
	if r, ok := ask("o").(*Refused); !ok || r.Answer != LimitReached {
		t.Error("a fourth exchange in a minute")
	}
	if err := ask("o2"); err != nil {
		t.Errorf("another Org waits for it: %v", err)
	}
	*now = now.Add(time.Minute)
	if err := ask("o"); err != nil {
		t.Error(err)
	}
}
