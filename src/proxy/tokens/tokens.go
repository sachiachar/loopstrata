// Package tokens checks the token of the user who asks. It knows no identity product: the record signin-<org> says how a token of the Org's
// users looks. docs/AGENT-PROXY.md#tokens has the design.
package tokens

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types/ref"
	"github.com/go-jose/go-jose/v4"

	"loopstrata.org/proxy/view"
)

const (
	// maxSize is a token's. It must fit in the request's id, with all else that's in there.
	maxSize = 8 << 10
	// skew is how wrong a clock may be.
	skew = 60 * time.Second
)

// Settings are docs/AGENT-PROXY.md#settings.
type Settings struct {
	MaxLife     time.Duration // of a token. An hour if zero
	Authorities []byte        // in PEM: trusted for issuers, besides the public ones
}

// Checker checks tokens with the issuers' keys, which Run reads. It's safe for use by several goroutines.
type Checker struct {
	maxLife time.Duration
	client  *http.Client
	log     *slog.Logger
	env     *cel.Env
	now     func() time.Time
	look    time.Duration // how often Run looks for something to read

	mu       sync.Mutex
	issuers  map[string]*issuer // by the address of their keys
	known    bool               // the records were read once
	started  bool               // see Started
	programs map[string]cel.Program
}

func New(s Settings, log *slog.Logger) (*Checker, error) {
	trusted, err := x509.SystemCertPool()
	if err != nil {
		return nil, err
	}
	if len(s.Authorities) > 0 && !trusted.AppendCertsFromPEM(s.Authorities) {
		return nil, errors.New("the certificate authorities for issuers can't be read")
	}
	if s.MaxLife == 0 {
		s.MaxLife = time.Hour
	}
	env, err := cel.NewEnv(cel.Variable("claims", cel.MapType(cel.StringType, cel.DynType)))
	if err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: trusted, MinVersion: tls.VersionTLS12}
	transport.MaxConnsPerHost = 8 // many Orgs can share an identity provider, and are all read at the start
	return &Checker{maxLife: s.MaxLife, log: log, env: env, now: time.Now, look: time.Second, issuers: map[string]*issuer{}, programs: map[string]cel.Program{},
		client: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// User is who asks, as a checked token says.
type User struct {
	ID    string
	Roles []string
	Token string // for the request's id. Never for a log
}

// NotSignedIn is the answer to each token that isn't good. Its text is always the same: the caller doesn't learn which check failed.
type NotSignedIn struct {
	// Why is the check that failed, for a metric and for tests. It holds nothing of the token.
	Why string
}

func (*NotSignedIn) Error() string { return "NotSignedIn" }

// asymmetric is the algorithms that a record may name. With a shared secret, whoever can check a token could make one.
var asymmetric = []jose.SignatureAlgorithm{jose.RS256, jose.RS384, jose.RS512, jose.PS256, jose.PS384, jose.PS512, jose.ES256, jose.ES384, jose.ES512, jose.EdDSA}

// Check gives the user if the request has a good token of the Org's, for the agent with this audience. how is the Org's record, and nil if it
// has no good one. The audience is the Agent's status.audience, and empty if there's no such agent. All these fail in the same way.
func (c *Checker) Check(r *http.Request, how *view.SignIn, audience string) (*User, error) {
	user, why := c.check(r, how, audience)
	if why != "" {
		return nil, &NotSignedIn{why}
	}
	return user, nil
}

func (c *Checker) check(r *http.Request, how *view.SignIn, audience string) (user *User, why string) {
	headers := r.Header.Values("Authorization")
	if len(headers) != 1 || r.URL.Query().Has("access_token") {
		return nil, "place"
	}
	scheme, token, _ := strings.Cut(headers[0], " ")
	if !strings.EqualFold(scheme, "Bearer") || token == "" {
		return nil, "place"
	}
	if len(token) > maxSize {
		return nil, "size"
	}
	if how == nil {
		return nil, "record"
	}
	var allowed []jose.SignatureAlgorithm
	for _, a := range asymmetric {
		if slices.Contains(how.Algorithms, string(a)) {
			allowed = append(allowed, a)
		}
	}
	if len(allowed) == 0 {
		return nil, "record"
	}
	signed, err := jose.ParseSignedCompact(token, allowed)
	if _, other := errors.AsType[*jose.ErrUnexpectedSignatureAlgorithm](err); other {
		return nil, "algorithm"
	} else if err != nil || len(signed.Signatures) != 1 {
		return nil, "form"
	}
	header := signed.Signatures[0].Header
	keys := c.named(how.Keys, header.KeyID)
	if len(keys) == 0 {
		return nil, "key"
	}
	keys = slices.DeleteFunc(keys, func(k jose.JSONWebKey) bool { return k.Algorithm != "" && k.Algorithm != header.Algorithm })
	if len(keys) == 0 {
		return nil, "algorithm"
	}
	var content []byte
	for _, k := range keys {
		if content, err = signed.Verify(k.Key); err == nil {
			break
		}
	}
	if err != nil {
		return nil, "signature"
	}

	// From here on, the issuer wrote what's read. It can still be for somebody else.
	var claims map[string]any
	if json.Unmarshal(content, &claims) != nil || claims == nil {
		return nil, "form"
	}
	if iss, _ := claims["iss"].(string); iss == "" || iss != how.Issuer {
		return nil, "issuer"
	}
	if audience == "" || !isFor(claims["aud"], audience) {
		return nil, "audience"
	}
	if !c.inTime(claims) {
		return nil, "time"
	}
	if from, ok := c.value(how.Org.From, claims).(string); !ok || from == "" || from != how.Org.Is {
		return nil, "org"
	}
	if person, _ := c.value(how.Person, claims).(bool); !person {
		return nil, "person"
	}
	id, _ := c.value(how.User, claims).(string)
	if id == "" {
		return nil, "person"
	}
	roles, ok := c.list(how.Roles, claims)
	if !ok {
		return nil, "roles"
	}
	return &User{ID: id, Roles: roles, Token: token}, ""
}

// isFor says whether the claim aud, a name or a list of names, has this one.
func isFor(aud any, audience string) bool {
	if one, ok := aud.(string); ok {
		return one == audience
	}
	list, _ := aud.([]any)
	return slices.Contains(list, any(audience))
}

// inTime checks when the token begins and ends. exp and iat are required.
func (c *Checker) inTime(claims map[string]any) bool {
	ends, hasEnd := claims["exp"].(float64)
	made, hasMade := claims["iat"].(float64)
	begins, hasBegin := claims["nbf"]
	from, isTime := begins.(float64)
	if !hasEnd || !hasMade || hasBegin && !isTime {
		return false
	}
	now := float64(c.now().UnixMilli()) / 1000
	return ends > now-skew.Seconds() && made <= now+skew.Seconds() && from <= now+skew.Seconds() && ends-made <= c.maxLife.Seconds()
}

// value is what an expression of a record gives for these claims. It's nil if the expression fails, such as for a claim that isn't there.
func (c *Checker) value(expression string, claims map[string]any) any {
	if v := c.eval(expression, claims); v != nil {
		return v.Value()
	}
	return nil
}

// list is the same for a list of texts. It's false for anything else.
func (c *Checker) list(expression string, claims map[string]any) ([]string, bool) {
	v := c.eval(expression, claims)
	if v == nil {
		return nil, false
	}
	list, err := v.ConvertToNative(reflect.TypeFor[[]any]())
	if err != nil {
		return nil, false
	}
	var out []string
	for _, x := range list.([]any) {
		if r, ok := x.(ref.Val); ok {
			x = r.Value()
		}
		s, ok := x.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func (c *Checker) eval(expression string, claims map[string]any) ref.Val {
	c.mu.Lock()
	program, known := c.programs[expression]
	c.mu.Unlock()
	if !known {
		if ast, issues := c.env.Compile(expression); issues.Err() == nil {
			program, _ = c.env.Program(ast)
		}
		c.mu.Lock()
		if len(c.programs) >= 1000 { // records change seldom, and Orgs share expressions
			clear(c.programs)
		}
		c.programs[expression] = program // nil for one that can't be read: it fails each time
		c.mu.Unlock()
	}
	if program == nil {
		return nil
	}
	v, _, err := program.Eval(map[string]any{"claims": claims})
	if err != nil {
		return nil
	}
	return v
}
