package catalogue

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// What's wrong in the JSON must stop the program, not be passed over.
func TestASchemaThatIsNotUnderstoodIsRefused(t *testing.T) {
	for s, want := range map[string]string{
		`{"type": "string", "format": "uri"}`:                                                           "unknown field",
		`{"properties": {"a": {"oneOf": []}}}`:                                                          "unknown field",
		`{"additionalProperties": true}`:                                                                "cannot unmarshal",
		`{"pattern": "a(?=b)"}`:                                                                         "error parsing regexp",
		`{"pattern": "^\\s+$"}`:                                                                         "isn't supported",
		`{"x-kubernetes-validations": [{"rule": "self.a ==", "message": "m"}]}`:                         "Syntax error",
		`{"x-kubernetes-validations": [{"rule": "other.a", "message": "m"}]}`:                           "undeclared reference",
		`{"x-kubernetes-validations": [{"rule": "self == oldSelf", "message": "m"}]}`:                   "oldSelf isn't supported",
		`{"x-kubernetes-validations": [{"rule": "true"}]}`:                                              "needs a rule and a message",
		`{"x-kubernetes-validations": [{"rule": "true", "message": "m", "messageExpression": "self"}]}`: "unknown field",
	} {
		if err := strict([]byte(s), new(Schema)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, not %q", s, err, want)
		}
	}
	if err := strict([]byte(`{"drivers": {"x": {"new_field": 1}}}`), new(Catalogue)); err == nil {
		t.Error("a driver's field that nothing here reads is passed over")
	}
}

// Each driver in the catalogue has its parts, its settings and only known features. A feature that needs a setting counts only with that
// setting.
//
// Rule: docs/DRIVERS.md#features
func TestEachDriverHasWhatTheChecksRead(t *testing.T) {
	c := Drivers()
	if len(c.Drivers) == 0 || len(c.Features) == 0 {
		t.Fatal("empty")
	}
	for name, d := range c.Drivers {
		if len(d.Parts) == 0 || d.Config == nil || d.Config.Properties == nil {
			t.Errorf("%s has no parts, or no settings", name)
		}
		for _, f := range d.Features {
			if _, ok := c.Features[f]; !ok {
				t.Errorf("%s: no feature %s", name, f)
			}
		}
		for f, setting := range d.FeatureSettings {
			if !slices.Contains(d.Features, f) || d.Config.Properties[setting] == nil {
				t.Errorf("%s: %s needs the setting %s, and it doesn't have both", name, f, setting)
			}
			if can, missing := d.Enforces(f, nil); can || missing != setting {
				t.Errorf("%s without a config: %s is %v, %q", name, f, can, missing)
			}
			if can, missing := d.Enforces(f, map[string]any{setting: map[string]any{}}); !can || missing != "" {
				t.Errorf("%s with %s: %s is %v, %q", name, setting, f, can, missing)
			}
		}
	}
}

// A feature can be taken from a driver for a test, and the catalogue itself stays as it is. A feature or a driver that isn't there is
// refused.
func TestWithout(t *testing.T) {
	less, err := Drivers().Without("substrate", "suspend")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(less.Drivers["substrate"].Features, "suspend") || !slices.Contains(less.Drivers["substrate"].Features, "direct") {
		t.Error(less.Drivers["substrate"].Features)
	}
	if !slices.Contains(Drivers().Drivers["substrate"].Features, "suspend") {
		t.Error("the catalogue itself changed")
	}
	for _, wrong := range [][2]string{{"substrate", "budgets"}, {"nothing", "suspend"}} {
		if _, err := Drivers().Without(wrong[0], wrong[1]); err == nil {
			t.Errorf("%v isn't refused", wrong)
		}
	}
}

// The catalogue says which keys a provider's Secret must have, for its driver and its way to sign in. An unknown driver or way is
// refused.
//
// Rule: docs/DRIVERS.md#what-each-secret-holds
func TestKeysOf(t *testing.T) {
	provider := func(driver, auth string) map[string]any {
		p := map[string]any{"driver": driver}
		if auth != "" {
			p["config"] = map[string]any{"auth": auth}
		}
		return p
	}
	for _, c := range []struct {
		driver, auth, as string
		keys             [][]string
	}{
		{"anthropic", "", "api-key", [][]string{{"api-key"}}},
		{"openai-compatible", "", "api-key", [][]string{{"api-key"}}},
		{"openai-compatible", "oauth", "oauth", [][]string{{"client-id", "client-secret"}, {"client-id", "username", "password"}}},
		{"openai-compatible", "none", "none", [][]string{}},
		{"substrate", "", "", [][]string{}},
	} {
		keys, err := Drivers().KeysOf(provider(c.driver, c.auth))
		if as := Drivers().AuthOf(provider(c.driver, c.auth)); err != nil || as != c.as || !reflect.DeepEqual(keys, c.keys) {
			t.Errorf("%s, %s: %s, %v, %v", c.driver, c.auth, as, keys, err)
		}
	}
	for _, p := range []map[string]any{provider("nothing", ""), provider("openai-compatible", "other"), nil} {
		if keys, err := Drivers().KeysOf(p); err == nil {
			t.Errorf("%v: %v, and not refused", p, keys)
		}
	}
}

// Defaults are filled in as the API server does it: at each level, and only where nothing is written. The value that was given isn't
// changed.
//
// Rule: docs/CONTROLLER.md#one-set-of-rules-in-two-languages
func TestWithDefaults(t *testing.T) {
	var s Schema
	if err := json.Unmarshal([]byte(`{"type": "object", "properties": {
		"a": {"type": "object", "default": {}, "properties": {"b": {"default": "x"}}},
		"c": {"type": "object", "properties": {"d": {"default": 1}}},
		"e": {"type": "array", "items": {"type": "object", "properties": {"f": {"default": true}}}},
		"g": {"type": "object", "additionalProperties": {"type": "object", "properties": {"h": {"default": 2}}}}}}`), &s); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		`{}`:                         `{"a":{"b":"x"}}`,
		`{"a": {"b": "y"}, "c": {}}`: `{"a":{"b":"y"},"c":{"d":1}}`,
		`{"a": null}`:                `{"a":null}`,
		`{"a": 3, "e": [{}, {"f": false}, 1], "z": {"b": [[]]}}`: `{"a":3,"e":[{"f":true},{"f":false},1],"z":{"b":[[]]}}`,
		`{"a": {}, "g": {"one": {}}}`:                            `{"a":{"b":"x"},"g":{"one":{"h":2}}}`,
		`[]`:                                                     `[]`,
	} {
		var v any
		if err := json.Unmarshal([]byte(in), &v); err != nil {
			t.Fatal(err)
		}
		before, _ := json.Marshal(v)
		if got, _ := json.Marshal(s.WithDefaults(v)); string(got) != want {
			t.Errorf("%s: %s, not %s", in, got, want)
		}
		if after, _ := json.Marshal(v); string(after) != string(before) {
			t.Errorf("%s was changed to %s", before, after)
		}
	}
}
