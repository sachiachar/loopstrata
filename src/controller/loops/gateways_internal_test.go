package loops

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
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

// An Org's rules that don't fit in its record are refused, and only what they take away stays. If that doesn't fit either, the Org gets nothing at
// the gateway. In both cases the record can be written, and another Org gets its rules in full.
func TestAnOrgWhoseRulesDoNotFit(t *testing.T) {
	const url = "https://orders.example.net/"
	rules := func(org string, long int, ops ...string) drivers.Rules {
		r := drivers.Rules{Org: drivers.Org{Name: org}, Token: drivers.Token{Issuer: "https://auth.example.net/" + org}, Tools: []drivers.Tool{
			{Name: "orders", Backend: "openapi", URL: url + strings.Repeat("a", long), Operations: map[string]string{}}}}
		for _, op := range ops {
			r.Tools[0].Operations[op] = op
		}
		return normal(r)
	}
	for _, c := range []struct {
		name       string
		live, full drivers.Rules
		want       drivers.Rules
		refused    bool
	}{
		{"it fits", rules("big", 1, "a"), rules("big", 100<<10, "a", "b"), rules("big", 100<<10, "a", "b"), false},
		{"the new rules don't fit", rules("big", 1, "a"), rules("big", 600<<10, "a"), normal(drivers.Rules{Org: drivers.Org{Name: "big"}, Token: drivers.Token{Issuer: "https://auth.example.net/big"}}), true},
		{"what stays doesn't fit", rules("big", 600<<10, "a", "b"), rules("big", 600<<10, "a", "c"), drivers.Rules{Org: drivers.Org{Name: "big"}}, true},
		{"it's live, and to deploy it again doesn't fit", rules("big", 600<<10, "a"), rules("big", 600<<10, "a"), drivers.Rules{Org: drivers.Org{Name: "big"}}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			one := func(name string, live, full drivers.Rules) *member {
				return &member{org: &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: name}}, full: full, policy: json.RawMessage(`{}`), policyHash: "p",
					held: held{rec: &orgRecord{Policies: map[string]json.RawMessage{"p": json.RawMessage(`{}`)}, Newest: "p",
						Parts: map[string]*orgPart{"tools": {Live: &orgRules{Hash: "1-0", Policy: "p", Rules: live, Full: true}}}}}}
			}
			big, other := one("big", c.live, c.full), one("other", rules("other", 1, "a"), rules("other", 1, "a", "b"))
			r := &round{ctx: t.Context(), part: "tools", members: []*member{big, other}}
			for range 2 { // a second look judges the same
				if _, err := r.plan(); err != nil {
					t.Fatal(err)
				}
				if hashOf(big.chosen.Rules) != hashOf(c.want) {
					t.Errorf("it gets rules of %d Tools, and the token %+v", len(big.chosen.Rules.Tools), big.chosen.Rules.Token)
				}
				if f := big.part("tools").Refused; (f != nil) != c.refused || (f != nil && (f.Reason != "TooLarge" || f.Policy != "p")) {
					t.Errorf("refused is %+v", f)
				}
				if !other.chosen.Full || hashOf(other.chosen.Rules) != hashOf(other.full) {
					t.Errorf("the other Org gets %+v", other.chosen)
				}
			}
			big.part("tools").Deploying = big.chosen
			if b, err := json.Marshal(big.rec); err != nil || len(b) > mostLive+1<<10 {
				t.Errorf("its record has %d bytes, %v", len(b), err)
			}
		})
	}
}
