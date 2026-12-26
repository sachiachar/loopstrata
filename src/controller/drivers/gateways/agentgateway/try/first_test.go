package try

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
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
//   - `late`: a new Tool, while the issuer gives its keys only after 3 s.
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
