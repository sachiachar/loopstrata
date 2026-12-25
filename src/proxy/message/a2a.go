package message

import (
	"encoding/base64"
	"encoding/json/jsontext"
	"math"
	"strings"
)

// field is one of A2A's names in an object.
type field struct {
	name string
	pass func(w *rewriter) error // passes on the value, or refuses it. Without it, the field is left out
	null bool                    // whether null is a value. Otherwise it means the same as no field
}

// What A2A 1.0 has in a SendMessageRequest. Checked in its specification/a2a.proto at v1.0.0.
var (
	requestFields = byName(
		field{name: "tenant"}, // the Org comes from the address
		field{name: "message", pass: message},
		field{name: "configuration", pass: configuration},
		field{name: "metadata", pass: metadata},
	)
	configurationFields = byName(
		field{name: "acceptedOutputModes", pass: texts},
		field{name: "taskPushNotificationConfig", pass: func(*rewriter) error { return bad("push notifications") }},
		field{name: "historyLength", pass: length},
		field{name: "returnImmediately", pass: atOnce},
	)
	messageFields = byName(
		field{name: "messageId", pass: filled},
		field{name: "contextId", pass: text},
		field{name: "taskId", pass: text},
		field{name: "role", pass: user},
		field{name: "parts", pass: parts},
		field{name: "metadata", pass: metadata},
		field{name: "extensions", pass: texts},
		field{name: "referenceTaskIds", pass: texts},
	)
	partFields = byName(
		field{name: "text", pass: text},
		field{name: "raw", pass: file},
		field{name: "url", pass: text}, // never opened here. The agent's egress profile says whether the agent can
		field{name: "data", pass: (*rewriter).copy, null: true},
		field{name: "metadata", pass: metadata},
		field{name: "filename", pass: text},
		field{name: "mediaType", pass: text},
	)
)

// byName gives the fields by their folded names. So another spelling of a name is found too.
func byName(all ...field) map[string]field {
	m := map[string]field{}
	for _, f := range all {
		m[fold(f.name)] = f
	}
	return m
}

var separators = strings.NewReplacer("_", "", "-", "")

// fold gives the same text for each spelling that a lenient reader could take for the same name.
func fold(name string) string { return separators.Replace(lower(name)) }

// lower also changes the letters outside ASCII that Unicode takes for a Latin one in another case, such as "ſ" for "s".
func lower(name string) string { return strings.ToLower(strings.ToUpper(name)) }

// object passes on an object with only these fields, and says which of them it had.
func (w *rewriter) object(of map[string]field) (had map[string]bool, err error) {
	if err := w.only('{'); err != nil {
		return nil, err
	}
	had = map[string]bool{}
	err = w.members(func(name string) error {
		f, known := of[fold(name)]
		if known && f.name != name {
			return bad("spelling")
		}
		if f.pass == nil || w.in.PeekKind() == 'n' && !f.null {
			return w.skip()
		}
		had[name] = true
		if err := w.write(jsontext.String(name)); err != nil {
			return err
		}
		return f.pass(w)
	})
	if err != nil {
		return nil, err
	}
	return had, w.write(jsontext.EndObject)
}

// list passes on an array.
func (w *rewriter) list(each func(w *rewriter) error) (count int, err error) {
	if err := w.only('['); err != nil {
		return 0, err
	}
	if err := w.elements(func() error { count++; return each(w) }); err != nil {
		return 0, err
	}
	return count, w.write(jsontext.EndArray)
}

// value reads a value that must be of this kind, and doesn't write it.
func (w *rewriter) value(kind jsontext.Kind) (jsontext.Token, error) {
	t, err := w.next()
	if err == nil && t.Kind() != kind {
		err = bad("form")
	}
	return t, err
}

// only passes on a value that must be of this kind. Of an object or an array, it is the start.
func (w *rewriter) only(kind jsontext.Kind) error {
	t, err := w.value(kind)
	if err != nil {
		return err
	}
	return w.write(t)
}

func request(w *rewriter) error {
	had, err := w.object(requestFields)
	if err == nil && !had["message"] {
		err = bad("no message")
	}
	return err
}

func configuration(w *rewriter) error {
	_, err := w.object(configurationFields)
	return err
}

func message(w *rewriter) error {
	had, err := w.object(messageFields)
	if err == nil && !(had["messageId"] && had["role"] && had["parts"]) {
		err = bad("missing field")
	}
	return err
}

func parts(w *rewriter) error {
	count, err := w.list(part)
	if err == nil && count == 0 {
		err = bad("missing field")
	}
	return err
}

func part(w *rewriter) error {
	had, err := w.object(partFields)
	if err != nil {
		return err
	}
	contents := 0
	for _, name := range []string{"text", "raw", "url", "data"} {
		if had[name] {
			contents++
		}
	}
	if contents != 1 {
		return bad("content of a part")
	}
	return nil
}

// metadata passes on an object with any names except ours.
func metadata(w *rewriter) error {
	if err := w.only('{'); err != nil {
		return err
	}
	if err := w.members(func(name string) error {
		if strings.HasPrefix(lower(name), "loopstrata.org/") {
			return bad("reserved key")
		}
		if err := w.write(jsontext.String(name)); err != nil {
			return err
		}
		return w.copy()
	}); err != nil {
		return err
	}
	return w.write(jsontext.EndObject)
}

func text(w *rewriter) error { return w.only('"') }

func texts(w *rewriter) error {
	_, err := w.list(text)
	return err
}

// filled is a text that A2A requires. An empty one counts as missing there.
func filled(w *rewriter) error {
	t, err := w.value('"')
	if err != nil {
		return err
	}
	if t.String() == "" {
		return bad("missing field")
	}
	return w.write(t)
}

// user is the only role that a client may have. An agent could take ROLE_AGENT for its own words.
func user(w *rewriter) error {
	t, err := w.value('"')
	if err != nil {
		return err
	}
	if t.String() != "ROLE_USER" {
		return bad("role")
	}
	return w.write(t)
}

// file passes on base64 in its standard form. A2A's readers must also take the form for URLs, and either without padding.
func file(w *rewriter) error {
	t, err := w.value('"')
	if err != nil {
		return err
	}
	given := t.String()
	if strings.ContainsAny(given, "\r\n") { // Go would ignore them
		return bad("base64")
	}
	if _, err := base64.StdEncoding.Strict().DecodeString(given); err == nil {
		return w.write(t) // the normal case needs no second copy
	}
	standard := strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimRight(given, "="))
	if padding := len(given) - len(standard); padding > 0 && (padding > 2 || len(given)%4 != 0) {
		return bad("base64")
	}
	content, err := base64.RawStdEncoding.DecodeString(standard)
	if err != nil {
		return bad("base64")
	}
	return w.write(jsontext.String(base64.StdEncoding.EncodeToString(content)))
}

func length(w *rewriter) error {
	t, err := w.value('0')
	if err != nil {
		return err
	}
	if n, err := t.Int(); err != nil || n < 0 || n > math.MaxInt32 {
		return bad("form")
	}
	return w.write(t)
}

// atOnce refuses the wish to get the answer before the result is there: nothing here could bring the result later.
func atOnce(w *rewriter) error {
	t, err := w.next()
	switch {
	case err != nil:
		return err
	case t.Kind() == 't':
		return bad("at once")
	case t.Kind() != 'f':
		return bad("form")
	}
	return w.write(t)
}
