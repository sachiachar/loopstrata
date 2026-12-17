package catalogue

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"cel.dev/cel-go/cel"
)

// Schema is the part of JSON Schema that the catalogue uses. A keyword that isn't here stops the program from starting:
// to ignore one would accept what the driver refuses.
type Schema struct {
	Type                 string             `json:"type"`
	Properties           map[string]*Schema `json:"properties"` // empty isn't absent: it refuses every field
	AdditionalProperties *Schema            `json:"additionalProperties"`
	Items                *Schema            `json:"items"`
	Required             []string           `json:"required"`
	Default              any                `json:"default"`
	Enum                 []string           `json:"enum"`
	Pattern              *Pattern           `json:"pattern"`
	MinLength            *int               `json:"minLength"`
	MaxLength            *int               `json:"maxLength"`
	MinItems             *int               `json:"minItems"`
	MaxItems             *int               `json:"maxItems"`
	MinProperties        *int               `json:"minProperties"`
	MaxProperties        *int               `json:"maxProperties"`
	Minimum              *float64           `json:"minimum"`
	Maximum              *float64           `json:"maximum"`
	Rules                []Rule             `json:"x-kubernetes-validations"`
	ListType             string             `json:"x-kubernetes-list-type"` // not checked: check_config in checks.py doesn't either
}

// Pattern is a regular expression, ready to use.
type Pattern struct {
	*regexp.Regexp
	Text string // as the driver wrote it
}

// In Python \s is also the spaces outside ASCII, and \v. The patterns use it only in a list of what they refuse.
const spaces = `\s\v\x{1c}-\x{1f}\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`

func (p *Pattern) UnmarshalJSON(b []byte) (err error) {
	if err = json.Unmarshal(b, &p.Text); err != nil {
		return err
	}
	if strings.Contains(strings.ReplaceAll(p.Text, `[^\s`, ""), `\s`) {
		return fmt.Errorf(`pattern %s: \s outside [^\s...] isn't supported`, p.Text)
	}
	p.Regexp, err = regexp.Compile(strings.ReplaceAll(p.Text, `\s`, spaces))
	return err
}

// Rule is a CEL rule, ready to run.
type Rule struct {
	Rule, Message string
	program       cel.Program
}

func (r *Rule) UnmarshalJSON(b []byte) error {
	var text struct {
		Rule    string `json:"rule"`
		Message string `json:"message"`
	}
	if err := strict(b, &text); err != nil {
		return err
	}
	if text.Rule == "" || text.Message == "" {
		return errors.New("a rule needs a rule and a message")
	}
	r.Rule, r.Message = text.Rule, text.Message
	if strings.Contains(r.Rule, "oldSelf") {
		return fmt.Errorf("rule %s: oldSelf isn't supported, since a driver's settings are checked without those before", r.Rule)
	}
	env, err := cel.NewEnv(cel.Variable("self", cel.DynType), cel.CrossTypeNumericComparisons(true))
	if err != nil {
		return err
	}
	ast, issues := env.Compile(r.Rule)
	if issues.Err() != nil {
		return fmt.Errorf("rule %s: %w", r.Rule, issues.Err())
	}
	r.program, err = env.Program(ast)
	return err
}

// Holds runs the rule. An error is not a yes: the caller refuses.
func (r *Rule) Holds(self any) (bool, error) {
	out, _, err := r.program.Eval(map[string]any{"self": self})
	if err != nil {
		return false, err
	}
	held, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("rule %s doesn't give true or false", r.Rule)
	}
	return held, nil
}

// WithDefaults is a copy of a decoded JSON value, with the schema's defaults where a field is missing. As apply_defaults in checks.py:
// a field that's null isn't missing.
func (s *Schema) WithDefaults(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			out[k] = s.child(k).WithDefaults(x)
		}
		if s.Type == "object" {
			for k, c := range s.Properties {
				if _, there := v[k]; !there && c.Default != nil {
					out[k] = c.WithDefaults(c.Default)
				}
			}
		}
		return out
	case []any:
		items := &Schema{}
		if s.Type == "array" && s.Items != nil {
			items = s.Items
		}
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = items.WithDefaults(x)
		}
		return out
	}
	return v
}

// child is the schema of an object's field; an empty one if it has none.
func (s *Schema) child(name string) *Schema {
	c := s.AdditionalProperties
	if s.Properties != nil {
		c = s.Properties[name]
	}
	if c == nil || s.Type != "object" {
		return &Schema{}
	}
	return c
}
