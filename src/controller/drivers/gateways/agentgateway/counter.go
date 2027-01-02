package agentgateway

import (
	"context"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/encoding/protowire"

	"loopstrata.org/controller/drivers"
)

// counter is where all copies of the gateway count together: Envoy's `ratelimit`, whose API agentgateway speaks. counter.yaml installs one.
type counter struct {
	namespace, service string
	port               int
}

const (
	// counterDomain is the only thing in the counter's own configuration. Each limit comes with the question, from the rules here.
	counterDomain = "loopstrata"
	// mostCounted is the highest limit that the counter takes: an uint32.
	mostCounted = math.MaxUint32
)

// uncountable is why the counter can't take an agent's limits or its uid. Empty if it can.
func uncountable(a drivers.Rights) string {
	if max(a.Limits.UserRequestsPerMinute, a.Limits.UserTokensPerDay, a.Limits.TokensPerDay) > mostCounted {
		return fmt.Sprintf("one of its limits is more than the %d that the counter takes", mostCounted)
	}
	if !uidForm(string(a.UID)) { // also without limits: its uid is in the rule of another agent that has one
		return "it has no uid that the driver can count by"
	}
	return ""
}

// limits is the limits on one Model's route, for the agents that may use it. It's nil if there are none, and false if they're too long.
//
// The rules have these traps, all read in the code of agentgateway 1.8.1:
//   - It drops a limit without an error if an expression of it fails. So each expression that reads the token has a default. Without a user in the
//     token, all such calls count as one user. For an agent that isn't in the rule, the limit is 0, which refuses.
//   - A limit in `local` counts in one copy only. So there's only `global`, and one for the route: agentgateway takes no second.
//
// What's counted has the uids of the Org and of the agent, and not their names: a new Org or agent of an old name starts at 0, and no Org counts
// in another's place. The Model isn't there, since a limit is for all of an agent's Models together. The user is the token's `sub`. It comes
// last, so nothing that an issuer puts there can look like another part.
func (r *renderer) limits(o drivers.Rules, agents []agent) (map[string]any, bool) {
	uids := make([]string, len(agents))
	for i, a := range agents {
		uids[i] = a.client + `: "` + string(a.UID) + `"`
	}
	caller := "jwt." + o.Token.Agent
	org, one := entry("org", `"`+string(o.Org.UID)+`"`), entry("agent", "default({"+strings.Join(uids, ", ")+"}["+caller+`], "none")`)
	user := entry("user", `default(jwt.sub, "nobody")`)

	var descriptors []any
	fits := true
	add := func(name, unit, per, most string, entries ...any) {
		override := `{"unit": "` + per + `", "requestsPerUnit": ` + most + `}`
		for _, e := range append(entries, entry("", override)) {
			fits = fits && len(e.(map[string]any)["expression"].(string)) <= mostExpression
		}
		descriptors = append(descriptors, map[string]any{
			"entries": append([]any{entry("limit", `"`+name+`"`)}, entries...), "unit": unit, "limitOverride": override})
	}
	// The limit of whoever calls. An agent without one shares the route with one that has it, so it gets the highest number there is.
	of := func(limit func(drivers.Limits) int) (string, bool) {
		var each []string
		some := false
		for _, a := range agents {
			most := limit(a.Limits)
			if some = some || most > 0; most == 0 {
				most = mostCounted
			}
			each = append(each, a.client+": "+strconv.Itoa(most))
		}
		return "default({" + strings.Join(each, ", ") + "}[" + caller + "], 0)", some
	}
	if most, some := of(func(l drivers.Limits) int { return l.UserRequestsPerMinute }); some {
		add("user-requests", "Requests", "minute", most, org, one, user)
	}
	if most, some := of(func(l drivers.Limits) int { return l.UserTokensPerDay }); some {
		add("user-tokens", "Tokens", "day", most, org, one, user)
	}
	if most, some := of(func(l drivers.Limits) int { return l.TokensPerDay }); some {
		add("agent-tokens", "Tokens", "day", most, org, one)
	}
	if o.TokensPerDay > 0 {
		add("org-tokens", "Tokens", "day", strconv.Itoa(o.TokensPerDay), org)
	}
	if len(descriptors) == 0 {
		return nil, true
	}
	return map[string]any{"global": map[string]any{
		// group and kind are what the API server would fill in: as for route, put would else see a difference each time.
		"backendRef":  map[string]any{"group": "", "kind": "Service", "name": r.s.counter.service, "namespace": r.s.counter.namespace, "port": int64(r.s.counter.port)},
		"domain":      counterDomain,
		"failureMode": "FailClosed", // a counter that doesn't answer refuses the call
		"descriptors": descriptors,
	}}, fits
}

