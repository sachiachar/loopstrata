package checks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"loopstrata.org/controller/catalogue"
)

// tests/schema/test_model.py has the same Agent and hash. If this fails, every agent that runs would be released again: a new form gets its own number.
//
// Rule: docs/CONTROLLER.md#the-revisions-hash
func TestARevisionsHashStaysWhatItWas(t *testing.T) {
	spec := `{"archetype": "service", "image": "registry.example.com/example@sha256:` + strings.Repeat("0", 64) + `", "port": 8080, "resources": {"cpu": "1", "memory": "1Gi"}, "settings": {"model": "gemma"}}`
	for _, change := range []string{spec,
		strings.Replace(spec, `"port": 8080, `, "", 1),
		strings.Replace(spec, `"resources": {"cpu": "1", "memory": "1Gi"}`, `"resources": {}`, 1),
		strings.Replace(spec, `"port": 8080`, `"port": 8080.0, "replicas": 3`, 1)} {
		if got := hash(t, decode(t, change)); got != hash(t, decode(t, spec)) {
			t.Errorf("%s: %s", change, got)
		}
	}
	for _, change := range []string{strings.Replace(spec, "gemma", "qwen", 1), strings.Replace(spec, "8080", "8081", 1), strings.Replace(spec, `"cpu": "1"`, `"cpu": 1`, 1)} {
		if hash(t, decode(t, change)) == hash(t, decode(t, spec)) {
			t.Errorf("%s: the same hash", change)
		}
	}
}

func hash(t *testing.T, spec any) string {
	t.Helper()
	h, err := RevisionHash(dict(spec))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// A hash is the same from encoding/json's numbers, from Kubernetes' decoder, which gives int64 and float64, and from the text.
//
// Rule: docs/CONTROLLER.md#the-revisions-hash
func TestTheHashDoesNotDependOnTheDecoder(t *testing.T) {
	var plain map[string]any
	in := `{"image": "x", "settings": {"a": 1.0, "b": 0.5, "c": 1e21, "d": [1, -0.0, 1e-7]}}`
	if err := json.Unmarshal([]byte(in), &plain); err != nil {
		t.Fatal(err)
	}
	kubernetes := map[string]any{"image": "x", "settings": map[string]any{"a": int64(1), "b": 0.5, "c": 1e21, "d": []any{int64(1), 0.0, 1e-7}}}
	if a, b, c := hash(t, decode(t, in)), hash(t, plain), hash(t, kubernetes); a != b || a != c {
		t.Error(a, b, c)
	}
}

// To make the hash of a spec changes nothing in the spec.
func TestTheHashLeavesTheSpecAsItWas(t *testing.T) {
	spec := dict(decode(t, `{"image": "x", "resources": {}}`))
	hash(t, spec)
	if got := encode(t, spec); got != `{"image":"x","resources":{}}` {
		t.Error(got)
	}
}

// A value has one text only, with its keys in order and its numbers in a fixed form. The hash is made from it. A value that has no such
// text is refused.
//
// Rule: docs/CONTROLLER.md#the-revisions-hash
func TestCanonical(t *testing.T) {
	for in, want := range map[string]string{
		`{"b": 1.0, "a": [1.5, null, true]}`:                               `{"a":[1.5,null,true],"b":1}`,
		`"<b>& é\u0001\u007f\"\\/"`:                                        "\"<b>& é\\u0001\u007f\\\"\\\\/\"",
		`{"￿": 1, "𐀀": 2}`:                                                 "{\"￿\":1,\"\U00010000\":2}", // by code point: in UTF-16 the second is first
		`[-0.0, 1e22, 0.0001, 0.00001]`:                                    `[0,10000000000000000000000,0.0001,1e-05]`,
		`[9223372036854775807, 9223372036854775808, 12345678901234567890]`: `[9223372036854775807,9223372036854775808,12345678901234567168]`, // as the API server keeps them
	} {
		if got, err := canonical(nil, decode(t, in)); err != nil || string(got) != want {
			t.Errorf("%s: %s, %v", in, got, err)
		}
	}
	for _, v := range []any{json.Number("1e999"), int32(1), []string{"a"}} {
		if got, err := canonical(nil, v); err == nil {
			t.Errorf("%#v: %s, and not refused", v, got)
		}
	}
}

// Whatever the JSON is, its fixed form is JSON too, and the fixed form of that is the same.
//
// Rule: docs/CONTROLLER.md#the-revisions-hash
// Rule: docs/VULNERABILITIES.md#flaws-in-our-own-code
func FuzzCanonical(f *testing.F) {
	for _, s := range append(slices.Clone(numbers), `{"a": [1.0, "<é>"]}`, `" "`) {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		var v any
		d := json.NewDecoder(strings.NewReader(s))
		d.UseNumber()
		if d.Decode(&v) != nil {
			return
		}
		once, err := canonical(nil, v)
		if err != nil {
			return
		}
		// It's JSON, and the form of its own form.
		if twice, err := canonical(nil, decode(t, string(once))); err != nil || string(twice) != string(once) {
			t.Errorf("%s, then %s: %v", once, twice, err)
		}
	})
}

