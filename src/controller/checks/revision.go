package checks

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"

	"loopstrata.org/controller/catalogue"
)

// RevisionHash is what makes an Agent's revision, from its spec: image, settings, resources and port.
//
// It's revision_hash in checks.py, in form 1: docs/CONTROLLER.md#the-revisions-hash. The hash is in the status of Agents that run, so if it
// came out otherwise for the same Agent, each of them would be released again. A change here is a new form, with its own number.
func RevisionHash(spec map[string]any) (string, error) {
	schema := catalogue.TheModel().Revision
	full := dict(schema.WithDefaults(spec))
	madeOf := map[string]any{}
	for field := range schema.Properties {
		madeOf[field] = full[field] // null if it isn't there
	}
	text, err := canonical(nil, madeOf)
	if err != nil {
		return "", fmt.Errorf("the revision's hash: %w", err)
	}
	sum := sha256.Sum256(text)
	return "1-" + hex.EncodeToString(sum[:])[:16], nil
}

// canonical writes a value as Python's json.dumps does with sorted keys, no spaces and ensure_ascii off, after one_form. encoding/json
// can't: it always escapes U+2028 and U+2029, and writes large and small numbers in its own way.
func canonical(out []byte, v any) ([]byte, error) {
	var err error
	switch v := v.(type) {
	case nil:
		return append(out, "null"...), nil
	case bool:
		return strconv.AppendBool(out, v), nil
	case string:
		return quoted(out, v), nil
	case []any:
		out = append(out, '[')
		for i, x := range v {
			if i > 0 {
				out = append(out, ',')
			}
			if out, err = canonical(out, x); err != nil {
				return nil, err
			}
		}
		return append(out, ']'), nil
	case map[string]any:
		out = append(out, '{')
		// Bytes of UTF-8 sort as Python's code points do.
		for i, k := range slices.Sorted(maps.Keys(v)) {
			if i > 0 {
				out = append(out, ',')
			}
			if out, err = canonical(append(quoted(out, k), ':'), v[k]); err != nil {
				return nil, err
			}
		}
		return append(out, '}'), nil
	}
	whole, fraction, err := number(v)
	if err != nil {
		return nil, err
	}
	if whole != nil {
		return whole.Append(out, 10), nil
	}
	// Python's repr: an exponent below 0.0001. One for large numbers never comes up, since those have no fraction.
	format := byte('f')
	if math.Abs(fraction) < 1e-4 {
		format = 'e'
	}
	return strconv.AppendFloat(out, fraction, format, -1, 64), nil
}

func quoted(out []byte, s string) []byte {
	out = append(out, '"')
	for i := range len(s) {
		switch c := s[i]; {
		case c == '"' || c == '\\':
			out = append(out, '\\', c)
		case c == '\n':
			out = append(out, `\n`...)
		case c == '\r':
			out = append(out, `\r`...)
		case c == '\t':
			out = append(out, `\t`...)
		case c == '\b':
			out = append(out, `\b`...)
		case c == '\f':
			out = append(out, `\f`...)
		case c < 0x20:
			out = fmt.Appendf(out, `\u%04x`, c)
		default:
			out = append(out, c)
		}
	}
	return append(out, '"')
}
