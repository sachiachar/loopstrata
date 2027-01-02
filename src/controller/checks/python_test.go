package checks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"loopstrata.org/controller/catalogue"
)

// These compare with the checks in Python on generated input, the same at each run. They need uv. Without it they're skipped, but not in CI.

type question struct {
	Ask  string   `json:"ask"`
	Args []string `json:"args"` // JSON
}

func askPython(t *testing.T, questions []question) []json.RawMessage {
	t.Helper()
	if _, err := exec.LookPath("uv"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("CI needs uv, to compare with the checks in Python")
		}
		t.Skip("uv isn't installed, so nothing is compared with the checks in Python")
	}
	in, err := json.Marshal(questions)
	if err != nil {
		t.Fatal(err)
	}
	run := exec.Command("uv", "run", "python", "testdata/oracle.py")
	run.Stdin, run.Stderr = bytes.NewReader(in), os.Stderr
	out, err := run.Output()
	if err != nil {
		t.Fatal(err)
	}
	var answers []json.RawMessage
	if err := json.Unmarshal(out, &answers); err != nil || len(answers) != len(questions) {
		t.Fatalf("%d answers to %d questions: %v", len(answers), len(questions), err)
	}
	return answers
}

func as[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return v
}

// decode reads JSON with its numbers as they're written, as Python does.
func decode(t testing.TB, s string) any {
	t.Helper()
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return v
}