// The shared examples have the same revision hash in Go as in Python.
//
// Rule: docs/CONTROLLER.md#the-revisions-hash
func TestSharedHashes(t *testing.T) {
	file := filepath.Join("..", "..", "..", "tests", "fixtures", "cases", "hashes.json")
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	cases := list(decode(t, string(b)))
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		if got := hash(t, at(c, "spec")); got != text(at(c, "hash")) {
			t.Errorf("%s: %s", encode(t, c), got)
		}
	}
}

// A driver's settings are refused if a field is unknown, missing or wrong, and the message names it. An address in them must be a right
// one with https.
//
// Rule: docs/CONTROLLER.md#one-set-of-rules-in-two-languages
func TestConfig(t *testing.T) {
	ok := func(driver, config string) {
		t.Helper()
		if wrong := Config(catalogue.Drivers().Drivers[driver].Config, decode(t, config), "config"); wrong != nil {
			t.Errorf("%s: %s: %q", driver, config, wrong)
		}
	}
	refused := func(driver, config string, want ...string) {
		t.Helper()
		if wrong := Config(catalogue.Drivers().Drivers[driver].Config, decode(t, config), "config"); !slices.Equal(wrong, want) {
			t.Errorf("%s: %s: %q, not %q", driver, config, wrong, want)
		}
	}
	ok("openai-compatible", `{}`)
	ok("openai-compatible", `{"auth": "oauth", "tokenUrl": "https://id.example.net/token", "scope": "models"}`)
	refused("openai-compatible", `{"auth": "oauth"}`, "config: auth: oauth needs a tokenUrl, and only it has one")
	refused("openai-compatible", `{"scope": "models"}`, "config: scope and audience are for auth: oauth")
	refused("openai-compatible", `{"auth": "none of them"}`, "config.auth: needs one of api-key, oauth, none")
	refused("openai-compatible", `{"auth": 1}`, "config.auth: needs the type string", "config.auth: needs one of api-key, oauth, none")
	refused("openai-compatible", `{"key": "made-up-key"}`, "config.key: unknown field")
	for _, url := range []string{`https://id.example.net\n`, `https://id.example\u00a0.net`, `http://id.example.net`} {
		if len(Config(catalogue.Drivers().Drivers["openai-compatible"].Config, decode(t, `{"auth": "oauth", "tokenUrl": "`+url+`"}`), "config")) == 0 {
			t.Errorf("tokenUrl %s is allowed", url)
		}
	}
	refused("keycloak", `{"more": 1}`, "config.more: unknown field") // it has no settings at all
	refused("s3", `{"prefix": "no-slash"}`, "config.prefix: doesn't match ^[A-Za-z0-9][A-Za-z0-9._/-]*/$")
	refused("s3", `[]`, "config: needs the type object")
	refused("s3", `null`, "config: needs the type object")
}

