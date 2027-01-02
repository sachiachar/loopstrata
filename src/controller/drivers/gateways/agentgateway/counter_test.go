package agentgateway

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"os"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/drivers"
)

// counting is the provider gateway, with a counter.
var counting = func() drivers.Provider {
	p := gateway
	p.Config = maps.Clone(p.Config)
	p.Config["counter"] = map[string]any{"namespace": "loopstrata-counter", "service": "ratelimit", "port": int64(8081)}
	return p
}()

// limited is the Org acme with limits of each kind, and globex with none.
func limited() drivers.Accepted {
	in := orgs("models")
	acme := &in.Orgs[0]
	acme.Needs, acme.TokensPerDay = []string{"budgets", "rate-limits"}, 50000000
	acme.Agents[0].Limits = drivers.Limits{UserRequestsPerMinute: 20, UserTokensPerDay: 1000000, TokensPerDay: 10000000}
	acme.Agents[1].Models = []string{"qwen3-14b-awq"} // the reader has no limit of its own
	return in
}

func limitsIn(t *testing.T, in drivers.Accepted) (drivers.Rendered, map[string]any) {
	t.Helper()
	r, err := New(nil).Render(counting, in)
	if err != nil {
		t.Fatal(err)
	}
	p := find(objectsOf(t, r), "AgentgatewayPolicy", "gateway.models.acme.qwen3-14b-awq")
	if p == nil {
		return r, nil
	}
	limits, _, _ := unstructured.NestedMap(p.Object, "spec", "traffic", "rateLimit")
	return r, limits
}

// Each limit counts for the right Org, Agent and user, at one counter that all copies of the gateway share. If the counter doesn't
// answer, the call is refused.
//
// Rule: docs/decisions/0016-shared-counter-for-limits.md
func TestAllCopiesCountInOnePlace(t *testing.T) {
	r, limits := limitsIn(t, limited())
	if len(r.Left) > 0 {
		t.Error(r.Left)
	}
	// Each limit: what's counted, in what, and how many. The reader's are as high as can be, since it shares the route.
	const who = `default({"agent-acme--reader": "agent-uid-2", "agent-acme--service-agent": "agent-uid"}[jwt.azp], "none")`
	want := `{"global": {
		"backendRef": {"group": "", "kind": "Service", "name": "ratelimit", "namespace": "loopstrata-counter", "port": 8081}, "domain": "loopstrata", "failureMode": "FailClosed", "descriptors": [
		{"unit": "Requests", "entries": [{"name": "limit", "expression": "\"user-requests\""}, {"name": "org", "expression": "\"uid-of-acme\""}, {"name": "agent", "expression": WHO}, {"name": "user", "expression": "default(jwt.sub, \"nobody\")"}],
			"limitOverride": "{\"unit\": \"minute\", \"requestsPerUnit\": default({\"agent-acme--reader\": 4294967295, \"agent-acme--service-agent\": 20}[jwt.azp], 0)}"},
		{"unit": "Tokens", "entries": [{"name": "limit", "expression": "\"user-tokens\""}, {"name": "org", "expression": "\"uid-of-acme\""}, {"name": "agent", "expression": WHO}, {"name": "user", "expression": "default(jwt.sub, \"nobody\")"}],
			"limitOverride": "{\"unit\": \"day\", \"requestsPerUnit\": default({\"agent-acme--reader\": 4294967295, \"agent-acme--service-agent\": 1000000}[jwt.azp], 0)}"},
		{"unit": "Tokens", "entries": [{"name": "limit", "expression": "\"agent-tokens\""}, {"name": "org", "expression": "\"uid-of-acme\""}, {"name": "agent", "expression": WHO}],
			"limitOverride": "{\"unit\": \"day\", \"requestsPerUnit\": default({\"agent-acme--reader\": 4294967295, \"agent-acme--service-agent\": 10000000}[jwt.azp], 0)}"},
		{"unit": "Tokens", "entries": [{"name": "limit", "expression": "\"org-tokens\""}, {"name": "org", "expression": "\"uid-of-acme\""}],
			"limitOverride": "{\"unit\": \"day\", \"requestsPerUnit\": 50000000}"}]}}`
	quotedWho, _ := json.Marshal(who)
	var expected, got any
	if err := json.Unmarshal([]byte(strings.ReplaceAll(want, "WHO", string(quotedWho))), &expected); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(limits)
	_ = json.Unmarshal(b, &got)
	if e, g := fmt.Sprint(expected), fmt.Sprint(got); e != g {
		t.Errorf("the limits are\n%s\nand not\n%s", g, e)
	}
	// The other Org has none, and nothing counts in one copy only.
	if other := find(objectsOf(t, r), "AgentgatewayPolicy", "gateway.models.globex.qwen3-14b-awq"); strings.Contains(fmt.Sprint(other.Object), "rateLimit") {
		t.Error("globex has a limit")
	}
	if strings.Contains(string(r.Config), `"local"`) || strings.Contains(string(r.Config), "FailOpen") {
		t.Error("a limit counts in one copy only, or lets calls through if the counter doesn't answer")
	}
}

