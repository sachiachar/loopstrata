package message

import (
	"bytes"
	"encoding/base64"
	jsonv1 "encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
)

func read(body string) (string, error) { return readAs(body, "application/json") }

func readAs(body string, types ...string) (string, error) {
	r, err := http.NewRequest("POST", "https://agents.example.net/acme/helper/message:send", strings.NewReader(body))
	if err != nil {
		return "", err
	}
	r.Header["Content-Type"] = types
	out, context, err := Read(r, same)
	// A contextId that wasn't there is contexts_test.go's.
	return strings.Replace(string(out), `,"contextId":"`+context+`"}`, "}", 1), err
}

func same(context string) string { return context }

// refused checks the answer, and that nothing of the message comes with it.
func refused(t *testing.T, body string, err error, answer, why string) {
	t.Helper()
	var r *Refused
	if !errors.As(err, &r) {
		t.Fatalf("%.200s: got %v, want %s", body, err, answer)
	}
	if r.Answer != answer || r.Why != why {
		t.Errorf("%.200s: got %s (%s), want %s (%s)", body, r.Answer, r.Why, answer, why)
	}
	if err.Error() != answer {
		t.Errorf("the error's text is %q", err)
	}
}

const good = `{"message": {"messageId": "m1", "role": "ROLE_USER", "parts": [{"text": "hello"}]}}`

// with puts more members in each kind of object of a good message.
var with = map[string]func(more string) string{
	"request": func(more string) string {
		return `{` + more + `, "message": {"messageId": "m1", "role": "ROLE_USER", "parts": [{"text": "hello"}]}}`
	},
	"configuration": func(more string) string {
		return `{"configuration": {` + more + `}, "message": {"messageId": "m1", "role": "ROLE_USER", "parts": [{"text": "hello"}]}}`
	},
	"message": func(more string) string {
		return `{"message": {` + more + `, "messageId": "m1", "role": "ROLE_USER", "parts": [{"text": "hello"}]}}`
	},
	"part": func(more string) string {
		return `{"message": {"messageId": "m1", "role": "ROLE_USER", "parts": [{"text": "first"}, {` + more + `, "text": "hello"}]}}`
	},
}

func onePart(part string) string {
	return `{"message":{"messageId":"m1","role":"ROLE_USER","parts":[` + part + `]}}`
}

func TestAMessageWithEverythingPasses(t *testing.T) {
	const tasks = `,"taskId":"t1","referenceTaskIds":["t0"]`
	want := `{"message":{"messageId":"m1","contextId":"c1"` + tasks + `,"role":"ROLE_USER","parts":[` +
		`{"text":"hello","metadata":{"a":1},"mediaType":"text/plain"},` +
		`{"raw":"/+8=","filename":"a.bin","mediaType":"application/octet-stream"},` +
		`{"url":"https://files.example.net/a.pdf"},{"data":{"n":[1.0,1e400,-0,12345678901234567890123]}},{"data":null}],` +
		`"metadata":{"b":{"c":null}},"extensions":["https://example.net/x"]},` +
		`"configuration":{"acceptedOutputModes":["text/plain"],"historyLength":0,"returnImmediately":false},"metadata":{"d":"e"}}`
	var spaced bytes.Buffer
	if err := jsonv1.Indent(&spaced, []byte(want), "", "  "); err != nil {
		t.Fatal(err)
	}
	want = strings.Replace(want, tasks, "", 1) // a service has no tasks
	got, err := read(spaced.String())
	if err != nil || got != want {
		t.Errorf("%v\n got %s\nwant %s", err, got, want)
	}
}

func TestTheTextIsOurs(t *testing.T) {
	for given, want := range map[string]string{
		`{"\u0074ext" : "\u0068\/\ud83d\ude00"}`:        `{"text":"h/😀"}`,
		`{"data": {"\u0061": 1.50, "A": [ true ]}}`:     `{"data":{"a":1.50,"A":[true]}}`,
		`{"text": "x", "metadata": {"k": 0.10, "K":2}}`: `{"text":"x","metadata":{"k":0.10,"K":2}}`,
		`{"text": "x", "raw": null, "metadata": null}`:  `{"text":"x"}`,
	} {
		if got, err := read(onePart(given)); err != nil || got != onePart(want) {
			t.Errorf("%s: got %s, %v", given, got, err)
		}
	}
}

