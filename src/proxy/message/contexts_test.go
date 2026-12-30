package message

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"uuid"
)

const testKey = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"

func TestAnotherIdForEachUser(t *testing.T) {
	c, err := NewContexts([]byte(testKey + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	// This one is fixed. If it changes, each agent loses its users' conversations.
	const adas = "e97872d1-c820-8ed1-8119-7dfec15a6c39"
	if got := c.For("org-uid", "agent-uid", "ada", "order-42"); got != adas {
		t.Errorf("Ada's is %s", got)
	}
	if id, err := uuid.Parse(adas); err != nil || id[6]>>4 != 8 || id[8]>>6 != 2 {
		t.Errorf("%v: it isn't a UUID of version 8: %v", id, err)
	}
	other, err := NewContexts([]byte(strings.Replace(testKey, "00", "ff", 1)))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{adas: "Ada's"}
	for name, id := range map[string]string{
		"Ben's":                      c.For("org-uid", "agent-uid", "ben", "order-42"),
		"Ada's other one":            c.For("org-uid", "agent-uid", "ada", "order-43"),
		"another agent's":            c.For("org-uid", "agent-2", "ada", "order-42"),
		"another Org's":              c.For("org-2", "agent-uid", "ada", "order-42"),
		"with another key":           other.For("org-uid", "agent-uid", "ada", "order-42"),
		"the agent's own, sent back": c.For("org-uid", "agent-uid", "ada", adas),
		// A user can choose the id, and perhaps a name. The two together must not pass for another user's.
		"a letter moved":    c.For("org-uid", "agent-uid", "adao", "rder-42"),
		"the user in front": c.For("org-uid", "agent-uid", "", "adaorder-42"),
	} {
		if had := seen[id]; had != "" {
			t.Errorf("%s is the same as %s", name, had)
		}
		seen[id] = name
	}
}

func TestTheKeyOfContexts(t *testing.T) {
	for _, file := range []string{"", "\n", testKey[2:], testKey + "00", strings.Repeat("x", 64), strings.Repeat("\x00", 32)} {
		if _, err := NewContexts([]byte(file)); err == nil || err.Error() != "the key isn't 32 bytes in hexadecimal" {
			t.Errorf("%q: %v", file, err)
		}
	}
}

// has gives each contextId in a text, by where it is.
func has(t *testing.T, text []byte) map[string]string {
	t.Helper()
	var v any
	if err := json.Unmarshal(text, &v); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	out := map[string]string{}
	var in func(at string, v any)
	in = func(at string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for name, value := range v {
				if s, is := value.(string); is && name == "contextId" {
					out[strings.TrimPrefix(at, ".")] = s
				}
				in(at+"."+name, value)
			}
		case []any:
			for _, value := range v {
				in(at, value)
			}
		}
	}
	in("", v)
	return out
}

func TestTheAgentsContextId(t *testing.T) {
	ask := func(body string) ([]byte, string, error) {
		r, _ := http.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		return Read(r, func(own string) string { return "bound " + own })
	}
	for given, want := range map[string]string{
		`"contextId": "order-42"`:            "order-42",
		`"contextId": "\u006frder-42"`:       "order-42",
		`"contextId": "a\"b é😀"`:             `a"b é😀`,
		`"contextId": "bound order-42"`:      "bound order-42", // one that an agent told somebody is bound like any other
		`"contextId": "` + long(256) + `"`:   long(256),
		`"metadata": {"contextId": "other"}`: "", // the agent's team agreed on that with its users, and it says nothing to A2A
		`"contextId": ""`:                    "",
		`"contextId": null`:                  "",
		`"unknown": 1`:                       "",
	} {
		text, context, err := ask(with["message"](given))
		if err != nil {
			t.Errorf("%.80s: %v", given, err)
			continue
		}
		if _, err := uuid.Parse(context); want == "" && err != nil || want != "" && context != want {
			t.Errorf("%.80s: the user's is %q", given, context)
		}
		if got := has(t, text)["message"]; got != "bound "+context {
			t.Errorf("%.80s: the agent's is %q", given, got)
		}
		if n := strings.Count(string(text), `"contextId":"bound `); n != 1 {
			t.Errorf("%.80s: it's there %d times", given, n)
		}
	}
	_, one, _ := ask(good)
	_, two, _ := ask(good)
	if one == two {
		t.Error("two conversations that begin have the same id")
	}
	for _, tooLong := range []string{long(257), strings.Repeat("é", 129)} {
		text, context, err := ask(with["message"](`"contextId": "` + tooLong + `"`))
		refused(t, "a long contextId", err, TooLarge, "context")
		if text != nil || context != "" {
			t.Error("something would be sent")
		}
	}

	// A service gets the name of no task, in whatever form.
	for _, tasks := range []string{`"taskId": "t1"`, `"taskId": 1`, `"referenceTaskIds": ["t0", "t1"]`, `"referenceTaskIds": {}`} {
		if text, _, err := ask(with["message"](tasks)); err != nil || strings.Contains(strings.ToLower(string(text)), "task") {
			t.Errorf("%s: %s, %v", tasks, text, err)
		}
	}
	_, _, err := ask(with["message"](`"task_id": "t1"`))
	refused(t, "task_id", err, BadMessage, "spelling")
}

func long(n int) string { return strings.Repeat("a", n) }

func TestTheUserGetsTheirOwnContextId(t *testing.T) {
	const users = `order"42`
	const inner = `{"messageId":"m","contextId":"bens","role":"ROLE_AGENT","parts":[{"text":"a"}]}`
	for body, want := range map[string]map[string]string{
		goodReply:                                {"message": users},
		inReply["message"](`"contextId":"bens"`): {"message": users},
		inReply["message"](`"contextId":null`):   {"message": users},
		inReply["message"](`"contextId":""`):     {"message": users},
		inReply["task"](`"metadata":null`):       {"task": users},
		inReply["task"](`"contextId":"bens","artifacts":[],"history":[` + inner + `,` + inner + `]`): {"task": users, "task.history": users},
		inReply["status"](`"message":` + inner):                                                      {"task": users, "task.status.message": users},
		inReply["history"](`"contextId":"bens"`):                                                     {"task": users, "task.history": users},
		inReply["history"](`"contextId":null`):                                                       {"task": users}, // A2A asks for one only in the message and the task
	} {
		text, err := Reply([]byte(body), users)
		if err != nil {
			t.Errorf("%s: %v", body, err)
			continue
		}
		got := has(t, text)
		if len(got) != len(want) {
			t.Errorf("%s: %v", text, got)
		}
		for at, id := range want {
			if got[at] != id {
				t.Errorf("%s: %q in %s", text, got[at], at)
			}
		}
		if strings.Contains(string(text), "bens") {
			t.Errorf("the user gets the agent's: %s", text)
		}
	}
	for name, put := range inReply {
		if name == "message" || name == "task" || name == "history" {
			_, err := Reply([]byte(put(`"contextId":1`)), users)
			refused(t, name, err, BadMessage, "form")
		}
	}
}
