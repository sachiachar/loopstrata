package message

import (
	"encoding/base64"
	"encoding/json/jsontext"
	"math"
	"slices"
	"strings"
)

// field is one of A2A's names in an object.
type field struct {
	name string
	pass func(w *rewriter) error // passes on the value, or refuses it. Without it, the field is left out
	null bool                    // whether null is a value. Otherwise it means the same as no field
	none func(w *rewriter) error // writes a value if the object has none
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
		field{name: "taskPushNotificationConfig", pass: push},
		field{name: "historyLength", pass: length},
		field{name: "returnImmediately", pass: atOnce},
	)
	messageFields = messageOf(parts, field{name: "contextId", pass: given, none: started},
		field{name: "taskId"}, field{name: "referenceTaskIds"}, // a `service` keeps no tasks, and nothing says whose they are
		"ROLE_USER") // the only role that a client may have. An agent could take ROLE_AGENT for its own words
	partFields = partOf(text) // a url is never opened here. The agent's egress profile says whether the agent can
)

// What A2A 1.0 has in a SendMessageResponse, from the same file.
var (
	replyFields = byName(
		field{name: "message", pass: answer},
		field{name: "task", pass: task},
		// A2A 1.0 has neither here. An agent that tries it is refused, and not only ignored.
		field{name: "taskPushNotificationConfig", pass: push},
		field{name: "pushNotificationConfig", pass: push},
	)
	taskFields = byName(
		field{name: "id", pass: filled},
		field{name: "contextId", pass: back, none: users},
		field{name: "status", pass: status},
		field{name: "artifacts", pass: artifacts},
		field{name: "history", pass: history},
		field{name: "metadata", pass: metadata},
		field{name: "taskPushNotificationConfig", pass: push},
		field{name: "pushNotificationConfig", pass: push},
	)
	statusFields = byName(
		field{name: "state", pass: oneOf("state", "TASK_STATE_SUBMITTED", "TASK_STATE_WORKING", "TASK_STATE_COMPLETED", "TASK_STATE_FAILED",
			"TASK_STATE_CANCELED", "TASK_STATE_INPUT_REQUIRED", "TASK_STATE_REJECTED", "TASK_STATE_AUTH_REQUIRED")},
		field{name: "message", pass: agents},
		field{name: "timestamp", pass: text},
	)
	artifactFields = byName(
		field{name: "artifactId", pass: filled},
		field{name: "name", pass: text},
		field{name: "description", pass: text},
		field{name: "parts", pass: replyParts},
		field{name: "metadata", pass: metadata},
		field{name: "extensions", pass: texts},
	)
	answerFields    = replied(field{name: "contextId", pass: back, none: users}, "ROLE_AGENT") // A2A asks for one here
	agentsFields    = replied(field{name: "contextId", pass: back}, "ROLE_AGENT")
	historyFields   = replied(field{name: "contextId", pass: back}, "ROLE_AGENT", "ROLE_USER")
	replyPartFields = partOf(func(*rewriter) error { return bad("a file's address") }) // the user's app could open it, and send its own address there
)

// replied is a message in a reply. Its task's names are the agent's own.
func replied(context field, roles ...string) map[string]field {
	return messageOf(replyParts, context, field{name: "taskId", pass: text}, field{name: "referenceTaskIds", pass: texts}, roles...)
}

func messageOf(parts func(*rewriter) error, context, task, tasks field, roles ...string) map[string]field {
	return byName(
		field{name: "messageId", pass: filled},
		context, task, tasks,
		field{name: "role", pass: oneOf("role", roles...)},
		field{name: "parts", pass: parts},
		field{name: "metadata", pass: metadata},
		field{name: "extensions", pass: texts},
	)
}

func partOf(url func(*rewriter) error) map[string]field {
	return byName(
		field{name: "text", pass: said},
		field{name: "raw", pass: file},
		field{name: "url", pass: url},
		field{name: "data", pass: (*rewriter).copy, null: true},
		field{name: "metadata", pass: metadata},
		field{name: "filename", pass: text},
		field{name: "mediaType", pass: text},
	)
}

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
	for _, f := range of {
		if f.none == nil || had[f.name] {
			continue
		}
		if err := w.write(jsontext.String(f.name)); err != nil {
			return nil, err
		}
		if err := f.none(w); err != nil {
			return nil, err
		}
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

// with passes on an object with only these fields, if it has each one that's needed.
func (w *rewriter) with(of map[string]field, needed ...string) error {
	had, err := w.object(of)
	if err != nil {
		return err
	}
	for _, name := range needed {
		if !had[name] {
			return bad("missing field")
		}
	}
	return nil
}

func message(w *rewriter) error { return w.with(messageFields, "messageId", "role", "parts") }

func reply(w *rewriter) error {
	had, err := w.object(replyFields)
	if err == nil && had["message"] == had["task"] {
		err = bad("not one message or task")
	}
	return err
}

func answer(w *rewriter) error   { return w.with(answerFields, "messageId", "role", "parts") }
func agents(w *rewriter) error   { return w.with(agentsFields, "messageId", "role", "parts") }
func task(w *rewriter) error     { return w.with(taskFields, "id", "status") }
func status(w *rewriter) error   { return w.with(statusFields, "state") }
func artifact(w *rewriter) error { return w.with(artifactFields, "artifactId", "parts") }

func artifacts(w *rewriter) error {
	_, err := w.list(artifact)
	return err
}

func history(w *rewriter) error {
	_, err := w.list(func(w *rewriter) error { return w.with(historyFields, "messageId", "role", "parts") })
	return err
}

func push(*rewriter) error { return bad("push notifications") }

func parts(w *rewriter) error      { return w.parts(partFields) }
func replyParts(w *rewriter) error { return w.parts(replyPartFields) }

func (w *rewriter) parts(of map[string]field) error {
	count, err := w.list(func(w *rewriter) error { return w.part(of) })
	if err == nil && count == 0 {
		err = bad("missing field")
	}
	return err
}

func (w *rewriter) part(of map[string]field) error {
	had, err := w.object(of)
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

// said is a part's text: what people and models read.
func said(w *rewriter) error {
	t, err := w.value('"')
	if err != nil {
		return err
	}
	if Hidden(t.String()) {
		return bad("hidden text")
	}
	return w.write(t)
}

// oneOf is one of these words.
func oneOf(why string, words ...string) func(w *rewriter) error {
	return func(w *rewriter) error {
		t, err := w.value('"')
		if err != nil {
			return err
		}
		if !slices.Contains(words, t.String()) {
			return bad(why)
		}
		return w.write(t)
	}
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
