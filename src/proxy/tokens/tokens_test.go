package tokens

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"

	"loopstrata.org/proxy/view"
)

const audience = "acme-helper"

// maker is a made-up issuer.
type maker struct {
	*httptest.Server
	mu     sync.Mutex
	keys   []any
	answer http.HandlerFunc // instead of the keys, if not nil
	asked  int
}

func newMaker(t *testing.T, keys ...any) *maker {
	m := &maker{keys: keys}
	m.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.asked++
		answer, keys := m.answer, m.keys
		m.mu.Unlock()
		if answer != nil {
			answer(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	}))
	m.Server.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	t.Cleanup(m.Close)
	return m
}

func (m *maker) set(f func()) { m.mu.Lock(); defer m.mu.Unlock(); f() }

func (m *maker) times() int { m.mu.Lock(); defer m.mu.Unlock(); return m.asked }

// record is as Keycloak's driver writes it.
func (m *maker) record() *view.SignIn {
	s := &view.SignIn{Format: 1, Issuer: m.URL + "/realms/acme", Keys: m.URL + "/keys", Algorithms: []string{"RS256"},
		User: "claims.sub", Roles: "claims.realm_access.roles", Person: "!claims.preferred_username.startsWith('service-account-')"}
	s.Org.From, s.Org.Is = "claims.iss", s.Issuer
	return s
}

func rsaKey(t testing.TB, bits int) *rsa.PrivateKey {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func public(key any, name string) jose.JSONWebKey {
	switch k := key.(type) {
	case *rsa.PrivateKey:
		key = k.Public()
	case *ecdsa.PrivateKey:
		key = k.Public()
	}
	return jose.JSONWebKey{Key: key, KeyID: name, Use: "sig"}
}

// sign makes a token. The headers are added to it.
func sign(t testing.TB, alg jose.SignatureAlgorithm, key any, name string, claims any, headers map[string]any) string {
	t.Helper()
	o := (&jose.SignerOptions{}).WithType("JWT")
	if name != "" {
		o = o.WithHeader("kid", name)
	}
	for k, v := range headers {
		o = o.WithHeader(jose.HeaderKey(k), v)
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: key}, o)
	if err != nil {
		t.Fatal(err)
	}
	b, ok := claims.([]byte)
	if !ok {
		if b, err = json.Marshal(claims); err != nil {
			t.Fatal(err)
		}
	}
	signed, err := s.Sign(b)
	if err != nil {
		t.Fatal(err)
	}
	token, err := signed.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// clock is a Checker's time.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *clock) add(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.t = c.t.Add(d) }

// checker runs until the test ends, with these records.
func checker(t *testing.T, log *slog.Logger, makers []*maker, records func() ([]*view.SignIn, error)) (*Checker, *clock) {
	t.Helper()
	var trusted []byte
	for _, m := range makers {
		trusted = append(trusted, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: m.Certificate().Raw})...)
	}
	c, err := New(Settings{Authorities: trusted}, log)
	if err != nil {
		t.Fatal(err)
	}
	time0 := &clock{t: time.Now()}
	c.now, c.look = time0.now, 5*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { c.Run(ctx, records); close(ended) }()
	t.Cleanup(func() { cancel(); <-ended })
	return c, time0
}

func always(s ...*view.SignIn) func() ([]*view.SignIn, error) {
	return func() ([]*view.SignIn, error) { return s, nil }
}

var silent = slog.New(slog.DiscardHandler)

func ask(token string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/acme/helper/message:send", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	return r
}

// why is the check that refuses, or empty.
func why(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return ""
	}
	n, ok := errors.AsType[*NotSignedIn](err)
	if !ok || n.Error() != "NotSignedIn" {
		t.Fatalf("the answer shows more: %v", err)
	}
	return n.Why
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