// Each limit that a driver can write for its settings is applied. That includes those that no driver combines yet, so a new driver can
// rely on them.
func TestConfigKeywords(t *testing.T) {
	var s catalogue.Schema
	if err := json.Unmarshal([]byte(`{"type": "object", "required": ["name"], "maxProperties": 4, "properties": {
		"name": {"type": "string", "minLength": 2, "maxLength": 3},
		"size": {"type": "integer", "minimum": 64, "maximum": 128},
		"share": {"type": "number", "x-kubernetes-validations": [{"rule": "self <= 1.0", "message": "at most 1"}]},
		"on": {"type": "boolean"},
		"of": {"type": "object", "additionalProperties": {"type": "object", "properties": {"n": {"type": "integer", "default": 5}},
			"x-kubernetes-validations": [{"rule": "self.n > 4", "message": "n is over 4"}]}},
		"list": {"type": "array", "minItems": 1, "maxItems": 2, "items": {"type": "string"}}}}`), &s); err != nil {
		t.Fatal(err)
	}
	for config, want := range map[string]string{
		`{"name": "éé"}`: "",
		`{"name": "ab", "size": 64.0, "share": 1, "on": true}`: "",
		`{"name": "ab", "of": {"a": {}, "b": {"n": 6}}}`:       "",
		`{}`:                                                         "c: needs name",
		`{"name": "a"}`:                                              "c.name: needs at least 2 characters",
		`{"name": "abcd"}`:                                           "c.name: has more than 3 characters",
		`{"name": "ab", "size": 63}`:                                 "c.size: is less than 64",
		`{"name": "ab", "size": 129}`:                                "c.size: is more than 128",
		`{"name": "ab", "size": 64.5}`:                               "c.size: needs the type integer",
		`{"name": "ab", "size": true}`:                               "c.size: needs the type integer",
		`{"name": "ab", "share": 1.5}`:                               "c.share: at most 1",
		`{"name": "ab", "on": "true"}`:                               "c.on: needs the type boolean",
		`{"name": "ab", "of": {"a": {"n": 4}}}`:                      "c.of.a: n is over 4",
		`{"name": "ab", "of": {"a": {"m": 4}}}`:                      "c.of.a.m: unknown field",
		`{"name": "ab", "list": []}`:                                 "c.list: needs at least 1 items",
		`{"name": "ab", "list": ["a", "b", "c"]}`:                    "c.list: has more than 2 items",
		`{"name": "ab", "list": ["a", 1]}`:                           "c.list[1]: needs the type string",
		`{"name": "ab", "a": 1, "size": 64, "share": 0, "on": true}`: "c: has more than 4 fields; c.a: unknown field",
	} {
		if got := strings.Join(Config(&s, decode(t, config), "c"), "; "); got != want {
			t.Errorf("%s: %q, not %q", config, got, want)
		}
	}
}

// If a rule for a setting can't be run, the setting is refused. It's never taken as right.
func TestARuleThatCannotRunRefuses(t *testing.T) {
	var s catalogue.Schema
	if err := json.Unmarshal([]byte(`{"type": "object", "properties": {"a": {"type": "string"}}, "x-kubernetes-validations": [{"rule": "self.a == 'x'", "message": "a is x"}]}`), &s); err != nil {
		t.Fatal(err)
	}
	if got := Config(&s, map[string]any{}, "c"); len(got) != 1 || !strings.Contains(got[0], "couldn't be checked") {
		t.Error(got)
	}
}

// A value in a config may be a credential put there by mistake, and what's wrong goes into a status.
//
// Rule: SECURITY.md#what-counts
func TestConfigNeverRepeatsAValue(t *testing.T) {
	for _, config := range []string{`{"auth": "made-up-secret"}`, `{"auth": "oauth", "tokenUrl": "made-up-secret"}`, `{"scope": "made-up-secret"}`, `"made-up-secret"`} {
		wrong := Config(catalogue.Drivers().Drivers["openai-compatible"].Config, decode(t, config), "config")
		if len(wrong) == 0 || strings.Contains(strings.Join(wrong, " "), "made-up-secret") {
			t.Errorf("%s: %q", config, wrong)
		}
	}
}

