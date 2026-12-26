// Package requestid is the request's id: agent-proxy seals the user's token into it, and only the identity broker can open it. Both use this package,
// so they can't disagree about the format. docs/AGENT-PROXY.md#the-requests-id has the design.
package requestid

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// Header has the id, in a message to an agent and in each call that the agent makes for it.
	Header = "Loopstrata-Request"

	format = "1"
	// sealedFor is in the encryption, so a key or a text of another use opens nothing here.
	sealedFor = "loopstrata request, 1"
	// maxSize is an id's. The largest token fits, with the longest names.
	maxSize = 12 << 10
	// skew is how far the broker's clock may be behind the proxy's.
	skew = 60 * time.Second
)

// ID is what's sealed.
type ID struct {
	Sandbox string `json:"sandbox"` // <atespace>/<name>
	Token   string `json:"token"`   // the user's. Never for a log
	Trace   string `json:"trace"`
	Issued  int64  `json:"issued"`  // in Unix seconds, and so is Expires
	Expires int64  `json:"expires"` // when the request must end
	JTI     string `json:"jti"`     // 16 random bytes, for the audit record. Seal makes it
	Org     string `json:"org"`     // the uid. A name isn't proof of ownership
	Agent   string `json:"agent"`   // the uid
	Policy  string `json:"policy"`  // the hash of the policy that the proxy decided under. It's recorded, and nothing is refused by it
	Eval    string `json:"eval,omitempty"`
}

// good says what's wrong with it by itself, or "".
func (id *ID) good() string {
	jti, err := hex.DecodeString(id.JTI)
	switch {
	case id.Sandbox == "" || id.Trace == "" || id.Org == "" || id.Agent == "" || id.Policy == "" || err != nil || len(jti) != 16:
		return "content"
	case id.Token == "": // a run that nobody asked for. Version 1 has none
		return "token"
	case id.Eval != "" && id.Eval != "candidate" && id.Eval != "current":
		return "eval"
	case id.Issued <= 0 || id.Expires <= id.Issued:
		return "times"
	}
	return ""
}

// Sealer makes ids, for agent-proxy.
type Sealer struct {
	to     hpke.PublicKey
	with   ed25519.PrivateKey
	prefix string // <format>.<broker's key>.<proxy's key>
}

func NewSealer(broker *ecdh.PublicKey, own ed25519.PrivateKey) (*Sealer, error) {
	if err := goodBroker(broker); err != nil {
		return nil, err
	}
	if len(own) != ed25519.PrivateKeySize {
		return nil, errors.New("the proxy's key isn't an Ed25519 key")
	}
	to, err := hpke.NewDHKEMPublicKey(broker)
	if err != nil {
		return nil, err
	}
	return &Sealer{to, own, strings.Join([]string{format, name(broker.Bytes()), name(own.Public().(ed25519.PublicKey))}, ".")}, nil
}

// Keys are the names of both.
type Keys struct{ Broker, Proxy string }

// Keys says which keys it uses, for a log.
func (s *Sealer) Keys() Keys {
	parts := strings.Split(s.prefix, ".")
	return Keys{parts[1], parts[2]}
}

// Seal makes the header's value. It makes the JTI itself, and refuses what no broker would take.
func (s *Sealer) Seal(id ID) (string, error) {
	random := make([]byte, 16)
	rand.Read(random) // it never fails
	id.JTI = hex.EncodeToString(random)
	if why := id.good(); why != "" {
		return "", errors.New("an id with bad " + why)
	}
	plain, err := json.Marshal(id)
	if err != nil {
		return "", errors.New("an id that isn't JSON") // the error could have a part of the token
	}
	sealed, err := hpke.Seal(s.to, hpke.HKDFSHA256(), hpke.AES256GCM(), info(s.prefix), plain)
	if err != nil {
		return "", err
	}
	text := s.prefix + "." + base64.RawURLEncoding.EncodeToString(sealed)
	text += "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(s.with, []byte(text)))
	if len(text) > maxSize {
		return "", errors.New("the id is too large")
	}
	return text, nil
}

// info ties the encryption to the format and to both keys, so an id that names other keys can't be opened.
func info(prefix string) []byte { return []byte(sealedFor + ": " + prefix) }

