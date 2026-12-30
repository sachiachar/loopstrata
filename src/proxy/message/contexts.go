package message

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"uuid"
)

// maxContext is the longest contextId of a user's, in bytes. A reply can have it once for each message in its history.
const maxContext = 256

// Contexts makes the contextId that an agent gets, from the user's own: docs/AGENT-PROXY.md#the-conversations-id. All replicas have the same key.
type Contexts struct{ key []byte }

// NewContexts takes the text of the key's file: 32 bytes in hexadecimal.
func NewContexts(file []byte) (*Contexts, error) {
	key, err := hex.DecodeString(string(bytes.TrimSpace(file)))
	if err != nil || len(key) != 32 {
		return nil, errors.New("the key isn't 32 bytes in hexadecimal") // the decoder's error can quote the key
	}
	return &Contexts{key}, nil
}

// For gives another id for each user, Agent and Org, and always the same one for the same four. It has the form of a UUID, since an agent may ask for that.
func (c *Contexts) For(org, agent, user, context string) string {
	h := hmac.New(sha256.New, c.key)
	for _, part := range []string{"loopstrata context, 1", org, agent, user, context} {
		// With its length before it, no part can pass for the end of the one before.
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(part))))
		h.Write([]byte(part))
	}
	id := uuid.UUID(h.Sum(nil)[:16])
	id[6], id[8] = id[6]&0x0f|0x80, id[8]&0x3f|0x80 // version 8, for ids of one's own making
	return id.String()
}

// given reads the user's contextId, and writes the agent's. An empty one is none.
func given(w *rewriter) error {
	t, err := w.value('"')
	if err != nil {
		return err
	}
	if t.String() == "" {
		return started(w)
	}
	if w.context = t.String(); len(w.context) > maxContext {
		return large("context")
	}
	return w.write(jsontext.String(w.bind(w.context)))
}

// started makes a contextId for a message without one. If the agent made it, the user would send it back, and the agent would get another.
func started(w *rewriter) error {
	w.context = uuid.New().String()
	return w.write(jsontext.String(w.bind(w.context)))
}

// back writes the user's contextId in the place of the agent's, whatever that is.
func back(w *rewriter) error {
	if _, err := w.value('"'); err != nil {
		return err
	}
	return users(w)
}

func users(w *rewriter) error { return w.write(jsontext.String(w.context)) }
