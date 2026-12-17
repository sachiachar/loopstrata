package checks

import (
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"unicode/utf8"

	"loopstrata.org/controller/catalogue"
)

// Config checks a driver's settings against the schema it publishes, and says what's wrong: nothing if they're right.
//
// It's check_config in checks.py, with as many problems for the same settings and other words for them. Each is a finding with the reason
// ConfigInvalid. The words never repeat a value: a credential that somebody put in a config by mistake would get into a status.
func Config(schema *catalogue.Schema, config any, where string) []string {
	c := &configCheck{}
	full := schema.WithDefaults(config)
	c.value(schema, full, where)
	if len(c.wrong) == 0 {
		c.rules(schema, full, where)
	}
	return c.wrong
}

type configCheck struct{ wrong []string }

func (c *configCheck) add(where, format string, args ...any) {
	c.wrong = append(c.wrong, where+": "+fmt.Sprintf(format, args...))
}

// value checks every keyword that says something about the value's type, as JSON Schema does: so a value can have several problems.
func (c *configCheck) value(s *catalogue.Schema, v any, where string) {
	whole, fraction, notNumber := number(v)
	ofType := map[string]bool{"string": is[string](v), "boolean": is[bool](v), "object": is[map[string]any](v), "array": is[[]any](v),
		"number": notNumber == nil, "integer": whole != nil}
	if s.Type != "" && !ofType[s.Type] {
		c.add(where, "needs the type %s", s.Type)
	}
	if t, ok := v.(string); s.Enum != nil && !(ok && slices.Contains(s.Enum, t)) {
		c.add(where, "needs one of %s", strings.Join(s.Enum, ", "))
	}
	if notNumber == nil {
		n := new(big.Float).SetFloat64(fraction)
		if whole != nil {
			n = new(big.Float).SetInt(whole)
		}
		if s.Minimum != nil && n.Cmp(big.NewFloat(*s.Minimum)) < 0 {
			c.add(where, "is less than %v", *s.Minimum)
		}
		if s.Maximum != nil && n.Cmp(big.NewFloat(*s.Maximum)) > 0 {
			c.add(where, "is more than %v", *s.Maximum)
		}
	}
	switch v := v.(type) {
	case string:
		c.size(utf8.RuneCountInString(v), s.MinLength, s.MaxLength, where, "characters")
		if s.Pattern != nil && !s.Pattern.MatchString(v) {
			c.add(where, "doesn't match %s", s.Pattern.Text)
		}
	case []any:
		c.size(len(v), s.MinItems, s.MaxItems, where, "items")
		if s.Items != nil {
			for i, x := range v {
				c.value(s.Items, x, fmt.Sprintf("%s[%d]", where, i))
			}
		}
	case map[string]any:
		c.size(len(v), s.MinProperties, s.MaxProperties, where, "fields")
		for _, n := range s.Required {
			if _, there := v[n]; !there {
				c.add(where, "needs %s", n)
			}
		}
		for _, n := range slices.Sorted(maps.Keys(v)) {
			if p := s.Properties[n]; p != nil {
				c.value(p, v[n], where+"."+n)
			} else if s.Properties != nil {
				c.add(where+"."+n, "unknown field")
			} else if s.AdditionalProperties != nil {
				c.value(s.AdditionalProperties, v[n], where+"."+n)
			}
		}
	}
}

func is[T any](v any) bool { _, ok := v.(T); return ok }

func (c *configCheck) size(n int, least, most *int, where, of string) {
	if least != nil && n < *least {
		c.add(where, "needs at least %d %s", *least, of)
	}
	if most != nil && n > *most {
		c.add(where, "has more than %d %s", *most, of)
	}
}

// rules runs the CEL rules, on settings that fit the schema.
func (c *configCheck) rules(s *catalogue.Schema, v any, where string) {
	for _, r := range s.Rules {
		if ok, err := r.Holds(forCEL(s, v)); err != nil {
			c.add(where, "the rule %q couldn't be checked", r.Rule)
		} else if !ok {
			c.add(where, "%s", r.Message)
		}
	}
	each(s, v, func(child *catalogue.Schema, x any, step string) any {
		c.rules(child, x, where+step)
		return nil
	})
}

// forCEL gives each number the type its schema says, as the API server does: 1.0 is an int where the schema has an integer.
func forCEL(s *catalogue.Schema, v any) any {
	if whole, fraction, err := number(v); err == nil {
		if whole != nil && s.Type != "number" && whole.IsInt64() {
			return whole.Int64()
		}
		if whole != nil {
			fraction, _ = new(big.Float).SetInt(whole).Float64()
		}
		return fraction
	}
	return each(s, v, func(child *catalogue.Schema, x any, _ string) any { return forCEL(child, x) })
}

// each runs f on what's in an object or a list, in order, and gives the same value made of its answers.
func each(s *catalogue.Schema, v any, f func(child *catalogue.Schema, x any, step string) any) any {
	none := &catalogue.Schema{}
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for _, n := range slices.Sorted(maps.Keys(v)) {
			child := s.Properties[n]
			if child == nil {
				child = s.AdditionalProperties
			}
			if child == nil {
				child = none
			}
			out[n] = f(child, v[n], "."+n)
		}
		return out
	case []any:
		child := s.Items
		if child == nil {
			child = none
		}
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = f(child, x, fmt.Sprintf("[%d]", i))
		}
		return out
	}
	return v
}
