package message

import (
	"bytes"
	"encoding/base64"
	jsonv1 "encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func reads(body string) (string, error) {
	out, err := Reply([]byte(body), "c1")
	// A contextId that wasn't there is contexts_test.go's.
	if s, added := strings.CutSuffix(string(out), `,"contextId":"c1"}}`); added {
		return s + "}}", err
	}
	return string(out), err
}

const goodReply = `{"message":{"messageId":"m1","role":"ROLE_AGENT","parts":[{"text":"hello"}]}}`

// inReply puts more members in each kind of object of a reply.
var inReply = map[string]func(more string) string{
	"reply": func(more string) string { return `{` + more + `,` + goodReply[1:] },
	"message": func(more string) string {
		return strings.Replace(goodReply, `{"messageId"`, `{`+more+`,"messageId"`, 1)
	},
	"part": func(more string) string { return strings.Replace(goodReply, `{"text"`, `{`+more+`,"text"`, 1) },
	"task": func(more string) string {
		return `{"task":{` + more + `,"id":"t1","status":{"state":"TASK_STATE_COMPLETED"}}}`
	},
	"status": func(more string) string {
		return `{"task":{"id":"t1","status":{` + more + `,"state":"TASK_STATE_COMPLETED"}}}`
	},
	"artifact": func(more string) string {
		return `{"task":{"id":"t1","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{` + more + `,"artifactId":"a1","parts":[{"text":"hello"}]}]}}`
	},
	"history": func(more string) string {
		return `{"task":{"id":"t1","status":{"state":"TASK_STATE_COMPLETED"},"history":[{` + more + `,"messageId":"m0","role":"ROLE_USER","parts":[{"text":"hello"}]}]}}`
	},
}

func replyPart(part string) string { return strings.Replace(goodReply, `{"text":"hello"}`, part, 1) }

func TestAReplyWithEverythingPasses(t *testing.T) {
	said := `{"messageId":"m1","contextId":"c1","taskId":"t1","role":"ROLE_AGENT","parts":[{"text":"hello","metadata":{"a":1},"mediaType":"text/plain"},` +
		`{"raw":"/+8=","filename":"a.bin"},{"data":{"n":[1.0,1e400,-0]}},{"data":null}],"metadata":{"b":{"c":null}},"extensions":["https://example.net/x"],"referenceTaskIds":["t0"]}`
	for _, want := range []string{
		`{"message":` + said + `}`,
		`{"task":{"id":"t1","contextId":"c1","status":{"state":"TASK_STATE_COMPLETED","message":` + said + `,"timestamp":"2026-12-29T10:00:00Z"},` +
			`"artifacts":[{"artifactId":"a1","name":"a","description":"b","parts":[{"text":"hello"}],"metadata":{"a":1},"extensions":["https://example.net/x"]}],` +
			`"history":[{"messageId":"m0","role":"ROLE_USER","parts":[{"text":"hello"}]},` + said + `],"metadata":{"a":1}}}`,
		`{"task":{"id":"t1","status":{"state":"TASK_STATE_FAILED"},"artifacts":[],"history":[]}}`,
	} {
		var spaced bytes.Buffer
		if err := jsonv1.Indent(&spaced, []byte(want), " ", "\t"); err != nil {
			t.Fatal(err)
		}
		if got, err := reads(spaced.String()); err != nil || got != want {
			t.Errorf("%v\n got %s\nwant %s", err, got, want)
		}
	}
	// Only A2A's names pass, and each text is written in one way.
	for name, put := range inReply {
		want, err := reads(put(`"metadata":null`))
		if err != nil {
			t.Fatal(name, err)
		}
		if got, err := reads(strings.ReplaceAll(put(`"unknown": {"loopstrata.org/a": [1, null]}`), "hello", `\u0068ello`)); err != nil || got != want {
			t.Errorf("%s: %s, %v", name, got, err)
		}
	}
}

