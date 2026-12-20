package loops

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
)

// An Org's record keeps the text of two policies at most: those that a part deploys, and the newest that went live. Each other policy keeps
// only its hash. A policy that no part names goes.
func TestARecordKeepsTwoPoliciesAtMost(t *testing.T) {
	text := func(s string) json.RawMessage { return json.RawMessage(`{"spec":"` + s + `"}`) }
	all := func() map[string]json.RawMessage {
		return map[string]json.RawMessage{"p0": text("0"), "p1": text("1"), "p2": text("2"), "p3": text("3")}
	}
	for _, c := range []struct {
		name   string
		newest string
		parts  map[string]*orgPart
		want   []string
		newer  string
	}{
		{"one", "p1", map[string]*orgPart{"models": {Live: &orgRules{Policy: "p1"}}, "tools": {Live: &orgRules{Policy: "p1"}}}, []string{"p1"}, "p1"},
		{"two", "p1", map[string]*orgPart{"models": {Live: &orgRules{Policy: "p1"}}, "tools": {Live: &orgRules{Policy: "p1"}, Deploying: &orgRules{Policy: "p2"}}},
			[]string{"p1", "p2"}, "p1"},
		{"three", "p2", map[string]*orgPart{"models": {Live: &orgRules{Policy: "p1"}}, "tools": {Live: &orgRules{Policy: "p2"}, Deploying: &orgRules{Policy: "p3"}}},
			[]string{"p2", "p3"}, "p2"},
		{"three, and a deploy of the live one", "p2", map[string]*orgPart{"models": {Live: &orgRules{Policy: "p1"}, Deploying: &orgRules{Policy: "p1"}},
			"tools": {Live: &orgRules{Policy: "p2"}, Deploying: &orgRules{Policy: "p3"}}}, []string{"p2", "p3"}, "p2"},
		{"the newest isn't named", "p0", map[string]*orgPart{"models": {Live: &orgRules{Policy: "p1"}}, "tools": {Deploying: &orgRules{Policy: "p2"}}},
			[]string{"p1", "p2"}, ""},
		{"none", "p0", map[string]*orgPart{"tools": {Live: &orgRules{}}}, nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := &held{rec: &orgRecord{Newest: c.newest, Policies: all(), Parts: c.parts}}
			h.tidy()
			if got := slices.Sorted(maps.Keys(h.rec.Policies)); !slices.Equal(got, c.want) {
				t.Errorf("it keeps %v, and not %v", got, c.want)
			}
			if h.rec.Newest != c.newer {
				t.Errorf("the newest is %q, and not %q", h.rec.Newest, c.newer)
			}
		})
	}
}