// The gateway asks the counter only for the limits that somebody set.
func TestOnlyTheLimitsThatAreSetAreAsked(t *testing.T) {
	names := func(change func(*drivers.Rules)) string {
		in := limited()
		in.Orgs[0].TokensPerDay, in.Orgs[0].Agents[0].Limits = 0, drivers.Limits{}
		change(&in.Orgs[0])
		_, limits := limitsIn(t, in)
		descriptors, _, _ := unstructured.NestedSlice(limits, "global", "descriptors")
		var out []string
		for _, d := range descriptors {
			out = append(out, strings.Trim(d.(map[string]any)["entries"].([]any)[0].(map[string]any)["expression"].(string), `"`))
		}
		return strings.Join(out, " ")
	}
	for want, change := range map[string]func(*drivers.Rules){
		"":              func(*drivers.Rules) {},
		"user-requests": func(o *drivers.Rules) { o.Agents[0].Limits.UserRequestsPerMinute = 1 },
		"user-tokens":   func(o *drivers.Rules) { o.Agents[0].Limits.UserTokensPerDay = 1 },
		"agent-tokens":  func(o *drivers.Rules) { o.Agents[0].Limits.TokensPerDay = 1 },
		"org-tokens":    func(o *drivers.Rules) { o.TokensPerDay = 1 },
	} {
		if got := names(change); got != want {
			t.Errorf("it asks for %q, and not %q", got, want)
		}
	}
}

// Without a counter, each copy would count for itself. So an Org with limits gets nothing, and the others go on.
func TestWithoutACounterLimitsAreRefused(t *testing.T) {
	for _, need := range needCounter {
		for _, part := range []string{"models", "tools"} {
			in := orgs(part)
			in.Orgs[0].Needs = []string{need}
			r := render(t, in)
			if len(r.Left) != 1 || r.Left[0].What != "Org acme" || r.Left[0].Reason != "NotSupported" || !strings.Contains(r.Left[0].Message, need) {
				t.Errorf("%s, %s: left out: %v", need, part, r.Left)
			}
			for _, o := range objectsOf(t, r) {
				if strings.Contains(o.GetName(), "acme") {
					t.Errorf("%s, %s: it renders %s", need, part, o.GetName())
				}
			}
		}
	}
}

// If the limits are too long for agentgateway, the Org loses the Model. It's never served without its limits.
func TestLimitsThatAreTooLongLeaveTheModelOut(t *testing.T) {
	in := limited()
	// Their rule still fits, since it has only the clients.
	in.Orgs[0].Agents = nil
	for i := range 300 {
		in.Orgs[0].Agents = append(in.Orgs[0].Agents, drivers.Rights{Name: fmt.Sprintf("a-%d", i), UID: types.UID(fmt.Sprintf("00000000-0000-0000-0000-%012d", i)),
			Client: fmt.Sprintf("agent-acme--a-%d", i), Models: []string{"qwen3-14b-awq"}, Limits: drivers.Limits{TokensPerDay: 5}})
	}
	r, _ := limitsIn(t, in)
	if len(r.Left) != 1 || r.Left[0].What != "Model acme/qwen3-14b-awq" || !strings.Contains(r.Left[0].Message, "their limits") {
		t.Errorf("left out: %v", r.Left)
	}
	if find(objectsOf(t, r), "HTTPRoute", "gateway.models.acme.qwen3-14b-awq") != nil {
		t.Error("the Model has a route without its limits")
	}
}

