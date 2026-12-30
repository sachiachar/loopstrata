package tokens

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"

	"loopstrata.org/proxy/view"
)

const (
	readEvery = 10 * time.Minute // an issuer's keys
	readAgain = 10 * time.Second // at most, after a failure or for a key that's unknown
	keepFor   = time.Hour        // the keys of an issuer that doesn't answer
	readFor   = 10 * time.Second // then it counts as no answer
	keysSize  = 1 << 20          // of an issuer's answer. A longer one is cut off, and then it isn't JSON
)

// issuer is what's known of one address of keys.
type issuer struct {
	keys    []jose.JSONWebKey
	read    time.Time // when the reading that gave the keys began. Zero for never
	tried   time.Time // when the last reading began
	reading bool
	wanted  bool   // a token named a key that isn't here
	wrong   string // why the last reading failed, for the log
}

// Run reads the keys of the issuers in the records until the context ends. Each issuer is read by itself, so one that hangs delays no other.
// records gives those of all Orgs, or an error while nobody knows them: then the issuers stay as they are.
func (c *Checker) Run(ctx context.Context, records func() ([]*view.SignIn, error)) {
	var all sync.WaitGroup
	defer all.Wait()
	tick := time.NewTicker(c.look)
	defer tick.Stop()
	for {
		if now, err := records(); err == nil {
			c.follow(now)
		}
		for address, i := range c.due() {
			all.Go(func() { c.read(ctx, address, i) })
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}

// follow keeps the issuers that a record names, and no others.
func (c *Checker) follow(records []*view.SignIn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := map[string]*issuer{}
	for _, r := range records {
		if next[r.Keys] = c.issuers[r.Keys]; next[r.Keys] == nil {
			next[r.Keys] = &issuer{}
		}
	}
	c.issuers, c.known = next, true
}

// Started says whether each issuer was asked once since the start. Before that, a good token could be refused only because nobody has read its
// key yet. An issuer that doesn't answer counts too: it stops nobody else's users. Once it's true, it stays true.
func (c *Checker) Started() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started && c.known {
		c.started = true
		for _, i := range c.issuers {
			c.started = c.started && !i.tried.IsZero() && (!i.reading || i.wrong != "" || !i.read.IsZero())
		}
	}
	return c.started
}

// due is the issuers to read now. It marks them as being read.
func (c *Checker) due() map[string]*issuer {
	c.mu.Lock()
	defer c.mu.Unlock()
	now, out := c.now(), map[string]*issuer{}
	for address, i := range c.issuers {
		if i.reading || !i.tried.IsZero() && now.Sub(i.tried) < readAgain || !i.wanted && !i.read.IsZero() && now.Sub(i.read) < readEvery {
			continue
		}
		i.reading, i.wanted, i.tried = true, false, now
		out[address] = i
	}
	return out
}

func (c *Checker) read(ctx context.Context, address string, i *issuer) {
	keys, err := c.ask(ctx, address)
	c.mu.Lock()
	defer c.mu.Unlock()
	i.reading = false
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		if i.wrong != err.Error() {
			c.log.Warn("an issuer's keys can't be read", "keys", address, "error", err)
		}
		i.wrong = err.Error()
		return
	}
	names := func(keys []jose.JSONWebKey) (out []string) {
		for _, k := range keys {
			out = append(out, k.KeyID)
		}
		return out
	}
	if had, has := names(i.keys), names(keys); i.wrong != "" || !slices.Equal(had, has) {
		c.log.Info("an issuer's keys are read", "keys", address, "names", has)
	}
	i.keys, i.read, i.wrong = keys, i.tried, ""
	i.wanted = false // by a token that came meanwhile. If these keys don't have its key, the next one asks again
}

// ask gets an issuer's keys. Its errors hold nothing that the issuer said.
func (c *Checker) ask(ctx context.Context, address string) ([]jose.JSONWebKey, error) {
	ctx, cancel := context.WithTimeout(ctx, readFor)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("the address isn't one")
	}
	a, err := c.client.Do(r)
	if err != nil {
		return nil, errors.New("no answer")
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK { // a redirect too: it's never followed
		return nil, fmt.Errorf("the status is %d", a.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(a.Body, keysSize))
	if err != nil {
		return nil, errors.New("no whole answer")
	}
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if json.Unmarshal(b, &set) != nil || set.Keys == nil {
		return nil, errors.New("the answer isn't a set of keys")
	}
	var keys []jose.JSONWebKey
	for _, raw := range set.Keys {
		var k jose.JSONWebKey
		if json.Unmarshal(raw, &k) == nil && usable(k) { // others may be of a new kind, or for something else
			keys = append(keys, k)
		}
	}
	return keys, nil
}

// Unread is how many issuers didn't give their keys the last time.
func (c *Checker) Unread() (count int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, i := range c.issuers {
		if i.wrong != "" {
			count++
		}
	}
	return count
}

// usable says whether a key can check a signature: a public one with a name, for signatures. Never a shared secret.
func usable(k jose.JSONWebKey) bool {
	if k.KeyID == "" || k.Use != "" && k.Use != "sig" || !k.Valid() {
		return false
	}
	switch key := k.Key.(type) {
	case *rsa.PublicKey:
		return key.N.BitLen() >= 2048
	case *ecdsa.PublicKey, ed25519.PublicKey:
		return true
	}
	return false
}

// named is the keys of this name. None are older than an hour. If there's none, the keys are read again soon.
func (c *Checker) named(address, name string) []jose.JSONWebKey {
	c.mu.Lock()
	defer c.mu.Unlock()
	i := c.issuers[address]
	if i == nil {
		return nil // Run adds it when it sees the record
	}
	var out []jose.JSONWebKey
	if !i.read.IsZero() && c.now().Sub(i.read) <= keepFor {
		for _, k := range i.keys {
			if k.KeyID == name {
				out = append(out, k)
			}
		}
	}
	i.wanted = i.wanted || len(out) == 0
	return out
}
