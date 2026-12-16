package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"time"
)

// requestID is what `agent-proxy` would seal into the header Loopstrata-Request. The real one has the user's token and the trace's id.
type requestID struct {
	Sandbox string `json:"sandbox"` // <atespace>/<name>
	User    string `json:"user"`
	Expires int64  `json:"expires"`
}

var sealedFor = []byte("loopstrata test broker, request id, 1") // so that a key used for something else opens nothing here

func sealID(to hpke.PublicKey, id requestID) (string, error) {
	plain, err := json.Marshal(id)
	if err != nil {
		return "", err
	}
	sealed, err := hpke.Seal(to, hpke.HKDFSHA256(), hpke.AES256GCM(), sealedFor, plain)
	return base64.RawURLEncoding.EncodeToString(sealed), err
}

// openID gives the id that was made for this sandbox, or why it can't be used.
func openID(with hpke.PrivateKey, text, sandbox string, now time.Time) (id requestID, err error) {
	if text == "" {
		return id, errors.New("NoID")
	}
	sealed, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return id, errors.New("BadID")
	}
	plain, err := hpke.Open(with, hpke.HKDFSHA256(), hpke.AES256GCM(), sealedFor, sealed)
	if err != nil || json.Unmarshal(plain, &id) != nil {
		return requestID{}, errors.New("BadID")
	}
	if id.Sandbox != sandbox {
		return requestID{}, errors.New("OtherSandbox")
	}
	if now.Unix() >= id.Expires {
		return requestID{}, errors.New("ExpiredID")
	}
	return id, nil
}

func writeKeys(private, public string) error {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	// O_EXCL: never replace a key that's in use.
	for _, f := range []struct {
		name string
		key  []byte
		mode os.FileMode
	}{{private, k.Bytes(), 0o600}, {public, k.PublicKey().Bytes(), 0o644}} {
		out, err := os.OpenFile(f.name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, f.mode)
		if err != nil {
			return err
		}
		_, err = out.WriteString(base64.StdEncoding.EncodeToString(f.key) + "\n")
		if err = errors.Join(err, out.Close()); err != nil {
			return err
		}
	}
	return nil
}

func readKey(file string) ([]byte, error) {
	text, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(string(trimSpace(text)))
}

func readPublic(file string) (hpke.PublicKey, error) {
	raw, err := readKey(file)
	if err != nil {
		return nil, err
	}
	k, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return nil, err
	}
	return hpke.NewDHKEMPublicKey(k)
}

func readPrivate(file string) (hpke.PrivateKey, error) {
	raw, err := readKey(file)
	if err != nil {
		return nil, err
	}
	k, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return nil, err
	}
	return hpke.NewDHKEMPrivateKey(k)
}

func trimSpace(b []byte) []byte { return bytes.TrimSpace(b) }
