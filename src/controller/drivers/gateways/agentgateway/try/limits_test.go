package try

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/config"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/gateways/agentgateway"
)

// The step limits is for limits.sh. It has two copies of the gateway, and the counter that counter.yaml installs, in another namespace. The script
// stops and starts parts of the counter when a line begins with NOW.

type limited struct {
	*run
	p   drivers.Provider
	ips []string
	// audience is what the gateway wants in a token, if it isn't that of accepted.
	audience string
}

// limits: two copies of the gateway count together. A user over a limit is refused, and so is an agent or an Org over its budget. Nobody
// else is.
func limits(t *testing.T) {
	cfg, err := config.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	kube, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	counter := os.Getenv("COUNTER_NAMESPACE")
	w := &limited{run: &run{t: t, ctx: t.Context(), kube: kube, d: agentgateway.New(kube)}, p: drivers.Provider{Name: "agw", URL: "http://" + gwHost,
		Config: map[string]any{"namespace": gatewayNS, "gateway": "gateway", "port": int64(80), "counter": map[string]any{"namespace": counter, "service": "ratelimit", "port": int64(8081)}}}}
	if err := w.d.Check(w.ctx, w.p); err != nil {
		t.Fatalf("Check: %v", err)
	}
	result(t, "Check, with the counter in another namespace", "passed")
	for _, ip := range w.copies() {
		w.ips = append(w.ips, ip)
	}

	// Without limits first, for the time that a call takes.
	in := accepted("models", 1)
	// Only the controller itself may write a Secret with an owner's mark: policies/controller.yaml. This test has another account, so its Model needs no key.
	in.Models[0].Service.Auth, in.Models[0].Service.Credential = "none", drivers.Credential{}
	w.goes(in, "Without limits")
	before := w.took("time-1")
	acme, globex := &in.Orgs[0], &in.Orgs[1]
	acme.Needs, globex.Needs = []string{"rate-limits", "budgets"}, []string{"rate-limits", "budgets"}
	acme.TokensPerDay = 5000
	acme.Agents[0].Limits = drivers.Limits{UserRequestsPerMinute: 20, UserTokensPerDay: 100, TokensPerDay: 1000}
	acme.Agents[1].Models = []string{"m1"}
	globex.Agents[0].Limits = drivers.Limits{UserRequestsPerMinute: 20, UserTokensPerDay: 100}
	w.goes(in, "With limits")
	result(t, "The time of a call, the median and the 95th of 100", before+" without limits, "+w.took("time-2")+" with them")

	w.early()
	var ok, over, others int
	for i := range 30 {
		switch w.ask(i, "acme", "a", "ann", "hi") {
		case http.StatusOK:
			ok++
		case http.StatusTooManyRequests:
			over++
		default:
			others++
		}
	}
	w.is("30 calls of a user over two copies, limit 20 a minute", fmt.Sprintf("%d passed, %d got 429, %d others", ok, over, others), "20 passed, 10 got 429, 0 others")
	w.is("Another user, and the same agent and user of the other Org", fmt.Sprint(w.ask(0, "acme", "a", "ben", "hi"), " ", w.ask(1, "globex", "a", "ann", "hi")), "200 200")
	w.is("Tokens of a user: 30 for each answer, limit 100 a day", w.six("globex", "a", "carl", "tokens 30"), "200 200 200 200 429 429")

	_ = w.ask(0, "acme", "a", "eve", "tokens 1000")
	time.Sleep(time.Second)
	w.is("An agent's budget is spent: another user of it, an agent without limits, the other Org",
		fmt.Sprint(w.ask(1, "acme", "a", "fay", "hi"), " ", w.ask(1, "acme", "b", "fay", "hi"), " ", w.ask(1, "globex", "a", "fay", "hi")), "429 200 200")
	_ = w.ask(0, "acme", "b", "eve", "tokens 5000")
	time.Sleep(time.Second)
	w.is("An Org's budget is spent: its other agent, the other Org", fmt.Sprint(w.ask(1, "acme", "b", "gus", "hi"), " ", w.ask(1, "globex", "a", "gus", "hi")), "429 200")

	// A lower limit is live once Live says so, and what's counted stays.
	globex.Agents[0].Limits.UserRequestsPerMinute = 3
	w.goes(in, "A lower limit")
	w.early()
	w.is("Six calls of a user, with the lower limit of 3", w.six("globex", "a", "hal", "hi"), "200 200 200 429 429 429")
	globex.Agents[0].Limits.UserRequestsPerMinute = 100000
	w.goes(in, "A higher limit")

	// One of two copies of ratelimit is replaced, while calls go on.
	calls, bad := 0, map[int]int{}
	t.Log("NOW replace ratelimit")
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		calls++
		if s := w.ask(calls, "globex", "a", fmt.Sprintf("u%d", calls/20), "hi"); s != http.StatusOK {
			bad[s]++
		}
	}
	result(t, "Calls while a copy of ratelimit is replaced", fmt.Sprintf("%d calls. Not 200: %v", calls, bad))

	for _, f := range []struct{ name, says string }{{"valkey", "the store of the counter"}, {"ratelimit", "the counter ratelimit in"}} {
		t.Log("NOW stop " + f.name)
		at := w.until(func() bool { return w.both("ida") == "500 500" }, 2*time.Minute)
		w.is("Without "+f.name+": both copies", w.both("ida"), "500 500")
		said := "nothing"
		if err := w.d.Check(w.ctx, w.p); err != nil {
			said = err.Error()
		}
		if !strings.Contains(said, f.says) {
			t.Errorf("without %s, Check says %s", f.name, said)
		}
		result(t, "Without "+f.name+", after "+at+": Check", said)
		t.Log("NOW start " + f.name)
		at = w.until(func() bool { return w.both("ida") == "200 200" && w.d.Check(w.ctx, w.p) == nil }, 5*time.Minute)
		w.is("With "+f.name+" again, after "+at+": both copies, and a user who had spent the tokens", w.both("ida")+" "+fmt.Sprint(w.ask(0, "globex", "a", "carl", "hi")), "200 200 429")
	}
}