// Caller is the sandbox that makes a call.
type Caller struct {
	Sandbox    string // <atespace>/<name>, from Substrate's proof
	Org, Agent string // the uids that the controller gave for this sandbox
}

// Refused is the answer to each id that isn't good. Its text is always the same: the caller doesn't learn which check failed.
type Refused struct {
	// Why is the check that failed, for a metric and for tests. It holds nothing of the id.
	Why string
}

func (*Refused) Error() string { return "the request's id is refused" }

// Opener opens ids, for the identity broker.
type Opener struct {
	keys    map[string]hpke.PrivateKey   // the broker's, by name
	proxies map[string]ed25519.PublicKey // by name
	longest time.Duration
}

// NewOpener takes the broker's own keys and the proxy's. While one is replaced, there are two of it. longest is the longest request.
func NewOpener(own []*ecdh.PrivateKey, proxies []ed25519.PublicKey, longest time.Duration) (*Opener, error) {
	if len(own) == 0 || len(proxies) == 0 {
		return nil, errors.New("the broker needs a key of its own, and one of the proxy's")
	}
	if longest < time.Second || longest%time.Second != 0 {
		return nil, errors.New("the longest request is in whole seconds")
	}
	o := &Opener{map[string]hpke.PrivateKey{}, map[string]ed25519.PublicKey{}, longest}
	for _, k := range own {
		if err := goodBroker(k.PublicKey()); err != nil {
			return nil, err
		}
		n := name(k.PublicKey().Bytes())
		if o.keys[n] != nil {
			return nil, fmt.Errorf("two of the broker's keys have the name %s", n)
		}
		private, err := hpke.NewDHKEMPrivateKey(k)
		if err != nil {
			return nil, err
		}
		o.keys[n] = private
	}
	for _, k := range proxies {
		if err := goodProxy(k); err != nil {
			return nil, err
		}
		n := name(k)
		if o.proxies[n] != nil {
			return nil, fmt.Errorf("two of the proxy's keys have the name %s", n)
		}
		o.proxies[n] = k
	}
	return o, nil
}

// Open gives what's in an id, if it's good for this caller now. It takes the two keys that the id names, and never tries another. Any error is
// a *Refused.
func (o *Opener) Open(text string, by Caller, now time.Time) (*ID, error) {
	id, why := o.open(text, by, now)
	if why != "" {
		return nil, &Refused{why}
	}
	return id, nil
}

func (o *Opener) open(text string, by Caller, now time.Time) (*ID, string) {
	if len(text) > maxSize {
		return nil, "size"
	}
	parts := strings.Split(text, ".")
	if len(parts) != 5 || parts[0] != format {
		return nil, "form"
	}
	key, proxy := o.keys[parts[1]], o.proxies[parts[2]]
	if key == nil {
		return nil, "broker's key"
	}
	if proxy == nil {
		return nil, "proxy's key"
	}
	// Strict: without it, two texts could be the same id.
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(parts[3])
	signature, wrong := base64.RawURLEncoding.Strict().DecodeString(parts[4])
	if err != nil || wrong != nil || strings.ContainsAny(text, "\r\n") { // Go's decoder skips line ends
		return nil, "form"
	}
	if !ed25519.Verify(proxy, []byte(strings.Join(parts[:4], ".")), signature) {
		return nil, "signature"
	}
	plain, err := hpke.Open(key, hpke.HKDFSHA256(), hpke.AES256GCM(), info(strings.Join(parts[:3], ".")), sealed)
	if err != nil {
		return nil, "seal"
	}
	id := &ID{}
	// A field that this version doesn't know could be a limit. So it isn't ignored.
	if json.Unmarshal(plain, id, json.RejectUnknownMembers(true)) != nil {
		return nil, "content"
	}
	if why := id.good(); why != "" {
		return nil, why
	}
	switch at := now.Unix(); {
	case id.Issued > at+int64(skew/time.Second):
		return nil, "future"
	case id.Expires-id.Issued > int64(o.longest/time.Second):
		return nil, "life"
	case at >= id.Expires:
		return nil, "expired"
	case id.Sandbox != by.Sandbox:
		return nil, "sandbox"
	case id.Org != by.Org:
		return nil, "org"
	case id.Agent != by.Agent:
		return nil, "agent"
	}
	return id, ""
}