// A counter needs a namespace apart from the Gateway's, a service and a port.
func TestACountersSettings(t *testing.T) {
	for name, c := range map[string]map[string]any{
		"no namespace":            {"service": "ratelimit", "port": int64(8081)},
		"the Gateway's namespace": {"namespace": "loopstrata-gateways", "service": "ratelimit", "port": int64(8081)},
		"no service":              {"namespace": "loopstrata-counter", "port": int64(8081)},
		"no port":                 {"namespace": "loopstrata-counter", "service": "ratelimit"},
	} {
		p := gateway
		p.Config = maps.Clone(p.Config)
		p.Config["counter"] = c
		if _, err := settingsOf(p); err == nil || !strings.Contains(err.Error(), "its counter needs") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// counterAt starts a stand-in for `ratelimit`, and gives a driver that reaches it.
func counterAt(t *testing.T, answer func(question []byte) ([]byte, error)) *Driver {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer(grpc.ForceServerCodec(plainBytes{}))
	s.RegisterService(&grpc.ServiceDesc{ServiceName: "envoy.service.ratelimit.v3.RateLimitService", HandlerType: (*any)(nil), Methods: []grpc.MethodDesc{{MethodName: "ShouldRateLimit",
		Handler: func(_ any, _ context.Context, read func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
			var q []byte
			if err := read(&q); err != nil {
				return nil, err
			}
			return answer(q)
		}}}}, nil)
	go s.Serve(l)
	t.Cleanup(s.Stop)
	return reaching(t, l.Addr().String())
}

func reaching(t *testing.T, address string) *Driver {
	return newDriver(nil, func(ctx context.Context, network, asked string) (net.Conn, error) {
		if asked != "ratelimit.loopstrata-counter.svc:8081" {
			t.Errorf("it asks %s", asked)
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	})
}

var theCounter = counter{namespace: "loopstrata-counter", service: "ratelimit", port: 8081}

// The check asks the counter two questions, and finds one that doesn't count, doesn't answer or has lost its store. The message has
// nothing of the store's own words.
func TestTheCounterIsAsked(t *testing.T) {
	// The questions, with a limit of 0 and of 1, as Envoy's protocol has them. `1a 02 08 00` is "count 0", and must be there.
	question := func(limit byte) string {
		return "\x0a\x0aloopstrata\x12\x1a\x0a\x0e\x0a\x05limit\x12\x05check\x12\x04\x08" + string(limit) + "\x10\x04\x1a\x02\x08\x00"
	}
	const ok, over = "\x08\x01", "\x08\x02"
	for name, c := range map[string]struct {
		zero, one string // the answers. Empty is an error
		want      string
		again     bool
	}{
		"it works":                    {over, ok, "", false},
		"with other fields first":     {"\x12\x02\x08\x02" + over, "\x12\x02\x08\x01" + ok, "", false},
		"it doesn't know the domain":  {ok, ok, "doesn't know the domain", false},
		"it doesn't say":              {"\x12\x00", ok, "doesn't know the domain", false},
		"it doesn't answer":           {"", "", "the counter ratelimit in the namespace loopstrata-counter doesn't answer", true},
		"its answer can't be read":    {"\xff", ok, "doesn't answer", true},
		"its store doesn't answer":    {over, "", "the store of the counter", true},
		"it refuses what's under one": {over, over, "refuses a call that's under its limit", false},
	} {
		t.Run(name, func(t *testing.T) {
			d := counterAt(t, func(q []byte) ([]byte, error) {
				i := slices.Index([]string{question(0), question(1)}, string(q))
				if i < 0 {
					t.Errorf("the question is %q", q)
				}
				if a := []string{c.zero, c.one}[max(i, 0)]; a != "" {
					return []byte(a), nil
				}
				return nil, status.Error(codes.Unknown, "a secret of the store")
			})
			err := d.checkCounter(t.Context(), theCounter)
			if c.want == "" {
				if err != nil {
					t.Error(err)
				}
				return
			}
			e, _ := err.(*drivers.Error)
			if e == nil || !strings.Contains(e.Message, c.want) || e.Again != c.again || strings.Contains(e.Message, "secret") {
				t.Errorf("it says %v", err)
			}
		})
	}
	if err := newDriver(nil, nil).checkCounter(t.Context(), counter{}); err != nil {
		t.Errorf("without the setting: %v", err)
	}
}

// With COUNTER_ADDRESS, the same questions go to a real `ratelimit`. COUNTER_WANT is a part of the answer that's expected; empty if all is well.
//
// Runs with: `ratelimit` (tests/agentgateway/README.md#limits-over-two-copies)
func TestARealCounter(t *testing.T) {
	address := os.Getenv("COUNTER_ADDRESS")
	if address == "" {
		t.Skip("COUNTER_ADDRESS isn't set")
	}
	err, want := reaching(t, address).checkCounter(t.Context(), theCounter), os.Getenv("COUNTER_WANT")
	if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
		t.Errorf("it says %v", err)
	}
}