// Each token here is good except for one thing.
func TestEachCheck(t *testing.T) {
	good, other, small := rsaKey(t, 2048), rsaKey(t, 2048), rsaKey(t, 1024)
	curve, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("a shared secret of at least 32 bytes")
	forEncryption, ofPS256 := public(other, "encrypts"), public(other, "ps256")
	forEncryption.Use, ofPS256.Algorithm = "enc", "PS256"
	m := newMaker(t, public(good, "one"), public(curve, "curve"), public(small, "small"), forEncryption, ofPS256, jose.JSONWebKey{Key: secret, KeyID: "secret"},
		map[string]any{"kty": "NEW", "kid": "later"}, "not a key")
	how := m.record()
	c, now := checker(t, silent, []*maker{m}, always(how))
	eventually(t, "the keys aren't read", func() bool { return len(c.named(how.Keys, "one")) == 1 })

	at := now.now().Unix()
	claims := func(change func(map[string]any)) map[string]any {
		out := map[string]any{"iss": how.Issuer, "aud": audience, "exp": at + 300, "iat": at, "sub": "u-1", "preferred_username": "ada",
			"realm_access": map[string]any{"roles": []string{"support", "customer"}}}
		if change != nil {
			change(out)
		}
		return out
	}
	with := func(key string, value any) string {
		return sign(t, jose.RS256, good, "one", claims(func(m map[string]any) {
			if value == nil {
				delete(m, key)
			} else {
				m[key] = value
			}
		}), nil)
	}
	record := func(change func(*view.SignIn)) *view.SignIn {
		out := *how
		change(&out)
		return &out
	}
	valid := with("azp", "front")
	parts := strings.Split(valid, ".")
	b64 := base64.RawURLEncoding.EncodeToString

	type row struct {
		token string
		how   *view.SignIn // the good one if nil
		why   string
	}
	rows := map[string]row{
		"a good token":                          {valid, nil, ""},
		"for several audiences":                 {with("aud", []string{"other", audience}), nil, ""},
		"a clock 50 s behind":                   {with("exp", at-50), nil, ""},
		"a clock 50 s ahead":                    {with("iat", at+50), nil, ""},
		"an nbf 50 s ahead":                     {with("nbf", at+50), nil, ""},
		"it lives for an hour":                  {with("exp", at+3600), nil, ""},
		"times with a fraction":                 {with("exp", float64(at)+300.5), nil, ""},
		"no roles":                              {with("realm_access", map[string]any{"roles": []string{}}), nil, ""},
		"another algorithm that the record has": {sign(t, jose.ES256, curve, "curve", claims(nil), nil), record(func(s *view.SignIn) { s.Algorithms = []string{"ES256"} }), ""},

		"no good record":                      {valid, &view.SignIn{}, "record"},
		"too long":                            {with("more", strings.Repeat("x", maxSize)), nil, "size"},
		"not a token":                         {"abc", nil, "form"},
		"two parts":                           {parts[0] + "." + parts[1], nil, "form"},
		"the form of JSON":                    {`{"payload":"` + parts[1] + `","protected":"` + parts[0] + `","signature":"` + parts[2] + `"}`, nil, "form"},
		"content that isn't JSON":             {sign(t, jose.RS256, good, "one", []byte("hello"), nil), nil, "form"},
		"content that's null":                 {sign(t, jose.RS256, good, "one", []byte("null"), nil), nil, "form"},
		"the algorithm none":                  {b64([]byte(`{"alg":"none","kid":"one"}`)) + "." + parts[1] + ".", nil, "algorithm"},
		"an algorithm the record hasn't":      {sign(t, jose.PS256, good, "one", claims(nil), nil), nil, "algorithm"},
		"a shared secret":                     {sign(t, jose.HS256, secret, "secret", claims(nil), nil), record(func(s *view.SignIn) { s.Algorithms = []string{"HS256", "none"} }), "record"},
		"the public key as a shared secret":   {sign(t, jose.HS256, good.N.Bytes(), "one", claims(nil), nil), record(func(s *view.SignIn) { s.Algorithms = []string{"RS256", "HS256"} }), "algorithm"},
		"a key for another algorithm":         {sign(t, jose.RS256, other, "ps256", claims(nil), nil), nil, "algorithm"},
		"no name of a key":                    {sign(t, jose.RS256, good, "", claims(nil), nil), nil, "key"},
		"a key that's unknown":                {sign(t, jose.RS256, other, "two", claims(nil), nil), nil, "key"},
		"a key for encryption":                {sign(t, jose.RS256, other, "encrypts", claims(nil), nil), nil, "key"},
		"a key that's too small":              {sign(t, jose.RS256, small, "small", claims(nil), nil), nil, "key"},
		"the keys of another issuer":          {valid, record(func(s *view.SignIn) { s.Keys = "https://other.example.net/keys" }), "key"},
		"another's key under this name":       {sign(t, jose.RS256, other, "one", claims(nil), nil), nil, "signature"},
		"its own key in the token":            {sign(t, jose.RS256, other, "one", claims(nil), map[string]any{"jwk": public(other, "one"), "jku": m.URL + "/other"}), nil, "signature"},
		"changed content":                     {parts[0] + "." + b64([]byte(`{"iss":"`+how.Issuer+`","sub":"root"}`)) + "." + parts[2], nil, "signature"},
		"no signature":                        {parts[0] + "." + parts[1] + ".", nil, "signature"},
		"something it must know, and doesn't": {sign(t, jose.RS256, good, "one", claims(nil), map[string]any{"crit": []string{"new"}, "new": 1}), nil, "signature"},
		"another issuer":                      {with("iss", how.Issuer+"2"), nil, "issuer"},
		"no issuer":                           {with("iss", nil), nil, "issuer"},
		"a record without an issuer":          {with("iss", ""), record(func(s *view.SignIn) { s.Issuer = "" }), "issuer"},
		"another agent's audience":            {with("aud", "acme-other"), nil, "audience"},
		"a gateway's audience":                {with("aud", []string{"loopstrata-tools", "loopstrata-models"}), nil, "audience"},
		"no audience":                         {with("aud", nil), nil, "audience"},
		"a part of the audience":              {with("aud", audience[:5]), nil, "audience"},
		"an audience that's no text":          {with("aud", map[string]any{audience: true}), nil, "audience"},
		"it ended":                            {with("exp", at-61), nil, "time"},
		"no end":                              {with("exp", nil), nil, "time"},
		"an end that's text":                  {with("exp", fmt.Sprint(at+300)), nil, "time"},
		"no beginning":                        {with("iat", nil), nil, "time"},
		"made later":                          {with("iat", at+70), nil, "time"},
		"it begins later":                     {with("nbf", at+70), nil, "time"},
		"a beginning that's text":             {with("nbf", "now"), nil, "time"},
		"it lives for more than an hour":      {with("exp", at+3601), nil, "time"},
		"another Org of the same issuer":      {with("org", "birch"), record(func(s *view.SignIn) { s.Org.From, s.Org.Is = "claims.org", "acme" }), "org"},
		"no Org, where the record needs one":  {valid, record(func(s *view.SignIn) { s.Org.From, s.Org.Is = "claims.org", "acme" }), "org"},
		"a record without an Org":             {with("org", ""), record(func(s *view.SignIn) { s.Org.From, s.Org.Is = "claims.org", "" }), "org"},
		"a client's own token":                {with("preferred_username", "service-account-helper"), nil, "person"},
		"no name to see who it is":            {with("preferred_username", nil), nil, "person"},
		"a record that doesn't say yes or no": {valid, record(func(s *view.SignIn) { s.Person = "'true'" }), "person"},
		"an expression that can't be read":    {valid, record(func(s *view.SignIn) { s.Person = "claims.(" }), "person"},
		"no expression":                       {valid, record(func(s *view.SignIn) { s.Person = "" }), "person"},
		"no user":                             {with("sub", nil), nil, "person"},
		"an empty user":                       {with("sub", ""), nil, "person"},
		"a user that's a number":              {with("sub", 7), nil, "person"},
		"roles that aren't there":             {with("realm_access", nil), nil, "roles"},
		"roles that are one text":             {with("realm_access", map[string]any{"roles": "support"}), nil, "roles"},
		"a role that's no text":               {with("realm_access", map[string]any{"roles": []any{"support", 7}}), nil, "roles"},
		"roles that are a map":                {with("realm_access", map[string]any{"roles": map[string]any{"support": true}}), nil, "roles"},
	}
	for what, r := range rows {
		if r.how == nil {
			r.how = how
		}
		user, err := c.Check(ask(r.token), r.how, audience)
		if got := why(t, err); got != r.why || (user != nil) != (r.why == "") {
			t.Errorf("%s: refused by %q, and not by %q", what, got, r.why)
		}
	}
	user, err := c.Check(ask(valid), how, audience)
	if err != nil || user.ID != "u-1" || !slices.Equal(user.Roles, []string{"support", "customer"}) || user.Token != valid {
		t.Errorf("the user is %+v, %v", user, err)
	}

	// What's wrong is in the request, or there's no such Org or agent.
	for what, r := range map[string]struct {
		change   func(*http.Request)
		how      *view.SignIn
		audience string
		why      string
	}{
		"small letters":           {func(r *http.Request) { r.Header.Set("Authorization", "bearer "+valid) }, how, audience, ""},
		"no header":               {func(r *http.Request) { r.Header.Del("Authorization") }, how, audience, "place"},
		"two headers":             {func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+valid) }, how, audience, "place"},
		"another scheme":          {func(r *http.Request) { r.Header.Set("Authorization", "Basic "+valid) }, how, audience, "place"},
		"no token":                {func(r *http.Request) { r.Header.Set("Authorization", "Bearer") }, how, audience, "place"},
		"two spaces":              {func(r *http.Request) { r.Header.Set("Authorization", "Bearer  "+valid) }, how, audience, "form"},
		"a second one in a line":  {func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+valid+", Bearer "+valid) }, how, audience, "form"},
		"in the address too":      {func(r *http.Request) { r.URL.RawQuery = "access_token=" + valid }, how, audience, "place"},
		"an Org without a record": {func(*http.Request) {}, nil, audience, "record"},
		"no such agent":           {func(*http.Request) {}, how, "", "audience"},
	} {
		q := ask(valid)
		r.change(q)
		_, err := c.Check(q, r.how, r.audience)
		if got := why(t, err); got != r.why {
			t.Errorf("%s: refused by %q, and not by %q", what, got, r.why)
		}
	}
}