// An Org's team may write the address of a public host with https, or of a Service of its own. Another Org's Service, a name inside the
// cluster and an IP address are refused. So is an address that can be read in two ways.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
// Rule: SECURITY.md#what-counts
func TestAddressError(t *testing.T) {
	for address, want := range map[string]string{
		"https://docs.example.net/a":                   "",
		"https://Docs.Example.net:8443":                "",
		"http://api.acme.svc":                          "",
		"http://api.acme.svc.cluster.local:8080/v1":    "",
		"https://pod.api.acme.svc.":                    "",
		"http://docs.example.net":                      "needs https: http is only for a Service in the Org's namespace",
		"ftp://docs.example.net":                       "needs https: http is only for a Service in the Org's namespace",
		"http://api.globex.svc":                        "is a Service outside the Org's namespace, acme",
		"https://acme.svc":                             "is a Service outside the Org's namespace, acme",
		"https://api.acme.svc.evil.globex.svc":         "is a Service outside the Org's namespace, acme",
		"https://kubernetes.default.svc.cluster.local": "is a Service outside the Org's namespace, acme",
		"https://api.acme.pod.cluster.local":           "is a name inside the cluster or its network",
		"https://metadata.google.internal":             "is a name inside the cluster or its network",
		"https://x.localhost":                          "is a name inside the cluster or its network",
		"https://localhost":                            "needs a full host name",
		"https://api":                                  "needs a full host name",
		"https://[::1]/":                               "needs a full host name",
		"https://[fd00::1]:443/":                       "needs a full host name",
		"https:///path":                                "needs a full host name",
		"docs.example.net":                             "needs a full host name",
		"https://é.example.net":                        "needs a full host name",
		"https://docs.example.Kom":                     "needs a full host name", // a kelvin sign, which is a k in small letters
		"https://docs.example.net..":                   "needs a full host name",
		"https://docs%2eexample.net":                   "needs a full host name",
		"https://10.0.0.1":                             "is an IP address: use a name",
		"https://169.254.169.254/latest":               "is an IP address: use a name",
		"https://127.1":                                "is an IP address: use a name",
		"https://0x7f.1":                               "is an IP address: use a name",
		"https://1.0x7f000001":                         "is an IP address: use a name",
		"https://docs.example.net@api.globex.svc":      "has a user name or a backslash in it",
		`https://docs.example.net\@api.globex.svc`:     "has a user name or a backslash in it",
		`https://api.globex.svc\.docs.example.net`:     "has a user name or a backslash in it",
		"https://docs.example.net:port":                notAnAddress,
		"https://docs.example.net:65536":               notAnAddress,
		"https://[::1":                                 notAnAddress,
		"https://docs.example.net/%zz":                 notAnAddress, // Go can't open it
		"https://docs.exam\tple.net":                   notAnAddress,
		" https://docs.example.net":                    notAnAddress,
	} {
		if got := AddressError(address, "acme"); got != want {
			t.Errorf("%q: %q, not %q", address, got, want)
		}
	}
}

// Whatever the text is, an address that's allowed is one of two kinds. It's a Service of the Org's own, or it has https and leads
// outside the cluster.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
// Rule: docs/VULNERABILITIES.md#flaws-in-our-own-code
func FuzzAddressError(f *testing.F) {
	for _, s := range []string{"https://docs.example.net/a?b#c", "http://api.acme.svc:80", "https://a@b.c", `https://a\b.c`, "https://[::1]:1", "https://127.1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, address string) {
		if AddressError(address, "acme") != "" {
			return
		}
		u, ok := split(address)
		host := strings.TrimSuffix(strings.TrimSuffix(u.host, "."), ".cluster.local")
		switch own := strings.HasSuffix(host, ".acme.svc"); {
		case !ok || strings.Contains(address, "@") && strings.Contains(u.netloc, "@"):
			t.Errorf("%q is allowed", address)
		case !own && (u.scheme != "https" || strings.HasSuffix(host, ".svc") || strings.HasSuffix(u.host, ".local")):
			t.Errorf("%q is allowed", address)
		}
	})
}

