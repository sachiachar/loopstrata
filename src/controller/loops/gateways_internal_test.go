package loops

import (
	"context"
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
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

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
//
// Rule: docs/CONTROLLER.md#what-an-org-gets-at-a-gateway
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
			r := &round{ctx: t.Context(), g: &gateways{documents: map[string]map[types.UID][]byte{}}, part: "tools", members: []*member{big, other}}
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

// An operation that's taken away takes its description with it. Other words for one that stays take nothing away, so they wait for the batch.
func TestWhatStaysOfAToolsDescriptions(t *testing.T) {
	rules := func(description string, words map[string]string, ops ...string) drivers.Rules {
		tool := drivers.Tool{Name: "orders", Backend: "mcp", Description: description, Descriptions: words, Operations: map[string]string{}}
		for _, op := range ops {
			tool.Operations[op] = op
		}
		return normal(drivers.Rules{Org: drivers.Org{Name: "acme"}, Token: drivers.Token{Issuer: "https://auth.example.net"}, Tools: []drivers.Tool{tool}})
	}
	live := &orgRules{Rules: rules("Orders.", map[string]string{"get": "Reads.", "refund": "Pays."}, "get", "refund")}
	less := rules("Orders.", map[string]string{"get": "Reads."}, "get")
	if got := removals(live, less); hashOf(got) != hashOf(less) || adds(live, &orgRules{Rules: less, Full: true}) || !takes(live, less) {
		t.Errorf("without refund, it keeps %+v", got.Tools)
	}
	other := rules("Orders and refunds.", map[string]string{"get": "Finds."}, "get", "refund")
	if got := removals(live, other); hashOf(got) != hashOf(live.Rules) || !adds(live, &orgRules{Rules: other, Full: true}) || takes(live, other) {
		t.Errorf("with other words, it keeps %+v", got.Tools)
	}
	if len(live.Rules.Tools[0].Descriptions) != 2 {
		t.Error("it changed the live rules")
	}
}

// A lower limit takes away, so it goes in at once. A higher one, or none, gives something, so the live one stays until the change goes in.
//
// Rule: docs/CONTROLLER.md#a-right-thats-taken-away-at-a-gateway
func TestALowerLimitTakesAway(t *testing.T) {
	rules := func(org, requests, user, agent int) drivers.Rules {
		return normal(drivers.Rules{Org: drivers.Org{Name: "acme"}, Token: drivers.Token{Issuer: "https://auth.example.net"}, TokensPerDay: org, Agents: []drivers.Rights{
			{Name: "helper", UID: "a-1", Client: "c", Models: []string{"fast"}, Limits: drivers.Limits{UserRequestsPerMinute: requests, UserTokensPerDay: user, TokensPerDay: agent}}}})
	}
	live := rules(100, 10, 50, 80)
	for name, c := range map[string]struct {
		now, stays  drivers.Rules
		takes, adds bool
	}{
		"the same":            {live, live, false, false},
		"the Org's is lower":  {rules(90, 10, 50, 80), rules(90, 10, 50, 80), true, false},
		"requests are fewer":  {rules(100, 9, 50, 80), rules(100, 9, 50, 80), true, false},
		"a user's is lower":   {rules(100, 10, 49, 80), rules(100, 10, 49, 80), true, false},
		"an agent's is lower": {rules(100, 10, 50, 79), rules(100, 10, 50, 79), true, false},
		"all are higher":      {rules(101, 11, 51, 81), live, false, true},
		"all are gone":        {rules(0, 0, 0, 0), live, false, true},
		"one of each":         {rules(200, 5, 0, 80), rules(100, 5, 50, 80), true, true},
	} {
		had := &orgRules{Rules: live}
		if got := removals(had, c.now); hashOf(got) != hashOf(c.stays) {
			t.Errorf("%s: %+v stays", name, got)
		}
		if takes(had, c.now) != c.takes || adds(had, &orgRules{Rules: c.now, Full: true}) != c.adds {
			t.Errorf("%s: it takes %v and adds %v", name, takes(had, c.now), adds(had, &orgRules{Rules: c.now, Full: true}))
		}
	}
	none := rules(0, 0, 0, 0)
	if got := removals(&orgRules{Rules: none}, live); hashOf(got) != hashOf(live) {
		t.Errorf("a first limit waits: %+v", got)
	}
}

// An agent's own limits for each user replace the Org's as a whole. Without its own, the Org's count. A budget is added to either.
func TestAnAgentsLimits(t *testing.T) {
	org := &v1alpha1.Rate{RequestsPerMinute: 20, ModelTokensPerDay: 7}
	for grant, want := range map[string]drivers.Limits{
		`{}`: {UserRequestsPerMinute: 20, UserTokensPerDay: 7},
		`{"budget": {"modelTokensPerDay": 5000}}`: {UserRequestsPerMinute: 20, UserTokensPerDay: 7, TokensPerDay: 5000},
		// Its own replaces the Org's as a whole.
		`{"perUser": {"requestsPerMinute": 3}}`:   {UserRequestsPerMinute: 3},
		`{"perUser": {"modelTokensPerDay": 1e6}}`: {UserTokensPerDay: 1000000},
	} {
		var g any
		if err := json.Unmarshal([]byte(grant), &g); err != nil {
			t.Fatal(err)
		}
		if got := agentLimits(g, org); got != want {
			t.Errorf("%s: %+v", grant, got)
		}
	}
	if got := agentLimits(map[string]any{}, nil); got != (drivers.Limits{}) {
		t.Errorf("without any: %+v", got)
	}
}

// While an Org's change is left out, only what it takes away is deployed. A call that goes elsewhere now is taken away too, and the others keep the
// document that's live.
//
// Rule: docs/CONTROLLER.md#a-right-thats-taken-away-at-a-gateway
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
//
// Rule: docs/CONTROLLER.md#what-an-org-gets-at-a-gateway
func TestADocumentThatIsLost(t *testing.T) {
	const text = `{"openapi":"3.1.0"}`
	sum := sha256.Sum256([]byte(text))
	hash := hex.EncodeToString(sum[:])
	copyOf := func(tool, mark, data string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: copyName(types.UID(tool), hash), Namespace: "ours", UID: types.UID("copy-" + tool),
			Labels: map[string]string{engine.OwnerLabel: mark, documentLabel: documentFormat}}, Immutable: new(true), Data: map[string]string{documentKey: data}}
	}
	loose := copyOf("loose", "loose", text)
	loose.Immutable = nil
	reads := map[string]int{}
	kube := fake.NewClientBuilder().WithObjects(copyOf("good", "good", text), copyOf("next", "next", text),
		copyOf("changed", "changed", text+" "), copyOf("marked", "good", text), loose).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, o client.Object, opts ...client.GetOption) error {
			reads[key.Name]++
			return c.Get(ctx, key, o, opts...)
		}}).Build()
	k := &engine.Kit{Namespace: "ours", Live: kube}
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
	for _, lost := range []string{"gone", "changed", "marked", "loose"} {
		t.Run(lost, func(t *testing.T) {
			one, other := org("one", "good", lost), org("other", "next")
			before := one.chosen
			r := &round{ctx: t.Context(), k: k, g: &gateways{documents: map[string]map[types.UID][]byte{}}, members: []*member{one, other}}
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

	t.Run("a copy is read once, and is looked for each time", func(t *testing.T) {
		clear(reads)
		g := &gateways{documents: map[string]map[types.UID][]byte{}}
		look := func(tools ...string) (map[string][]byte, *orgRules) {
			one := org("one", tools...)
			r := &round{ctx: t.Context(), k: k, g: g, provider: "gw", part: "tools", members: []*member{one}}
			documents, err := r.withDocuments()
			if err != nil {
				t.Fatal(err)
			}
			return documents, one.chosen
		}
		for range 3 {
			if documents, chosen := look("good", "next"); string(documents[hash]) != text || !chosen.Full {
				t.Errorf("the driver gets %q for %+v", documents, chosen)
			}
		}
		if good, next := reads[copyName("good", hash)], reads[copyName("next", hash)]; good != 1 || next != 1 {
			t.Errorf("it read the copies %d and %d times", good, next)
		}
		// Somebody deletes a copy that was read.
		if err := kube.Delete(t.Context(), copyOf("next", "next", text)); err != nil {
			t.Fatal(err)
		}
		if _, chosen := look("good", "next"); chosen.Full || len(chosen.Rules.Tools) != 1 {
			t.Errorf("without the copy, the Org gets %+v", chosen)
		}
		if n := len(g.documents["gw/tools"]); n != 1 {
			t.Errorf("it keeps %d documents, and uses 1", n)
		}
		if look(); len(g.documents) != 0 {
			t.Errorf("it keeps documents that nothing uses: %d", len(g.documents))
		}
	})
}

// A gateway can say only of a Tool or a Model in the configuration that it doesn't go live. One that the driver left out isn't in it, and a gateway that
// can't tell what it has says nothing of them.
//
// Rule: docs/CONTROLLER.md#a-tool-that-doesnt-go-live
func TestWhatDoesNotGoLive(t *testing.T) {
	rules := func(org, hash string, out ...left) *orgRules {
		return &orgRules{Hash: hash, Left: out, Rules: drivers.Rules{Org: drivers.Org{Name: org}, Tools: []drivers.Tool{{Name: "orders"}, {Name: "stock"}},
			Agents: []drivers.Rights{{Name: "helper", Models: []string{"small", "large", "shared"}}, {Name: "rogue", Models: []string{"small", "secret"}}}}}
	}
	of := func(org string, p *orgPart) *member {
		return &member{org: &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: org}}, held: held{rec: &orgRecord{Parts: map[string]*orgPart{"tools": p}}}}
	}
	before := []left{{"Tool one/orders", "Before"}}
	world := func() *round {
		r := &round{ctx: t.Context(), part: "tools", members: []*member{
			of("one", &orgPart{Live: rules("one", "new", left{"Tool one/stock", "NotSupported"}, left{"Model one/large", "NotSupported"}, left{"Model shared", "CannotSignIn"},
				left{"Agent one/rogue", "NotSupported"})}),
			of("two", &orgPart{Live: rules("two", "old"), Deploying: rules("two", "new", left{"Org two", "NotSupported"})}),
			of("old", &orgPart{Live: rules("old", "old")}),
			of("none", nil),
		}, leaving: []*held{{rec: &orgRecord{Parts: map[string]*orgPart{"tools": {Deploying: rules("left", "new")}}}}}}
		r.members[0].rec.Parts["tools"].Live.Down = before
		return r
	}
	for _, c := range []struct {
		name, has string
		names     []string
		then      string
		down      []left
	}{
		{"nothing", "all", nil, "all", nil},
		{"a Tool", "all", []string{"Tool one/orders"}, "all", []left{{"Tool one/orders", "NotLive"}}},
		{"twice", "all", []string{"Tool one/orders", "Tool one/orders"}, "all", []left{{"Tool one/orders", "NotLive"}}},
		{"a Model", "all", []string{"Model one/small"}, "all", []left{{"Model one/small", "NotLive"}}},
		{"both", "all", []string{"Tool one/orders", "Model one/small"}, "all", []left{{"Model one/small", "NotLive"}, {"Tool one/orders", "NotLive"}}},
		{"a Model without its Org", "all", []string{"Model small"}, "some", before},
		{"a Model that the driver left out for this Org", "all", []string{"Model one/large"}, "some", before},
		{"a Model that the driver left out for each Org", "all", []string{"Model one/shared"}, "some", before},
		{"a Model of an agent that the driver left out", "all", []string{"Model one/secret"}, "some", before},
		{"a Model of an Org that the driver left out", "all", []string{"Model two/small"}, "some", before},
		{"a Model that nobody is granted", "all", []string{"Model one/gone"}, "some", before},
		{"a Model of an Org that leaves", "all", []string{"Model left/small"}, "all", nil},
		{"a Tool of an Org that leaves", "all", []string{"Tool left/orders"}, "all", nil},
		{"one that the driver left out", "all", []string{"Tool one/stock"}, "some", before},
		{"one of an Org that the driver left out", "all", []string{"Tool two/orders"}, "some", before},
		{"one of another configuration", "all", []string{"Tool one/orders", "Tool old/orders"}, "some", before},
		{"one that nobody has", "all", []string{"Tool one/gone"}, "some", before},
		{"not each copy has the rest", "some", []string{"Tool one/orders"}, "some", before},
		{"the driver can't tell", "unknown", []string{"Tool one/orders"}, "unknown", before},
		{"it can't tell, and names what nobody has", "unknown", []string{"Tool one/gone"}, "unknown", before},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, l := world(), drivers.Live{Has: c.has}
			for _, n := range c.names {
				l.Left = append(l.Left, drivers.Left{What: n})
			}
			wrong := r.onlyItsOwn(&l, config{Hash: "new"})
			r.setDown(l, config{Hash: "new"})
			if l.Has != c.then || (wrong != "") != (c.has == "all" && c.then == "some") {
				t.Errorf("Has is %s, and the text %q", l.Has, wrong)
			}
			if got := r.members[0].rec.Parts["tools"].Live.Down; !slices.Equal(got, c.down) {
				t.Errorf("the record says %v, and not %v", got, c.down)
			}
		})
	}
}

