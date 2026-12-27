// Package exchange gets an agent's token for a gateway from the identity provider, for the user who asked, and keeps it for a short while.
// docs/IDENTITY-BROKER.md#the-exchange has the design. It knows no identity product: the request is data from the identity driver.
package exchange

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"cel.dev/cel-go/cel"
	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/routes"
)

const (
	answerSize = 64 << 10         // of the identity provider's answer
	answerIn   = 10 * time.Second // the whole exchange
	mostKept   = 100_000          // tokens. With more, none is kept until some have ended
)

// Settings are docs/IDENTITY-BROKER.md#limits.
type Settings struct {
	Keep      time.Duration // the longest that a token is kept
	PerMinute int           // exchanges, for each Org
}

// For is whose token is wanted, and for what.
type For struct {
	Org, Agent  string // names, for a Hold
	OrgUID, UID types.UID
	Token       string // the user's, from the id
	Expires     time.Time
	Issuer      string // the Org's
	User        string // the expression for the user's id
	Audience    string // the agent's own: the user's token has it
	Gateway     routes.Gateway
	Credential  drivers.Credential
}

// Refused is why there's no token.
type Refused struct {
	Answer string // one of the names below
	Why    string // for the log. One of a few fixed words
}

func (r *Refused) Error() string { return r.Answer + ": " + r.Why }

const (
	NotSignedIn  = "NotSignedIn"
	NotReady     = "NotReady"
	LimitReached = "LimitReached"
)

type key struct {
	org, agent types.UID
	token      [sha256.Size]byte
	audience   string
}

type kept struct {
	org, agent string
	token      string
	until      time.Time
}

type minute struct {
	began time.Time
	count int
}

// Exchanger is safe for use by several goroutines.
type Exchanger struct {
	Settings
	client *http.Client
	log    *slog.Logger
	ended  func(org, answer string, took time.Duration)
	env    *cel.Env
	now    func() time.Time

	mu       sync.Mutex
	kept     map[key]kept
	underWay map[key]*flight
	minutes  map[types.UID]*minute
	users    map[string]cel.Program // by the expression
	swept    time.Time
}

// flight is an exchange that's under way. Others who want the same token wait for it.
type flight struct {
	org, agent string
	done       chan struct{}
	token      string
	err        *Refused
	dropped    bool // a Hold came meanwhile
}

// New takes a client that follows no redirect and uses no proxy. ended is told of each exchange: the Org's name, and the answer or "" for a token. It
// must be short.
func New(s Settings, client *http.Client, log *slog.Logger, ended func(org, answer string, took time.Duration)) (*Exchanger, error) {
	if s.Keep < 0 || s.PerMinute < 1 {
		return nil, errors.New("a token is kept for 0 or longer, and each Org may have at least 1 exchange in a minute")
	}
	env, err := cel.NewEnv(cel.Variable("claims", cel.MapType(cel.StringType, cel.DynType)))
	if err != nil {
		return nil, err
	}
	return &Exchanger{Settings: s, client: client, log: log, ended: ended, env: env, now: time.Now, kept: map[key]kept{}, underWay: map[key]*flight{}, minutes: map[types.UID]*minute{},
		users: map[string]cel.Program{}}, nil
}

// User checks what the user's token says, before anything is done with it, and gives the user's id. agent-proxy checked its signature, and signed
// the id that it was in. An error is a *Refused.
func (x *Exchanger) User(f For) (string, error) {
	c, ok := claimsOf(f.Token)
	switch {
	case !ok:
		return "", &Refused{NotSignedIn, "token's form"}
	case c.issuer != f.Issuer:
		return "", &Refused{NotSignedIn, "token's issuer"}
	case !slices.Contains(c.audiences, f.Audience):
		return "", &Refused{NotSignedIn, "token's audience"}
	case !x.now().Before(c.expires):
		return "", &Refused{NotSignedIn, "token's time"}
	}
	user := x.user(f.User, c.all)
	if user == "" {
		return "", &Refused{NotSignedIn, "token's user"}
	}
	return user, nil
}

