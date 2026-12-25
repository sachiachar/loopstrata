// Package state is agent-proxy's address for the controller. docs/AGENT-PROXY.md#the-address-for-the-controller has the design.
package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"k8s.io/client-go/rest"
)

const (
	// Audience is what the controller asks its token for. A token for the API server, or for another program, isn't taken.
	Audience = "agent-proxy"

	maxToken  = 8 << 10
	skew      = 60 * time.Second // how wrong a clock may be
	readEvery = 10 * time.Minute // the API server's keys
	readAgain = 10 * time.Second // at most, after a failure or for a key that's unknown
	readFor   = 5 * time.Second
	maxAnswer = 1 << 20
)

// Caller knows the controller by its service account token. It asks the API server for its public keys, and never about a token. So a replica
// that's cut off can still say that it refuses. It keeps the last keys for as long as it gets no others.
type Caller struct {
	subject string
	client  *http.Client
	host    string
	log     *slog.Logger
	now     func() time.Time
	look    time.Duration // how often Run looks if there's something to read

	mu     sync.Mutex
	issuer string
	keys   []jose.JSONWebKey
	read   time.Time // the keys are from then. Zero for never
	tried  time.Time
	wanted bool // a token named a key that isn't here
}

// NewCaller takes tokens of one service account only.
func NewCaller(config *rest.Config, namespace, account string, log *slog.Logger) (*Caller, error) {
	client, err := rest.HTTPClientFor(config)
	if err != nil {
		return nil, err
	}
	host, _, err := rest.DefaultServerUrlFor(config)
	if err != nil {
		return nil, err
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Caller{subject: "system:serviceaccount:" + namespace + ":" + account, client: client, host: strings.TrimSuffix(host.String(), "/"), log: log, now: time.Now, look: time.Second}, nil
}

// Run reads the API server's keys until the context ends.
func (c *Caller) Run(ctx context.Context) {
	tick := time.NewTicker(c.look)
	defer tick.Stop()
	wrong := ""
	for {
		if c.due() {
			err := c.readKeys(ctx)
			switch {
			case ctx.Err() != nil:
				return
			case err == nil:
				wrong = ""
			case err.Error() != wrong:
				wrong = err.Error()
				c.log.Warn("the API server's keys can't be read", "error", err)
			}
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}

func (c *Caller) due() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if !c.tried.IsZero() && now.Sub(c.tried) < readAgain || !c.wanted && !c.read.IsZero() && now.Sub(c.read) < readEvery {
		return false
	}
	c.tried, c.wanted = now, false
	return true
}

func (c *Caller) readKeys(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, readFor)
	defer cancel()
	var about struct {
		Issuer string `json:"issuer"`
	}
	if err := c.ask(ctx, "/.well-known/openid-configuration", &about); err != nil {
		return err
	}
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	// Not the address that the first answer names: that can be outside the cluster.
	if err := c.ask(ctx, "/openid/v1/jwks", &set); err != nil {
		return err
	}
	var keys []jose.JSONWebKey
	for _, raw := range set.Keys {
		var k jose.JSONWebKey
		if json.Unmarshal(raw, &k) == nil && k.KeyID != "" && k.Valid() && k.IsPublic() {
			keys = append(keys, k)
		}
	}
	if about.Issuer == "" || len(keys) == 0 {
		return errors.New("the API server names no issuer or no key")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.issuer, c.keys, c.read = about.Issuer, keys, c.now()
	return nil
}

func (c *Caller) ask(ctx context.Context, path string, into any) error {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, c.host+path, nil)
	if err != nil {
		return err
	}
	a, err := c.client.Do(r)
	if err != nil {
		return err
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: the status is %d", path, a.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(a.Body, maxAnswer)).Decode(into); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// Is says whether the controller sent the request. If not, why is the check that failed, for the log. It holds nothing of the token.
func (c *Caller) Is(r *http.Request) (why string) {
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 {
		return "place"
	}
	scheme, token, _ := strings.Cut(headers[0], " ")
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		return "place"
	}
	if len(token) > maxToken {
		return "size"
	}
	// The algorithms that an API server signs with. A shared secret is never one of them.
	signed, err := jose.ParseSignedCompact(token, []jose.SignatureAlgorithm{jose.RS256, jose.ES256, jose.ES384, jose.ES512})
	if err != nil || len(signed.Signatures) != 1 {
		return "form"
	}
	issuer, key := c.key(signed.Signatures[0].Header.KeyID)
	if key == nil {
		return "key"
	}
	content, err := signed.Verify(key.Key)
	if err != nil {
		return "signature"
	}
	var claims struct {
		Issuer    string   `json:"iss"`
		Subject   string   `json:"sub"`
		Audiences []string `json:"aud"` // an API server always writes a list
		Ends      float64  `json:"exp"`
		Begins    float64  `json:"nbf"`
	}
	if json.Unmarshal(content, &claims) != nil {
		return "form"
	}
	now := float64(c.now().Unix())
	switch {
	case claims.Issuer != issuer:
		return "issuer"
	case !slices.Contains(claims.Audiences, Audience):
		return "audience"
	case claims.Ends <= now-skew.Seconds() || claims.Begins > now+skew.Seconds():
		return "time"
	case claims.Subject != c.subject:
		return "account"
	}
	return ""
}

func (c *Caller) key(name string) (issuer string, key *jose.JSONWebKey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.keys {
		if c.keys[i].KeyID == name {
			return c.issuer, &c.keys[i]
		}
	}
	c.wanted = true
	return "", nil
}
