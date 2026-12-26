// Package proof says which sandbox calls. Substrate's egress gateway adds a token for it ("actor JWT") that no agent can write or choose.
// docs/IDENTITY-BROKER.md#a-call-step-by-step has the design.
package proof

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

const (
	readEvery = 10 * time.Minute // the issuer's keys
	readAgain = 10 * time.Second // at most, after a failure or for a key that's unknown. So made-up tokens can't overload the issuer
	keepFor   = time.Hour        // the keys of an issuer that doesn't answer
	readFor   = 5 * time.Second  // then it counts as no answer
	keysSize  = 1 << 20          // of an answer. A longer one is cut off, and then it isn't JSON
)

// Sandbox is the one that calls.
type Sandbox struct{ Space, Name string }

func (s Sandbox) String() string { return s.Space + "/" + s.Name }

// Checker is safe for use by several goroutines. Run keeps the issuer's keys.
type Checker struct {
	issuer, audience string
	client           *http.Client
	log              *slog.Logger
	now              func() time.Time

	mu      sync.Mutex
	keys    jose.JSONWebKeySet
	read    time.Time     // when the reading that gave the keys began. Zero for never
	tried   time.Time     // when the last one began
	reading chan struct{} // closed when the one that's under way ends. nil for none
}

// New takes an issuer with https. The client must follow no redirect.
func New(issuer, audience string, client *http.Client, log *slog.Logger) (*Checker, error) {
	if u, err := url.Parse(issuer); err != nil || u.Scheme != "https" || u.Host == "" || audience == "" {
		return nil, errors.New("the issuer of the proofs is an address with https, and their audience isn't empty")
	}
	return &Checker{issuer: issuer, audience: audience, client: client, log: log, now: time.Now}, nil
}

// Run reads the keys again and again, until the context ends. So a key that the issuer took away stops, and calls seldom wait for one.
func (c *Checker) Run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		c.mu.Lock()
		due := c.now().Sub(c.read) >= readEvery
		c.mu.Unlock()
		if due {
			c.fetch(ctx)
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}

// Ready says whether there are keys that count.
func (c *Checker) Ready() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.good()
}

func (c *Checker) good() bool { return !c.read.IsZero() && c.now().Sub(c.read) < keepFor }

// Check gives the sandbox, or why the token proves none. The reason is one of a few fixed words, and holds nothing of the token.
func (c *Checker) Check(ctx context.Context, token string) (s Sandbox, why string) {
	signed, err := jwt.ParseSigned(token, []jose.SignatureAlgorithm{jose.ES256, jose.RS256})
	if err != nil || len(signed.Headers) != 1 || signed.Headers[0].KeyID == "" {
		return s, "proof's form"
	}
	key, ok := c.key(ctx, signed.Headers[0].KeyID)
	if !ok {
		return s, "proof's key"
	}
	if key.Algorithm != "" && key.Algorithm != signed.Headers[0].Algorithm {
		return s, "proof's signature"
	}
	var claims jwt.Claims
	if signed.Claims(key.Key, &claims) != nil { // go-jose refuses an algorithm that isn't for this kind of key
		return s, "proof's signature"
	}
	now := c.now()
	switch {
	case claims.Issuer != c.issuer:
		return s, "proof's issuer"
	case !claims.Audience.Contains(c.audience):
		return s, "proof's audience"
	case claims.Expiry == nil || !now.Before(claims.Expiry.Time()) || claims.NotBefore != nil && now.Before(claims.NotBefore.Time()):
		return s, "proof's time"
	}
	// The same keys sign `worker-for-actor/...`, which isn't the sandbox itself.
	name, found := strings.CutPrefix(claims.Subject, "actor/")
	parts := strings.Split(name, "/")
	if !found || len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return s, "proof's subject"
	}
	return Sandbox{parts[0], parts[1]}, ""
}

// key waits for a new reading if the key is unknown, but not while it holds the lock: calls with a known key go on.
func (c *Checker) key(ctx context.Context, name string) (jose.JSONWebKey, bool) {
	for again := false; ; again = true {
		c.mu.Lock()
		if c.good() {
			if found := c.keys.Key(name); len(found) == 1 {
				c.mu.Unlock()
				return found[0], true
			}
		}
		c.mu.Unlock()
		if again || !c.fetch(ctx) {
			return jose.JSONWebKey{}, false
		}
	}
}

// fetch reads the keys, or waits for the reading that's under way. It's false if it's too early for another, or if the caller goes away.
func (c *Checker) fetch(ctx context.Context) bool {
	c.mu.Lock()
	wait := c.reading
	if wait == nil {
		if !c.tried.IsZero() && c.now().Sub(c.tried) < readAgain {
			c.mu.Unlock()
			return false
		}
		wait = make(chan struct{})
		c.reading, c.tried = wait, c.now()
		go func() { // not in the caller's context: others wait for it too
			keys, err := c.ask()
			c.mu.Lock()
			defer c.mu.Unlock()
			if err != nil {
				c.log.Error("the keys of Substrate's issuer can't be read", "error", err)
			} else {
				c.keys, c.read = keys, c.tried
			}
			c.reading = nil
			close(wait)
		}()
	}
	c.mu.Unlock()
	select {
	case <-wait:
		return true
	case <-ctx.Done():
		return false
	}
}

func (c *Checker) ask() (keys jose.JSONWebKeySet, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), readFor)
	defer cancel()
	var about struct {
		Issuer string `json:"issuer"`
		Keys   string `json:"jwks_uri"`
	}
	if err := c.get(ctx, strings.TrimSuffix(c.issuer, "/")+"/.well-known/openid-configuration", &about); err != nil {
		return keys, err
	}
	if about.Issuer != c.issuer {
		return keys, errors.New("it calls itself another name")
	}
	if u, err := url.Parse(about.Keys); err != nil || u.Scheme != "https" {
		return keys, errors.New("its keys aren't behind https")
	}
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := c.get(ctx, about.Keys, &set); err != nil {
		return keys, err
	}
	for _, raw := range set.Keys {
		var k jose.JSONWebKey
		if json.Unmarshal(raw, &k) == nil && usable(k) { // others may be of a new kind
			keys.Keys = append(keys.Keys, k)
		}
	}
	if len(keys.Keys) == 0 {
		return keys, errors.New("it has no key that can be used")
	}
	return keys, nil
}

// usable says whether a key can check a proof: a public one with a name, for signatures. Never a shared secret.
func usable(k jose.JSONWebKey) bool {
	if k.KeyID == "" || !k.Valid() || k.Use != "" && k.Use != "sig" {
		return false
	}
	switch key := k.Key.(type) {
	case *rsa.PublicKey:
		return key.N.BitLen() >= 2048
	case *ecdsa.PublicKey:
		return key.Curve == elliptic.P256()
	}
	return false
}

func (c *Checker) get(ctx context.Context, address string, into any) error {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	a, err := c.client.Do(r)
	if err != nil {
		return err
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		return fmt.Errorf("the status is %d", a.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(a.Body, keysSize)).Decode(into) != nil {
		return errors.New("the answer isn't JSON as it must be")
	}
	return nil
}
