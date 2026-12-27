package try

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/catalogue"
	"loopstrata.org/controller/drivers"
)

// first: no call may fail once Live says `all` after an OpenAPI Tool's first start. That was issue 224. The driver alone does it, with Acme's API
// and issuer as stand-ins. Each of ROUNDS takes the Tool away and brings one back. Once Live says `all`, 50 calls a second go to both copies:
//
//   - `new`: a Tool that wasn't there before, so its small gateway has a new name;
//   - `again`: the same Tool, so its small gateway has the name that it had, at another address. DNS can still have the earlier one;
//   - `late`: a new Tool, while the issuer gives its keys only after 3 s;
//   - `model`, `model-late`, `mcp` and `mcp-late`: an Org's first Model or MCP Tool, whose issuer's keys agentgateway doesn't have yet. With `-late`,
//     they come after 3 s. In that time, a right of Globex's is taken away: that must go live, and only Acme's may be named. That was issue 252.
func first(t *testing.T) {
	r := start(t)
	p := provider()
	p.Config["openapi"] = map[string]any{"namespace": smallNS, "image": os.Getenv("SMALL_IMAGE")}
	p.Config, _ = catalogue.Drivers().Drivers["agentgateway"].Config.WithDefaults(p.Config).(map[string]any)
	if err := r.d.Check(r.ctx, p); err != nil {
		t.Fatalf("Check: %v", err)
	}
	send := func(in drivers.Accepted) drivers.Rendered {
		want, err := r.d.Render(p, in)
		if err != nil || len(want.Left) > 0 {
			t.Fatalf("Render: %v %v", err, want.Left)
		}
		if err := r.d.Deploy(r.ctx, p, want); err != nil {
			t.Fatalf("Deploy: %v", err)
		}
		return want
	}
	live := func(want drivers.Rendered) time.Duration {
		for began := time.Now(); time.Since(began) < 2*time.Minute; time.Sleep(20 * time.Millisecond) {
			if l, err := r.d.Live(r.ctx, p, want); err == nil && l.Has == "all" && len(l.Left) == 0 {
				return time.Since(began)
			}
		}
		t.Fatal("Live didn't say `all` within two minutes")
		return 0
	}
	tok := agentToken(t, "acme", "tools", "agent-acme--a", "support")
	const after = 10 * time.Second // each call that failed in issue 224 was in a row that began at once
	var ips []string
	for _, ip := range r.copies() {
		ips = append(ips, ip)
	}
	total := map[string]int{}
	for n, kind := range strings.Fields(os.Getenv("ROUNDS")) {
		if what, _, _ := strings.Cut(kind, "-"); what == "model" || what == "mcp" {
			total[kind] += r.firstKeys(p, kind, n+1, ips, after)
			continue
		}
		live(send(withAPI("none")))
		version := "1"
		if kind != "again" {
			version = fmt.Sprintf("new-%d-%d", time.Now().Unix(), n)
		}
		in := withAPI(version)
		if kind == "late" {
			in.Orgs[0].Token.Keys = issuerAt + "acme/late/" + version
		}
		want := send(in)
		took := live(want)

		at := time.Now()
		var mu sync.Mutex
		var all sync.WaitGroup
		calls, whys := 0, map[string]int{}
		var last time.Duration
		for time.Since(at) < after {
			ip := ips[calls%len(ips)]
			calls++
			all.Go(func() {
				began := time.Since(at)
				if _, why := once(ip, "acme", "orders", tok, "get_order"); why != "" {
					mu.Lock()
					defer mu.Unlock()
					whys[why]++
					last = max(last, began)
				}
			})
			time.Sleep(20 * time.Millisecond)
		}
		all.Wait()
		failed := 0
		for _, x := range whys {
			failed += x
		}
		total[kind] += failed
		said := "none"
		if failed > 0 {
			said = fmt.Sprintf("%d, %v. The last began %.2f s after Live said `all`", failed, whys, last.Seconds())
		}
		result(t, fmt.Sprintf("First start %d, %s", n+1, kind), fmt.Sprintf("Live said `all` %.1f s after the deploy. Of %d calls then, failed: %s", took.Seconds(), calls, said))
	}
	if len(total) == 0 {
		t.Error("ROUNDS is empty")
	}
	for kind, n := range total {
		if n > 0 {
			t.Errorf("%s: %d calls failed after Live said `all`", kind, n)
		}
	}
	live(send(withAPI("none")))
}

