package cluster

import (
	"context"
	"slices"
	"sync"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/gateways/agentgateway"
)

// noted is a client that notes each write.
type noted struct {
	client.Client
	mu     sync.Mutex // the driver writes several objects at the same time
	writes []string
}

func (n *noted) note(verb string, o client.Object) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.writes = append(n.writes, verb+" "+o.GetObjectKind().GroupVersionKind().Kind+" "+o.GetName())
}

func (n *noted) Create(ctx context.Context, o client.Object, opts ...client.CreateOption) error {
	n.note("create", o)
	return n.Client.Create(ctx, o, opts...)
}

func (n *noted) Update(ctx context.Context, o client.Object, opts ...client.UpdateOption) error {
	n.note("update", o)
	return n.Client.Update(ctx, o, opts...)
}

func (n *noted) Patch(ctx context.Context, o client.Object, p client.Patch, opts ...client.PatchOption) error {
	n.note("patch", o)
	return n.Client.Patch(ctx, o, p, opts...)
}

func (n *noted) Delete(ctx context.Context, o client.Object, opts ...client.DeleteOption) error {
	n.note("delete", o)
	return n.Client.Delete(ctx, o, opts...)
}

// The API server fills in fields that a spec leaves out. If the driver leaves out one of them, it sees a difference each time, and sends and logs
// an update that changes nothing.
func TestTheSameConfigurationWritesNothing(t *testing.T) {
	install(t)
	p := provider(80)
	p.Name = "unchanged"
	p.Config["counter"] = map[string]any{"namespace": "loopstrata-counter", "service": "ratelimit", "port": int64(8081)}
	for _, part := range []string{"models", "tools"} {
		t.Run(part, func(t *testing.T) {
			in := accepted(part)
			if part == "models" {
				in.Orgs[0].Needs, in.Orgs[0].TokensPerDay = []string{"budgets", "rate-limits"}, 1000
				in.Orgs[0].Agents[0].Limits = drivers.Limits{UserRequestsPerMinute: 20}
			}
			n := &noted{Client: cluster.Controller}
			d := agentgateway.New(n)
			r, err := d.Render(p, in)
			if err != nil || len(r.Left) > 0 {
				t.Fatalf("%v %+v", err, r.Left)
			}
			if err := d.Deploy(t.Context(), p, r); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"unchanged." + part + ".acme", "unchanged." + part + ".globex"} { // those that Live asks
				if !slices.Contains(n.writes, "create HTTPRoute "+name) {
					t.Errorf("no route %s: %v", name, n.writes)
				}
			}
			n.writes = nil
			if err := d.Deploy(t.Context(), p, r); err != nil {
				t.Fatal(err)
			}
			if len(n.writes) > 0 {
				t.Errorf("the same configuration was written again: %q", n.writes)
			}
		})
	}
}