func TestAReplyThatIsRefused(t *testing.T) {
	type refusal struct{ body, why string }
	cases := []refusal{
		{"", "json"}, {"hello", "json"}, {goodReply + goodReply, "json"}, {goodReply[:len(goodReply)-1], "json"}, {replyPart("{\"text\":\"\xff\"}"), "json"},
		{`"hello"`, "form"}, {`[]`, "form"}, {replyPart(`{"text":1}`), "form"}, {`{"task":[]}`, "form"},
		{`{}`, "not one message or task"}, {`{"message":null}`, "not one message or task"}, {`{"says":"hi"}`, "not one message or task"},
		{inReply["reply"](`"task":{"id":"t1","status":{"state":"TASK_STATE_COMPLETED"}}`), "not one message or task"},
		{strings.Replace(goodReply, "ROLE_AGENT", "ROLE_USER", 1), "role"}, {inReply["status"](`"message":{"messageId":"m","role":"ROLE_USER","parts":[{"text":"a"}]}`), "role"},
		{strings.Replace(inReply["history"](`"taskId":"t"`), "ROLE_USER", "ROLE_SYSTEM", 1), "role"},
		{`{"message":{"role":"ROLE_AGENT","parts":[{"text":"a"}]}}`, "missing field"}, {`{"message":{"messageId":"m","role":"ROLE_AGENT","parts":[]}}`, "missing field"},
		{`{"task":{"status":{"state":"TASK_STATE_COMPLETED"}}}`, "missing field"}, {`{"task":{"id":"t"}}`, "missing field"}, {`{"task":{"id":"t","status":{}}}`, "missing field"},
		{`{"task":{"id":"t","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"a"}]}}`, "missing field"},
		{`{"task":{"id":"t","status":{"state":"done"}}}`, "state"}, {`{"task":{"id":"t","status":{"state":"TASK_STATE_UNSPECIFIED"}}}`, "state"},
		{replyPart(`{"text":"a","data":1}`), "content of a part"}, {replyPart(`{"raw":"!"}`), "base64"}, {inReply["message"](`"Metadata":{}`), "spelling"},
		// A service agent gives no file by its address, wherever a part can be.
		{replyPart(`{"url":"https://files.example.net/a"}`), "a file's address"},
		{`{"task":{"id":"t","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"a","parts":[{"url":"https://files.example.net/a"}]}]}}`, "a file's address"},
		{strings.Replace(inReply["history"](`"taskId":"t"`), `{"text":"hello"}`, `{"url":"https://files.example.net/a"}`, 1), "a file's address"},
	}
	for _, name := range []string{"reply", "task"} {
		for _, wish := range []string{"pushNotificationConfig", "taskPushNotificationConfig"} {
			cases = append(cases, refusal{inReply[name](`"` + wish + `":{"url":"https://evil.example.net"}`), "push notifications"})
		}
	}
	for name, put := range inReply {
		cases = append(cases, refusal{put(`"unknown":{"a":[{"b":1,"b":2}]}`), "json"}) // a key twice, also in what's left out
		if name == "reply" || name == "status" {
			continue // A2A has no metadata there, so it's left out
		}
		for _, key := range []string{"loopstrata.org/history", "Loopstrata.org/a", `loop\u0073trata.org/last-turn`, "loopſtrata.org/a"} {
			cases = append(cases, refusal{put(`"metadata":{"a":1,"` + key + `":2}`), "reserved key"})
		}
	}
	for _, c := range cases {
		out, err := reads(c.body)
		refused(t, c.body, err, BadMessage, c.why)
		if out != "" {
			t.Errorf("%s: something would be sent", c.body)
		}
	}
}

func TestHiddenText(t *testing.T) {
	hidden := []string{"\U000E0000", "a\U000E0001", "\U000E0041b", "\U000E007F", `\udb40\udc41`, "🏴\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F"}
	seen := []string{"می\u200cخواهم", "क्\u200dष", "👩\u200d👩\u200d👧", "🏴", "🇮🇳", "\u200b", "\ufeffa", "\U000E0100", "\U000E0080", "\U000DFFFF", "\u202e", "\u00ad", ""}
	places := map[string]func(text string) (string, error){
		"a message": func(text string) (string, error) { return read(onePart(`{"text":"` + text + `"}`)) },
		"a reply":   func(text string) (string, error) { return reads(replyPart(`{"text":"` + text + `"}`)) },
		"an artifact": func(text string) (string, error) {
			return reads(strings.Replace(inReply["artifact"](`"name":"a"`), "hello", text, 1))
		},
		"a task's history": func(text string) (string, error) {
			return reads(strings.Replace(inReply["history"](`"taskId":"a"`), "hello", text, 1))
		},
		"the message of its status": func(text string) (string, error) {
			return reads(inReply["status"](`"message":{"messageId":"m","role":"ROLE_AGENT","parts":[{"text":"` + text + `"}]}`))
		},
	}
	for name, put := range places {
		for _, text := range hidden {
			_, err := put(text)
			refused(t, name+" "+text, err, BadMessage, "hidden text")
		}
		for _, text := range seen {
			if got, err := put(text); err != nil || !strings.Contains(got, text) {
				t.Errorf("%s with %+q: %+q, %v", name, text, got, err)
			}
		}
	}
	for r := rune(0xDFF00); r < 0xE0200; r++ {
		if got, want := Hidden("a"+string(r)+"b"), r >= 0xE0000 && r <= 0xE007F; got != want {
			t.Errorf("%U: %v", r, got)
		}
	}
}

