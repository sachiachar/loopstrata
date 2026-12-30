package loops_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"text/tabwriter"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/loops"
	readerpkg "loopstrata.org/controller/reader"
	"loopstrata.org/controller/status"
	"loopstrata.org/controller/testcluster"
)

// --- two replicas ---

// replica is one of the two, and the line between it and the API server.
type replica struct {
	ctrl.Manager
	ended  chan error
	writes atomic.Int64 // all but the Lease's and its Events
	cut    atomic.Bool  // nothing goes through any more, also not the Lease
	cutAt  atomic.Value // the path of a POST that's the last thing to go through: it's done, and the answer is lost
}

func (r *replica) between(q *http.Request, next http.RoundTripper) (*http.Response, error) {
	if r.cut.Load() {
		return nil, errors.New("the line is cut")
	}
	if q.Method != http.MethodGet && !strings.Contains(q.URL.Path, "/leases") && !strings.Contains(q.URL.Path, "/events") {
		r.writes.Add(1)
	}
	answer, err := next.RoundTrip(q)
	if at, _ := r.cutAt.Load().(string); at != "" && q.Method == http.MethodPost && q.URL.Path == at {
		r.cut.Store(true)
		if answer != nil {
			answer.Body.Close()
		}
		return nil, errors.New("the line is cut")
	}
	return answer, err
}

// newReplica starts one with all the loops of the program. It doesn't wait until it leads.
func newReplica(t *testing.T, set drivers.Set) *replica {
	t.Helper()
	r := &replica{ended: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	var err error
	if r.Manager, err = engine.New(ctx, via(r.between).Config, cluster.Settings(), set, loops.All); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); r.ended <- r.Start(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return r
}

func (r *replica) leads(t *testing.T) {
	t.Helper()
	select {
	case <-r.Elected():
	case <-time.After(40 * time.Second): // a Lease that nobody gives up lasts 15 s
		t.Fatal("it doesn't get the Lease")
	}
}

// --- what a person reads ---

// said is each resource's conditions, such as "IdentityReady False NoAnswer".
type said map[string][]string

// saidNow reads every resource of ours. One of a kind that has no loop yet says nothing.
func saidNow(t *testing.T) (said, map[string]string) {
	t.Helper()
	out, versions := said{}, map[string]string{}
	for _, kind := range v1alpha1.Kinds {
		l := kind.List.DeepCopyObject().(client.ObjectList)
		if err := cluster.Admin.List(t.Context(), l); err != nil {
			t.Fatal(err)
		}
		items, err := runtime.DefaultUnstructuredConverter.ToUnstructured(l)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range items["items"].([]any) {
			u := unstructured.Unstructured{Object: i.(map[string]any)}
			if u.GetName() == "policies-work" { // testcluster's own
				continue
			}
			name := strings.TrimPrefix(fmt.Sprintf("%T ", kind.Object), "*v1alpha1.") + u.GetName()
			versions[name], out[name] = u.GetResourceVersion(), nil
			conditions, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
			for _, c := range conditions {
				c := c.(map[string]any)
				line := fmt.Sprint(c["type"], " ", c["status"])
				if c["status"] != status.True {
					line += fmt.Sprint(" ", c["reason"])
				}
				if c["observedGeneration"] != u.GetGeneration() {
					line += " (old)"
				}
				out[name] = append(out[name], line)
			}
		}
	}
	return out, versions
}

func (s said) String() string {
	var b strings.Builder
	var none []string
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	for _, name := range slices.Sorted(maps.Keys(s)) {
		if len(s[name]) == 0 {
			none = append(none, name)
		}
		for i, line := range s[name] {
			if i > 0 {
				name = ""
			}
			fmt.Fprintln(w, name+"\t"+strings.Join(strings.SplitN(line, " ", 3), "\t"))
		}
	}
	w.Flush()
	fmt.Fprintln(&b, "No loop yet, so no status:", strings.Join(none, ", "))
	return b.String()
}

// with is the same, but for some resources.
func (s said) with(other said) said { out := maps.Clone(s); maps.Copy(out, other); return out }

// says waits until every resource says what it should, and nothing else.
func says(t *testing.T, want said) {
	t.Helper()
	// A provider that goes down is seen at the Platform's next look: a minute, and some chance.
	for end := time.Now().Add(80 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		now, _ := saidNow(t)
		if maps.EqualFunc(now, now.with(want), slices.Equal) {
			t.Logf("\n%s", now)
			return
		}
		if time.Now().After(end) {
			t.Fatalf("it says\n%s\nand not\n%s", now, want)
		}
	}
}

// tells waits until a condition of a resource of the Org acme has this in its message. `says` compares only the reason, and one reason can have
// several messages: the last one can come later, and then something is still written. This test leaves the loops' looks and the gateways' wait for
// more changes as they are: up to 30 s each. So this waits longer than both.
func tells(t *testing.T, o v1alpha1.Object, name, condition, text string) {
	t.Helper()
	testcluster.Within(t, 80*time.Second, func() error {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKey{Namespace: "acme", Name: name}, o); err != nil {
			return err
		}
		said := "nothing"
		for _, c := range o.Head().Conditions {
			if c.Type == condition {
				said = c.Message
			}
		}
		if !strings.Contains(said, text) {
			return fmt.Errorf("the %s of %s says %q, and not %q", condition, name, said, text)
		}
		return nil
	})
}