func TestKeysChange(t *testing.T) {
	one, two := rsaKey(t, 2048), rsaKey(t, 2048)
	m := newMaker(t, public(one, "one"))
	how := m.record()
	var log bytes.Buffer
	c, now := checker(t, slog.New(slog.NewTextHandler(&log, nil)), []*maker{m}, always(how))
	token := func(key any, name string) string {
		at := now.now().Unix()
		return sign(t, jose.RS256, key, name, map[string]any{"iss": how.Issuer, "aud": audience, "exp": at + 300, "iat": at, "sub": "u", "preferred_username": "ada",
			"realm_access": map[string]any{"roles": []string{}}}, nil)
	}
	is := func(key any, name string) string {
		_, err := c.Check(ask(token(key, name)), how, audience)
		return why(t, err)
	}
	becomes := func(key any, name, want string) {
		t.Helper()
		eventually(t, fmt.Sprintf("the key %s isn't %q", name, want), func() bool { return is(key, name) == want })
	}
	settle := func() { time.Sleep(50 * time.Millisecond) } // Run has looked several times
	becomes(one, "one", "")

	// A new key: the first token is refused, and that makes the proxy read the keys again. Not more than once in 10 seconds.
	now.add(readAgain)
	settle()
	before := m.times()
	m.set(func() { m.keys = []any{public(one, "one"), public(two, "two")} })
	if got := is(two, "two"); got != "key" {
		t.Errorf("a key that nobody has read: %q", got)
	}
	becomes(two, "two", "")
	for range 20 {
		is(one, "made-up")
	}
	settle()
	if n := m.times() - before; n != 1 {
		t.Errorf("the keys were read %d times", n)
	}
	now.add(readAgain)
	settle()
	if n := m.times() - before; n != 2 {
		t.Errorf("after 10 seconds, the keys were read %d times", n)
	}

	// The issuer removes a key.
	m.set(func() { m.keys = []any{public(two, "two")} })
	settle()
	if got := is(one, "one"); got != "" {
		t.Errorf("before the next reading: %q", got)
	}
	now.add(readEvery)
	becomes(one, "one", "key")
	becomes(two, "two", "")
	settle()

	// It gives no good answer for an hour. A key of another issuer never counts.
	for what, answer := range map[string]http.HandlerFunc{
		"an error":   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		"no JSON":    func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>") },
		"no keys":    func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "{}") },
		"a redirect": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) },
		"too much": func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, `{"keys": [], "x": "`+strings.Repeat("x", keysSize)+`"}`)
		},
	} {
		asked := m.times()
		m.set(func() { m.answer = answer })
		now.add(readEvery)
		eventually(t, "nobody asks", func() bool { return m.times() > asked })
		settle()
		if n := m.times() - asked; n != 1 {
			t.Errorf("%s: asked %d times", what, n) // twice if a redirect is followed
		}
		if got := is(two, "two"); got != "" {
			t.Errorf("%s: after less than an hour, %q", what, got)
		}
	}
	now.add(11 * time.Minute) // 50 minutes passed already
	if got := is(two, "two"); got != "key" {
		t.Errorf("after more than an hour: %q", got)
	}
	m.set(func() { m.answer = nil })
	settle()
	now.add(readAgain)
	becomes(two, "two", "")

	// It says that it has no key any more. That's an answer.
	m.set(func() { m.keys = []any{} })
	now.add(readEvery)
	becomes(two, "two", "key")
	if s := log.String(); strings.Contains(s, "eyJ") || strings.Contains(s, "ada") {
		t.Errorf("the log has a token or a claim: %s", s)
	}
}