func (w *limited) is(what, got, want string) {
	w.t.Helper()
	result(w.t, what, got)
	if got != want {
		w.t.Errorf("%s: %s, and not %s", what, got, want)
	}
}

// goes deploys it, and waits until each copy has it.
func (w *limited) goes(in drivers.Accepted, what string) {
	w.t.Helper()
	r, err := w.d.Render(w.p, in)
	if err != nil || len(r.Left) > 0 {
		w.t.Fatalf("Render: %v %+v", err, r.Left)
	}
	began := time.Now()
	if err := w.d.Deploy(w.ctx, w.p, r); err != nil {
		w.t.Fatalf("Deploy: %v", err)
	}
	for {
		l, err := w.d.Live(w.ctx, w.p, r)
		if err != nil {
			w.t.Fatalf("Live: %v", err)
		}
		if l.Has == "all" && len(l.Left) == 0 {
			break
		}
		if time.Since(began) > 2*time.Minute {
			w.t.Fatalf("%s: never live: %+v", what, l)
		}
		time.Sleep(200 * time.Millisecond)
	}
	result(w.t, what+": live in both copies after", fmt.Sprintf("%.1f s", time.Since(began).Seconds()))
}

func (w *limited) ask(i int, org, agent, user, says string) int {
	c := claims(org, "models", "agent-"+org+"--"+agent)
	c["sub"] = user
	if w.audience != "" {
		c["aud"] = w.audience
	}
	return w.with(i, org, token(w.t, org, c), says)
}

func (w *limited) with(i int, org, tok, says string) int {
	s, _ := call(w.ips[i%2], "/models/"+org+"/m1/v1/chat/completions", tok, map[string]any{"model": "m", "messages": []any{map[string]any{"role": "user", "content": says}}}, nil)
	return s
}

func (w *limited) both(user string) string {
	return fmt.Sprint(w.ask(0, "globex", "a", user, "tokens 1"), " ", w.ask(1, "globex", "a", user, "tokens 1"))
}

// six asks six times, and waits after each: tokens are counted after the answer.
func (w *limited) six(org, agent, user, says string) string {
	var got []string
	for i := range 6 {
		got = append(got, fmt.Sprint(w.ask(i, org, agent, user, says)))
		time.Sleep(500 * time.Millisecond)
	}
	return strings.Join(got, " ")
}

// took is how long 100 calls took, of ten users.
func (w *limited) took(users string) string {
	var all []time.Duration
	for u := range 10 {
		c := claims("globex", "models", "agent-globex--a")
		c["sub"] = fmt.Sprint(users, "-", u)
		tok := token(w.t, "globex", c)
		for i := range 10 {
			began := time.Now()
			if s := w.with(i, "globex", tok, "hi"); s != http.StatusOK {
				w.t.Errorf("a call to measure got %d", s)
			}
			all = append(all, time.Since(began))
		}
	}
	slices.Sort(all)
	ms := func(d time.Duration) string { return fmt.Sprintf("%.1f ms", float64(d.Microseconds())/1000) }
	return ms(all[50]) + " and " + ms(all[95])
}

// until waits, and says how long.
func (w *limited) until(ok func() bool, most time.Duration) string {
	began := time.Now()
	for !ok() && time.Since(began) < most {
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Sprintf("%.0f s", time.Since(began).Seconds())
}

// early waits until a minute of the clock has enough time left: ratelimit counts for each.
func (w *limited) early() {
	if s := time.Now().Second(); s > 40 {
		time.Sleep(time.Duration(61-s) * time.Second)
	}
}
