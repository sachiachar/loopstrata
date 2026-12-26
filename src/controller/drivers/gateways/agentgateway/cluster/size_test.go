package cluster

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/gateways/agentgateway"
	"loopstrata.org/controller/engine"
)

// askGateway is how long the loop gives a deploy: loops/gateways.go.
const askGateway = 20 * time.Second

// With many objects, an Org's routes go in the first deploy without it, in the time that the loop gives. The rest may need more deploys: each goes
// on where the last one stopped. OBJECTS=16000 tries it with more.
func TestAnOrgLeavesAGatewayWithManyObjects(t *testing.T) {
	install(t)
	objects := 4000
	if n, err := strconv.Atoi(os.Getenv("OBJECTS")); err == nil {
		objects = n
	}
	const models = 20
	p := provider(80)
	p.Name = "many"
	to := *cluster.Config
	to.QPS = -1 // the program's client has no limit of its own either: controller-runtime takes it away
	kube, err := client.New(&to, client.Options{Scheme: engine.Scheme()})
	if err != nil {
		t.Fatal(err)
	}
	d := agentgateway.New(kube)
	in := drivers.Accepted{Part: "models"}
	var names []string
	for i := range models {
		m := accepted("models").Models[0]
		m.Name, m.UID, m.Service.Auth = fmt.Sprintf("model-%02d", i), types.UID(fmt.Sprintf("model-uid-%02d", i)), "none"
		in.Models, names = append(in.Models, m), append(names, m.Name)
	}
	for i := range objects / 2 / models { // a policy and a route for each Model of each Org
		o := accepted("models").Orgs[0]
		o.Org = drivers.Org{Name: fmt.Sprintf("org-%04d", i), UID: types.UID(fmt.Sprintf("uid-%04d", i))}
		o.Agents = []drivers.Rights{{Name: "a", UID: "agent-uid", Client: "agent-a", Models: names}}
		in.Orgs = append(in.Orgs, o)
	}
	deploy := func(in drivers.Accepted) error {
		r, err := d.Render(p, in)
		if err != nil || len(r.Left) > 0 {
			t.Fatalf("%v %+v", err, r.Left)
		}
		ctx, cancel := context.WithTimeout(t.Context(), askGateway)
		defer cancel()
		start := time.Now()
		err = d.Deploy(ctx, p, r)
		t.Logf("%d Orgs: %v, %v", len(in.Orgs), time.Since(start).Round(10*time.Millisecond), err)
		return err
	}
	finish := func(in drivers.Accepted, err error) {
		t.Helper()
		for tries := 1; err != nil; tries++ {
			if reason(err) != "NoAnswer" || tries == 10 {
				t.Fatalf("after %d deploys: %v", tries, err)
			}
			err = deploy(in)
		}
	}
	of := func(org string) (n int) {
		for name := range there(t, "HTTPRoute") {
			if strings.HasPrefix(name, "many.models."+org) {
				n++
			}
		}
		return n
	}
	finish(in, deploy(in))
	if n := of(""); n != len(in.Orgs)*(models+1) {
		t.Fatalf("%d routes are there", n)
	}
	if err := deploy(in); err != nil {
		t.Errorf("the same again: %v", err)
	}

	left := in.Orgs[0].Org.Name
	in.Orgs = in.Orgs[1:]
	err = deploy(in)
	if n := of(left); n > 0 {
		t.Errorf("%d of its routes are still there after one deploy", n)
	}
	finish(in, err)
	if n := of(""); n != len(in.Orgs)*(models+1) {
		t.Errorf("%d routes are there at the end", n)
	}

	none := drivers.Accepted{Part: "models"} // the other tests see an empty gateway
	finish(none, deploy(none))
	if n := of(""); n > 0 {
		t.Errorf("%d routes are left when no Org uses the gateway", n)
	}
}