// One issuer hangs, and one isn't trusted. A third works, and an Org that comes later does too.
func TestIssuersDoNotDisturbEachOther(t *testing.T) {
	key := rsaKey(t, 2048)
	hangs, stranger, works, later := newMaker(t, public(key, "k")), newMaker(t, public(key, "k")), newMaker(t, public(key, "k")), newMaker(t, public(key, "k"))
	done := make(chan struct{})
	hangs.answer = func(http.ResponseWriter, *http.Request) { <-done }
	t.Cleanup(func() { close(done) })
	// Each server of httptest has the same certificate, so the stranger's address has a name that isn't in it.
	stranger.URL = strings.Replace(stranger.URL, "127.0.0.1", "localhost", 1)

	var mu sync.Mutex
	records, old := []*view.SignIn{hangs.record(), stranger.record(), works.record()}, false
	c, now := checker(t, silent, []*maker{works}, func() ([]*view.SignIn, error) {
		mu.Lock()
		defer mu.Unlock()
		if old {
			return nil, view.ErrOld
		}
		return slices.Clone(records), nil
	})
	has := func(m *maker) bool { return len(c.named(m.record().Keys, "k")) == 1 }
	eventually(t, "the issuer that works isn't read", func() bool { return has(works) })
	if has(hangs) || has(stranger) || has(later) {
		t.Error("an issuer has keys that nobody could read")
	}
	mu.Lock()
	records = append(records, later.record())
	mu.Unlock()
	eventually(t, "the Org that came later isn't read", func() bool { return has(later) })

	// An old view knows no records. The keys stay, and are read again as before.
	mu.Lock()
	old = true
	mu.Unlock()
	before := works.times()
	now.add(readEvery)
	eventually(t, "with an old view, the keys aren't read", func() bool { return works.times() > before })
	if !has(works) {
		t.Error("with an old view, the keys are gone")
	}
	// An Org that left takes its issuer's keys along.
	mu.Lock()
	old, records = false, []*view.SignIn{works.record()}
	mu.Unlock()
	eventually(t, "the keys of an Org that left stay", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return len(c.issuers) == 1 && slices.Collect(maps.Keys(c.issuers))[0] == works.record().Keys
	})
}

