package checks

import (
	"encoding/json"
	"fmt"
	"iter"
	"maps"
	"math"
	"math/big"
	"slices"
)

// Helpers to read decoded JSON. A value that's missing or has another type is empty: the API server has checked the schema.

func at(v any, path ...string) any {
	for _, p := range path {
		v = dict(v)[p]
	}
	return v
}

func dict(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

func list(v any) []any {
	l, _ := v.([]any)
	return l
}

func has(m map[string]any, field string) bool { _, there := m[field]; return there }

// inOrder goes through an object in the order of its names, so that the same resources always give the same findings in the same order.
func inOrder[V any](m map[string]V) iter.Seq2[string, V] {
	return func(yield func(string, V) bool) {
		for _, n := range slices.Sorted(maps.Keys(m)) {
			if !yield(n, m[n]) {
				return
			}
		}
	}
}

// without is the names that aren't in others.
func without(names, others []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(others, n) })
}

// integer is a whole number, and the largest int for one that's larger. otherwise, if it's none.
// Whole is a whole number from JSON, or 0 if there's none.
func Whole(v any) int { return integer(v, 0) }

func integer(v any, otherwise int) int {
	whole, _, err := number(v)
	switch {
	case err != nil || whole == nil:
		return otherwise
	case !whole.IsInt64():
		return math.MaxInt
	}
	return int(whole.Int64())
}

func texts(v any) []string {
	var out []string
	for _, x := range list(v) {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// number is a decoded JSON number, exactly one of the two: a whole number, or a fraction. The three types are what encoding/json and
// Kubernetes' decoder give. As in one_form in checks.py, 1.0 is whole, and an integer of more than 64 bits is the nearest float64.
func number(v any) (whole *big.Int, fraction float64, err error) {
	switch v := v.(type) {
	case int64:
		return big.NewInt(v), 0, nil
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return big.NewInt(n), 0, nil
		}
		if fraction, err = v.Float64(); err != nil {
			return nil, 0, fmt.Errorf("%s is not a number that JSON's readers agree on", v)
		}
	case float64:
		fraction = v
	default:
		return nil, 0, fmt.Errorf("%T is not a number", v)
	}
	if math.IsInf(fraction, 0) || math.IsNaN(fraction) {
		return nil, 0, fmt.Errorf("%v is not a number in JSON", fraction)
	}
	if fraction != math.Trunc(fraction) {
		return nil, fraction, nil
	}
	whole, _ = big.NewFloat(fraction).Int(nil)
	return whole, 0, nil
}
