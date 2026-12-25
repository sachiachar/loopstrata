package loops

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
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

// While an Org's change is left out, only what it takes away is deployed. A call that goes elsewhere now is taken away too, and the others keep the
// document that's live.
func TestWhatStaysOfAToolWithADocument(t *testing.T) {
	get, refund, other := drivers.Call{Method: "GET", Path: "/orders"}, drivers.Call{Method: "POST", Path: "/refunds"}, drivers.Call{Method: "DELETE", Path: "/orders"}
	const server = "https://api.example.net/v1"
	rules := func(api *drivers.API) drivers.Rules {
		return normal(drivers.Rules{Org: drivers.Org{Name: "acme"}, Token: drivers.Token{Issuer: "https://auth.example.net"},
			Agents: []drivers.Rights{{Name: "helper", Operations: []string{"orders.get", "orders.refund"}}, {Name: "none"}},
			Tools:  []drivers.Tool{{Name: "orders", Backend: "openapi", Operations: map[string]string{"get": "get", "refund": "refund"}, API: api}}})
	}
	was := &drivers.API{Hash: "old", Server: server, Calls: map[string]drivers.Call{"get": get, "refund": refund}}
	for _, c := range []struct {
		name string
		live *drivers.API
		now  *drivers.API
		want []string
	}{
		{"another description", was, &drivers.API{Hash: "new", Server: server, Calls: was.Calls}, []string{"get", "refund"}},
		{"another method", was, &drivers.API{Hash: "new", Server: server, Calls: map[string]drivers.Call{"get": other, "refund": refund}}, []string{"refund"}},
		{"a call that's gone", was, &drivers.API{Hash: "new", Server: server, Calls: map[string]drivers.Call{"get": get}}, []string{"get"}},
		{"another server", was, &drivers.API{Hash: "new", Server: server + "/admin", Calls: was.Calls}, nil},
		{"live without a document", nil, was, nil},
		{"no document any more", was, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := removals(&orgRules{Rules: rules(c.live)}, rules(c.now)).Tools[0]
			if ops := slices.Sorted(maps.Keys(got.Operations)); !slices.Equal(ops, c.want) {
				t.Errorf("it keeps %v, and not %v", ops, c.want)
			}
			// What goes elsewhere now is taken away at once. A new description of the same calls waits for the batch.
			if at, all := takes(&orgRules{Rules: rules(c.live)}, rules(c.now)), len(c.want) == 2; at == all {
				t.Errorf("it's deployed at once: %v", at)
			}
			if c.live == nil {
				return
			}
			if got.API.Hash != "old" || !slices.Equal(slices.Sorted(maps.Keys(got.API.Calls)), c.want) {
				t.Errorf("its document is %+v", got.API)
			}
			if len(was.Calls) != 2 {
				t.Error("it changed the live rules")
			}
		})
	}

	in := rules(was)
	out := without(in, []string{"orders"})
	if len(out.Tools) > 0 || len(out.Agents) != 2 || len(out.Agents[0].Operations) > 0 {
		t.Errorf("without its Tool, the Org has %+v", out)
	}
	if len(in.Tools) != 1 || len(in.Agents[0].Operations) != 2 {
		t.Error("it changed what it was given")
	}
}

// If a copy is gone, or isn't what its hash says, the gateway doesn't get that Tool. The Org's other Tools, and the other Orgs, get theirs.
func TestADocumentThatIsLost(t *testing.T) {
	const text = `{"openapi":"3.1.0"}`
	sum := sha256.Sum256([]byte(text))
	hash := hex.EncodeToString(sum[:])
	copyOf := func(tool, mark, data string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: copyName(types.UID(tool), hash), Namespace: "ours",
			Labels: map[string]string{engine.OwnerLabel: mark}}, Data: map[string]string{documentKey: data}}
	}
	k := &engine.Kit{Namespace: "ours", Live: fake.NewClientBuilder().WithObjects(copyOf("good", "good", text), copyOf("next", "next", text),
		copyOf("changed", "changed", text+" "), copyOf("marked", "good", text)).Build()}
	tool := func(name string) drivers.Tool {
		return drivers.Tool{Name: name, UID: types.UID(name), Backend: "openapi", Operations: map[string]string{"get": "get"}, API: &drivers.API{Hash: hash}}
	}
	org := func(name string, tools ...string) *member {
		r := drivers.Rules{Org: drivers.Org{Name: name}, Token: drivers.Token{Issuer: "https://auth.example.net"}, Agents: []drivers.Rights{{Name: "helper"}}}
		for _, tl := range tools {
			r.Tools = append(r.Tools, tool(tl))
			r.Agents[0].Operations = append(r.Agents[0].Operations, tl+".get")
		}
		return &member{chosen: &orgRules{Rules: normal(r), Full: true}}
	}
	for _, lost := range []string{"gone", "changed", "marked"} {
		t.Run(lost, func(t *testing.T) {
			one, other := org("one", "good", lost), org("other", "next")
			before := one.chosen
			r := &round{ctx: t.Context(), k: k, members: []*member{one, other}}
			documents, err := r.withDocuments()
			if err != nil {
				t.Fatal(err)
			}
			if len(documents) != 1 || string(documents[hash]) != text {
				t.Errorf("the driver gets the documents %q", documents)
			}
			got := one.chosen
			if len(got.Rules.Tools) != 1 || got.Rules.Tools[0].Name != "good" || !slices.Equal(got.Rules.Agents[0].Operations, []string{"good.get"}) || got.Full {
				t.Errorf("the Org gets %+v", got)
			}
			if len(before.Rules.Tools) != 2 || !before.Full {
				t.Error("it changed the rules that it was given")
			}
			if len(other.chosen.Rules.Tools) != 1 || !other.chosen.Full {
				t.Errorf("the other Org gets %+v", other.chosen)
			}
		})
	}
}