func TestAuthoritiesThatCannotBeRead(t *testing.T) {
	if _, err := New(Settings{Authorities: []byte("hello")}, silent); err == nil {
		t.Error("it starts without the authorities that somebody gave it")
	}
}

// An issuer that doesn't answer counts until it does.
func TestUnreadIssuers(t *testing.T) {
	one := public(rsaKey(t, 2048), "one")
	good, bad := newMaker(t, one), newMaker(t, one)
	bad.set(func() { bad.answer = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) } })
	c, now := checker(t, silent, []*maker{good, bad}, always(good.record(), bad.record()))
	eventually(t, "one issuer is unread", func() bool { return good.times() > 0 && c.Unread() == 1 })
	bad.set(func() { bad.answer = nil })
	now.add(readAgain)
	eventually(t, "no issuer is unread", func() bool { return c.Unread() == 0 })
}

// Until each issuer was asked once, a good token can be refused. So the program waits for that before it's ready, and not for one that's down.
func TestStarted(t *testing.T) {
	one := public(rsaKey(t, 2048), "one")
	slow, down, later := newMaker(t, one), newMaker(t, one), newMaker(t, one)
	answers, never := make(chan struct{}), make(chan struct{})
	slow.set(func() {
		slow.answer = func(w http.ResponseWriter, _ *http.Request) { <-answers; w.WriteHeader(500) }
	})
	down.set(func() { down.answer = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) } })
	later.set(func() { later.answer = func(http.ResponseWriter, *http.Request) { <-never } })
	answer := sync.OnceFunc(func() { close(answers) })
	t.Cleanup(func() { answer(); close(never) })

	var mu sync.Mutex
	var records []*view.SignIn // nil while the view is old
	c, _ := checker(t, silent, []*maker{slow, down, later}, func() ([]*view.SignIn, error) {
		mu.Lock()
		defer mu.Unlock()
		if records == nil {
			return nil, view.ErrOld
		}
		return slices.Clone(records), nil
	})
	time.Sleep(50 * time.Millisecond)
	if c.Started() {
		t.Error("it has started, and knows no records")
	}
	set := func(r ...*view.SignIn) { mu.Lock(); defer mu.Unlock(); records = r }
	set(slow.record(), down.record())
	eventually(t, "the issuers are asked", func() bool { return slow.times() > 0 && c.Unread() == 1 })
	if c.Started() {
		t.Error("it has started, and one issuer hasn't answered yet")
	}
	answer()
	eventually(t, "it starts, though both issuers are down", c.Started)
	set(slow.record(), down.record(), later.record())
	eventually(t, "the new Org's issuer is asked", func() bool { return later.times() > 0 })
	if !c.Started() {
		t.Error("a new Org's issuer stops everybody")
	}

	none, _ := checker(t, silent, []*maker{slow}, always())
	eventually(t, "it starts without an Org", none.Started)
}