// An agent's rights are its own and those of its sets. A set never gives an operation that can't be undone. An agent that the policy
// doesn't name has none.
//
// Rule: docs/CONTROLLER.md#accesspolicy
func TestRightsOf(t *testing.T) {
	policy := dict(decode(t, `{
		"sets": {"common": {"tools": ["a.read", "a.delete", "b.read"], "models": ["small"], "egress": ["web"]}},
		"agents": {
			"one": {"sets": ["common", "absent"], "tools": ["b.read"], "budget": {"costPerMonth": 5}},
			"two": {"sets": ["common"], "tools": ["a.delete"]},
			"none": {}}}`))
	effectOf := func(op string) string {
		if op == "a.delete" {
			return "irreversible"
		}
		return "read"
	}
	for agent, want := range map[string]string{
		"one":     `[["b.read","a.read"],["small"],["web"]]`,
		"two":     `[["a.delete","a.read","b.read"],["small"],["web"]]`, // what's irreversible, only where it's listed
		"none":    `[null,null,null]`,
		"unnamed": `[null,null,null]`,
	} {
		r := RightsOf(policy, agent, effectOf)
		if got := encode(t, []any{r.Tools, r.Models, r.Egress}); got != want {
			t.Errorf("%s: %s, not %s", agent, got, want)
		}
	}
	if r := RightsOf(policy, "one", effectOf); at(r.Grant, "budget", "costPerMonth") == nil {
		t.Error("the budget is gone")
	}
	if r := RightsOf(nil, "one", effectOf); r.Tools != nil || r.Grant != nil {
		t.Error("rights without a policy")
	}
}

// Each operation has an effect, and acts as the user or as the agent. That's also so for what a Knowledge or a Memory offers. Without a
// word in the Tool, it acts as the user. Two Orgs' Tools of one name stay apart.
//
// Rule: docs/CONTROLLER.md#tool
func TestOperations(t *testing.T) {
	docs := []Resource{
		dict(decode(t, `{"kind": "Tool", "metadata": {"namespace": "acme", "name": "crm"}, "spec": {"operations": {"find": {"effect": "read"}}}}`)),
		dict(decode(t, `{"kind": "Tool", "metadata": {"namespace": "globex", "name": "crm"}, "spec": {"actsAs": "agent", "operations": {"drop": {"effect": "irreversible"}}}}`)),
		dict(decode(t, `{"kind": "Knowledge", "metadata": {"namespace": "acme", "name": "docs"}, "spec": {}}`)),
		dict(decode(t, `{"kind": "Memory", "metadata": {"namespace": "acme", "name": "users"}, "spec": {}}`)),
		dict(decode(t, `{"kind": "Model", "metadata": {"name": "small"}, "spec": {"operations": {"x": {}}}}`)),
	}
	got := Operations(docs)
	want := map[OperationID]Operation{
		{"acme", "crm.find"}:              {"user", "read"}, // as the user, unless it says otherwise
		{"globex", "crm.drop"}:            {"agent", "irreversible"},
		{"acme", "knowledge-docs.search"}: {"agent", "read"},
		{"acme", "memory-users.recall"}:   {"user", "read"},
		{"acme", "memory-users.remember"}: {"user", "reversible"},
		{"acme", "memory-users.forget"}:   {"user", "irreversible"},
	}
	if len(got) != len(want) {
		t.Errorf("%v", got)
	}
	for id, o := range want {
		if got[id] != o {
			t.Errorf("%v: %v, not %v", id, got[id], o)
		}
	}
}

// An internal profile may name only Services of the Org's own namespace. Each other one is named in the message.
//
// Rule: docs/CONTROLLER.md#egressprofile
func TestOutside(t *testing.T) {
	profile := dict(decode(t, `{"spec": {"internal": true, "rules": [{"http": {"hosts": ["api.acme.svc", "api.globex.svc"]}}, {"https": {"hosts": ["*.globex.svc"]}}]}}`))
	want := []string{"http://api.globex.svc is a Service outside the Org's namespace, acme", "https://*.globex.svc is a Service outside the Org's namespace, acme"}
	if got := Outside(profile, "acme"); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if got := Outside(dict(decode(t, `{"spec": {"rules": [{"http": {"hosts": ["api.globex.svc"]}}]}}`)), "acme"); got != nil {
		t.Errorf("%q", got) // not internal: the schema refuses it
	}
}