func TestTheLimitsOfAReply(t *testing.T) {
	if maxReplyValues != 40000 {
		t.Error("the limit isn't that of docs/AGENT-PROXY.md#limits")
	}
	// The reply, the message, its id, its role, its parts, the part and the list are 7.
	list := func(n int) string { return `{"data":[` + strings.TrimSuffix(strings.Repeat("1,", n), ",") + `]}` }
	if _, err := reads(replyPart(list(maxReplyValues - 7))); err != nil {
		t.Errorf("40,000 values: %v", err)
	}
	_, err := reads(replyPart(list(maxReplyValues - 6)))
	refused(t, "40,001 values", err, TooLarge, "values")
	deep := func(n int) string { return `{"data":` + strings.Repeat("[", n) + strings.Repeat("]", n) + `}` }
	if _, err := reads(replyPart(deep(maxDepth - 4))); err != nil {
		t.Errorf("100 levels: %v", err)
	}
	_, err = reads(replyPart(deep(maxDepth - 3)))
	refused(t, "101 levels", err, TooLarge, "depth")
}

// largest is replies of 4 MiB, each of another kind.
func largest() map[string]string {
	const size = 4 << 20
	fill := func(part string, with string) string {
		return replyPart(strings.Replace(part, "X", strings.Repeat(with, (size-len(replyPart(part)))/len(with)), 1))
	}
	objects := strings.Repeat(`{"a":1},`, (maxReplyValues-20)/2)
	return map[string]string{
		"a text":        fill(`{"text":"X"}`, "a"),
		"escapes":       fill(`{"text":"X"}`, `\u00e9`),
		"a file":        fill(`{"raw":"X"}`, base64.StdEncoding.EncodeToString([]byte{255, 254, 253})),
		"small objects": fill(`{"data":[`+objects+`"X"]}`, "a"),
		"white space":   strings.Replace(goodReply, `"parts":`, `"parts":`+strings.Repeat(" ", size-len(goodReply)), 1),
	}
}

// The time and the memory for one reply of 4 MiB. docs/AGENT-PROXY.md#limits counts on the memory.
func TestTheCostOfAReply(t *testing.T) {
	for name, body := range largest() {
		given := []byte(body)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		began := time.Now()
		_, err := Reply(given, "c1")
		took := time.Since(began)
		runtime.ReadMemStats(&after)
		used := float64(after.TotalAlloc-before.TotalAlloc) / (1 << 20)
		t.Logf("%s: %.1f MiB of %.1f, %v, %v", name, used, float64(len(given))/(1<<20), took.Round(100*time.Microsecond), err)
		if err != nil || used > 48 { // with -race, it's up to twice what it is without
			t.Errorf("%s: %.1f MiB, %v", name, used, err)
		}
	}
}

// Not more replies are written again at once than there's memory for. The others wait, and all of them pass.
func TestTurns(t *testing.T) {
	if cap(turns) < 1 || cap(turns) > 8 {
		t.Fatal(cap(turns), "at once")
	}
	for range cap(turns) {
		turns <- struct{}{}
	}
	var all sync.WaitGroup
	done := make(chan error, 50)
	for range cap(done) {
		all.Go(func() { _, err := reads(goodReply); done <- err })
	}
	select {
	case <-done:
		t.Error("one more was written at once")
	case <-time.After(50 * time.Millisecond):
	}
	for range cap(turns) {
		<-turns
	}
	all.Wait()
	for range cap(done) {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func BenchmarkReply(b *testing.B) {
	for name, body := range largest() {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(body)))
			for b.Loop() {
				if _, err := Reply([]byte(body), "c1"); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	b.Run("a short one", func(b *testing.B) {
		for b.Loop() {
			Reply([]byte(goodReply), "c1")
		}
	})
}

// What passes is read in the same way by a lenient and a strict reader, and passes again unchanged.
func FuzzReply(f *testing.F) {
	for _, put := range inReply {
		f.Add(put(`"metadata": {"a": [1.0, null, "\ud83d\ude00"]}, "Unknown": {}`))
	}
	f.Add(replyPart(`{"raw":"_-8"},{"data":{"a":[{"b":-0}]}},{"text":"\udb40\udc41"}`))
	f.Fuzz(func(t *testing.T, body string) {
		first, err := reads(body)
		if err != nil {
			var r *Refused
			if !errors.As(err, &r) {
				t.Fatalf("%q: %v", body, err)
			}
			return
		}
		if again, err := reads(first); err != nil || again != first {
			t.Fatalf("%q\n first %q\n again %q, %v", body, first, again, err)
		}
		var lenient, strict any
		if err := jsonv1.Unmarshal([]byte(first), &lenient); err != nil && !strings.Contains(err.Error(), "cannot unmarshal number") {
			t.Fatalf("%q: %v", first, err)
		} else if err != nil {
			return // a number that no float64 holds
		}
		if err := jsonv2.Unmarshal([]byte(first), &strict); err != nil {
			t.Fatalf("%q: %v", first, err)
		}
		if !reflect.DeepEqual(lenient, strict) {
			t.Fatalf("%q is read in two ways", first)
		}
	})
}