// Get gives a token for the gateway. An error is a *Refused, or the context's.
func (x *Exchanger) Get(ctx context.Context, f For) (string, error) {
	k := key{f.OrgUID, f.UID, sha256.Sum256([]byte(f.Token)), f.Gateway.Audience}
	x.mu.Lock()
	now := x.now()
	x.sweep(now)
	if had, there := x.kept[k]; there && now.Before(had.until) {
		x.mu.Unlock()
		return had.token, nil
	}
	fl := x.underWay[k]
	if fl == nil {
		if !x.may(f.OrgUID, now) {
			x.mu.Unlock()
			return "", &Refused{LimitReached, "exchanges"}
		}
		fl = &flight{org: f.Org, agent: f.Agent, done: make(chan struct{})}
		x.underWay[k] = fl
		go x.fly(k, fl, f)
	}
	x.mu.Unlock()
	select {
	case <-fl.done:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if fl.err != nil {
		return "", fl.err
	}
	return fl.token, nil
}

// may counts an exchange, if the Org may have another one in this minute.
func (x *Exchanger) may(org types.UID, now time.Time) bool {
	m := x.minutes[org]
	if m == nil || now.Sub(m.began) >= time.Minute {
		m = &minute{began: now}
		x.minutes[org] = m
	}
	if m.count >= x.PerMinute {
		return false
	}
	m.count++
	return true
}

func (x *Exchanger) sweep(now time.Time) {
	if now.Sub(x.swept) < time.Second*10 {
		return
	}
	x.swept = now
	for k, had := range x.kept {
		if !now.Before(had.until) {
			delete(x.kept, k)
		}
	}
	for org, m := range x.minutes {
		if now.Sub(m.began) >= time.Minute {
			delete(x.minutes, org)
		}
	}
}

// Drop forgets the tokens of an agent, or of the whole Org without one. A token that's on its way isn't kept either.
func (x *Exchanger) Drop(org, agent string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for k, had := range x.kept {
		if had.org == org && (agent == "" || had.agent == agent) {
			delete(x.kept, k)
		}
	}
	for _, fl := range x.underWay {
		if fl.org == org && (agent == "" || fl.agent == agent) {
			fl.dropped = true
		}
	}
}

// fly isn't in a caller's context: others wait for the same token.
func (x *Exchanger) fly(k key, fl *flight, f For) {
	ctx, cancel := context.WithTimeout(context.Background(), answerIn)
	defer cancel()
	began, answer := time.Now(), ""
	token, ends, err := x.exchange(ctx, f)
	if err != nil {
		answer = err.Answer
	}
	x.ended(f.Org, answer, time.Since(began))
	x.mu.Lock()
	defer x.mu.Unlock()
	fl.token, fl.err = token, err
	delete(x.underWay, k)
	if now := x.now(); err == nil && !fl.dropped && len(x.kept) < mostKept {
		until := now.Add(x.Keep)
		for _, t := range []time.Time{ends, f.Expires} {
			if t.Before(until) {
				until = t
			}
		}
		if now.Before(until) {
			x.kept[k] = kept{f.Org, f.Agent, token, until}
		}
	}
	close(fl.done)
}

// exchange asks once. Nothing that the provider says is logged: it could have a part of a token.
func (x *Exchanger) exchange(ctx context.Context, f For) (token string, ends time.Time, _ *Refused) {
	no := func(answer, why string) (string, time.Time, *Refused) {
		if answer == NotReady {
			x.log.Error("no token for a gateway", "org", f.Org, "agent", f.Agent, "gateway", f.Gateway.Audience, "why", why)
		}
		return "", time.Time{}, &Refused{answer, why}
	}
	user, err := x.User(f)
	if err != nil {
		return no(NotSignedIn, "token")
	}
	before, _ := claimsOf(f.Token)
	to, err := routes.Address(f.Gateway.Requests.Address)
	if err != nil {
		return no(NotReady, "provider's address")
	}
	id, err := f.Credential.Value(routes.ClientID, to)
	secret, err2 := f.Credential.Value(routes.ClientSecret, to)
	if err != nil || err2 != nil {
		return no(NotReady, "agent's credential")
	}
	form := url.Values{}
	for name, value := range f.Gateway.Requests.User.Form {
		form.Set(name, value)
	}
	form.Set(f.Gateway.Requests.User.TokenIn, f.Token)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, to.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return no(NotReady, "provider's address")
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "application/json")
	r.SetBasicAuth(url.QueryEscape(id), url.QueryEscape(secret)) // RFC 6749, 2.3.1
	a, err := x.client.Do(r)
	if err != nil {
		return no(NotReady, "no answer of the provider")
	}
	defer a.Body.Close()
	b, err := io.ReadAll(io.LimitReader(a.Body, answerSize)) // a longer one is cut off, and then it isn't JSON
	if err != nil {
		return no(NotReady, "provider's answer")
	}
	if a.StatusCode != http.StatusOK {
		var said struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(b, &said)
		// RFC 6749, 5.2, and RFC 8693, 2.2.2. All else is about the agent's client or the request, and not about the user's token.
		if a.StatusCode == http.StatusBadRequest && (said.Error == "invalid_grant" || said.Error == "invalid_request" || said.Error == "invalid_token") {
			return no(NotSignedIn, "exchange")
		}
		return no(NotReady, "provider refuses the agent")
	}
	var got struct {
		Token   string `json:"access_token"`
		Refresh string `json:"refresh_token"`
	}
	if json.Unmarshal(b, &got) != nil || got.Token == "" {
		return no(NotReady, "provider's answer")
	}
	if got.Refresh != "" { // it would outlive the request, and nobody asked for it
		return no(NotReady, "refresh token")
	}
	after, ok := claimsOf(got.Token)
	switch {
	case !ok || strings.ContainsFunc(got.Token, func(c rune) bool { return c <= ' ' || c > '~' }):
		return no(NotReady, "new token's form")
	case after.issuer != f.Issuer || after.issuer != before.issuer:
		return no(NotReady, "new token's issuer")
	case !slices.Contains(after.audiences, f.Gateway.Audience):
		return no(NotReady, "new token's audience")
	case !x.now().Before(after.expires):
		return no(NotReady, "new token's time")
	case x.user(f.User, after.all) != user:
		return no(NotReady, "new token's user")
	}
	if before.expires.Before(after.expires) {
		return got.Token, before.expires, nil
	}
	return got.Token, after.expires, nil
}