// --- the test ---

// The whole of step 2a: two replicas with all the loops of the program, and examples/acme. Only the products are stand-ins.
// `go test -run TheWhole -v ./loops` prints what each resource says at each point.
func TestTheWhole(t *testing.T) {
	n, set := acmes()
	gate := newGate()
	set["agentgateway"] = gateDriver{gate, nil}
	set["anthropic"], set["openai-compatible"] = modelService{caller{network: n}}, modelService{caller{network: n}}
	startReader(t).says(readerpkg.Answer{Found: []string{ // what Acme's orders API has
		"get_order_status", "create_return_label", "issue_refund", "list_refunds", "count_exceptions", "flag_refund", "unflag_refund", "reverse_refund"}})
	first := newReplica(t, set)
	first.leads(t)
	second := newReplica(t, set)

	for name, s := range acmeSecrets {
		putSecret(t, name, s.hosts, s.keys...)
	}
	files, err := filepath.Glob(testcluster.Root() + "/examples/acme/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no examples: %v", err)
	}
	var all []*unstructured.Unstructured
	for _, file := range files {
		docs, err := testcluster.Read(file)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, docs...)
	}
	// As Argo CD does it: what's in the Org's namespace must wait until the controller has made that.
	// The AccessPolicy goes in a later wave than its Agents and Tools, as docs/CONTROLLER.md#with-argo-cd has it. Argo CD has no health check for
	// those two kinds, so that wave doesn't wait for them. A name that isn't there when the policy is accepted gets nothing until the policy changes.
	wave := func(o *unstructured.Unstructured) int {
		switch {
		case o.GetNamespace() == "":
			return 0
		case o.GetKind() != "AccessPolicy":
			return 1
		}
		return 2
	}
	slices.SortStableFunc(all, func(a, b *unstructured.Unstructured) int { return wave(a) - wave(b) })
	for _, o := range all {
		if o.GetKind() == "Platform" { // a second Org needs a trace store of its own
			providers, _, _ := unstructured.NestedMap(o.Object, "spec", "providers")
			providers["tracing-birch"] = providers["tracing"]
			if err := unstructured.SetNestedMap(o.Object, providers, "spec", "providers"); err != nil {
				t.Fatal(err)
			}
		}
		testcluster.Eventually(t, func() error { return cluster.Git.Create(t.Context(), o) })
		t.Cleanup(func() { _ = cluster.Git.Delete(context.Background(), o) })
	}

	ready := []string{"Available True", "Ready True"}
	org := []string{"NamespaceReady True", "IdentityReady True", "SandboxesReady True", "TracesReady True", "AuditReady Unknown NotChecked", "Ready Unknown NotChecked"}
	well := said{
		"Platform default":         {"DriversFound True", "ConfigValid True", "Reachable True", "GatewaysDeployed True", "Ready True"},
		"Org acme":                 org,
		"Model claude-haiku-4-5":   ready,
		"Model claude-sonnet-5-5":  ready,
		"Model qwen3-14b-awq":      ready,
		"EgressProfile git-github": {"Valid True", "Ready True"},
		// The policy is accepted, and approves the Tool that it names. The gateway has both. It names no operation of refunds.
		"AccessPolicy default": {"Enforceable True", "Published True", "Ready True"},
		"Tool orders":          {"OperationsFound True", "Published True", "Ready True"},
		"Tool refunds":         {"OperationsFound True", "Published False NotApproved", "Ready False NotApproved"},
		// It needs the search of a Knowledge too. That kind has no loop yet, so no gateway gets the search, and the Agent waits for it.
		"Agent service-agent": {"IdentityReady True", "Granted True", "Recoverable True", "GatewaysReady Unknown Deploying", "RevisionReady Unknown Waiting",
			"GatePassed Unknown Waiting", "Ready Unknown Deploying"},
	}
	// lacks waits until the search of the Knowledge is all that the Agent waits for.
	lacks := func(t *testing.T) {
		t.Helper()
		tells(t, &v1alpha1.Agent{}, "service-agent", "Ready", "provider gateway, part tools: the live configuration doesn't have it yet: knowledge-policies.search")
	}

	// quiet checks that nobody writes while nothing changes, and gives what's there.
	quiet := func(t *testing.T) map[string]string {
		t.Helper()
		time.Sleep(time.Second) // a run that began with the last change may still end
		_, before := saidNow(t)
		api, products := first.writes.Load()+second.writes.Load(), n.login.written()+n.ate.written()
		time.Sleep(5 * time.Second)
		_, after := saidNow(t)
		if !maps.Equal(before, after) || first.writes.Load()+second.writes.Load() != api || n.login.written()+n.ate.written() != products {
			t.Errorf("wrote while nothing changed:\n%v\n%v", before, after)
		}
		return after
	}

	if !t.Run("everything is applied", func(t *testing.T) {
		says(t, well)
		// Before the policy is accepted, refunds is NotApproved too, for want of a policy.
		tells(t, &v1alpha1.Tool{}, "refunds", "Published", "the AccessPolicy in force doesn't have this Tool")
		lacks(t)
		quiet(t)
		acme := &v1alpha1.Org{}
		if err := cluster.Admin.Get(t.Context(), client.ObjectKey{Name: "acme"}, acme); err != nil {
			t.Fatal(err)
		}
		// What the AccessPolicy of examples/acme says is what the gateway's copies use.
		limits := drivers.Limits{UserRequestsPerMinute: 20, UserTokensPerDay: 1_000_000, TokensPerDay: 10_000_000}
		if got, _ := gate.rulesOf("models", "acme"); len(got.Agents) != 1 || got.Agents[0].Name != "service-agent" || got.Agents[0].Limits != limits ||
			!slices.Equal(slices.Sorted(slices.Values(got.Agents[0].Models)), []string{"claude-haiku-4-5", "qwen3-14b-awq"}) {
			t.Errorf("the gateway's part models has %+v", got.Agents)
		}
		if got := gate.live()["acme"]; !slices.Equal(got, []string{"service-agent:orders.create_return_label,orders.get_order_status"}) {
			t.Errorf("the gateway's part tools allows %v", got)
		}
		if got := n.login.get("acme"); got.mark != acme.UID || !slices.Equal(got.roles, []string{"auditor", "customer", "support_staff"}) {
			t.Errorf("its place: %+v", got)
		}
		if got := n.ate.readersOf("acme"); !slices.Equal(got, []string{marked(acme)}) {
			t.Errorf("who reads its Secrets: %v", got)
		}
		if s := tracesSecretOf(t, "acme"); s == nil || s.Labels[engine.OwnerLabel] != string(acme.UID) {
			t.Error("it has no key for its traces")
		}
		if second.writes.Load() > 0 {
			t.Error("the replica that waits wrote something")
		}
	}) {
		return
	}

	t.Run("providers go down and come back", func(t *testing.T) {
		n.set("auth.example.net", "down")
		n.set("models.internal.example.net", "down")
		says(t, well.with(said{
			"Platform default": {"DriversFound True", "ConfigValid True", "Reachable False NoAnswer", "GatewaysDeployed Unknown Waiting", "Ready False NoAnswer"},
			"Org acme": {"NamespaceReady True", "IdentityReady False NoAnswer", "SandboxesReady Unknown Waiting", "TracesReady Unknown Waiting", "AuditReady Unknown Waiting",
				"Ready False NoAnswer"},
			"Model qwen3-14b-awq": {"Available False NoAnswer", "Ready False NoAnswer"}, // and the others' provider answers
			// The Agent waits for its Org. What the gateway has stays there, so the AccessPolicy and the Tool are still Published.
			"Agent service-agent": {"IdentityReady Unknown Waiting", "Granted Unknown Waiting", "Recoverable Unknown Waiting", "GatewaysReady Unknown Waiting",
				"RevisionReady Unknown Waiting", "GatePassed Unknown Waiting", "Ready Unknown Waiting"},
		}))
		quiet(t)
		n.set("auth.example.net", "")
		n.set("models.internal.example.net", "")
		says(t, well)
		lacks(t)
	})

	t.Run("the leader is lost in the middle", func(t *testing.T) {
		before := quiet(t)
		restarts, models, tools := n.ate.restartsNow(), gate.deployed("models"), gate.deployed("tools")
		// It makes the new Org's namespace, and never knows that it did.
		first.cutAt.Store("/api/v1/namespaces")
		birch := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "birch"}, Spec: v1alpha1.OrgSpec{Roles: []string{"a", "b"}, Use: &v1alpha1.OrgUse{Traces: "tracing-birch"}}}
		put(t, cluster.Git, birch)
		testcluster.Eventually(t, func() error {
			if !first.cut.Load() {
				return errors.New("the leader makes no namespace")
			}
			return nil
		})
		second.leads(t)
		// It has no audit, so nothing is left to judge.
		says(t, well.with(said{"Org birch": {"NamespaceReady True", "IdentityReady True", "SandboxesReady True", "TracesReady True", "AuditReady True", "Ready True"}}))
		select {
		case err := <-first.ended:
			first.ended <- err
			if err == nil {
				t.Error("the first lost its Lease, and ended as if it was asked to")
			}
		case <-time.After(20 * time.Second):
			t.Error("the first lost its Lease, and goes on")
		}

		// The new leader looked at everything again, and left alone what was right. The gateway's configuration has each Org, so the new one needs a
		// deploy, and the Platform says so meanwhile.
		after := quiet(t)
		delete(after, "Org birch")
		delete(before, "Platform default")
		delete(after, "Platform default")
		if !maps.Equal(before, after) {
			t.Errorf("wrote what hadn't changed:\n%v\n%v", before, after)
		}
		if got := n.login.get(birch.Name); got.mark != birch.UID || !slices.Equal(got.roles, []string{"a", "b"}) {
			t.Errorf("its place: %+v", got)
		}
		if got := n.ate.readersOf(birch.Name); !slices.Equal(got, []string{marked(birch)}) {
			t.Errorf("who reads its Secrets: %v", got)
		}
		if got := n.ate.restartsNow() - restarts; got != 1 {
			t.Errorf("%d restarts for one new Org", got)
		}
		if m, tl := gate.deployed("models")-models, gate.deployed("tools")-tools; m != 1 || tl != 1 {
			t.Errorf("%d deploys of the models and %d of the tools for one new Org", m, tl)
		}
		if got := gate.live(); len(got["acme"]) != 1 || len(got["birch"]) != 0 {
			t.Errorf("the gateway's part tools allows %v", got)
		}
		namespaces := &corev1.NamespaceList{}
		if err := cluster.Admin.List(t.Context(), namespaces, client.MatchingLabels{engine.OwnerLabel: string(birch.UID)}); err != nil || len(namespaces.Items) != 1 {
			t.Errorf("%d namespaces, %v", len(namespaces.Items), err)
		}
	})
}
