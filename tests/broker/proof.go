package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// verifier checks the token that Substrate's egress gateway adds for the sandbox that calls ("actor JWT"), as Substrate's
// docs/guides/actor-jwts.md says.
type verifier struct {
	issuer, audience string
	client           *http.Client

	mu     sync.Mutex
	keys   map[string]crypto.PublicKey
	looked time.Time
}

const lookAgain = 10 * time.Second // an unknown key is looked up at most this often, so made-up tokens can't overload the issuer

// sandbox gives the one that calls, <atespace>/<name>, or why there's no proof of it.
func (v *verifier) sandbox(r *http.Request, now time.Time) (string, error) {
	sent := r.Header.Values("Authorization")
	if len(sent) == 0 {
		return "", errors.New("NoProof")
	}
	token, found := strings.CutPrefix(sent[0], "Bearer ")
	if len(sent) != 1 || !found { // two headers could mean two different things to two readers
		return "", errors.New("BadProof")
	}
	name, err := v.check(token, now)
	if err != nil {
		return "", fmt.Errorf("BadProof: %w", err)
	}
	return name, nil
}

func (v *verifier) check(token string, now time.Time) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", errors.New("not a token")
	}
	var header struct{ Alg, Kid string }
	var claims struct {
		Iss, Sub string
		Aud      []string
		Exp, Nbf int64
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || decode(parts[0], &header) != nil || decode(parts[1], &claims) != nil {
		return "", errors.New("not a token")
	}
	key, err := v.key(header.Kid, now)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	// The key decides the algorithm, and the header has to agree: never the other way round.
	switch k := key.(type) {
	case *ecdsa.PublicKey:
		if header.Alg != "ES256" || len(signature) != 64 || !ecdsa.Verify(k, digest[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
			return "", errors.New("wrong signature")
		}
	case *rsa.PublicKey:
		if header.Alg != "RS256" || rsa.VerifyPKCS1v15(k, crypto.SHA256, digest[:], signature) != nil {
			return "", errors.New("wrong signature")
		}
	default:
		return "", errors.New("wrong signature")
	}
	switch {
	case claims.Iss != v.issuer:
		return "", errors.New("another issuer")
	case !contains(claims.Aud, v.audience):
		return "", errors.New("another audience")
	case now.Unix() >= claims.Exp || now.Unix() < claims.Nbf:
		return "", errors.New("expired, or not valid yet")
	}
	// The same keys sign `worker-for-actor/...`, which isn't the sandbox itself.
	name, found := strings.CutPrefix(claims.Sub, "actor/")
	if !found || strings.Count(name, "/") != 1 {
		return "", errors.New("not a sandbox")
	}
	return name, nil
}

func (v *verifier) key(kid string, now time.Time) (crypto.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if k := v.keys[kid]; k != nil {
		return k, nil
	}
	if now.Sub(v.looked) < lookAgain {
		return nil, errors.New("unknown key")
	}
	v.looked = now
	found, err := v.fetch()
	if err != nil {
		return nil, fmt.Errorf("the issuer's keys: %w", err)
	}
	v.keys = found
	if k := found[kid]; k != nil {
		return k, nil
	}
	return nil, errors.New("unknown key")
}

func (v *verifier) fetch() (map[string]crypto.PublicKey, error) {
	var about struct {
		Issuer  string `json:"issuer"`
		JwksURI string `json:"jwks_uri"`
	}
	if err := v.get(v.issuer+"/.well-known/openid-configuration", &about); err != nil {
		return nil, err
	}
	if about.Issuer != v.issuer {
		return nil, fmt.Errorf("it calls itself %s", about.Issuer)
	}
	if u, err := url.Parse(about.JwksURI); err != nil || u.Scheme != "https" {
		return nil, errors.New("its keys aren't behind https")
	}
	var set struct {
		Keys []struct{ Kty, Kid, Crv, X, Y, N, E string }
	}
	if err := v.get(about.JwksURI, &set); err != nil {
		return nil, err
	}
	keys := map[string]crypto.PublicKey{}
	for _, k := range set.Keys {
		switch {
		case k.Kty == "EC" && k.Crv == "P-256":
			x, errX := number(k.X)
			y, errY := number(k.Y)
			if errX == nil && errY == nil {
				public := &ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y}
				if _, err := public.ECDH(); err == nil { // it's a point on the curve
					keys[k.Kid] = public
				}
			}
		case k.Kty == "RSA":
			n, errN := number(k.N)
			e, errE := number(k.E)
			if errN == nil && errE == nil && n.BitLen() >= 2048 && e.IsInt64() {
				keys[k.Kid] = &rsa.PublicKey{N: n, E: int(e.Int64())}
			}
		}
	}
	return keys, nil
}

func (v *verifier) get(address string, into any) error {
	answer, err := v.client.Get(address)
	if err != nil {
		return err
	}
	defer answer.Body.Close()
	if answer.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answers %d", address, answer.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(answer.Body, 1<<20)).Decode(into)
}

func decode(part string, into any) error {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

func number(text string) (*big.Int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(text)
	return new(big.Int).SetBytes(raw), err
}

func contains(all []string, one string) bool {
	for _, x := range all {
		if x == one {
			return true
		}
	}
	return false
}