// firstKeys is a first start of a Model or an MCP Tool of an Org whose keys agentgateway doesn't have. It gives the number of calls that failed after Live
// had nothing left.
func (r *run) firstKeys(p drivers.Provider, kind string, round int, ips []string, after time.Duration) int {
	t := r.t
	part, missing := "models", []string{"Model acme/m1 KeysMissing"}
	if strings.HasPrefix(kind, "mcp") { // they have one policy, so each waits for the same keys
		part, missing = "tools", []string{"Tool acme/orders KeysMissing", "Tool acme/slow KeysMissing", "Tool acme/stock KeysMissing"}
	}
	late := strings.HasSuffix(kind, "-late")
	send := func(in drivers.Accepted) drivers.Rendered {
		want, err := r.d.Render(p, in)
		if err != nil || len(want.Left) > 0 {
			t.Fatalf("Render: %v %v", err, want.Left)
		}
		if err := r.d.Deploy(r.ctx, p, want); err != nil {
			t.Fatalf("Deploy: %v", err)
		}
		return want
	}
	// until asks Live until it says `all`, and names exactly this.
	until := func(want drivers.Rendered, left ...string) time.Time {
		for end := time.Now().Add(2 * time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			asked := time.Now()
			l, err := r.d.Live(r.ctx, p, want)
			if err != nil || l.Has != "all" || len(l.Left) != len(left) {
				continue
			}
			same := true
			for i := range left {
				same = same && l.Left[i].What+" "+l.Left[i].Reason == left[i]
			}
			if same {
				return asked
			}
		}
		t.Fatalf("Live didn't say `all` with %v within two minutes", left)
		return time.Time{}
	}
	both := func() drivers.Accepted {
		in := accepted(part, 1)
		for i := range in.Orgs {
			o := &in.Orgs[i]
			// A Tool with an API has a small gateway, which takes longer to start than the keys. The other kinds try that.
			o.Tools = slices.DeleteFunc(o.Tools, func(tl drivers.Tool) bool { return tl.API != nil })
			for j := range o.Agents {
				o.Agents[j].Operations = slices.DeleteFunc(slices.Clone(o.Agents[j].Operations), func(op string) bool { return strings.HasPrefix(op, "books.") })
			}
			for j := range o.Tools { // `orders` is Acme's API here, for the other kinds
				o.Tools[j].URL = "http://mcp." + o.Org.Name + ".svc.cluster.local:9000/mcp"
			}
		}
		return in
	}
	// try gives nothing if Acme's agent got an answer, or why not.
	try := func(ip, tok string) string {
		if part == "models" {
			if code, said := chat(ip, "acme", "m1", tok, "m1"); code != http.StatusOK {
				return fmt.Sprint(code, " ", said)
			}
		} else if ok, said := ran(ip, "acme", "orders", tok, "get_order"); !ok {
			return said
		}
		return ""
	}
	tok := agentToken(t, "acme", part, "agent-acme--a", "support")
	globexOnly := both()
	globexOnly.Orgs = globexOnly.Orgs[1:]
	until(send(globexOnly))

	in, path := both(), "new/"
	if late {
		path = "late/"
	}
	in.Orgs[0].Token.Keys = fmt.Sprintf("%sacme/%s%d-%d", issuerAt, path, time.Now().Unix(), round)
	began := time.Now()
	want := send(in)
	other := ""
	if late {
		named := until(want, missing...)
		refused := try(ips[0], tok)
		if !strings.HasPrefix(refused, "401") {
			t.Errorf("%s: without the keys, a valid token gives %q", kind, refused)
		}
		// The first look came before the keys. Now Globex's agent loses a right.
		if part == "models" {
			in.Orgs[1].Agents[0].Models, in.Orgs[1].Agents[1].Models = nil, []string{"m1"}
		} else {
			in.Orgs[1].Agents[0].Operations = []string{"orders.get_order"}
		}
		changed := time.Now()
		want = send(in)
		at := until(want, missing...)
		other = fmt.Sprintf(" Live named only %v after %.1f s, and a valid token got `%s`. A right of Globex's was taken away then, and was live %.1f s later, with these still named.",
			missing, named.Sub(began).Seconds(), refused, at.Sub(changed).Seconds())
		gone := agentToken(t, "globex", part, "agent-globex--a", "support")
		for _, ip := range ips {
			code, _ := chat(ip, "globex", "m1", gone, "m1")
			still := code == http.StatusOK
			if part == "tools" {
				still, _ = ran(ip, "globex", "orders", gone, "refund")
			}
			if still {
				t.Errorf("%s: a copy still allows what was taken away from Globex", kind)
			}
		}
	}
	at := until(want)
	calls, whys := 0, map[string]int{}
	var mu sync.Mutex
	var all sync.WaitGroup
	for time.Since(at) < after {
		ip := ips[calls%len(ips)]
		calls++
		all.Go(func() {
			if why := try(ip, tok); why != "" {
				mu.Lock()
				defer mu.Unlock()
				whys[why]++
			}
		})
		time.Sleep(20 * time.Millisecond)
	}
	all.Wait()
	failed := 0
	for _, n := range whys {
		failed += n
	}
	result(t, fmt.Sprintf("First start %d, %s", round, kind), fmt.Sprintf("Live named nothing %.1f s after the first deploy.%s Of %d calls then, failed: %d %v",
		at.Sub(began).Seconds(), other, calls, failed, whys))
	empty := accepted(part, 1)
	empty.Models, empty.Orgs = nil, nil
	send(empty)
	return failed
}

// withAPI is Acme with the OpenAPI Tool `orders`, whose document has this version. With "none", it has no Tool.
func withAPI(version string) drivers.Accepted {
	in := accepted("tools", 1)
	in.Models, in.Orgs = nil, in.Orgs[:1]
	acme := &in.Orgs[0]
	acme.Tools = nil
	if version == "none" {
		return in
	}
	doc := apiDocument("acme", v30, false)
	doc["info"].(map[string]any)["version"] = version
	b, _ := json.Marshal(doc)
	sum := sha256.Sum256(b)
	hash := hex.EncodeToString(sum[:])
	in.Documents = map[string][]byte{hash: b}
	acme.Tools = []drivers.Tool{{Name: "orders", UID: types.UID("uid-of-acme-orders"), Backend: "openapi", ActsAs: "user",
		URL: "http://orders.acme.svc.cluster.local:9000/openapi.json", Operations: map[string]string{"get_order": "get_order", "refund": "refund"},
		API: &drivers.API{Hash: hash, Server: "http://orders.acme.svc.cluster.local:9000/v1", Calls: map[string]drivers.Call{
			"get_order": {Method: http.MethodGet, Path: "/orders/{id}"}, "refund": {Method: http.MethodPost, Path: "/orders/{id}/refund"}}}}}
	return in
}