func TestTheContentType(t *testing.T) {
	for _, ok := range []string{"application/json", "application/a2a+json", "Application/JSON; charset=UTF-8", `application/a2a+json;charset="utf-8"`} {
		if _, err := readAs(good, ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, not := range [][]string{nil, {""}, {"text/plain"}, {"application/grpc"}, {"application/grpc+json"}, {"application/json-seq"}, {"multipart/form-data; boundary=x"},
		{"application/json; charset=utf-16"}, {"application/json; charset"}, {"application/json, text/plain"}, {"application/json", "application/json"}} {
		out, err := readAs(good, not...)
		refused(t, strings.Join(not, " and "), err, BadMessage, "type")
		if out != "" {
			t.Errorf("%v: something would be sent", not)
		}
	}
}

func TestWhatIsNotJSON(t *testing.T) {
	for _, body := range []string{"", " ", "hello", "\ufeff" + good, good + "x", good + good, good + "{", good[:len(good)-1], onePart(`{"text":"` + "\xff" + `"}`),
		onePart(`{"text":"\ud800"}`), onePart(`{"text":"` + "a\nb" + `"}`), onePart(`{"data":01}`), onePart(`{"data":NaN}`), onePart(`{"data":[1,]}`),
		onePart(`{"data":[1`), onePart(`{"text":"x"},`), `{"unknown":[1,}`, with["request"](`"unknown": "` + "\xff" + `"`), with["request"](`"unknown": ["\udfff"]`), `{"unknown":{"a"`, "{'message':1}", good + "/* */"} {
		_, err := read(body)
		refused(t, body, err, BadMessage, "json")
	}
	if _, err := read(" \r\n\t" + good + "\n "); err != nil {
		t.Error("white space around the message:", err)
	}
}

func TestAKeyThatIsThereTwice(t *testing.T) {
	for _, body := range []string{
		with["request"](`"message": {}`), // the second one is the good one
		with["request"](`"unknown": 1, "unknown": 1`),
		with["request"](`"unknown": {"a": [{"b": 1, "b": 1}]}`),
		with["request"](`"tenant": "a", "tenant": "b"`),
		with["request"](`"metadata": {"a": 1, "a": 2}`),
		with["request"](`"metadata": {"a": {"b": 1, "\u0062": 2}}`),
		with["configuration"](`"historyLength": 1, "historyLength": 2`),
		with["message"](`"contextId": "a", "contextId": "b"`),
		with["message"](`"contextId": null, "contextId": "b"`),
		with["message"](`"metadata": {"a": 1, "a": 2}`),
		with["part"](`"text": "a"`),
		with["part"](`"te\u0078t": "a"`),
		with["part"](`"metadata": {"a": 1, "a": 2}`),
		onePart(`{"data": {"a": [{"b": 1, "b": 2}]}}`),
	} {
		_, err := read(body)
		if strings.HasPrefix(body, `{"message": {},`) {
			refused(t, body, err, BadMessage, "missing field") // the first one is refused before the second is seen
			continue
		}
		refused(t, body, err, BadMessage, "json")
	}
}

func TestAnotherSpelling(t *testing.T) {
	levels := map[string]map[string]field{"request": requestFields, "configuration": configurationFields, "message": messageFields, "part": partFields}
	for level, of := range levels {
		for _, f := range of {
			spellings := []string{strings.ToUpper(f.name), strings.ToUpper(f.name[:1]) + f.name[1:], f.name + "_", f.name[:1] + "-" + f.name[1:],
				`\u005f` + f.name}
			if strings.Contains(f.name, "s") {
				spellings = append(spellings, strings.Replace(f.name, "s", "ſ", 1))
			}
			if strings.Contains(f.name, "k") {
				spellings = append(spellings, strings.Replace(f.name, "k", "\u212a", 1))
			}
			for _, s := range spellings {
				body := with[level](`"` + s + `": null`)
				_, err := read(body)
				refused(t, body, err, BadMessage, "spelling")
			}
		}
	}
	for level, s := range map[string]string{"configuration": "return_immediately", "message": "context_id", "part": "media_type"} {
		_, err := read(with[level](`"` + s + `": "x"`))
		refused(t, s, err, BadMessage, "spelling")
	}
}

func TestNamesThatA2ADoesNotHave(t *testing.T) {
	for level, put := range with {
		plain, err := read(put(`"unknown": 1`))
		if err != nil {
			t.Fatal(level, err)
		}
		if strings.Contains(plain, "unknown") {
			t.Errorf("%s: an unknown name is passed on", level)
		}
		for _, more := range []string{`"kind": "message"`, `"unknown": {"Message": [{"loopstrata.org/x": null}]}`, `"": []`, `"loopstrata.org/x": 1`} {
			if got, err := read(put(more)); err != nil || got != plain {
				t.Errorf("%s with %s: %s, %v", level, more, got, err)
			}
		}
	}
	for _, tenant := range []string{`"globex"`, `{"a": 1}`, `null`} {
		if got, err := read(with["request"](`"tenant": ` + tenant)); err != nil || strings.Contains(got, "tenant") {
			t.Errorf("tenant %s: %s, %v", tenant, got, err)
		}
	}
}

func TestOurKeysInMetadata(t *testing.T) {
	for _, level := range []string{"request", "message", "part"} {
		for _, key := range []string{"loopstrata.org/", "loopstrata.org/user", "Loopstrata.ORG/user", "loop\u017ftrata.org/user", `loopstrata.org\/user`, `\u006coopstrata.org/user`} {
			body := with[level](`"metadata": {"a": 1, "` + key + `": null}`)
			_, err := read(body)
			refused(t, body, err, BadMessage, "reserved key")
		}
		for _, key := range []string{"loopstrata.org", "example.net/loopstrata.org/", "loopstrata.organic/x"} {
			if got, err := read(with[level](`"metadata": {"` + key + `": 1}`)); err != nil || !strings.Contains(got, key) {
				t.Errorf("%s in the %s's metadata: %s, %v", key, level, got, err)
			}
		}
	}
}

func TestWishesThatNothingCanMeet(t *testing.T) {
	for _, value := range []string{`{}`, `{"url": "https://example.net"}`, `false`} {
		_, err := read(with["configuration"](`"taskPushNotificationConfig": ` + value))
		refused(t, value, err, BadMessage, "push notifications")
	}
	_, err := read(with["configuration"](`"returnImmediately": true`))
	refused(t, "returnImmediately", err, BadMessage, "at once")
	for _, more := range []string{`"taskPushNotificationConfig": null`, `"returnImmediately": null`} {
		if got, err := read(with["configuration"](more)); err != nil || !strings.Contains(got, `"configuration":{}`) {
			t.Errorf("%s: %s, %v", more, got, err)
		}
	}
}

func TestWhatMustBeThere(t *testing.T) {
	for body, why := range map[string]string{
		`{}`:                "no message",
		`{"message": null}`: "no message",
		`{"metadata": {}}`:  "no message",
		`{"message": {}}`:   "missing field",
		`{"message": {"role": "ROLE_USER", "parts": [{"text": "x"}]}}`:                  "missing field",
		`{"message": {"messageId": "", "role": "ROLE_USER", "parts": [{"text": "x"}]}}`: "missing field",
		`{"message": {"messageId": "m", "parts": [{"text": "x"}]}}`:                     "missing field",
		`{"message": {"messageId": "m", "role": "ROLE_USER"}}`:                          "missing field",
		onePart(``):              "missing field",
		onePart(`{}`):            "content of a part",
		onePart(`{"text":null}`): "content of a part",
		onePart(`{"filename":"a","mediaType":"text/plain"}`):                                    "content of a part",
		onePart(`{"text":"a","data":null}`):                                                     "content of a part",
		onePart(`{"text":"a","url":"https://example.net"}`):                                     "content of a part",
		onePart(`{"raw":"","url":"https://example.net"}`):                                       "content of a part",
		onePart(`{"text":"a"},{"kind":"file","file":{}}`):                                       "content of a part",
		`{"message": {"messageId": "m", "role": "ROLE_AGENT", "parts": [{"text": "x"}]}}`:       "role",
		`{"message": {"messageId": "m", "role": "ROLE_UNSPECIFIED", "parts": [{"text": "x"}]}}`: "role",
		`{"message": {"messageId": "m", "role": "user", "parts": [{"text": "x"}]}}`:             "role",
	} {
		_, err := read(body)
		refused(t, body, err, BadMessage, why)
	}
}

func TestTheFormOfEachField(t *testing.T) {
	bodies := []string{`null`, `[]`, `"x"`, `{"message": []}`, `{"message": "x"}`, onePart(`null`), onePart(`"x"`), onePart(`[]`)}
	forms := map[string]map[string]string{
		"request":       {"configuration": "object", "metadata": "object"},
		"configuration": {"acceptedOutputModes": "texts", "historyLength": "length", "returnImmediately": "bool"},
		"message":       {"contextId": "text", "metadata": "object", "extensions": "texts"},
		"part":          {"metadata": "object", "filename": "text", "mediaType": "text"},
	}
	values := map[string][]string{
		"object": {`1`, `"x"`, `[]`, `true`}, "text": {`1`, `{}`, `["x"]`, `true`}, "texts": {`"x"`, `{}`, `[1]`, `[null]`, `[["x"]]`},
		"length": {`-1`, `1.5`, `1e1`, `2147483648`, `99999999999999999999`, `"1"`, `true`}, "bool": {`"true"`, `1`, `{}`},
	}
	for level, of := range forms {
		for name, form := range of {
			for _, value := range values[form] {
				bodies = append(bodies, with[level](`"`+name+`": `+value))
			}
		}
	}
	for _, content := range []string{"text", "raw", "url"} {
		for _, value := range values["text"] {
			bodies = append(bodies, onePart(`{"`+content+`":`+value+`}`))
		}
	}
	for _, field := range []string{`"messageId": 1, "role": "ROLE_USER", "parts": []`, `"messageId": "m", "role": 1`, `"messageId": "m", "parts": {}`} {
		bodies = append(bodies, `{"message": {`+field+`}}`)
	}
	for _, body := range bodies {
		_, err := read(body)
		refused(t, body, err, BadMessage, "form")
	}
}

func TestFiles(t *testing.T) {
	for given, want := range map[string]string{"": "", "/+8=": "/+8=", "_-8=": "/+8=", "_-8": "/+8=", "/+8": "/+8=", "/+9=": "/+8=", "YQ==": "YQ==", "YQ": "YQ==", "YWJj": "YWJj"} {
		if got, err := read(onePart(`{"raw":"` + given + `"}`)); err != nil || got != onePart(`{"raw":"`+want+`"}`) {
			t.Errorf("%s: %s, %v", given, got, err)
		}
	}
	for _, given := range []string{"a", "YQ=", "YQ===", "YWJj=", "YWJj====", "=", "====", "YQ==YQ==", "Y Q=", `YW\nJj`, `YWJj\r\n`, "é", "YQ!="} {
		_, err := read(onePart(`{"raw":"` + given + `"}`))
		refused(t, given, err, BadMessage, "base64")
	}
}

func TestTheLimits(t *testing.T) {
	if maxSize != 1048576 || maxValues != 10000 || maxDepth != 100 {
		t.Error("the limits aren't those of docs/AGENT-PROXY.md#limits")
	}

	// Of size: the last byte that fits, and one more.
	text := func(size int) string {
		return onePart(`{"text":"` + strings.Repeat("a", size-len(onePart(`{"text":""}`))) + `"}`)
	}
	if got, err := read(text(maxSize)); err != nil || len(got) != maxSize {
		t.Errorf("1 MiB: %d bytes, %v", len(got), err)
	}
	_, err := read(text(maxSize + 1))
	refused(t, "1 MiB and a byte", err, TooLarge, "size")

	// With a Content-Length that's too much, nothing is read.
	unread := strings.NewReader(text(maxSize + 1))
	early, _ := http.NewRequest("POST", "/", unread)
	early.Header.Set("Content-Type", "application/json")
	_, _, err = Read(early, same)
	refused(t, "a Content-Length of 1 MiB and a byte", err, TooLarge, "size")
	if unread.Len() != maxSize+1 {
		t.Error("the message was read")
	}

	// The same without a Content-Length. Not more is read than what shows that it's too much.
	r, _ := http.NewRequest("POST", "/", io.MultiReader(strings.NewReader(text(maxSize)), strings.NewReader(strings.Repeat(" ", maxSize))))
	r.Header.Set("Content-Type", "application/json")
	r.ContentLength = -1
	_, _, err = Read(r, same)
	refused(t, "2 MiB without a length", err, TooLarge, "size")
	if rest, _ := io.ReadAll(r.Body); len(rest) != maxSize-1 {
		t.Errorf("%d bytes are left", len(rest))
	}

	// Of values: the request, the message, its id, its role, its parts, the part and the list are 7.
	list := func(n int) string { return "[" + strings.TrimSuffix(strings.Repeat("1,", n), ",") + "]" }
	if _, err := read(onePart(`{"data":` + list(maxValues-7) + `}`)); err != nil {
		t.Errorf("10,000 values: %v", err)
	}
	for name, body := range map[string]string{
		"in data":        onePart(`{"data":` + list(maxValues-6) + `}`),
		"left out":       with["request"](`"unknown": ` + list(maxValues-7)),
		"in metadata":    with["message"](`"metadata": {"a": ` + list(maxValues) + `}`),
		"nulls in parts": onePart(`{"text":"a"` + strings.Repeat(`},{"url":null,"text":"a"`, maxValues/3) + `}`),
	} {
		_, err := read(body)
		refused(t, name, err, TooLarge, "values")
	}

	// Of levels: data's value is on the fifth.
	deep := func(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }
	if _, err := read(onePart(`{"data":` + deep(maxDepth-4) + `}`)); err != nil {
		t.Errorf("100 levels: %v", err)
	}
	for name, body := range map[string]string{
		"in data":     onePart(`{"data":` + deep(maxDepth-3) + `}`),
		"objects":     onePart(`{"data":` + strings.Repeat(`{"a":`, maxDepth-3) + "1" + strings.Repeat("}", maxDepth-3) + `}`),
		"left out":    with["request"](`"unknown": ` + deep(maxDepth)),
		"in metadata": with["part"](`"metadata": {"a": ` + deep(maxDepth) + `}`),
	} {
		_, err := read(body)
		refused(t, name, err, TooLarge, "depth")
	}
}

func TestAMessageThatBreaksOff(t *testing.T) {
	r, _ := http.NewRequest("POST", "/", io.MultiReader(strings.NewReader(good), iotest.ErrReader(errors.New("secret"))))
	r.Header.Set("Content-Type", "application/json")
	out, _, err := Read(r, same)
	refused(t, "broken off", err, BadMessage, "broken off")
	if out != nil {
		t.Error("something would be sent")
	}
}

// The memory for one message, all that's allocated on the way. docs/AGENT-PROXY.md#limits counts on it.
func TestTheMemory(t *testing.T) {
	small := strings.Repeat("1,", maxSize/2-60)
	objects := strings.Repeat(`{"a":1},`, (maxValues-10)/2)
	for name, body := range map[string]string{
		"1 MiB of small values":           onePart(`{"data":[` + small + `1]}`),
		"1 MiB of small values, left out": with["request"](`"unknown": [` + small[:len(small)-200] + `1]`),
		"as many objects as may be":       onePart(`{"data":[` + objects + `1],"metadata":{"a":"` + strings.Repeat("a", maxSize-len(objects)-200) + `"}}`),
		"a text of 1 MiB":                 onePart(`{"text":"` + strings.Repeat("a", maxSize-100) + `"}`),
		"a file of 1 MiB":                 onePart(`{"raw":"` + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{255}, (maxSize-100)/4*3)) + `"}`),
		"a file of 1 MiB, for URLs":       onePart(`{"raw":"` + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{255}, (maxSize-100)/4*3)) + `"}`),
	} {
		if len(body) > maxSize {
			t.Fatal(name, len(body))
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := (&rewriter{most: maxValues, bind: same}).rewrite([]byte(body), request)
		runtime.ReadMemStats(&after)
		used := float64(after.TotalAlloc-before.TotalAlloc)/(1<<20) - 1 // rewrite's argument is a copy that the test makes
		t.Logf("%s: %.1f MiB, %v", name, used, err)
		if used > 16 { // Go objects took 46. With -race, it's up to twice what it is without
			t.Errorf("%s: %.1f MiB", name, used)
		}
	}
}

// What passes is read in the same way by a lenient and a strict reader, and passes again unchanged.
func FuzzRead(f *testing.F) {
	for _, put := range with {
		f.Add(put(`"metadata": {"a": [1.0, null, "\ud83d\ude00"]}, "Unknown": {}`))
		f.Add(put(`"contextId": "a", "returnImmediately": false, "mediaType": "a", "tenant": 1`))
	}
	f.Add(onePart(`{"raw":"_-8"},{"data":{"a":[{"b":-0}]}},{"url":"https://example.net"}`))
	f.Fuzz(func(t *testing.T, body string) {
		first, err := read(body)
		if err != nil {
			var r *Refused
			if !errors.As(err, &r) {
				t.Fatalf("%q: %v", body, err)
			}
			return
		}
		if again, err := read(first); err != nil || again != first {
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