// user is what the expression gives. It's empty if that isn't a text, or if the expression fails.
func (x *Exchanger) user(expression string, claims map[string]any) string {
	x.mu.Lock()
	program, known := x.users[expression]
	x.mu.Unlock()
	if !known {
		if ast, issues := x.env.Compile(expression); issues.Err() == nil {
			program, _ = x.env.Program(ast)
		}
		x.mu.Lock()
		if len(x.users) >= 1000 { // records change seldom, and Orgs share expressions
			clear(x.users)
		}
		x.users[expression] = program // nil for one that can't be read: it fails each time
		x.mu.Unlock()
	}
	if program == nil {
		return ""
	}
	v, _, err := program.Eval(map[string]any{"claims": claims})
	if err != nil {
		return ""
	}
	user, _ := v.Value().(string)
	return user
}

type claims struct {
	issuer    string
	audiences []string
	expires   time.Time
	all       map[string]any
}

// claimsOf reads a token without checking its signature. The gateway checks the new one, and agent-proxy checked the user's.
func claimsOf(token string) (c claims, ok bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return c, false
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(b, &c.all) != nil || c.all == nil {
		return c, false
	}
	c.issuer, _ = c.all["iss"].(string)
	switch aud := c.all["aud"].(type) {
	case string:
		c.audiences = []string{aud}
	case []any:
		for _, a := range aud {
			if s, is := a.(string); is {
				c.audiences = append(c.audiences, s)
			}
		}
	}
	ends, ok := c.all["exp"].(float64)
	c.expires = time.Unix(int64(ends), 0)
	return c, ok && c.issuer != ""
}