// A driver can leave a Model out for every Org, or for one Org only. An Org's record never has what was left out for another.
func TestWhatIsLeftOutForOneOrgOnly(t *testing.T) {
	from := drivers.Rendered{Left: []drivers.Left{
		{What: "Model shared", Reason: "CannotSignIn"}, {What: "Model one/large", Reason: "NotSupported"}, {What: "Model unused", Reason: "NotSupported"}}}
	for org, want := range map[string][]left{
		"one": {{"Model one/large", "NotSupported"}, {"Model shared", "CannotSignIn"}},
		"two": {{"Model shared", "CannotSignIn"}},
	} {
		rules := drivers.Rules{Org: drivers.Org{Name: org}, Agents: []drivers.Rights{{Name: "a", Models: []string{"large", "shared"}}}}
		r := &round{ctx: t.Context()}
		if got := r.leftOut(&orgPart{}, from, rules); !slices.Equal(got, want) {
			t.Errorf("%s: %v, and not %v", org, got, want)
		}
	}
}

// An Org's rules are in a configuration only if its hash is theirs, or if it names the Org with their hash.
func TestWhichRulesAreInAConfiguration(t *testing.T) {
	c := config{Hash: "new", Kept: map[types.UID]string{"one": "old", "none": ""}}
	for _, x := range []struct {
		name string
		org  types.UID
		hash string
		want bool
	}{
		{"its own", "two", "new", true},
		{"kept", "one", "old", true},
		{"an Org that isn't named", "two", "old", false},
		{"other rules of an Org that's named", "one", "older", false},
		{"no hash", "none", "", false},
		{"no hash, and not named", "two", "", false},
	} {
		if got := c.has(x.org, &orgRules{Hash: x.hash}); got != x.want {
			t.Errorf("%s: %v", x.name, got)
		}
	}
	if c.has("one", nil) || (config{}).has("one", &orgRules{}) {
		t.Error("nothing is in a configuration")
	}
}