func encode(t testing.TB, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func pick[T any](r *rand.Rand, from ...T) T { return from[r.IntN(len(from))] }

// Numbers as people may write them.
var numbers = []string{"0", "-0", "-0.0", "1", "1.0", "-1.0", "1.5", "0.1", "0.3", "100", "1e2", "1E2", "1.5e1", "1e-1", "0.0001", "0.00001", "1.5e-7",
	"1e-7", "5e-324", "1e15", "1e16", "1e17", "1.5e16", "123456789.125", "1e21", "1e22", "1.7976931348623157e308", "9007199254740993", "9007199254740993.0",
	"9223372036854775807", "9223372036854775808", "-9223372036854775809", "123456789012345678901234567890", "0.30000000000000004", "4.35", "1e-400"}

var strange = []string{"", "a", "<b>&amp;</b>", "é", "e\u0301", "日本語", "🙂", "\u2028\u2029", "\u007f", "\u0000\u0001\u001f", "\b\f\n\r\t", `"\`, "/", "\ufffd", "\ue000", "\U00010000", "ﬀ"}

// value is any JSON text.
func value(t *testing.T, r *rand.Rand, depth int) string {
	switch n := r.IntN(10); {
	case n < 3:
		return pick(r, numbers...)
	case n < 4:
		return fmt.Sprint(r.NormFloat64() * pick(r, 1e-8, 1e-5, 1e-3, 1, 1e6, 1e14, 1e18, 1e30))
	case n < 6 || depth == 0:
		return encode(t, pick(r, strange...)+pick(r, strange...))
	case n < 7:
		return pick(r, "null", "true", "false", "[]", "{}")
	case n < 8:
		return "[" + value(t, r, depth-1) + "," + value(t, r, depth-1) + "]"
	}
	fields := map[string]json.RawMessage{}
	for range r.IntN(5) {
		fields[pick(r, strange...)+pick(r, strange...)] = json.RawMessage(value(t, r, depth-1))
	}
	// encoding/json writes a RawMessage again, but leaves its numbers.
	return encode(t, fields)
}

// For thousands of random specs, Go and Python make the same text and the same revision hash.
//
// Rule: docs/CONTROLLER.md#one-set-of-rules-in-two-languages
// Rule: docs/CONTROLLER.md#the-revisions-hash
func TestTextAndHashAsPython(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	var questions []question
	for _, n := range numbers {
		questions = append(questions, question{"text", []string{n}})
	}
	for range 3000 {
		questions = append(questions, question{"text", []string{value(t, r, 4)}})
		spec := map[string]json.RawMessage{}
		for _, f := range []string{"image", "settings", "resources", "port", "replicas"} {
			if r.IntN(3) > 0 {
				spec[f] = json.RawMessage(value(t, r, 3))
			}
		}
		if r.IntN(2) == 0 {
			spec["resources"] = json.RawMessage(pick(r, `{}`, `{"cpu": 2}`, `{"cpu": 0.5}`, `{"memory": "2Gi"}`, `{"cpu": null}`))
		}
		questions = append(questions, question{"hash", []string{encode(t, spec)}})
	}
	for i, raw := range askPython(t, questions) {
		q, want := questions[i], as[string](t, raw)
		v := decode(t, q.Args[0])
		if q.Ask == "hash" {
			got, err := RevisionHash(v.(map[string]any))
			if err != nil || got != want {
				t.Errorf("%s: %s, %v. Python: %s", q.Args[0], got, err, want)
			}
		} else if got, err := canonical(nil, v); err != nil || string(got) != want {
			t.Errorf("%s: %s, %v. Python: %s", q.Args[0], got, err, want)
		}
	}
}

// fitting is settings that a schema may accept, with something wrong now and then.
func fitting(t *testing.T, r *rand.Rand, s *catalogue.Schema) string {
	if r.IntN(12) == 0 {
		return value(t, r, 2)
	}
	switch {
	case s.Enum != nil:
		return encode(t, pick(r, s.Enum...))
	case s.Type == "string":
		return encode(t, pick(r, "a", "30s", "1h30m", "2Gi", "1.5Gi", "500m", "team/", "/", "https://id.example.net/token", "http://x", "https://a\u00a0b", "https://a\vb", "https://a\u2003b",
			"python-", "a-b", strings.Repeat("é", 63), strings.Repeat("é", 64), strings.Repeat("a", 257), "x@sha256:"+strings.Repeat("0", 64)))
	case s.Type == "integer":
		return pick(r, "0", "63", "64", "64.0", "64.5", "512", "8192", "8193", "1e3", "1e30", "12345678901234567890", "true")
	case s.Type == "array":
		items := []string{}
		for range pick(r, 0, 1, 2, 64, 65) {
			items = append(items, fitting(t, r, s.Items))
		}
		return "[" + strings.Join(items, ",") + "]"
	}
	fields := map[string]json.RawMessage{}
	for n, c := range s.Properties {
		if r.IntN(3) > 0 {
			fields[n] = json.RawMessage(fitting(t, r, c))
		}
	}
	if s.AdditionalProperties != nil {
		for range r.IntN(4) {
			fields[pick(r, "a", "b-c", "É")] = json.RawMessage(fitting(t, r, s.AdditionalProperties))
		}
	}
	if r.IntN(8) == 0 {
		fields["more"] = json.RawMessage("1")
	}
	return encode(t, fields)
}

// For hundreds of random settings of each driver, Go finds as many mistakes as Python.
//
// Rule: docs/CONTROLLER.md#one-set-of-rules-in-two-languages
func TestConfigAsPython(t *testing.T) {
	r := rand.New(rand.NewPCG(2, 2))
	var questions []question
	var schemas []*catalogue.Schema
	for name, d := range catalogue.Drivers().Drivers {
		for which, s := range map[string]*catalogue.Schema{"config": d.Config, "resource_config": d.ResourceConfig} {
			for range 300 {
				if s != nil {
					questions = append(questions, question{"config", []string{encode(t, name), encode(t, which), fitting(t, r, s)}})
					schemas = append(schemas, s)
				}
			}
		}
	}
	right, wrong := 0, 0
	for i, raw := range askPython(t, questions) {
		q, want := questions[i], as[*int](t, raw)
		if want == nil {
			// Python's checks stop on it. The kinds' schemas refuse what isn't an object before.
			t.Errorf("%v: Python raises an error", q.Args)
			continue
		}
		got := Config(schemas[i], decode(t, q.Args[2]), "config")
		if len(got) != *want {
			t.Errorf("%v: %q. Python: %d", q.Args, got, *want)
		}
		if *want == 0 {
			right++
		} else {
			wrong++
		}
	}
	if right < 100 || wrong < 100 {
		t.Errorf("only %d right and %d wrong settings: this tests too little", right, wrong)
	}
}

// For 20,000 random addresses, Go and Python allow the same ones, except that Go also refuses what it can't open.
//
// Rule: docs/CONTROLLER.md#one-set-of-rules-in-two-languages
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestAddressErrorAsPython(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 3))
	hosts := []string{"example.net", "api.acme.svc", "api.acme.svc.cluster.local", "api.globex.svc", "acme.svc", "svc", "svc.cluster.local", "localhost", "api", "x.local",
		"x.localhost", "x.internal", "10.0.0.1", "127.1", "0x7f.1", "1.0x7f", "x.0x", "2130706433", "[::1]", "[::1%25eth0]", "[1.2.3.4]", "[v1.a]", "[v.a]", "[a", "a]", "x[::1]", "[::1]x",
		"EXAMPLE.net", "é.net", "a_b.net", "-a.net", "a..net", ".net", "example.net.", "example.net..", "api.acme.svc.", "Api.Acme.Svc", "a%2eb.net", "a b.net", "a\tb.net", "℀.net", "İ.net", "*.net", ""}
	var questions []question
	for range 20000 {
		a := pick(r, "https://", "https://", "https://", "http://", "HTTPS://", "ftp://", "https:", "//", "", " https://", "ht\ntps://", "1https://", "https:///", `https:\\`, "a+b://", "é://") +
			pick(r, "", "", "", "", "", "user@", "u:p@", "@", "a@b@", "[x]@") + pick(r, hosts...) +
			pick(r, "", "", "", "", ":", ":443", ":0443", ":65535", ":65536", ":99999999999999999999", ":-1", ":x", ":٣", ":44 3", ":1:2") +
			pick(r, "", "", "", "/", "/a?b#c", "?q", "#f", "/@", `\@evil.net`, "/%zz", "/ ", "/é", "/:", "/[")
		questions = append(questions, question{"address", []string{encode(t, a), encode(t, pick(r, "acme", "globex"))}})
	}
	allowed := 0
	for i, raw := range askPython(t, questions) {
		q := questions[i]
		address := decode(t, q.Args[0]).(string)
		got, want := AddressError(address, decode(t, q.Args[1]).(string)), ""
		said := as[[2]*string](t, raw)
		if said[0] != nil {
			want = *said[0]
		}
		if said[1] == nil || shown(address) != *said[1] {
			t.Errorf("%q is shown as %q, and in Python not", address, shown(address))
		}
		if want == "" && got == "" {
			allowed++
		}
		if got == want {
			continue
		}
		_, err := url.Parse(address)
		if want == "" && got == notAnAddress && err != nil {
			continue // Go can't open it, so here it's refused
		}
		if want != "" && got != "" && (utf8.RuneCountInString(address) != len(address) || strings.Contains(address, "[x]@")) {
			continue // both refuse it, in other words
		}
		t.Errorf("%q: %q. Python: %q", address, got, want)
	}
	if allowed < 100 {
		t.Errorf("only %d addresses are allowed: this tests too little", allowed)
	}
}

// For 1,000 random policies, Go and Python give an agent the same rights. They also agree on the operations of each Tool.
//
// Rule: docs/CONTROLLER.md#one-set-of-rules-in-two-languages
// Rule: docs/CONTROLLER.md#accesspolicy
func TestRightsAndOperationsAsPython(t *testing.T) {
	r := rand.New(rand.NewPCG(4, 4))
	// No name twice: the schema makes each of these lists a set.
	some := func(from ...string) []string {
		r.Shuffle(len(from), func(i, j int) { from[i], from[j] = from[j], from[i] })
		return from[:r.IntN(len(from)+1)]
	}
	grant := func() map[string]any {
		g := map[string]any{}
		for k, from := range map[string][]string{"tools": {"a.x", "a.y", "b.x", "b.y"}, "models": {"m", "n", "o"}, "egress": {"e", "f"}} {
			if r.IntN(3) > 0 {
				g[k] = some(from...)
			}
		}
		return g
	}
	var questions []question
	for range 1000 {
		agent := grant()
		agent["sets"] = some("s", "t", "absent")
		if r.IntN(2) == 0 {
			agent["budget"] = map[string]any{"modelTokensPerDay": 1}
		}
		policy := map[string]any{"agents": map[string]any{"one": agent}, "sets": map[string]any{"s": grant(), "t": grant()}}
		questions = append(questions, question{"rights", []string{encode(t, policy), encode(t, pick(r, "one", "one", "one", "two")), encode(t, some("a.x", "b.y"))}})
	}
	docs := `[{"kind": "Tool", "metadata": {"namespace": "acme", "name": "t"}, "spec": {"actsAs": "agent", "operations": {"a": {"effect": "read"}, "b": {"effect": "irreversible"}}}},
		{"kind": "Tool", "metadata": {"namespace": "globex", "name": "t"}, "spec": {"operations": {"a": {"effect": "reversible"}}}},
		{"kind": "Knowledge", "metadata": {"namespace": "acme", "name": "k"}, "spec": {}}, {"kind": "Memory", "metadata": {"namespace": "acme", "name": "m"}, "spec": {}},
		{"kind": "Model", "metadata": {"name": "m"}, "spec": {}}]`
	questions = append(questions, question{"operations", []string{docs}})
	profile := `{"spec": {"internal": true, "rules": [{"http": {"hosts": ["api.acme.svc", "api.globex.svc", "*.acme.svc"]}}, {"https": {"hosts": ["*.example.net", "x"]}}]}}`
	questions = append(questions, question{"outside", []string{profile, `"acme"`}})

	answers := askPython(t, questions)
	for i, raw := range answers[:1000] {
		q, want := questions[i], as[[]any](t, raw)
		irreversible := texts(decode(t, q.Args[2]))
		got := RightsOf(dict(decode(t, q.Args[0])), decode(t, q.Args[1]).(string), func(op string) string {
			if slices.Contains(irreversible, op) {
				return "irreversible"
			}
			return "read"
		})
		_, budget := got.Grant["budget"]
		for j, names := range [][]string{got.Tools, got.Models, got.Egress} {
			if !slices.Equal(names, texts(want[j])) {
				t.Errorf("%v: %v. Python: %v", q.Args, names, want[j])
			}
		}
		if budget != want[3] {
			t.Errorf("%v: a budget: %v. Python: %v", q.Args, budget, want[3])
		}
	}
	var resources []Resource
	for _, d := range list(decode(t, docs)) {
		resources = append(resources, dict(d))
	}
	var all [][]string
	for id, o := range Operations(resources) {
		all = append(all, []string{id.Org, id.Name, o.ActsAs, o.Effect})
	}
	slices.SortFunc(all, slices.Compare[[]string])
	if want := as[[][]string](t, answers[1000]); !reflect.DeepEqual(all, want) {
		t.Errorf("operations: %v. Python: %v", all, want)
	}
	if got, want := Outside(dict(decode(t, profile)), "acme"), as[[]string](t, answers[1001]); !slices.Equal(got, want) {
		t.Errorf("outside: %q. Python: %q", got, want)
	}
}
