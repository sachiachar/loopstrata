package requestid

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"slices"
)

// The keys are in files as `openssl genpkey` writes them, in PEM. The file says what a key is for, so one can't be taken for another.

// name is how an id names a key: the start of the SHA-256 of the public one.
func name(public []byte) string {
	sum := sha256.Sum256(public)
	return hex.EncodeToString(sum[:4])
}

// BrokerPublic reads the broker's public key, for the proxy.
func BrokerPublic(file []byte) (*ecdh.PublicKey, error) {
	k, err := read(file, "PUBLIC KEY", x509.ParsePKIXPublicKey)
	if k, ok := k.(*ecdh.PublicKey); ok {
		return k, goodBroker(k)
	}
	return nil, errors.Join(errors.New("the broker's public key isn't an X25519 key in PEM"), err)
}

// BrokerPrivate reads the broker's own key.
func BrokerPrivate(file []byte) (*ecdh.PrivateKey, error) {
	k, err := read(file, "PRIVATE KEY", x509.ParsePKCS8PrivateKey)
	if k, ok := k.(*ecdh.PrivateKey); ok && k.Curve() == ecdh.X25519() {
		return k, nil
	}
	return nil, errors.Join(errors.New("the broker's private key isn't an X25519 key in PEM"), err)
}

// ProxyPublic reads the proxy's public key, for the broker.
func ProxyPublic(file []byte) (ed25519.PublicKey, error) {
	k, err := read(file, "PUBLIC KEY", x509.ParsePKIXPublicKey)
	if k, ok := k.(ed25519.PublicKey); ok {
		return k, goodProxy(k)
	}
	return nil, errors.Join(errors.New("the proxy's public key isn't an Ed25519 key in PEM"), err)
}

// ProxyPrivate reads the proxy's own key.
func ProxyPrivate(file []byte) (ed25519.PrivateKey, error) {
	k, err := read(file, "PRIVATE KEY", x509.ParsePKCS8PrivateKey)
	if k, ok := k.(ed25519.PrivateKey); ok {
		return k, nil
	}
	return nil, errors.Join(errors.New("the proxy's private key isn't an Ed25519 key in PEM"), err)
}

// read takes the one key that's in a file. Its errors have nothing of the key.
func read(file []byte, kind string, parse func([]byte) (any, error)) (any, error) {
	b, rest := pem.Decode(file)
	if b == nil || b.Type != kind {
		return nil, errors.New("there's no " + kind + " in the file")
	}
	if more, _ := pem.Decode(rest); more != nil {
		return nil, errors.New("there's more than one key in the file")
	}
	k, err := parse(b.Bytes)
	if err != nil {
		return nil, errors.New("the " + kind + " can't be read")
	}
	return k, nil
}

var errSmall = errors.New("the public key is of small order: anybody could open or sign with it")

// goodBroker refuses a key that gives everybody the same secret. Go refuses that too, but only when it seals.
func goodBroker(k *ecdh.PublicKey) error {
	if k == nil || k.Curve() != ecdh.X25519() {
		return errors.New("the broker's key isn't an X25519 key")
	}
	if small(k) {
		return errSmall
	}
	return nil
}

// small says whether a point is of small order. X25519 multiplies by a multiple of 8, so each such point gives zero, which Go refuses. That's the
// same for any private key, so this one is no secret.
func small(k *ecdh.PublicKey) bool {
	fixed, err := ecdh.X25519().NewPrivateKey(slices.Repeat([]byte{1}, 32))
	if err != nil {
		return true
	}
	_, err = fixed.ECDH(k)
	return err != nil
}

// goodProxy refuses a key for which one signature can fit many texts. Go's Verify takes such a key. The point (x, y) of Ed25519 is the point
// (1+y)/(1-y) of X25519, and has the same order there.
func goodProxy(k ed25519.PublicKey) error {
	if len(k) != ed25519.PublicKeySize {
		return errors.New("the proxy's key isn't an Ed25519 key")
	}
	p := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 255), big.NewInt(19))
	b := slices.Clone(k)
	b[31] &= 0x7f // the sign of x
	slices.Reverse(b)
	y, one := new(big.Int).SetBytes(b), big.NewInt(1)
	below := new(big.Int).ModInverse(new(big.Int).Mod(new(big.Int).Sub(one, y), p), p)
	if below == nil { // y is 1: the point that changes nothing
		return errSmall
	}
	u := new(big.Int).Add(one, y)
	u.Mod(u.Mul(u, below), p)
	b = u.FillBytes(b)
	slices.Reverse(b)
	if as, err := ecdh.X25519().NewPublicKey(b); err != nil || small(as) {
		return errSmall
	}
	return nil
}