// entry is one part of what's counted: a name, and an expression that gives its value.
func entry(name, expression string) map[string]any {
	return map[string]any{"name": name, "expression": expression}
}

// checkCounter asks the counter two questions that count nothing.
//
// A limit of 0 must be refused. If it isn't, the counter doesn't know our domain, and then it lets every call through. A limit of 1 must be allowed:
// for that one, the counter asks its store, so an error says that the store doesn't answer.
func (d *Driver) checkCounter(ctx context.Context, c counter) error {
	if c.namespace == "" {
		return nil
	}
	at := net.JoinHostPort(c.service+"."+c.namespace+".svc", strconv.Itoa(c.port))
	conn, err := grpc.NewClient("passthrough:///"+at, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithNoProxy(),
		grpc.WithContextDialer(func(ctx context.Context, address string) (net.Conn, error) { return d.dial(ctx, "tcp", address) }))
	if err != nil {
		return &drivers.Error{Reason: "ConfigInvalid", Message: "the counter's address can't be used"}
	}
	defer conn.Close()
	switch code, err := ask(ctx, conn, 0); {
	case err != nil:
		return drivers.TryAgain("the counter %s in the namespace %s doesn't answer. Until it does, the gateway refuses each call that has a limit", c.service, c.namespace)
	case code != overLimit:
		return drivers.Refused("the counter %s in the namespace %s doesn't know the domain %s, so it would let every call through. The driver's counter.yaml has the right configuration",
			c.service, c.namespace, counterDomain)
	}
	switch code, err := ask(ctx, conn, 1); {
	case err != nil:
		return drivers.TryAgain("the store of the counter %s in the namespace %s doesn't answer. Until it does, the gateway refuses each call that has a limit", c.service, c.namespace)
	case code != underLimit:
		return drivers.Refused("the counter %s in the namespace %s refuses a call that's under its limit", c.service, c.namespace)
	}
	return nil
}

// The answers of `ratelimit`: RateLimitResponse.Code.
const (
	underLimit = 1
	overLimit  = 2
)

// ask asks if a limit for each day is reached, and counts nothing. The messages are a few fields of envoy.service.ratelimit.v3, so they're written
// here: the module that has them would bring five others.
func ask(ctx context.Context, conn *grpc.ClientConn, limit uint64) (code uint64, err error) {
	field := func(b []byte, n protowire.Number, v []byte) []byte {
		return protowire.AppendBytes(protowire.AppendTag(b, n, protowire.BytesType), v)
	}
	number := func(b []byte, n protowire.Number, v uint64) []byte {
		return protowire.AppendVarint(protowire.AppendTag(b, n, protowire.VarintType), v)
	}
	const day = 4
	pair := field(field(nil, 1, []byte("limit")), 2, []byte("check"))
	descriptor := field(nil, 1, pair)
	descriptor = field(descriptor, 2, number(number(nil, 1, limit), 2, day))
	descriptor = field(descriptor, 3, number(nil, 1, 0)) // it's there and 0: count nothing. Without it, the counter counts 1
	question := field(field(nil, 1, []byte(counterDomain)), 2, descriptor)

	var answer []byte
	if err := conn.Invoke(ctx, "/envoy.service.ratelimit.v3.RateLimitService/ShouldRateLimit", question, &answer, grpc.ForceCodec(plainBytes{})); err != nil {
		return 0, err
	}
	for len(answer) > 0 {
		n, kind, size := protowire.ConsumeTag(answer)
		if size < 0 {
			return 0, protowire.ParseError(size)
		}
		answer = answer[size:]
		if n == 1 && kind == protowire.VarintType {
			v, size := protowire.ConsumeVarint(answer)
			return v, protowire.ParseError(min(size, 0))
		}
		if size = protowire.ConsumeFieldValue(n, kind, answer); size < 0 {
			return 0, protowire.ParseError(size)
		}
		answer = answer[size:]
	}
	return 0, nil // the answer doesn't say
}

// plainBytes gives gRPC the message as it is.
type plainBytes struct{}

// Name is the format's name in the request, as if the message were encoded as usual.
func (plainBytes) Name() string { return "proto" }

// Marshal gives the bytes that it gets.
func (plainBytes) Marshal(v any) ([]byte, error) {
	b, ok := v.([]byte)
	if !ok {
		return nil, fmt.Errorf("not bytes: %T", v)
	}
	return b, nil
}

// Unmarshal does too.
func (plainBytes) Unmarshal(data []byte, v any) error {
	b, ok := v.(*[]byte)
	if !ok {
		return fmt.Errorf("not bytes: %T", v)
	}
	*b = append([]byte(nil), data...)
	return nil
}