// An Org's record isn't written for a deploy only if the deploy, and its end, change nothing in it.
func TestWhenAnOrgsRecordStays(t *testing.T) {
	rules := func(org string) drivers.Rules { return drivers.Rules{Org: drivers.Org{Name: org}} }
	live := orgRules{Hash: "h", Policy: "p", Rules: rules("one"), Left: []left{{"Tool one/a", "NotSupported"}}, Full: true}
	part := func(change func(*orgPart)) *orgPart {
		l := live
		p := &orgPart{Live: &l}
		change(p)
		return p
	}
	given := func(change func(*orgRules)) *orgRules {
		g := live
		g.Hash = "new"
		change(&g)
		return &g
	}
	as, less := func(*orgPart) {}, func(g *orgRules) { g.Full = false }
	for _, x := range []struct {
		name  string
		p     *orgPart
		given *orgRules
		tried bool
		want  bool
	}{
		{"the same", part(as), given(func(*orgRules) {}), false, true},
		{"what's down is known", part(func(p *orgPart) { p.Live.Down = []left{{"Tool one/b", "NotLive"}} }), given(func(*orgRules) {}), false, true},
		{"nothing live", &orgPart{}, given(func(*orgRules) {}), false, false},
		{"live rules without a hash", part(func(p *orgPart) { p.Live.Hash = "" }), given(func(*orgRules) {}), false, false},
		{"other rules", part(as), given(func(g *orgRules) { g.Rules = rules("two") }), false, false},
		{"another policy", part(as), given(func(g *orgRules) { g.Policy = "q" }), false, false},
		{"something else left out", part(as), given(func(g *orgRules) { g.Left = nil }), false, false},
		{"now they're all of the policy", part(func(p *orgPart) { p.Live.Full = false }), given(func(*orgRules) {}), false, false},
		{"a change that's refused still waits", part(func(p *orgPart) { p.Refused = &refusal{} }), given(less), false, true},
		{"a refused change that was taken back", part(func(p *orgPart) { p.Refused = &refusal{} }), given(func(*orgRules) {}), false, false},
		{"a suspect that waits for its turn", part(func(p *orgPart) { p.Suspect = true }), given(less), false, true},
		{"a suspect that's tried", part(func(p *orgPart) { p.Suspect = true }), given(less), true, false},
	} {
		if got := sameAsLive(x.p, x.given, x.tried); got != x.want {
			t.Errorf("%s: %v", x.name, got)
		}
	}
}
