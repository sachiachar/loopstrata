// Package message reads what a user sends to an agent, and what the agent replies, and writes both again. Whoever gets one, and the audit
// service, get the new text and never the sender's: two programs can read one JSON text in two ways. docs/AGENT-PROXY.md#the-message has the
// design, and #the-reply too.
package message

import (
	"bytes"
	"encoding/json/jsontext"
	"io"
	"mime"
	"net/http"
	"runtime"
	"strings"
)

// The limits of a message, docs/AGENT-PROXY.md#limits.
const (
	maxSize   = 1 << 20
	maxValues = 10_000 // what's left out counts too
	maxDepth  = 100

	// Those of a reply. Its size is limited where it's read.
	maxReplyValues = 40_000
)

// The answers to a message that isn't passed on.
const (
	BadMessage = "BadMessage"
	TooLarge   = "TooLarge"
)

// Refused is the answer to a message that isn't passed on.
type Refused struct {
	Answer string // BadMessage or TooLarge
	// Why is what's wrong, for a metric and for tests. It's one of a few fixed words, and holds nothing of the message.
	Why string
}

func (r *Refused) Error() string { return r.Answer }

func bad(why string) error   { return &Refused{BadMessage, why} }
func large(why string) error { return &Refused{TooLarge, why} }

// Read gives the message of a POST to /message:send, written again: only A2A 1.0's names, and each value once. The error is a *Refused.
func Read(r *http.Request) ([]byte, error) {
	if !IsJSON(r.Header.Values("Content-Type")) {
		return nil, bad("type")
	}
	if r.ContentLength > maxSize {
		return nil, large("size")
	}
	text, err := io.ReadAll(io.LimitReader(r.Body, maxSize+1))
	if len(text) > maxSize {
		return nil, large("size")
	}
	if err != nil {
		return nil, bad("broken off")
	}
	return rewrite(text, maxValues, request)
}

// turns is how many replies are written again at once. Meanwhile each needs twice its size, and the replica's memory has room for these only.
// It's work for the processor, so more at once wouldn't be faster.
var turns = make(chan struct{}, min(runtime.GOMAXPROCS(0), 8))

// Reply gives an agent's reply written again, as Read does with a message. It's for a `service` agent: one of another archetype may need more.
// The error is a *Refused. Its Answer is for a user's message, so only its Why counts here.
func Reply(text []byte) ([]byte, error) {
	turns <- struct{}{}
	defer func() { <-turns }()
	return rewrite(text, maxReplyValues, reply)
}

// Hidden says whether a text has characters of Unicode's block Tags, U+E0000 to U+E007F. People see nothing of them, and a model can read them
// as letters. Other characters that nobody sees are needed: U+200C and U+200D by Persian, by scripts of India and by emoji.
func Hidden(text string) bool {
	return strings.Contains(text, "\xf3\xa0\x80") || strings.Contains(text, "\xf3\xa0\x81") // how UTF-8 begins each of them, and no other
}

// IsJSON says whether these are the Content-Type of A2A's JSON: one header, and no other text encoding than UTF-8.
func IsJSON(headers []string) bool {
	if len(headers) != 1 {
		return false
	}
	kind, params, err := mime.ParseMediaType(headers[0])
	if err != nil || kind != "application/json" && kind != "application/a2a+json" {
		return false
	}
	charset, named := params["charset"]
	return !named || strings.EqualFold(charset, "utf-8")
}

// rewrite goes through a text of this form.
func rewrite(text []byte, most int, form func(*rewriter) error) ([]byte, error) {
	var out bytes.Buffer
	out.Grow(len(text))
	// The decoder refuses a key that's there twice in an object, also in what's left out. It also refuses what isn't UTF-8.
	w := &rewriter{in: jsontext.NewDecoder(bytes.NewBuffer(text)), out: jsontext.NewEncoder(&out), most: most}
	if err := form(w); err != nil {
		return nil, err
	}
	if _, err := w.in.ReadToken(); err != io.EOF {
		return nil, bad("json")
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// rewriter goes through the text once, value by value, and keeps only the new text.
type rewriter struct {
	in     *jsontext.Decoder
	out    *jsontext.Encoder
	values int
	most   int // values
}

// next reads the start of a value. The token is valid until the next read.
func (w *rewriter) next() (jsontext.Token, error) {
	t, err := w.in.ReadToken()
	if err != nil {
		return t, bad("json") // the decoder's error can quote the message
	}
	if w.values++; w.values > w.most {
		return t, large("values")
	}
	if w.in.StackDepth() > maxDepth {
		return t, large("depth")
	}
	return t, nil
}

// members reads the rest of an object, and calls each for every name. each must read the value.
func (w *rewriter) members(each func(name string) error) error {
	for {
		t, err := w.in.ReadToken()
		if err != nil {
			return bad("json")
		}
		if t.Kind() == '}' {
			return nil
		}
		if err := each(t.String()); err != nil {
			return err
		}
	}
}

// elements reads the rest of an array, and calls each for every value. each must read the value.
func (w *rewriter) elements(each func() error) error {
	for w.in.PeekKind() != ']' {
		if err := each(); err != nil {
			return err
		}
	}
	if _, err := w.in.ReadToken(); err != nil {
		return bad("json")
	}
	return nil
}

func (w *rewriter) write(t jsontext.Token) error {
	if err := w.out.WriteToken(t); err != nil {
		return bad("json")
	}
	return nil
}

// copy passes on a value of any form.
func (w *rewriter) copy() error {
	t, err := w.next()
	if err != nil {
		return err
	}
	return w.rest(t)
}

// rest passes on a value whose start was read already.
func (w *rewriter) rest(t jsontext.Token) error {
	kind := t.Kind()
	if err := w.write(t); err != nil {
		return err
	}
	switch kind {
	case '{':
		if err := w.members(func(name string) error {
			if err := w.write(jsontext.String(name)); err != nil {
				return err
			}
			return w.copy()
		}); err != nil {
			return err
		}
		return w.write(jsontext.EndObject)
	case '[':
		if err := w.elements(w.copy); err != nil {
			return err
		}
		return w.write(jsontext.EndArray)
	}
	return nil
}

// skip leaves out a value of any form. It counts all the same.
func (w *rewriter) skip() error {
	t, err := w.next()
	if err != nil {
		return err
	}
	switch t.Kind() {
	case '{':
		return w.members(func(string) error { return w.skip() })
	case '[':
		return w.elements(w.skip)
	}
	return nil
}
