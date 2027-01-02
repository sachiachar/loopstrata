package loops_test

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/status"
	"loopstrata.org/controller/testcluster"
)

// --- a stand-in for a gateway ---

// gate is a gateway's product: what was deployed, and which configuration its two copies use. It outlives a controller.
type gate struct {
	mu        sync.Mutex
	rendered  map[string]drivers.Accepted // what each configuration has, by its hash
	sent      map[string]string           // the newest deploy of each part
	has       map[string]string           // the configuration that the copies use, by part
	deploys   []string                    // `<part> <hash>`, in order
	refused   []drivers.Accepted          // each configuration that Render or Deploy refused, in order
	asked     int                         // the calls to Live
	lag       bool                        // the copies keep what they had
	slow      string                      // the copies keep what they had in this part
	salt      string                      // Render makes another configuration of the same input, as another version of a driver can
	hangs     time.Duration               // Live takes this long
	cut       string                      // copy two is cut off, and keeps this configuration of the part tools. Copy one goes on
	more      int                         // this many healthy copies more than two
	unknown   time.Duration               // if not 0, the driver can't tell what a copy uses, and says to wait this long
	foreign   string                      // a configuration of the part tools that one copy uses, and the controller didn't deploy. A deploy replaces it
	refuses   string                      // Deploy fails for a configuration that grants an agent of this name
	breaks    string                      // Render fails for one that does
	refuseAll bool                        // Deploy fails for each configuration
	again     int                         // Deploy says "try again" this many more times
	down      bool                        // Check fails: the provider isn't ready
	fails     map[string]string           // the Tools that don't go live, as `Tool <org>/<tool>`, with the reason. Nobody reaches one
	keyless   string                      // an Org whose issuer gave no keys, so none of its Models goes live
	clings    bool                        // such a Tool still answers as it did before, so the driver can't name it yet
	names     []drivers.Left              // what Live names besides, whether it's right or not
	serves    map[string]drivers.Tool     // what answers for each Tool, as each has a process of its own
	modelAt   string                      // ModelAt gives this address
	toolsAt   string                      // ToolsAt gives this address
	leaves    bool                        // Render leaves out each Tool, as agentgateway's driver does with openapi Tools, and hashes only the rest
	keys      bool                        // Render leaves out a Tool that says it has a key, if the key isn't there, as agentgateway's driver does
	drops     bool                        // Render leaves out each Org, as agentgateway's driver does if an Org has limits and there's no counter
}

func newGate() *gate {
	return &gate{rendered: map[string]drivers.Accepted{}, sent: map[string]string{}, has: map[string]string{}, fails: map[string]string{}, serves: map[string]drivers.Tool{}}
}

func (g *gate) set(change func(*gate)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	change(g)
}

func (g *gate) deployed(part string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(slices.DeleteFunc(slices.Clone(g.deploys), func(d string) bool { return !strings.HasPrefix(d, part+" ") }))
}

// refusedIn is each configuration of a part that was refused, in order.
func (g *gate) refusedIn(part string) []drivers.Accepted {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(g.refused), func(a drivers.Accepted) bool { return a.Part != part })
}

// live is what the copies allow in the part tools: for each Org, each agent and its operations.
func (g *gate) live() map[string][]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := allows(g.rendered[g.has["tools"]])
	for org, agents := range out {
		for i, a := range agents {
			name, ops, _ := strings.Cut(a, ":")
			agents[i] = name + ":" + strings.Join(slices.DeleteFunc(strings.Split(ops, ","), func(op string) bool {
				tool, _, _ := strings.Cut(op, ".")
				what := "Tool " + org + "/" + tool
				_, answers := g.serves[what]
				return g.fails[what] != "" && !answers
			}), ",")
		}
	}
	return out
}

// starts gives each Tool of the part tools the process that the copies' configuration asks for. One that fails has none, or still its earlier one.
// It says which Tools don't go live, and whether one of them still answers. Call it with the lock.
func (g *gate) starts() (left []drivers.Left, still bool) {
	now := map[string]drivers.Tool{}
	for _, o := range g.rendered[g.has["tools"]].Orgs {
		for _, tl := range o.Tools {
			what := "Tool " + o.Org.Name + "/" + tl.Name
			if g.fails[what] == "" {
				now[what] = tl
				continue
			}
			if was, there := g.serves[what]; there && g.clings {
				now[what], still = was, true
			}
			left = append(left, drivers.Left{What: what, Reason: g.fails[what], Message: "the stand-in's own words"})
		}
	}
	g.serves = now
	return append(left, g.names...), still
}

// served is what answers for an Org's Tool orders.
func (g *gate) served(org string) (drivers.Tool, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	tl, is := g.serves["Tool "+org+"/orders"]
	return tl, is
}

// allows is what a configuration allows: for each Org, each agent and its operations.
func allows(in drivers.Accepted) map[string][]string {
	out := map[string][]string{}
	for _, o := range in.Orgs {
		out[o.Org.Name] = nil
		for _, a := range o.Agents {
			out[o.Org.Name] = append(out[o.Org.Name], a.Name+":"+strings.Join(a.Operations, ","))
		}
	}
	return out
}

// rulesOf is an Org's rules in the configuration of a part that the copies use.
func (g *gate) rulesOf(part, org string) (drivers.Rules, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, o := range g.rendered[g.has[part]].Orgs {
		if o.Org.Name == org {
			return o, true
		}
	}
	return drivers.Rules{}, false
}

func grants(in drivers.Accepted, agent string) bool {
	for _, o := range in.Orgs {
		if agent != "" && slices.ContainsFunc(o.Agents, func(a drivers.Rights) bool { return a.Name == agent }) {
			return true
		}
	}
	return false
}

type gateDriver struct {
	*gate
	fuse *fuse
}

var _ drivers.Addresses = gateDriver{}

func (d gateDriver) ModelAt(p drivers.Provider, org string, m drivers.Model) (string, string, error) {
	if d.modelAt != "" {
		return "chat/completions", d.modelAt, nil
	}
	return "chat/completions", "https://" + p.Name + ".example.net/models/" + org + "/" + m.Name + "/v1/chat/completions", nil
}

func (d gateDriver) ToolsAt(p drivers.Provider, org string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.toolsAt != "" {
		return d.toolsAt, nil
	}
	return "https://" + p.Name + ".example.net/tools/" + org, nil
}

func (gateDriver) Hosts(drivers.Provider) []string { return nil }

func (d gateDriver) Check(context.Context, drivers.Provider) error {
	d.mu.Lock()
	down := d.down
	d.mu.Unlock()
	if d.fuse.isBurnt() {
		return drivers.TryAgain("the stand-in doesn't answer")
	}
	if down {
		return drivers.Refused("the gateway's API server refuses the credential")
	}
	return nil
}

// Render hashes its input: the same input gives the same configuration.
func (d gateDriver) Render(_ drivers.Provider, in drivers.Accepted) (drivers.Rendered, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if grants(in, d.breaks) {
		d.refused = append(d.refused, in)
		return drivers.Rendered{}, &drivers.Error{Reason: "NotSupported", Message: "the configuration is too large"}
	}
	// Each Tool of an OpenAPI document comes with the one that its hash names, whatever the test is about. An MCP Tool has none.
	for _, o := range in.Orgs {
		for _, tl := range o.Tools {
			if tl.Backend == "mcp" {
				if tl.API != nil {
					return drivers.Rendered{}, &drivers.Error{Reason: "WrongPart", Message: "the MCP Tool " + tl.Name + " has an API"}
				}
				continue
			}
			if tl.API == nil {
				return drivers.Rendered{}, &drivers.Error{Reason: "WrongPart", Message: "the Tool " + tl.Name + " has no API"}
			}
			if sum := sha256.Sum256(in.Documents[tl.API.Hash]); hex.EncodeToString(sum[:]) != tl.API.Hash {
				return drivers.Rendered{}, &drivers.Error{Reason: "WrongPart", Message: "the document of " + tl.Name + " isn't there"}
			}
		}
	}
	var left []drivers.Left
	if d.leaves && in.Part == "tools" {
		in.Orgs = slices.Clone(in.Orgs)
		for i, o := range in.Orgs {
			for _, tl := range o.Tools {
				left = append(left, drivers.Left{What: "Tool " + o.Org.Name + "/" + tl.Name, Reason: "NotSupported", Message: "the stand-in serves no openapi Tools"})
			}
			in.Orgs[i] = drivers.Rules{Org: o.Org, Token: o.Token}
		}
	}
	if d.keys && in.Part == "tools" {
		in.Orgs = slices.Clone(in.Orgs)
		for i, o := range in.Orgs {
			in.Orgs[i].Tools = slices.DeleteFunc(slices.Clone(o.Tools), func(tl drivers.Tool) bool {
				there := slices.ContainsFunc(in.ToolKeys, func(k drivers.ToolKey) bool { return k.Tool == tl.UID && k.Credential.Has(k.Key) })
				if !tl.Credential || there {
					return false
				}
				left = append(left, drivers.Left{What: "Tool " + o.Org.Name + "/" + tl.Name, Reason: "CredentialMissing", Message: "the stand-in has no key for it"})
				return true
			})
		}
	}
	if d.drops {
		for _, o := range in.Orgs {
			left = append(left, drivers.Left{What: "Org " + o.Org.Name, Reason: "NotSupported", Message: "the stand-in has no counter"})
		}
		in.Orgs = nil
	}
	if len(in.Orgs) == 0 {
		in = drivers.Accepted{Part: in.Part} // without rights, it's always the same configuration
	}
	b, err := json.Marshal(in)
	if err != nil {
		return drivers.Rendered{}, err
	}
	sum := sha256.Sum256(append(b, d.salt...))
	r := drivers.Rendered{Part: in.Part, Config: b, Hash: "1-" + hex.EncodeToString(sum[:8]), Left: left}
	d.rendered[r.Hash] = in
	return r, nil
}

func (d gateDriver) Deploy(_ context.Context, _ drivers.Provider, r drivers.Rendered) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fuse.isBurnt() {
		return drivers.TryAgain("the stand-in doesn't answer")
	}
	if d.again > 0 {
		d.again--
		return drivers.TryAgain("the gateway's API server is busy")
	}
	if d.refuseAll || grants(d.rendered[r.Hash], d.refuses) {
		d.refused = append(d.refused, d.rendered[r.Hash])
		return drivers.Refused("the gateway refuses the configuration")
	}
	if !d.fuse.write(func() {
		d.deploys, d.sent[r.Part] = append(d.deploys, r.Part+" "+r.Hash), r.Hash
		if r.Part == "tools" {
			d.foreign = ""
		}
	}) {
		return drivers.TryAgain("the answer was lost")
	}
	return nil
}

func (d gateDriver) Live(ctx context.Context, _ drivers.Provider, want drivers.Rendered) (drivers.Live, error) {
	d.mu.Lock()
	hangs := d.hangs
	d.mu.Unlock()
	if hangs > 0 {
		select {
		case <-time.After(hangs):
		case <-ctx.Done():
			return drivers.Live{}, ctx.Err()
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fuse.isBurnt() {
		return drivers.Live{}, drivers.TryAgain("the stand-in doesn't answer")
	}
	d.asked++
	if !d.lag && want.Part != d.slow {
		d.has[want.Part] = d.sent[want.Part]
	}
	if d.unknown > 0 {
		return drivers.Live{Has: "unknown", Wait: d.unknown}, nil
	}
	other := d.has[want.Part]
	if want.Part == "tools" {
		other = cmp.Or(d.foreign, d.cut, other)
	}
	l := drivers.Live{Has: "all", Copies: []drivers.Copy{{Name: "one", Hash: d.has[want.Part]}, {Name: "two", Hash: other}}}
	for i := range d.more {
		l.Copies = append(l.Copies, drivers.Copy{Name: fmt.Sprintf("more-%d", i), Hash: d.has[want.Part]})
	}
	for _, c := range l.Copies {
		if c.Hash != want.Hash {
			l.Has = "some"
		}
	}
	if want.Part == "tools" {
		left, still := d.starts()
		if l.Left = left; still {
			l.Has = "some"
		}
	}
	if want.Part == "models" && d.keyless != "" && l.Has == "all" {
		models := map[string]bool{}
		for _, o := range d.rendered[want.Hash].Orgs {
			for _, a := range o.Agents {
				for _, m := range a.Models {
					if o.Org.Name == d.keyless && !models[m] {
						models[m] = true
						l.Left = append(l.Left, drivers.Left{What: "Model " + o.Org.Name + "/" + m, Reason: "KeysMissing", Message: "the stand-in's own words"})
					}
				}
			}
		}
	}
	return l, nil
}

// looksAgain waits until the loop has asked the gateway n more times which configuration it uses.
func looksAgain(t *testing.T, g *gate, n int) {
	t.Helper()
	g.mu.Lock()
	from := g.asked
	g.mu.Unlock()
	testcluster.Eventually(t, func() error {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.asked < from+n {
			return fmt.Errorf("the loop asked %d times, not %d", g.asked-from, n)
		}
		return nil
	})
}

// noTokens is an identity driver without Token.
type noTokens struct{ drivers.Identity }

// service is a stand-in for a model service. It needs nothing. Its address is the provider's url, unless it has one of its own.
type service struct{ fixed string }

func (service) Hosts(drivers.Provider) []string               { return nil }
func (service) Check(context.Context, drivers.Provider) error { return nil }
func (s service) Address(p drivers.Provider) string {
	if p.Credential.Has("api-key") {
		panic("a credential that the driver doesn't need")
	}
	return cmp.Or(s.fixed, p.URL)
}

// --- what these tests use ---

// gatewayDrivers is the stand-ins for identity and for the gateway, and for a model service. The fuse can be nil.
func gatewayDrivers(g *gate, f *fuse) drivers.Set {
	login := loginDriver{&login{places: map[string]place{}}, f}
	return drivers.Set{"keycloak": login, "agentgateway": gateDriver{g, f}, "openai-compatible": service{}, "anthropic": service{fixed: fixedAddress}}
}

// fixedAddress is that of the stand-in for a model service that needs no url.
const fixedAddress = "https://fixed.models.example.net"

// gatewayPlatform is a Platform whose gateways are the stand-in, until the test ends. The gateways' records go too. Call it before the
// test starts a controller.
func gatewayPlatform(t *testing.T, change ...func(*v1alpha1.Platform)) *v1alpha1.Platform {
	t.Helper()
	t.Cleanup(func() {
		l := &corev1.ConfigMapList{}
		if err := cluster.Admin.List(context.Background(), l, client.InNamespace(testcluster.Namespace), client.HasLabels{"loopstrata.org/gateway"}); err != nil {
			t.Error(err)
		}
		for i := range l.Items {
			if err := client.IgnoreNotFound(cluster.Admin.Delete(context.Background(), &l.Items[i])); err != nil {
				t.Error(err)
			}
		}
	})
	putSecret(t, "login", "auth.example.net", "client-id", "client-secret")
	p := &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.PlatformSpec{
		Use: v1alpha1.PlatformUse{Identity: "login", Models: "gw", Tools: "gw"},
		Providers: map[string]v1alpha1.Provider{
			"login": {Driver: "keycloak", URL: "https://auth.example.net", Credential: &v1alpha1.Secret{Name: "login"}},
			"gw":    {Driver: "agentgateway", URL: "https://gw.example.net"},
		}}}
	for _, c := range change {
		c(p)
	}
	put(t, cluster.Git, p)
	return p
}

// writeStatus writes a status that no loop of these tests writes.
func writeStatus(t *testing.T, o client.Object) {
	t.Helper()
	if err := cluster.Status.Status().Update(t.Context(), o); err != nil {
		t.Fatal(err)
	}
}

// gatewayOrg is an Org with its namespace and its place at the identity provider, as the Org's loop would make them.
func gatewayOrg(t *testing.T, name string, use *v1alpha1.OrgUse) *v1alpha1.Org {
	t.Helper()
	put(t, cluster.Admin, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
	return orgIn(t, name, use)
}

// orgIn is an Org in a namespace that's there, with its place at the identity provider.
func orgIn(t *testing.T, name string, use *v1alpha1.OrgUse) *v1alpha1.Org {
	t.Helper()
	o := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.OrgSpec{Roles: []string{"customer"}, Use: use}}
	put(t, cluster.Git, o)
	o.Status = v1alpha1.OrgStatus{StatusHead: v1alpha1.StatusHead{ObservedGeneration: o.Generation}, Namespace: name, Scopes: map[string]string{"identity": "org/" + name}}
	writeStatus(t, o)
	return o
}

// gatewayAgent is an Agent with an identity client.
func gatewayAgent(t *testing.T, o *v1alpha1.Org, name string) *v1alpha1.Agent {
	t.Helper()
	a := &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: o.Name}, Spec: v1alpha1.AgentSpec{Image: "registry.example.net/agent@sha256:" + strings.Repeat("a", 64)}}
	put(t, cluster.Git, a)
	a.Status.IdentityClient = name + "-client"
	writeStatus(t, a)
	return a
}

// gatewayTool is a Tool `orders` whose two operations were found.
func gatewayTool(t *testing.T, o *v1alpha1.Org) *v1alpha1.Tool {
	t.Helper()
	tl := newTool(o.Name, "orders", "https://orders.example.net/openapi.json")
	put(t, cluster.Git, tl)
	toolStatus(t, tl, []string{"get_order", "issue_refund"}, true)
	return tl
}

// grant writes policy-<org> as the AccessPolicy's loop does when it accepts a policy: what each agent is granted, and the uids of the
// agents and the Tool. The role customer may use each operation.
func grant(t *testing.T, o *v1alpha1.Org, tl *v1alpha1.Tool, agents []*v1alpha1.Agent, given map[string][]string) {
	t.Helper()
	named, roles := map[string]any{}, map[string]any{}
	for agent, ops := range given {
		named[agent] = map[string]any{"tools": ops}
		for _, op := range ops {
			roles[op] = []string{"customer"}
		}
	}
	policy(t, o, tl, agents, map[string]any{"agents": named, "roles": roles}, nil)
}

// policy writes policy-<org> with this spec, the uids of the agents and the Tool, and the Tool's operations. change can change
// the record first.
func policy(t *testing.T, o *v1alpha1.Org, tl *v1alpha1.Tool, agents []*v1alpha1.Agent, spec map[string]any, change func(record map[string]any)) {
	t.Helper()
	uids := map[string]any{}
	for _, a := range agents {
		uids[a.Name] = a.UID
	}
	operations := map[string]any{}
	for op, about := range tl.Spec.Operations {
		name := cmp.Or(about.BackendName, op)
		operations[op] = map[string]any{"effect": about.Effect, "backendName": name, "method": "GET", "path": "/" + name}
	}
	record := map[string]any{"format": 1, "orgUid": o.UID, "hash": "1-0000000000000000", "agents": uids,
		"tools": map[string]any{tl.Name: map[string]any{"uid": tl.UID, "host": "orders.example.net", "server": theServer, "actsAs": cmp.Or(tl.Spec.ActsAs, "user"), "operations": operations}}, "spec": spec}
	if change != nil {
		change(record)
	}
	putPolicy(t, o.Name, record)
}

func putPolicy(t *testing.T, org string, record any) {
	t.Helper()
	b, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	cm, key := &corev1.ConfigMap{}, types.NamespacedName{Namespace: testcluster.Namespace, Name: "policy-" + org}
	o := &v1alpha1.Org{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Name: org}, o); err != nil {
		t.Fatal(err)
	}
	mark := map[string]string{engine.OwnerLabel: string(o.UID)}
	if err := cluster.Admin.Get(t.Context(), key, cm); apierrors.IsNotFound(err) {
		put(t, cluster.Admin, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace, Labels: mark}, Data: map[string]string{"record": string(b)}})
		return
	} else if err != nil {
		t.Fatal(err)
	}
	cm.Labels, cm.Data = mark, map[string]string{"record": string(b)}
	if err := cluster.Admin.Update(t.Context(), cm); err != nil {
		t.Fatal(err)
	}
}

// gatewaysAre waits until the Platform's GatewaysDeployed is so, and gives its message.
func gatewaysAre(t *testing.T, is, reason string) string {
	t.Helper()
	return becomes(t, &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}}, "GatewaysDeployed", is, reason)
}

// gatewaysSay waits until GatewaysDeployed is so, with these words in its message.
func gatewaysSay(t *testing.T, is, reason, words string) {
	t.Helper()
	p := &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}}
	testcluster.Eventually(t, func() error {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(p), p); err != nil {
			return err
		}
		if c := conditionOf(p, "GatewaysDeployed"); c.Status != is || c.Reason != reason || !strings.Contains(c.Message, words) {
			return fmt.Errorf("GatewaysDeployed is %+v", c)
		}
		return nil
	})
}

// liveIs waits until the copies allow this, and nothing else.
func liveIs(t *testing.T, g *gate, want map[string][]string) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		if got := g.live(); !maps.EqualFunc(got, want, slices.Equal) {
			return fmt.Errorf("the copies allow %v, and not %v", got, want)
		}
		return nil
	})
}

// deploysAre waits until the part tools had this many deploys.
func deploysAre(t *testing.T, g *gate, n int) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		if got := g.deployed("tools"); got != n {
			return fmt.Errorf("%d deploys, not %d", got, n)
		}
		return nil
	})
}

// recordOf is a record of the gateways' loop.
func recordOf(t *testing.T, name string) (map[string]any, map[string]string) {
	t.Helper()
	cm := &corev1.ConfigMap{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: testcluster.Namespace, Name: name}, cm); err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(cm.Data["record"]), &out); err != nil {
		t.Fatal(err)
	}
	return out, cm.Labels
}

func field(v any, path ...string) any {
	for _, p := range path {
		m, _ := v.(map[string]any)
		v = m[p]
	}
	return v
}

// inConfiguration is the hash of the gateway's configuration, live or deploying, that has the Org's live rules, as the records say. It's empty if
// it doesn't have them.
func inConfiguration(t *testing.T, o *v1alpha1.Org, part, which string) string {
	t.Helper()
	r, _ := recordOf(t, "live-"+o.Name+"--gw")
	gw, _ := recordOf(t, "live--gw")
	given, _ := field(r, "parts", part, "live", "hash").(string)
	hash, _ := field(gw, "parts", part, which, "hash").(string)
	if given == "" || (given != hash && field(gw, "parts", part, which, "kept", string(o.UID)) != given) {
		return ""
	}
	return hash
}

// world is an Org with two agents, helper and rogue, and the Tool orders. The policy grants helper to get an order.
type world struct {
	org    *v1alpha1.Org
	tool   *v1alpha1.Tool
	agents []*v1alpha1.Agent
}

func newWorld(t *testing.T, name string) world {
	t.Helper()
	return newWorldUsing(t, name, nil)
}

// newWorldUsing is a world whose Org has its own `use`.
func newWorldUsing(t *testing.T, name string, use *v1alpha1.OrgUse) world {
	t.Helper()
	o := gatewayOrg(t, name, use)
	w := world{org: o, tool: gatewayTool(t, o), agents: []*v1alpha1.Agent{gatewayAgent(t, o, "helper"), gatewayAgent(t, o, "rogue")}}
	w.grant(t, map[string][]string{"helper": {"orders.get_order"}})
	return w
}

func (w world) grant(t *testing.T, given map[string][]string) {
	t.Helper()
	grant(t, w.org, w.tool, w.agents, given)
}

// --- the tests ---

// The gateway gets the rights that the policies give. The records then say what's live, with no secret, and belong to the Org. To look
// again deploys nothing, and neither does a change that the configuration doesn't have.
//
// Rule: docs/CONTROLLER.md#gateways
func TestAGatewayIsDeployedAndGoesLive(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-live")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	gatewaysAre(t, "True", "GatewaysDeployed")
	liveIs(t, g, map[string][]string{"gw-live": {"helper:orders.get_order"}})

	// The records say what's live, and carry no secret.
	g.mu.Lock()
	hash := g.has["tools"]
	g.mu.Unlock()
	org, labels := recordOf(t, "live-gw-live--gw")
	if field(org, "parts", "tools", "live", "hash") != hash || field(org, "parts", "tools", "deploying") != nil || field(org, "orgUid") != string(w.org.UID) {
		t.Errorf("the Org's record: %v", org)
	}
	if labels["loopstrata.org/owner"] != string(w.org.UID) || labels["loopstrata.org/gateway"] != "gw" {
		t.Errorf("its labels: %v", labels)
	}
	ref, _ := field(org, "parts", "tools", "live", "policy").(string)
	if spec := field(org, "policies", ref, "spec"); spec == nil || field(org, "newest") != ref {
		t.Errorf("it doesn't have the policy in force: %v", org)
	}
	gw, _ := recordOf(t, "live--gw")
	if field(gw, "parts", "tools", "live", "hash") != hash || field(gw, "parts", "tools", "deploying") != nil {
		t.Errorf("the gateway's record: %v", gw)
	}

	// To look again deploys nothing. A change that the configuration doesn't have deploys nothing either.
	edit(t, w.org, func(o *v1alpha1.Org) { o.Spec.DisplayName = "Again" })
	looksAgain(t, g, 5)
	if n := g.deployed("tools"); n != 1 {
		t.Errorf("%d deploys for one configuration", n)
	}
	gatewaysAre(t, "True", "GatewaysDeployed")
}

// keysAre checks the names in one object of a record.
func keysAre(t *testing.T, where string, v any, want ...string) {
	t.Helper()
	m, _ := v.(map[string]any)
	if got := slices.Sorted(maps.Keys(m)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Errorf("%s has the names %v, and not %v", where, got, want)
	}
}

// goNames finds names that start with a capital letter, as Go's names do, outside the policy record that the AccessPolicy's loop wrote.
func goNames(v any, path string) []string {
	var out []string
	switch v := v.(type) {
	case map[string]any:
		for k, inner := range v {
			if k == "policies" {
				continue
			}
			if k != "" && k[0] >= 'A' && k[0] <= 'Z' {
				out = append(out, path+"."+k)
			}
			out = append(out, goNames(inner, path+"."+k)...)
		}
	case []any:
		for i, inner := range v {
			out = append(out, goNames(inner, fmt.Sprintf("%s[%d]", path, i))...)
		}
	}
	return out
}

// The records live-<org>--<provider> and live--<provider> have the format that docs/CONTROLLER.md#what-it-stores gives.
//
// Rule: docs/CONTROLLER.md#what-it-stores
func TestTheGatewaysRecordsHaveAFixedFormat(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-format")
	edit(t, w.tool, func(o *v1alpha1.Tool) {
		op := o.Spec.Operations["get_order"]
		op.Description = new("One order.")
		o.Spec.Operations["get_order"] = op
	})
	toolStatus(t, w.tool, []string{"get_order", "issue_refund"}, true) // for the new generation
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	gatewaysAre(t, "True", "GatewaysDeployed")
	liveIs(t, g, map[string][]string{"gw-format": {"helper:orders.get_order"}})

	org, _ := recordOf(t, "live-gw-format--gw")
	keysAre(t, "the Org's record", org, "format", "orgUid", "provider", "policies", "newest", "parts")
	ref, _ := field(org, "parts", "tools", "live", "policy").(string)
	if policies, _ := org["policies"].(map[string]any); len(policies) != 1 || policies[ref] == nil || field(org, "parts", "models", "live", "policy") != ref {
		t.Errorf("the record doesn't have the policy once, by the hash that each part names: %v", org)
	}
	keysAre(t, "parts.tools", field(org, "parts", "tools"), "live")
	keysAre(t, "parts.tools.live", field(org, "parts", "tools", "live"), "hash", "policy", "rules", "full")
	rules := field(org, "parts", "tools", "live", "rules")
	keysAre(t, "rules", rules, "org", "token", "agents", "roles", "tools")
	keysAre(t, "rules.org", field(rules, "org"), "name", "uid")
	keysAre(t, "rules.token", field(rules, "token"), "issuer", "keys", "audience", "agent", "roles")
	agents, _ := field(rules, "agents").([]any)
	tools, _ := field(rules, "tools").([]any)
	if len(agents) != 1 || len(tools) != 1 {
		t.Fatalf("rules: %v", rules)
	}
	keysAre(t, "rules.agents[0]", agents[0], "name", "uid", "client", "operations")
	keysAre(t, "rules.tools[0]", tools[0], "name", "uid", "backend", "url", "actsAs", "operations", "description", "descriptions", "api")
	if bad := goNames(org, "record"); len(bad) > 0 {
		t.Errorf("the Org's record has Go's names: %v", bad)
	}

	gw, _ := recordOf(t, "live--gw")
	keysAre(t, "the gateway's record", gw, "format", "provider", "parts")
	keysAre(t, "parts.tools", field(gw, "parts", "tools"), "target", "live", "deployed")
	keysAre(t, "parts.tools.target", field(gw, "parts", "tools", "target"), "driver", "url", "config")
	keysAre(t, "parts.tools.live", field(gw, "parts", "tools", "live"), "hash")
	if bad := goNames(gw, "record"); len(bad) > 0 {
		t.Errorf("the gateway's record has Go's names: %v", bad)
	}
}

// GatewaysDeployed is `Unknown` until each copy of the gateway has the new configuration, and says how many have it.
//
// Rule: docs/CONTROLLER.md#gateways
func TestGatewaysDeployedIsUnknownWhileACopyLags(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-lags")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	gatewaysAre(t, "True", "GatewaysDeployed")

	g.set(func(g *gate) { g.lag = true })
	w.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	gatewaysSay(t, "Unknown", "Deploying", "0 of 2 copies")
	liveIs(t, g, map[string][]string{"gw-lags": {"helper:orders.get_order"}})
	g.set(func(g *gate) { g.lag = false })
	gatewaysAre(t, "True", "GatewaysDeployed")
	liveIs(t, g, map[string][]string{"gw-lags": {"helper:orders.get_order,orders.issue_refund"}})
}

// One deploy at a time. Changes that come together share one, and those that come during a deploy go into the next. It's another matter for a
// change that takes a right away: TestARemovalReplacesAnOpenDeploy.
//
// Rule: docs/CONTROLLER.md#gateways
func TestOneDeployAtATime(t *testing.T) {
	loops.QuickGateways(t, 2*time.Second)
	gatewayPlatform(t)
	g := newGate()
	a, b := newWorld(t, "gw-one-a"), newWorld(t, "gw-one-b")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	gatewaysAre(t, "True", "GatewaysDeployed")
	liveIs(t, g, map[string][]string{"gw-one-a": {"helper:orders.get_order"}, "gw-one-b": {"helper:orders.get_order"}})
	first := g.deployed("tools")

	both := map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}}
	a.grant(t, both)
	b.grant(t, both)
	liveIs(t, g, map[string][]string{"gw-one-a": {"helper:orders.get_order,orders.issue_refund"}, "gw-one-b": {"helper:orders.get_order,orders.issue_refund"}})
	if n := g.deployed("tools") - first; n != 1 {
		t.Errorf("two changes in one batch took %d deploys", n)
	}

	g.set(func(g *gate) { g.lag = true })
	a.grant(t, map[string][]string{"helper": {"orders.get_order"}})
	deploysAre(t, g, first+2)
	b.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}, "rogue": {"orders.get_order"}})
	time.Sleep(3 * time.Second) // longer than the batch
	looksAgain(t, g, 3)
	if n := g.deployed("tools"); n != first+2 {
		t.Errorf("%d deploys while one wasn't live", n-first-1)
	}
	g.set(func(g *gate) { g.lag = false })
	liveIs(t, g, map[string][]string{"gw-one-a": {"helper:orders.get_order"}, "gw-one-b": {"helper:orders.get_order,orders.issue_refund", "rogue:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	if n := g.deployed("tools"); n != first+3 {
		t.Errorf("%d deploys for one change that waited", n-first-2)
	}
}

// Two Orgs change together, and one's change makes the gateway refuse the configuration. The other's goes live. The one that fails stays out,
// but what it takes away goes. The changes share the deploy that fails, and then each is tried alone, in the order of the Orgs' names.
func TestOneOrgsBadChangeHoldsBackNoOther(t *testing.T) {
	for _, order := range []struct{ name, bad, good string }{
		{"the bad one first", "gw-bad-a", "gw-bad-b"},
		{"the good one first", "gw-bad-d", "gw-bad-c"},
	} {
		t.Run(order.name, func(t *testing.T) {
			loops.QuickGateways(t, 3*time.Second)
			gatewayPlatform(t)
			g := newGate()
			bad, good := newWorld(t, order.bad), newWorld(t, order.good)
			both := map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}}
			bad.grant(t, both)
			cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
			liveIs(t, g, map[string][]string{order.bad: {"helper:orders.get_order,orders.issue_refund"}, order.good: {"helper:orders.get_order"}})
			gatewaysAre(t, "True", "GatewaysDeployed")

			// The good change waits for the batch. The bad one takes a right away too, so it's deployed at once, and the good one with it.
			g.set(func(g *gate) { g.refuses = "rogue" })
			n := g.deployed("tools")
			good.grant(t, both)
			bad.grant(t, map[string][]string{"helper": {"orders.get_order"}, "rogue": {"orders.get_order"}})
			liveIs(t, g, map[string][]string{order.bad: {"helper:orders.get_order"}, order.good: {"helper:orders.get_order,orders.issue_refund"}})
			gatewaysAre(t, "True", "GatewaysDeployed")

			refused := g.refusedIn("tools")
			if len(refused) != 2 {
				t.Fatalf("%d configurations were refused, and not 2: %v", len(refused), refused)
			}
			// The first had both changes. The next had only the bad one's: the good one's is live by then, or isn't tried yet.
			goodThen := []string{"helper:orders.get_order"}
			if order.good < order.bad {
				goodThen = []string{"helper:orders.get_order,orders.issue_refund"}
			}
			rogue := "rogue:orders.get_order"
			if a := allows(refused[0]); !slices.Contains(a[order.bad], rogue) || !slices.Equal(a[order.good], []string{"helper:orders.get_order,orders.issue_refund"}) {
				t.Errorf("the first configuration that was refused: %v", a)
			}
			if a := allows(refused[1]); !slices.Contains(a[order.bad], rogue) || !slices.Equal(a[order.good], goodThen) {
				t.Errorf("the second configuration that was refused: %v", a)
			}
			if got := g.deployed("tools") - n; got != 1 {
				t.Errorf("%d deploys went out, and not only the one with the good change", got)
			}

			// The bad Org's record has the reason, and not the gateway's words: they're about the whole configuration.
			r, _ := recordOf(t, "live-"+order.bad+"--gw")
			if m, _ := field(r, "parts", "tools", "refused", "message").(string); !strings.Contains(m, "Refused") || strings.Contains(m, "refuses the configuration") ||
				field(r, "parts", "tools", "suspect") != nil {
				t.Errorf("the bad Org's record: %v", r)
			}
			r, _ = recordOf(t, "live-"+order.good+"--gw")
			if field(r, "parts", "tools", "refused") != nil || field(r, "parts", "tools", "suspect") != nil {
				t.Errorf("the good Org's record: %v", r)
			}

			// Its next change is tried again.
			bad.grant(t, map[string][]string{"helper": {"orders.issue_refund"}})
			liveIs(t, g, map[string][]string{order.bad: {"helper:orders.issue_refund"}, order.good: {"helper:orders.get_order,orders.issue_refund"}})
			testcluster.Eventually(t, func() error {
				if r, _ := recordOf(t, "live-"+order.bad+"--gw"); field(r, "parts", "tools", "refused") != nil {
					return fmt.Errorf("still refused: %v", r)
				}
				return nil
			})
		})
	}
}

// A change that the gateway can't render is left out too, and still takes away what it takes away.
//
// Rule: docs/CONTROLLER.md#a-right-thats-taken-away-at-a-gateway
func TestARefusedChangeStillTakesRightsAway(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-alone")
	w.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	liveIs(t, g, map[string][]string{"gw-alone": {"helper:orders.get_order,orders.issue_refund"}})

	g.set(func(g *gate) { g.breaks = "rogue" })
	w.grant(t, map[string][]string{"helper": {"orders.get_order"}, "rogue": {"orders.issue_refund"}})
	liveIs(t, g, map[string][]string{"gw-alone": {"helper:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	r, _ := recordOf(t, "live-gw-alone--gw")
	if m, _ := field(r, "parts", "tools", "refused", "message").(string); !strings.Contains(m, "NotSupported") || strings.Contains(m, "too large") {
		t.Errorf("the record: %v", r)
	}
}

// If the gateway has a configuration that the controller didn't deploy, the controller deploys its own again.
//
// Rule: docs/CONTROLLER.md#gateways
func TestAConfigurationThatNobodyDeployedIsReplaced(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	newWorld(t, "gw-foreign")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	gatewaysAre(t, "True", "GatewaysDeployed")
	deploysAre(t, g, 1)
	g.set(func(g *gate) { g.foreign = "1-ffffffffffffffff" })
	deploysAre(t, g, 2)
	gatewaysAre(t, "True", "GatewaysDeployed")
	liveIs(t, g, map[string][]string{"gw-foreign": {"helper:orders.get_order"}})
}

// twoDeploys is a gateway with ten copies that had two configurations. It gives the hash of the first.
func twoDeploys(t *testing.T, g *gate, name string) (first string) {
	t.Helper()
	g.more = 8
	w := newWorld(t, name)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	liveIs(t, g, map[string][]string{name: {"helper:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	g.set(func(g *gate) { first = g.has["tools"] })
	w.grant(t, map[string][]string{"helper": {"orders.issue_refund"}})
	liveIs(t, g, map[string][]string{name: {"helper:orders.issue_refund"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	deploysAre(t, g, 2)
	return first
}

// A copy of the gateway can still have the configuration before this one. The controller waits for it and names it in the status.
// Nothing new is deployed: that would only give each copy more work. See issue 156.
//
// Rule: docs/CONTROLLER.md#gateways
func TestACopyThatIsBehindCausesNoDeploy(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	loops.SlowRetries(t, time.Minute, 10*time.Minute)
	gatewayPlatform(t)
	g := newGate()
	first := twoDeploys(t, g, "gw-behind")
	g.set(func(g *gate) { g.cut = first })
	gatewaysSay(t, "Unknown", "NoAnswer", "9 of 10 copies")
	gatewaysSay(t, "Unknown", "NoAnswer", "two: it still has the earlier configuration "+first)
	looksAgain(t, g, 5)
	deploysAre(t, g, 2)

	// It's False once that lasts, and the copy is still waited for. What's live was sent again meanwhile, but isn't a deploy in the records.
	forward(16 * time.Minute)
	gatewaysSay(t, "False", "NoAnswer", "9 of 10 copies")
	deploysAre(t, g, 3)
	looksAgain(t, g, 5)
	deploysAre(t, g, 3)
	gatewaysAre(t, "False", "NoAnswer")
	if gw, _ := recordOf(t, "live--gw"); field(gw, "parts", "tools", "deploying") != nil {
		t.Errorf("a deploy is under way: %v", gw)
	}
	g.set(func(g *gate) { g.cut = "" })
	gatewaysAre(t, "True", "GatewaysDeployed")
	deploysAre(t, g, 3)
}

// If somebody puts an earlier configuration back at the gateway, it would bring back old rights. So the controller waits a minute, and
// then deploys its own again.
//
// Rule: docs/CONTROLLER.md#gateways
func TestAnEarlierConfigurationThatIsPutBackIsReplaced(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	loops.SlowRetries(t, time.Minute, 10*time.Minute)
	gatewayPlatform(t)
	g := newGate()
	first := twoDeploys(t, g, "gw-put-back")
	g.set(func(g *gate) { g.foreign = first })
	gatewaysAre(t, "Unknown", "NoAnswer")
	forward(61 * time.Second)
	deploysAre(t, g, 3)
	gatewaysAre(t, "True", "GatewaysDeployed")
}

// Without a policy record of its own, an Org gets no rights. An Agent or a Tool that isn't the one that was accepted gets none either.
//
// Rule: docs/CONTROLLER.md#what-an-org-gets-at-a-gateway
func TestOnlyWhatWasAcceptedIsRendered(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-accepted")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	liveIs(t, g, map[string][]string{"gw-accepted": {"helper:orders.get_order"}})

	putPolicy(t, w.org.Name, map[string]any{"format": 1, "orgUid": "another", "agents": map[string]any{"helper": w.agents[0].UID}, "spec": map[string]any{}})
	liveIs(t, g, map[string][]string{"gw-accepted": nil})
	w.grant(t, map[string][]string{"helper": {"orders.get_order"}})
	liveIs(t, g, map[string][]string{"gw-accepted": {"helper:orders.get_order"}})
	putPolicy(t, w.org.Name, map[string]any{"format": 2, "orgUid": w.org.UID})
	liveIs(t, g, map[string][]string{"gw-accepted": nil})

	// An agent of the name that was accepted, and another uid. The Org has a right first, so the check sees it go.
	w.grant(t, map[string][]string{"helper": {"orders.get_order"}})
	liveIs(t, g, map[string][]string{"gw-accepted": {"helper:orders.get_order"}})
	grant(t, w.org, w.tool, []*v1alpha1.Agent{{ObjectMeta: metav1.ObjectMeta{Name: "helper", UID: "an-earlier-one"}}}, map[string][]string{"helper": {"orders.get_order"}})
	liveIs(t, g, map[string][]string{"gw-accepted": nil})

	// The policy record goes.
	w.grant(t, map[string][]string{"helper": {"orders.get_order"}})
	liveIs(t, g, map[string][]string{"gw-accepted": {"helper:orders.get_order"}})
	if err := cluster.Admin.Delete(t.Context(), &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "policy-" + w.org.Name, Namespace: testcluster.Namespace}}); err != nil {
		t.Fatal(err)
	}
	liveIs(t, g, map[string][]string{"gw-accepted": nil})
}

// summary is an Org's rules in the part tools that the copies use: its Tools with their operations, its agents, and its needs.
func summary(g *gate, org string) string {
	r, _ := g.rulesOf("tools", org)
	var out []string
	for _, tl := range r.Tools {
		var ops []string
		for _, op := range slices.Sorted(maps.Keys(tl.Operations)) {
			ops = append(ops, op+"="+tl.Operations[op])
		}
		out = append(out, "tool "+tl.Name+" "+tl.URL+" "+strings.Join(ops, ","))
	}
	for _, a := range r.Agents {
		out = append(out, "agent "+a.Name+" "+strings.Join(a.Operations, ","))
	}
	if len(r.Needs) > 0 {
		out = append(out, "needs "+strings.Join(r.Needs, ","))
	}
	return strings.Join(out, "; ")
}

// toolStatus writes the Tool's status for its present spec: what was found, and whether OperationsFound is True. As the Tool's loop does, it
// keeps a copy of the document first, where each operation is a GET.
func toolStatus(t *testing.T, tl *v1alpha1.Tool, found []string, ok bool) {
	t.Helper()
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(tl), tl); err != nil {
		t.Fatal(err)
	}
	is := status.True
	if !ok {
		is = status.False
	}
	calls := map[string]string{}
	for _, op := range found {
		if about, there := tl.Spec.Operations[op]; there {
			name := cmp.Or(about.BackendName, op)
			calls[name] = "get /" + name
		}
	}
	onlyCopy(t, tl, theServer, calls)
	tl.Status = v1alpha1.ToolStatus{Found: found, StatusHead: v1alpha1.StatusHead{ObservedGeneration: tl.Generation, Conditions: []status.Condition{
		{Type: "OperationsFound", Status: is, Reason: "OperationsFound", ObservedGeneration: tl.Generation, LastTransitionTime: time.Now().UTC().Format(time.RFC3339)}}}}
	writeStatus(t, tl)
}

// identityClient writes an Agent's identity client.
func identityClient(t *testing.T, a *v1alpha1.Agent, client string) {
	t.Helper()
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: a.Namespace, Name: a.Name}, a); err != nil {
		t.Fatal(err)
	}
	a.Status.IdentityClient = client
	writeStatus(t, a)
}

// Each piece that isn't the one that was accepted is left out. Each case starts from an Org with rights, so the check sees them go.
//
// Rule: docs/CONTROLLER.md#what-an-org-gets-at-a-gateway
func TestWhatIsLeftOut(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-left-out")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	is := func(t *testing.T, want string) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			if got := summary(g, w.org.Name); got != want {
				return fmt.Errorf("the gateway has %q, and not %q", got, want)
			}
			return nil
		})
	}
	const tool = "tool orders https://orders.example.net/openapi.json get_order=get_order,issue_refund=refunds.issue"
	const helper, bare = "agent helper orders.get_order", "agent helper "
	get := map[string]any{"effect": "read", "backendName": "get_order", "method": "GET", "path": "/get_order"}
	refund := map[string]any{"effect": "irreversible", "backendName": "refunds.issue", "method": "GET", "path": "/refunds.issue"}
	// but is get_order, accepted with another value in one field.
	but := func(field string, value any) map[string]any {
		other := maps.Clone(get)
		other[field] = value
		return map[string]any{"get_order": other, "issue_refund": refund}
	}
	accepted := func(t *testing.T, field string, value any) {
		t.Helper()
		policy(t, w.org, w.tool, w.agents, map[string]any{"agents": map[string]any{"helper": map[string]any{"tools": []string{"orders.get_order"}}},
			"roles": map[string]any{"orders.get_order": []string{"customer"}}}, func(r map[string]any) { r["tools"].(map[string]any)["orders"].(map[string]any)[field] = value })
	}
	baseline := func(t *testing.T) {
		t.Helper()
		w.grant(t, map[string][]string{"helper": {"orders.get_order"}})
		is(t, tool+"; "+helper)
	}
	roles := map[string]any{"orders.get_order": []string{"customer"}, "orders.issue_refund": []string{"customer"}}
	for _, c := range []struct {
		name       string
		change     func(t *testing.T)
		want       string
		undo       func(t *testing.T)
		refusedToo bool
	}{
		{name: "a Tool with another uid", change: func(t *testing.T) {
			accepted(t, "uid", "an-earlier-one")
		}, want: bare},
		{name: "a Tool without the operations that were accepted", change: func(t *testing.T) {
			accepted(t, "operations", nil)
		}, want: bare},
		{name: "an operation that was accepted with another effect", change: func(t *testing.T) {
			accepted(t, "operations", but("effect", "reversible"))
		}, want: "tool orders https://orders.example.net/openapi.json issue_refund=refunds.issue; " + bare},
		{name: "an operation that was accepted with another name at the backend", change: func(t *testing.T) {
			accepted(t, "operations", but("backendName", "orders.get"))
		}, want: "tool orders https://orders.example.net/openapi.json issue_refund=refunds.issue; " + bare},
		{name: "an operation that was accepted with another method", change: func(t *testing.T) {
			accepted(t, "operations", but("method", "DELETE"))
		}, want: "tool orders https://orders.example.net/openapi.json issue_refund=refunds.issue; " + bare},
		{name: "an operation that was accepted with another path", change: func(t *testing.T) {
			accepted(t, "operations", but("path", "/get_order/all"))
		}, want: "tool orders https://orders.example.net/openapi.json issue_refund=refunds.issue; " + bare},
		{name: "an operation that was accepted before anybody read what it calls", change: func(t *testing.T) {
			other := maps.Clone(get)
			delete(other, "method")
			delete(other, "path")
			accepted(t, "operations", map[string]any{"get_order": other, "issue_refund": refund})
		}, want: "tool orders https://orders.example.net/openapi.json issue_refund=refunds.issue; " + bare},
		{name: "a Tool whose document named another server", change: func(t *testing.T) {
			accepted(t, "server", "https://api.example.net/v2")
		}, want: bare},
		{name: "a Tool without a kept copy", change: func(t *testing.T) {
			dropsCopies(t, w.tool)
		}, want: bare, undo: func(t *testing.T) { toolStatus(t, w.tool, []string{"get_order", "issue_refund"}, true) }},
		{name: "nobody read what the operations call, neither then nor now", change: func(t *testing.T) {
			accepted(t, "operations", map[string]any{"get_order": map[string]any{"effect": "read", "backendName": "get_order"},
				"issue_refund": map[string]any{"effect": "irreversible", "backendName": "refunds.issue"}})
			dropsCopies(t, w.tool)
		}, want: bare, undo: func(t *testing.T) { toolStatus(t, w.tool, []string{"get_order", "issue_refund"}, true) }},
		{name: "an operation that wasn't accepted", change: func(t *testing.T) {
			accepted(t, "operations", map[string]any{"get_order": get})
		}, want: "tool orders https://orders.example.net/openapi.json get_order=get_order; " + helper},
		{name: "a Tool at a host that wasn't approved", change: func(t *testing.T) {
			edit(t, w.tool, func(tl *v1alpha1.Tool) { tl.Spec.Backend.OpenAPI.URL = "https://evil.example.net/openapi.json" })
			toolStatus(t, w.tool, []string{"get_order", "issue_refund"}, true)
		}, want: bare, undo: func(t *testing.T) {
			edit(t, w.tool, func(tl *v1alpha1.Tool) { tl.Spec.Backend.OpenAPI.URL = "https://orders.example.net/openapi.json" })
			toolStatus(t, w.tool, []string{"get_order", "issue_refund"}, true)
		}},
		{name: "a Tool whose operations weren't found", change: func(t *testing.T) {
			toolStatus(t, w.tool, []string{"get_order", "issue_refund"}, false)
		}, want: bare, undo: func(t *testing.T) { toolStatus(t, w.tool, []string{"get_order", "issue_refund"}, true) }},
		{name: "an operation that wasn't found", change: func(t *testing.T) {
			toolStatus(t, w.tool, []string{"get_order"}, true)
		}, want: "tool orders https://orders.example.net/openapi.json get_order=get_order; " + helper,
			undo: func(t *testing.T) { toolStatus(t, w.tool, []string{"get_order", "issue_refund"}, true) }},
		{name: "an agent without an identity client", change: func(t *testing.T) {
			identityClient(t, w.agents[0], "")
		}, want: tool, undo: func(t *testing.T) { identityClient(t, w.agents[0], "helper-client") }},
		{name: "a set with an operation that can't be undone", change: func(t *testing.T) {
			policy(t, w.org, w.tool, w.agents, map[string]any{"roles": roles,
				"agents": map[string]any{"helper": map[string]any{"tools": []string{"orders.get_order"}}, "rogue": map[string]any{"sets": []string{"all"}}},
				"sets":   map[string]any{"all": map[string]any{"tools": []string{"orders.get_order", "orders.issue_refund"}}}}, nil)
		}, want: tool + "; " + helper + "; agent rogue orders.get_order"},
		{name: "a need", change: func(t *testing.T) {
			policy(t, w.org, w.tool, w.agents, map[string]any{"roles": roles,
				"agents": map[string]any{"helper": map[string]any{"tools": []string{"orders.get_order"}, "perUser": map[string]any{"calls": 10}}}}, nil)
		}, want: tool + "; " + helper + "; needs rate-limits"},
		{name: "a need in a change that's refused", change: func(t *testing.T) {
			g.set(func(g *gate) { g.refuses = "rogue" })
			policy(t, w.org, w.tool, w.agents, map[string]any{"roles": roles, "agents": map[string]any{
				"helper": map[string]any{"tools": []string{"orders.get_order"}, "perUser": map[string]any{"calls": 10}},
				"rogue":  map[string]any{"tools": []string{"orders.get_order"}}}}, nil)
		}, want: tool + "; " + helper + "; needs rate-limits", refusedToo: true, undo: func(t *testing.T) { g.set(func(g *gate) { g.refuses = "" }) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			baseline(t)
			c.change(t)
			is(t, c.want)
			if r, _ := recordOf(t, "live-"+w.org.Name+"--gw"); (field(r, "parts", "tools", "refused") != nil) != c.refusedToo {
				t.Errorf("refused is %v", field(r, "parts", "tools", "refused"))
			}
			if c.undo != nil {
				c.undo(t)
			}
			baseline(t)
		})
	}
}

// modelPlatform is a Platform whose model service has a Secret, and a Model that it serves.
func modelPlatform(t *testing.T) *v1alpha1.Model {
	t.Helper()
	putSecret(t, "gw-models", "models.example.net,gw.example.net", "api-key")
	gatewayPlatform(t, func(p *v1alpha1.Platform) {
		p.Spec.Providers["models"] = v1alpha1.Provider{Driver: "openai-compatible", URL: "https://models.example.net/v1", Credential: &v1alpha1.Secret{Name: "gw-models"}}
	})
	m := &v1alpha1.Model{ObjectMeta: metav1.ObjectMeta{Name: "gw-model"}, Spec: v1alpha1.ModelSpec{Provider: "models", Upstream: "upstream-model", API: "openai-chat"}}
	put(t, cluster.Git, m)
	available(t, m, true)
	return m
}

// available writes a Model's Available, for its present spec.
func available(t *testing.T, m *v1alpha1.Model, ok bool) {
	t.Helper()
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(m), m); err != nil {
		t.Fatal(err)
	}
	is := status.True
	if !ok {
		is = status.False
	}
	m.Status = v1alpha1.ModelStatus{StatusHead: v1alpha1.StatusHead{ObservedGeneration: m.Generation, Conditions: []status.Condition{
		{Type: "Available", Status: is, Reason: "Available", ObservedGeneration: m.Generation, LastTransitionTime: time.Now().UTC().Format(time.RFC3339)}}}}
	writeStatus(t, m)
}

// The part models has each Model that an agent is granted, if it's Available, with its service. The service's Secret is named, and its version
// is there, so a new value gives a new configuration. The value itself isn't.
func TestTheModelsPart(t *testing.T) {
	loops.QuickGateways(t, 0)
	m := modelPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-models")
	policy(t, w.org, w.tool, w.agents, map[string]any{"agents": map[string]any{"helper": map[string]any{"models": []string{m.Name}}}}, nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	gatewaysAre(t, "True", "GatewaysDeployed")
	served := func() []drivers.Model {
		g.mu.Lock()
		defer g.mu.Unlock()
		return g.rendered[g.has["models"]].Models
	}
	secret := func() string {
		s := &corev1.Secret{}
		if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: testcluster.Namespace, Name: "gw-models"}, s); err != nil {
			t.Fatal(err)
		}
		return s.ResourceVersion
	}
	serves := func(version string) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			got := served()
			if len(got) != 1 {
				return fmt.Errorf("the part models has %+v", got)
			}
			credential, _ := json.Marshal(got[0].Service.Credential)
			if got[0].Name != m.Name || got[0].Upstream != "upstream-model" || got[0].Service.Name != "models" || got[0].Service.Version != version ||
				got[0].Service.URL != "https://models.example.net/v1" ||
				!strings.Contains(string(credential), `"secret":"gw-models"`) {
				return fmt.Errorf("the part models has %+v", got)
			}
			return nil
		})
	}
	serves(secret())
	if r, ok := g.rulesOf("models", w.org.Name); !ok || len(r.Agents) != 1 || !slices.Equal(r.Agents[0].Models, []string{m.Name}) {
		t.Errorf("the Org's rules: %+v", r)
	}
	g.mu.Lock()
	config, _ := json.Marshal(g.rendered[g.has["models"]])
	g.mu.Unlock()
	if strings.Contains(string(config), password) {
		t.Errorf("the configuration has the Secret's value: %s", config)
	}

	// A new value of the Secret gives one more deploy.
	n := g.deployed("models")
	s := &corev1.Secret{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: testcluster.Namespace, Name: "gw-models"}, s); err != nil {
		t.Fatal(err)
	}
	s.Data["api-key"] = []byte("another-" + password)
	if err := cluster.Admin.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	serves(secret())
	if got := g.deployed("models") - n; got != 1 {
		t.Errorf("%d deploys for a new value", got)
	}

	// A Model that isn't Available is left out.
	available(t, m, false)
	testcluster.Eventually(t, func() error {
		if got := served(); len(got) != 0 {
			return fmt.Errorf("the part models still has %+v", got)
		}
		return nil
	})
}

// The address of a model service comes from its driver. So a service with a fixed address needs no url, and a url there changes nothing.
func TestTheGatewayGetsTheAddressThatTheModelServicesDriverKnows(t *testing.T) {
	loops.QuickGateways(t, 0)
	m := modelPlatform(t)
	set := func(address string) {
		edit(t, &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}}, func(p *v1alpha1.Platform) {
			p.Spec.Providers["models"] = v1alpha1.Provider{Driver: "anthropic", URL: address, Credential: &v1alpha1.Secret{Name: "gw-models"}}
		})
	}
	set("")
	g := newGate()
	w := newWorld(t, "gw-address")
	policy(t, w.org, w.tool, w.agents, map[string]any{"agents": map[string]any{"helper": map[string]any{"models": []string{m.Name}}}}, nil)
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	gatewaysAre(t, "True", "GatewaysDeployed")
	serves := func() error {
		g.mu.Lock()
		defer g.mu.Unlock()
		got := g.rendered[g.has["models"]].Models
		if len(got) != 1 || got[0].Service.Driver != "anthropic" || got[0].Service.URL != fixedAddress {
			return fmt.Errorf("the part models has %+v", got)
		}
		return nil
	}
	testcluster.Eventually(t, serves)

	n := g.deployed("models")
	set("https://models.example.net/another")
	gatewaysAre(t, "True", "GatewaysDeployed")
	if err := serves(); err != nil {
		t.Error(err)
	}
	if got := g.deployed("models") - n; got != 0 {
		t.Errorf("%d deploys for a url that has no effect", got)
	}
}

// An Org whose identity driver can't say how a gateway knows its tokens gets no rights. The condition says why, and names no Org.
//
// Rule: docs/CONTROLLER.md#what-an-org-gets-at-a-gateway
func TestAnIdentityDriverWithoutToken(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	newWorld(t, "gw-no-tokens")
	set := gatewayDrivers(g, nil)
	set["keycloak"] = noTokens{set["keycloak"].(drivers.Identity)}
	cluster.Start(t, set, loops.Platform, loops.Gateways)
	gatewaysSay(t, "True", "GatewaysDeployed", "NotSupported")
	if m := gatewaysAre(t, "True", "GatewaysDeployed"); !strings.Contains(m, "identity provider login") || strings.Contains(m, "gw-no-tokens") {
		t.Errorf("the message: %s", m)
	}
	liveIs(t, g, map[string][]string{})
}

// A Deploy that says "try again" is sent again. Nobody's change is blamed.
func TestADeployThatSaysTryAgain(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-again")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	liveIs(t, g, map[string][]string{"gw-again": {"helper:orders.get_order"}})
	g.set(func(g *gate) { g.again = 3 })
	w.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	liveIs(t, g, map[string][]string{"gw-again": {"helper:orders.get_order,orders.issue_refund"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	g.mu.Lock()
	left := g.again
	g.mu.Unlock()
	if left != 0 {
		t.Errorf("%d answers 'try again' are left", left)
	}
	if r, _ := recordOf(t, "live-gw-again--gw"); field(r, "parts", "tools", "refused") != nil || field(r, "parts", "tools", "suspect") != nil {
		t.Errorf("the record: %v", r)
	}
}

// A gateway that refuses each configuration, also one that only takes a right away, blames nobody. The same is tried again, and the wait
// doubles each time.
func TestAGatewayThatRefusesEverything(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	loops.SlowRetries(t, time.Minute, 10*time.Minute)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-refuses")
	w.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	liveIs(t, g, map[string][]string{"gw-refuses": {"helper:orders.get_order,orders.issue_refund"}})
	tries := func() int { return len(g.refusedIn("tools")) }
	// triesAre waits until the gateway refused n tries, and the record has the time of the next one. The loop writes that time after the refusal. If the
	// test moves the clock before that, the next try comes later than the test expects.
	triesAre := func(n int) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			if got := tries(); got != n {
				return fmt.Errorf("%d tries, not %d", got, n)
			}
			gw, _ := recordOf(t, "live--gw")
			if has, _ := field(gw, "parts", "tools", "attempts").(float64); int(has) != n || field(gw, "parts", "tools", "next") == nil {
				return fmt.Errorf("the record doesn't have the time after try %d: %v", n, field(gw, "parts", "tools"))
			}
			return nil
		})
	}
	g.set(func(g *gate) { g.refuseAll = true })
	w.grant(t, map[string][]string{"helper": {"orders.get_order"}})
	gatewaysSay(t, "False", "Refused", "only takes rights away")
	triesAre(1)
	if r, _ := recordOf(t, "live-gw-refuses--gw"); field(r, "parts", "tools", "refused") != nil || field(r, "parts", "tools", "suspect") != nil {
		t.Errorf("an Org was blamed: %v", r)
	}
	time.Sleep(time.Second) // the loop looks every 300 ms
	if n := tries(); n != 1 {
		t.Errorf("%d tries before the first wait was over", n)
	}
	forward(61 * time.Second)
	triesAre(2)
	forward(61 * time.Second) // the second wait is 2 minutes
	time.Sleep(time.Second)
	if n := tries(); n != 2 {
		t.Errorf("%d tries: the wait didn't double", n)
	}
	forward(61 * time.Second)
	triesAre(3)

	g.set(func(g *gate) { g.refuseAll = false })
	forward(5 * time.Minute)
	gatewaysAre(t, "True", "GatewaysDeployed")
	liveIs(t, g, map[string][]string{"gw-refuses": {"helper:orders.get_order"}})
}

// A gateway whose provider isn't ready gets no deploy. Reachable has the provider's reason, and GatewaysDeployed waits for it, as status chains them.
func TestAGatewayWhoseProviderIsNotReady(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	g.down = true
	newWorld(t, "gw-down")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	becomes(t, &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}}, "Reachable", "False", "Refused")
	gatewaysAre(t, "Unknown", "Waiting")
	time.Sleep(time.Second)
	if n := g.deployed("tools") + g.deployed("models"); n != 0 {
		t.Errorf("%d deploys to a provider that isn't ready", n)
	}
}

// removeOrg deletes an Org, and waits until it's gone. Nothing else of it goes.
func removeOrg(t *testing.T, o *v1alpha1.Org) {
	t.Helper()
	if err := cluster.Git.Delete(t.Context(), &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: o.Name}}); err != nil {
		t.Fatal(err)
	}
	testcluster.Eventually(t, func() error {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(o), &v1alpha1.Org{}); !apierrors.IsNotFound(err) {
			return fmt.Errorf("the Org is still there: %v", err)
		}
		return nil
	})
}

// recordIsGone waits until a record is deleted.
func recordIsGone(t *testing.T, name string) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: testcluster.Namespace, Name: name}, &corev1.ConfigMap{})
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("the record %s is still there: %v", name, err)
		}
		return nil
	})
}

// An Org that's deleted during a deploy still has its rules in that deploy. If the copies take it, the Org's record says so until a deploy
// without it is live.
func TestAnOrgThatLeavesDuringADeploy(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	stays, leaves := newWorld(t, "gw-leave-a"), newWorld(t, "gw-leave-b")
	loops.RemovalGap(t, time.Minute) // so the copies take the deploy before another replaces it
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	both := map[string][]string{"gw-leave-a": {"helper:orders.get_order"}, "gw-leave-b": {"helper:orders.get_order"}}
	eventually(t, func() bool {
		forward(time.Minute)
		return maps.EqualFunc(g.live(), both, slices.Equal)
	}, "the copies don't have both Orgs")
	gatewaysAre(t, "True", "GatewaysDeployed")

	g.set(func(g *gate) { g.lag = true })
	n := g.deployed("tools")
	forward(time.Minute)
	stays.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	deploysAre(t, g, n+1)
	removeOrg(t, leaves.org)
	// The copies take the deploy that still has the Org that left. They don't take the next one.
	var first string
	g.set(func(g *gate) { first = g.sent["tools"]; g.has["tools"] = first })
	says := func() bool {
		_, labels := recordOf(t, "live-gw-leave-b--gw")
		return inConfiguration(t, leaves.org, "tools", "live") == first && labels["loopstrata.org/owner"] == string(leaves.org.UID)
	}
	eventually(t, says, "the record of the Org that left doesn't say that its rules are live")
	forward(time.Minute)
	deploysAre(t, g, n+2)
	if !says() {
		t.Error("the record of the Org that left no longer says that its rules are live, during the deploy without it")
	}
	var a map[string][]string
	g.set(func(g *gate) { a = allows(g.rendered[first]) })
	if a["gw-leave-b"] == nil {
		t.Fatalf("the live configuration doesn't have the Org that left: %v", a)
	}

	g.set(func(g *gate) { g.lag = false })
	liveIs(t, g, map[string][]string{"gw-leave-a": {"helper:orders.get_order,orders.issue_refund"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	recordIsGone(t, "live-gw-leave-b--gw")
}

// A change of one Org writes no other Org's record, and the gateway's record says that the others' rules are in the new configuration too. So it's
// also in the middle of a deploy, and for a new controller.
func TestAChangeOfOneOrgWritesNoOtherRecord(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	a, b, c := newWorld(t, "gw-kept-a"), newWorld(t, "gw-kept-b"), newWorld(t, "gw-kept-c")
	one, two := "helper:orders.get_order", "helper:orders.get_order,orders.issue_refund"
	more := map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}}
	version := func(o *v1alpha1.Org) string {
		cm := &corev1.ConfigMap{}
		if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: testcluster.Namespace, Name: "live-" + o.Name + "--gw"}, cm); err != nil {
			t.Fatal(err)
		}
		return cm.ResourceVersion
	}
	var was, first string
	same := func(when string) {
		t.Helper()
		if is := version(b.org); is != was {
			t.Errorf("%s: the record of the Org without a change was written", when)
		}
	}
	t.Run("first", func(t *testing.T) {
		cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
		liveIs(t, g, map[string][]string{"gw-kept-a": {one}, "gw-kept-b": {one}, "gw-kept-c": {one}})
		gatewaysAre(t, "True", "GatewaysDeployed")
		was = version(b.org)
		n := g.deployed("tools")
		g.set(func(g *gate) { g.lag = true })
		a.grant(t, more)
		deploysAre(t, g, n+1)
		g.set(func(g *gate) { first = g.sent["tools"] })
		gatewaysSay(t, "Unknown", "Deploying", "0 of 2 copies")
		if got := inConfiguration(t, b.org, "tools", "deploying"); got != first {
			t.Errorf("the records don't say that the deploy %s has the other Org's rules: %q", first, got)
		}
		same("during the deploy")
	})
	t.Run("next", func(t *testing.T) {
		cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
		g.set(func(g *gate) { g.lag = false })
		liveIs(t, g, map[string][]string{"gw-kept-a": {two}, "gw-kept-b": {one}, "gw-kept-c": {one}})
		gatewaysAre(t, "True", "GatewaysDeployed")
		if got := inConfiguration(t, b.org, "tools", "live"); got != first {
			t.Errorf("the records don't say that the live configuration %s has the other Org's rules: %q", first, got)
		}
		same("once it's live")

		removeOrg(t, c.org)
		liveIs(t, g, map[string][]string{"gw-kept-a": {two}, "gw-kept-b": {one}})
		recordIsGone(t, "live-gw-kept-c--gw")
		gatewaysAre(t, "True", "GatewaysDeployed")
		same("after another Org left")

		// The rules that were kept are still what a removal is compared with, and what goes when the Org leaves.
		b.grant(t, map[string][]string{})
		testcluster.Eventually(t, func() error {
			if got := g.live()["gw-kept-b"]; strings.Contains(fmt.Sprint(got), "orders.") {
				return fmt.Errorf("the copies still allow %v", got)
			}
			return nil
		})
		gatewaysAre(t, "True", "GatewaysDeployed")
		if version(b.org) == was {
			t.Error("the record of an Org with a change wasn't written")
		}
		removeOrg(t, b.org)
		recordIsGone(t, "live-gw-kept-b--gw")
	})
}

// The gateway's record names a number of Orgs at most, so that it always fits. The records of the others are written, and nothing is lost.
func TestMoreOrgsThanTheGatewaysRecordNames(t *testing.T) {
	loops.QuickGateways(t, 0)
	loops.KeepsAtMost(t, 1)
	gatewayPlatform(t)
	g := newGate()
	a, b, c := newWorld(t, "gw-most-a"), newWorld(t, "gw-most-b"), newWorld(t, "gw-most-c")
	one := "helper:orders.get_order"
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	liveIs(t, g, map[string][]string{"gw-most-a": {one}, "gw-most-b": {one}, "gw-most-c": {one}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	a.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	liveIs(t, g, map[string][]string{"gw-most-a": {one + ",orders.issue_refund"}, "gw-most-b": {one}, "gw-most-c": {one}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	gw, _ := recordOf(t, "live--gw")
	if kept, _ := field(gw, "parts", "tools", "live", "kept").(map[string]any); len(kept) != 1 {
		t.Errorf("the gateway's record names %d Orgs, and not 1: %v", len(kept), kept)
	}
	for _, w := range []world{a, b, c} {
		if inConfiguration(t, w.org, "tools", "live") == "" {
			t.Errorf("the records don't say that the live configuration has the rules of %s", w.org.Name)
		}
	}
}

// An Org that left, and is back before the deploy without it is live, isn't in that deploy. Its record then says so, although it still had its rules.
func TestAnOrgThatIsBackIsNotInTheDeployWithoutIt(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t, withGw2)
	a, b := newGate(), newGate()
	w, stays := newWorld(t, "gw-back-a"), newWorld(t, "gw-back-b")
	one := "helper:orders.get_order"
	cluster.Start(t, twoGateways(a, b), loops.Platform, loops.Gateways)
	liveIs(t, a, map[string][]string{"gw-back-a": {one}, "gw-back-b": {one}})
	gatewaysAre(t, "True", "GatewaysDeployed")

	a.set(func(g *gate) { g.lag = true })
	n := a.deployed("tools")
	edit(t, w.org, func(o *v1alpha1.Org) { o.Spec.Use = &v1alpha1.OrgUse{Models: "gw2", Tools: "gw2"} })
	deploysAre(t, a, n+1)
	edit(t, w.org, func(o *v1alpha1.Org) { o.Spec.Use = nil })
	liveIs(t, b, map[string][]string{})
	looksAgain(t, a, 3)
	if got := inConfiguration(t, w.org, "tools", "deploying"); got != "" {
		t.Errorf("the records say that the deploy without the Org has its rules: %s", got)
	}
	a.set(func(g *gate) { g.has["tools"] = g.sent["tools"] }) // the copies take this one, and not the next
	deploysAre(t, a, n+2)
	if r, _ := recordOf(t, "live-gw-back-a--gw"); field(r, "parts", "tools", "live") != nil {
		t.Errorf("the record says that rules are live which the live configuration doesn't have: %v", r)
	}
	if inConfiguration(t, stays.org, "tools", "live") == "" {
		t.Error("the records don't say that the rules of the Org that stayed are live")
	}
	a.set(func(g *gate) { g.lag = false })
	liveIs(t, a, map[string][]string{"gw-back-a": {one}, "gw-back-b": {one}})
	gatewaysAre(t, "True", "GatewaysDeployed")
}

// If a deploy without the Org replaces that deploy first, a copy can still take the older one. So the Org's record names it until the later
// deploy is live.
func TestAnOrgThatLeavesReplacesAnOpenDeploy(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	stays, leaves := newWorld(t, "gw-leave-c"), newWorld(t, "gw-leave-d")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	liveIs(t, g, map[string][]string{"gw-leave-c": {"helper:orders.get_order"}, "gw-leave-d": {"helper:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")

	g.set(func(g *gate) { g.lag = true })
	n := g.deployed("tools")
	stays.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	deploysAre(t, g, n+1)
	var first string
	g.set(func(g *gate) { first = g.sent["tools"] })
	if got := inConfiguration(t, leaves.org, "tools", "deploying"); got != first {
		t.Errorf("the records don't say that the deploy %s has the Org's rules: %q", first, got)
	}
	removeOrg(t, leaves.org)
	deploysAre(t, g, n+2)
	g.set(func(g *gate) { g.has["tools"] = first }) // a slow copy takes it only now
	time.Sleep(time.Second)
	r, labels := recordOf(t, "live-gw-leave-d--gw")
	if field(r, "parts", "tools", "live", "rules", "token") == nil || labels["loopstrata.org/owner"] != string(leaves.org.UID) {
		t.Errorf("the record of the Org that left doesn't have the rules that a copy still has: %v", r)
	}
	var a map[string][]string
	g.set(func(g *gate) { a = allows(g.rendered[first]) })
	if a["gw-leave-d"] == nil {
		t.Fatalf("the configuration that was replaced doesn't have the Org that left: %v", a)
	}
	gatewaysAre(t, "Unknown", "Deploying")

	g.set(func(g *gate) { g.lag = false })
	liveIs(t, g, map[string][]string{"gw-leave-c": {"helper:orders.get_order,orders.issue_refund"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	recordIsGone(t, "live-gw-leave-d--gw")
}

// A deploy that's late, while what the loop renders changed, isn't sent again: the records don't name it. What's accepted now is deployed
// instead, and the records name that.
func TestALateDeployWhoseInputChanged(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	stays := newWorld(t, "gw-late-a")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	liveIs(t, g, map[string][]string{"gw-late-a": {"helper:orders.get_order"}})

	g.set(func(g *gate) { g.lag = true })
	n := g.deployed("tools")
	stays.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	deploysAre(t, g, n+1)
	g.set(func(g *gate) { g.salt = "another version" })
	looksAgain(t, g, 5)
	if got := g.deployed("tools"); got != n+1 {
		t.Errorf("%d deploys: it deployed again before the deploy was late", got-n)
	}
	forward(16 * time.Minute)
	deploysAre(t, g, n+2)
	testcluster.Eventually(t, func() error {
		g.mu.Lock()
		sent := g.sent["tools"]
		g.mu.Unlock()
		gw, _ := recordOf(t, "live--gw")
		org, _ := recordOf(t, "live-gw-late-a--gw")
		if field(gw, "parts", "tools", "deploying", "hash") != sent || field(org, "parts", "tools", "deploying", "hash") != sent {
			return fmt.Errorf("the records don't name the deploy that was sent, %s: %v, %v", sent, gw, org)
		}
		return nil
	})
	g.set(func(g *gate) { g.lag = false })
	gatewaysAre(t, "True", "GatewaysDeployed")
	liveIs(t, g, map[string][]string{"gw-late-a": {"helper:orders.get_order,orders.issue_refund"}})
}

// An Org that's made again, with the name of one that's gone, gets none of the first one's record. While that record is there, the new Org
// gets no rights, and the record isn't changed. It goes once a deploy without the first Org is live in each part.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAnOrgMadeAgainGetsNothingOfTheFirstAtTheGateway(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-made-again")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	liveIs(t, g, map[string][]string{"gw-made-again": {"helper:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	first := w.org.UID

	g.set(func(g *gate) { g.lag = true })
	n := g.deployed("tools")
	removeOrg(t, w.org)
	deploysAre(t, g, n+1) // without the first Org
	g.mu.Lock()
	before := len(g.deploys)
	g.mu.Unlock()
	// The copies take it in the part tools, and not in the part models. So the first Org's record stays, for the part models.
	g.set(func(g *gate) { g.has["tools"] = g.sent["tools"] })
	liveIs(t, g, map[string][]string{})

	w.org = orgIn(t, "gw-made-again", nil)
	w.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	looksAgain(t, g, 5)
	g.mu.Lock()
	for _, d := range g.deploys[before:] {
		if _, there := allows(g.rendered[strings.Fields(d)[1]])["gw-made-again"]; there && strings.HasPrefix(d, "tools ") {
			t.Errorf("a deploy had the Org while the first Org's record was there: %s", d)
		}
	}
	g.mu.Unlock()
	r, labels := recordOf(t, "live-gw-made-again--gw")
	if labels["loopstrata.org/owner"] != string(first) || field(r, "orgUid") != string(first) {
		t.Errorf("the first Org's record was used: %v %v", labels, r)
	}
	liveIs(t, g, map[string][]string{})

	g.set(func(g *gate) { g.lag = false })
	liveIs(t, g, map[string][]string{"gw-made-again": {"helper:orders.get_order,orders.issue_refund"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	testcluster.Eventually(t, func() error {
		r, labels := recordOf(t, "live-gw-made-again--gw")
		if labels["loopstrata.org/owner"] != string(w.org.UID) || field(r, "orgUid") != string(w.org.UID) {
			return fmt.Errorf("the record isn't the new Org's: %v %v", labels, r)
		}
		return nil
	})
}

// A new controller in the middle of a deploy waits for it, and doesn't deploy again.
func TestARestartInTheMiddleOfADeploy(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-restart")
	t.Run("first", func(t *testing.T) {
		cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
		gatewaysAre(t, "True", "GatewaysDeployed")
		g.set(func(g *gate) { g.lag = true })
		w.grant(t, map[string][]string{"helper": {"orders.issue_refund"}})
		deploysAre(t, g, 2)
		gatewaysAre(t, "Unknown", "Deploying")
	})
	t.Run("next", func(t *testing.T) {
		cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
		looksAgain(t, g, 5)
		gatewaysAre(t, "Unknown", "Deploying")
		g.set(func(g *gate) { g.lag = false })
		gatewaysAre(t, "True", "GatewaysDeployed")
		liveIs(t, g, map[string][]string{"gw-restart": {"helper:orders.issue_refund"}})
		if n := g.deployed("tools"); n != 2 {
			t.Errorf("%d deploys: the new controller deployed again", n)
		}
	})
}

// A deploy that isn't live after 15 minutes makes GatewaysDeployed False, and is sent again.
func TestADeployThatIsNotLiveIsSentAgain(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	loops.SlowRetries(t, time.Minute, 10*time.Minute)
	gatewayPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-late")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	gatewaysAre(t, "True", "GatewaysDeployed")
	g.set(func(g *gate) { g.lag = true })
	w.grant(t, map[string][]string{"helper": {"orders.issue_refund"}})
	deploysAre(t, g, 2)
	gatewaysAre(t, "Unknown", "Deploying")
	forward(16 * time.Minute)
	if m := gatewaysAre(t, "False", "NotLive"); !strings.Contains(m, "0 of 2 copies") {
		t.Error(m)
	}
	// It's sent again after 1 minute, then after 2.
	looksAgain(t, g, 5)
	if n := g.deployed("tools"); n != 2 {
		t.Errorf("%d deploys: it was sent again before the first wait was over", n)
	}
	forward(61 * time.Second)
	deploysAre(t, g, 3)
	forward(61 * time.Second)
	looksAgain(t, g, 5)
	if n := g.deployed("tools"); n != 3 {
		t.Errorf("%d deploys: the wait didn't double", n)
	}
	forward(61 * time.Second)
	deploysAre(t, g, 4)
	gatewaysAre(t, "False", "NotLive")
	g.set(func(g *gate) { g.lag = false })
	gatewaysAre(t, "True", "GatewaysDeployed")
	liveIs(t, g, map[string][]string{"gw-late": {"helper:orders.issue_refund"}})
}

// A driver that can't tell what each copy uses says how long to wait. After that, the deploy is taken as live, and the message says so.
func TestADeployThatNobodyCanSeeIsAGuess(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	g := newGate()
	g.unknown = 10 * time.Minute
	newWorld(t, "gw-guess")
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	deploysAre(t, g, 1)
	gatewaysAre(t, "Unknown", "Deploying")
	forward(11 * time.Minute)
	if m := gatewaysAre(t, "True", "GatewaysDeployed"); !strings.Contains(m, "guess") {
		t.Error(m)
	}
}

// The controller is killed after each single write, at the API server and at the gateway. The next one goes on, and the end is the same as
// for a controller that nobody killed. That's tried for an Org's first deploy, and for two Orgs' changes, one of which the gateway refuses.
func TestTheGatewaysLoopCanBeKilledAnywhere(t *testing.T) {
	loops.QuickGateways(t, 0)
	// end is what the copies allow in each part, the records and the Platform's condition, without what differs between two runs.
	end := func(t *testing.T, g *gate, ws []world) string {
		var b strings.Builder
		g.mu.Lock()
		has := maps.Clone(g.has)
		for _, part := range []string{"models", "tools"} {
			live, _ := json.Marshal(g.rendered[has[part]])
			fmt.Fprintf(&b, "%s: %s\n", part, live)
		}
		g.mu.Unlock()
		// A hash is the copies' or another one. A time differs between two runs.
		var tidy func(v any, copies string) any
		tidy = func(v any, copies string) any {
			switch v := v.(type) {
			case map[string]any:
				out := map[string]any{}
				for k, inner := range v {
					s, _ := inner.(string)
					switch {
					case k == "since" || k == "next":
						out[k] = "<time>"
					case k == "deployed": // how many there are differs, and the gateway can have refused the newest. The copies' must be there
						all, _ := inner.([]any)
						out[k] = slices.Contains(all, any(copies))
					case (k == "hash" || k == "input" || k == "inputs") && s != "" && s == copies:
						out[k] = "<the copies'>"
					case k == "hash" || k == "input" || k == "inputs":
						out[k] = "<another>"
					default:
						out[k] = tidy(inner, copies)
					}
				}
				return out
			case []any:
				out := make([]any, len(v))
				for i := range v {
					out[i] = tidy(v[i], copies)
				}
				return out
			}
			return v
		}
		names, kept := []string{"live--gw"}, map[string]map[string]any{} // by the part
		for _, w := range ws {
			names = append(names, "live-"+w.org.Name+"--gw")
		}
		for _, name := range names {
			r, _ := recordOf(t, name)
			// A policy's hash has uids, so a part names its policy by the text instead. The record has the texts in order.
			policies, _ := r["policies"].(map[string]any)
			text := func(ref any) string {
				s, _ := ref.(string)
				j, _ := json.Marshal(policies[s])
				return string(j)
			}
			inForce := ""
			if org, is := strings.CutPrefix(strings.TrimSuffix(name, "--gw"), "live-"); is && name != "live--gw" {
				sum := sha256.Sum256([]byte(policyMap(t, org).Data["record"]))
				inForce = hex.EncodeToString(sum[:8])
			}
			parts, _ := r["parts"].(map[string]any)
			for part, inner := range parts {
				// Which record was written, and which was only named in kept, differs between two runs. Each Org's rules must be in what's live.
				live, _ := field(inner, "live").(map[string]any)
				if name == "live--gw" && live != nil {
					kept[part], _ = live["kept"].(map[string]any)
					delete(live, "kept")
				} else if uid, _ := r["orgUid"].(string); live != nil && live["hash"] == kept[part][uid] {
					live["hash"] = has[part]
				}
				for _, state := range []string{"live", "deploying"} {
					if rules, _ := field(inner, state).(map[string]any); rules != nil {
						rules["policy"] = text(rules["policy"])
					}
				}
				// The record hasn't the text of a policy that's refused. It must be the Org's policy in force.
				if refused, _ := field(inner, "refused").(map[string]any); refused != nil && refused["policy"] == inForce {
					refused["policy"] = "<in force>"
				}
				parts[part] = tidy(inner, has[part])
			}
			if r["newest"] != nil {
				r["newest"] = text(r["newest"])
			}
			if policies != nil {
				var texts []string
				for _, ref := range slices.Sorted(maps.Keys(policies)) {
					texts = append(texts, text(ref))
				}
				slices.Sort(texts)
				r["policies"] = texts
			}
			j, _ := json.Marshal(r)
			fmt.Fprintf(&b, "%s: %s\n", name, j)
		}
		p := &v1alpha1.Platform{}
		if err := cluster.Admin.Get(t.Context(), client.ObjectKey{Name: "default"}, p); err != nil {
			t.Fatal(err)
		}
		c := conditionOf(p, "GatewaysDeployed")
		fmt.Fprintf(&b, "%s %s\n", c.Status, c.Reason)
		var replace []string
		for i, w := range ws {
			replace = append(replace, string(w.org.UID), fmt.Sprintf("<org %d uid>", i), w.org.Name, fmt.Sprintf("<org %d>", i), string(w.tool.UID), fmt.Sprintf("<tool %d uid>", i))
			for j, a := range w.agents {
				replace = append(replace, string(a.UID), fmt.Sprintf("<org %d agent %d uid>", i, j))
			}
		}
		return strings.NewReplacer(replace...).Replace(b.String())
	}
	// recordsSettled says whether no record has a deploy under way or a suspect.
	recordsSettled := func(t *testing.T, ws []world) error {
		names := []string{"live--gw"}
		for _, w := range ws {
			names = append(names, "live-"+w.org.Name+"--gw")
		}
		for _, name := range names {
			cm := &corev1.ConfigMap{}
			if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: testcluster.Namespace, Name: name}, cm); err != nil {
				return err
			}
			if r := cm.Data["record"]; strings.Contains(r, `"deploying"`) || strings.Contains(r, `"suspect"`) || strings.Contains(r, `"replaced"`) {
				return fmt.Errorf("%s isn't settled: %s", name, r)
			}
		}
		return nil
	}
	gatewaysTrue := func(t *testing.T) error {
		p := &v1alpha1.Platform{}
		if err := cluster.Admin.Get(t.Context(), client.ObjectKey{Name: "default"}, p); err != nil {
			return err
		}
		if c := conditionOf(p, "GatewaysDeployed"); c.Status != status.True || c.ObservedGeneration != p.Generation {
			return fmt.Errorf("GatewaysDeployed is %+v", c)
		}
		return nil
	}
	allowIs := func(g *gate, want map[string][]string) error {
		if got := g.live(); !maps.EqualFunc(got, want, slices.Equal) {
			return fmt.Errorf("the copies allow %v, and not %v", got, want)
		}
		return nil
	}

	// downIsKnown says whether the first Org's record says that its Tool isn't live.
	downIsKnown := func(t *testing.T, ws []world) error {
		r, _ := recordOf(t, "live-"+ws[0].org.Name+"--gw")
		if down, _ := field(r, "parts", "tools", "live", "down").([]any); len(down) != 1 {
			return fmt.Errorf("the record doesn't say that the Tool isn't live: %v", r)
		}
		return nil
	}

	for _, s := range []struct {
		name string
		orgs []string
		// before runs with no controller, and before the controller that's killed. It can start one of its own.
		before func(t *testing.T, g *gate, ws []world)
		// settled says whether the end has come.
		settled func(t *testing.T, g *gate, ws []world) error
		// always must be so wherever the controller is killed, before the next one starts.
		always func(t *testing.T, ws []world) error
		least  int // writes, at least
	}{
		{name: "first", orgs: []string{"x"}, settled: func(t *testing.T, g *gate, ws []world) error {
			return errors.Join(gatewaysTrue(t), allowIs(g, map[string][]string{ws[0].org.Name: {"helper:orders.get_order"}}), recordsSettled(t, ws))
		}, least: 8},
		{name: "refused", orgs: []string{"a", "b"}, before: func(t *testing.T, g *gate, ws []world) {
			bad, good := ws[0], ws[1]
			bad.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
			t.Run("before", func(t *testing.T) {
				cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
				liveIs(t, g, map[string][]string{bad.org.Name: {"helper:orders.get_order,orders.issue_refund"}, good.org.Name: {"helper:orders.get_order"}})
				gatewaysAre(t, "True", "GatewaysDeployed")
				testcluster.Eventually(t, func() error { return recordsSettled(t, ws) })
			})
			g.set(func(g *gate) { g.refuses = "rogue" })
			bad.grant(t, map[string][]string{"helper": {"orders.get_order"}, "rogue": {"orders.get_order"}})
			good.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
		}, settled: func(t *testing.T, g *gate, ws []world) error {
			bad, good := ws[0], ws[1]
			if err := errors.Join(gatewaysTrue(t), recordsSettled(t, ws),
				allowIs(g, map[string][]string{bad.org.Name: {"helper:orders.get_order"}, good.org.Name: {"helper:orders.get_order,orders.issue_refund"}})); err != nil {
				return err
			}
			r, _ := recordOf(t, "live-"+bad.org.Name+"--gw")
			if field(r, "parts", "tools", "refused") == nil || field(r, "parts", "models", "refused") == nil {
				return fmt.Errorf("the bad change isn't refused in both parts: %v", r)
			}
			return nil
		}, least: 15},
		// A deploy is open, since a copy is cut off. A right that it gives is taken away, and it's replaced.
		{name: "replaced", orgs: []string{"a", "b"}, before: func(t *testing.T, g *gate, ws []world) {
			t.Run("before", func(t *testing.T) {
				cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
				liveIs(t, g, map[string][]string{ws[0].org.Name: {"helper:orders.get_order"}, ws[1].org.Name: {"helper:orders.get_order"}})
				gatewaysAre(t, "True", "GatewaysDeployed")
				testcluster.Eventually(t, func() error { return recordsSettled(t, ws) })
				cutsOff(g)
				ws[0].grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
				liveIs(t, g, map[string][]string{ws[0].org.Name: {"helper:orders.get_order,orders.issue_refund"}, ws[1].org.Name: {"helper:orders.get_order"}})
			})
			ws[0].grant(t, map[string][]string{"helper": {"orders.get_order"}}) // as it's live
			g.set(func(g *gate) { g.cut, g.lag = "", true })                    // copy one keeps the refund until the next deploy
		}, settled: func(t *testing.T, g *gate, ws []world) error {
			g.set(func(g *gate) { // the copies take what comes after the first deploy
				if len(g.deploys) > 0 && g.sent["tools"] != g.has["tools"] {
					g.lag = false
				}
			})
			return errors.Join(gatewaysTrue(t), recordsSettled(t, ws),
				allowIs(g, map[string][]string{ws[0].org.Name: {"helper:orders.get_order"}, ws[1].org.Name: {"helper:orders.get_order"}}))
		}, least: 4},
		// One Org's Tool doesn't go live with its change. The other Org's change does.
		{name: "down", orgs: []string{"a", "b"}, before: func(t *testing.T, g *gate, ws []world) {
			t.Run("before", func(t *testing.T) {
				cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
				liveIs(t, g, map[string][]string{ws[0].org.Name: {"helper:orders.get_order"}, ws[1].org.Name: {"helper:orders.get_order"}})
				gatewaysAre(t, "True", "GatewaysDeployed")
				testcluster.Eventually(t, func() error { return recordsSettled(t, ws) })
			})
			g.set(func(g *gate) { g.fails["Tool "+ws[0].org.Name+"/orders"] = "UnsafeDocument" })
			for _, w := range ws {
				w.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
			}
		}, settled: func(t *testing.T, g *gate, ws []world) error {
			if err := errors.Join(gatewaysTrue(t), recordsSettled(t, ws),
				allowIs(g, map[string][]string{ws[0].org.Name: {"helper:"}, ws[1].org.Name: {"helper:orders.get_order,orders.issue_refund"}})); err != nil {
				return err
			}
			return downIsKnown(t, ws)
		}, always: func(t *testing.T, ws []world) error {
			// The new rules are never there as live without it, not even between two writes. Else the Tool would be Published for a moment.
			r, _ := recordOf(t, "live-"+ws[0].org.Name+"--gw")
			if !strings.Contains(fmt.Sprint(field(r, "parts", "tools", "live", "rules", "agents")), "orders.issue_refund") {
				return nil
			}
			return downIsKnown(t, ws)
		}, least: 6},
	} {
		t.Run(s.name, func(t *testing.T) {
			run := func(name string, writes int) (killed bool, is string) {
				t.Run(name, func(t *testing.T) {
					gatewayPlatform(t)
					g, f := newGate(), newFuse(writes)
					var ws []world
					for _, o := range s.orgs {
						ws = append(ws, newWorld(t, "gk-"+s.name+"-"+name+"-"+o)) // an Org's name has at most 25 characters
					}
					if s.before != nil {
						s.before(t, g, ws)
					}
					t.Run("first", func(t *testing.T) {
						via(f.through).Start(t, gatewayDrivers(g, f), loops.Platform, loops.Gateways)
						testcluster.Eventually(t, func() error {
							if killed = f.isBurnt(); killed {
								return nil
							}
							if err := s.settled(t, g, ws); err != nil {
								return fmt.Errorf("neither killed nor at the end: %w", err)
							}
							f.mu.Lock() // that write can be the one that kills it. It has the lock until it's over
							defer f.mu.Unlock()
							killed = f.isBurnt()
							return nil
						})
					})
					if killed && s.always != nil {
						if err := s.always(t, ws); err != nil {
							t.Errorf("at the stop: %v", err)
						}
					}
					if killed {
						t.Run("next", func(t *testing.T) {
							cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
							testcluster.Eventually(t, func() error { return s.settled(t, g, ws) })
						})
					}
					is = end(t, g, ws)
				})
				return killed, is
			}

			_, want := run("never", 1000)
			n := 1
			for ; n < 150; n++ {
				killed, got := run(fmt.Sprintf("after-%d", n), n)
				if got != want {
					t.Errorf("killed after write %d, the end is\n%s\nand not\n%s", n, got, want)
				}
				if !killed {
					break
				}
			}
			t.Logf("killed after each of %d writes", n-1)
			if n-1 < s.least {
				t.Errorf("that's fewer than %d, so it left some out", s.least)
			}
		})
	}
}

// --- a provider that an Org or the Platform stops using ---

// gates is a gateway driver whose providers are each a stand-in of its own: by `<provider>@<namespace>`, or else by the provider's name. Like
// agentgateway's driver, it finds the gateway from `config.namespace`, and refuses settings without one.
type gates map[string]gateDriver

var _ drivers.Gateway = gates{}

func (g gates) of(p drivers.Provider) (gateDriver, error) {
	ns, _ := p.Config["namespace"].(string)
	if ns == "" {
		return gateDriver{}, &drivers.Error{Reason: "ConfigInvalid", Message: "provider " + p.Name + ": config.namespace is missing"}
	}
	if d, there := g[p.Name+"@"+ns]; there {
		return d, nil
	}
	return g[p.Name], nil
}

func (gates) Hosts(drivers.Provider) []string { return nil }
func (g gates) Check(ctx context.Context, p drivers.Provider) error {
	d, err := g.of(p)
	if err != nil {
		return err
	}
	return d.Check(ctx, p)
}
func (g gates) Render(p drivers.Provider, in drivers.Accepted) (drivers.Rendered, error) {
	d, err := g.of(p)
	if err != nil {
		return drivers.Rendered{}, err
	}
	return d.Render(p, in)
}
func (g gates) Deploy(ctx context.Context, p drivers.Provider, r drivers.Rendered) error {
	d, err := g.of(p)
	if err != nil {
		return err
	}
	return d.Deploy(ctx, p, r)
}
func (g gates) Live(ctx context.Context, p drivers.Provider, want drivers.Rendered) (drivers.Live, error) {
	d, err := g.of(p)
	if err != nil {
		return drivers.Live{}, err
	}
	return d.Live(ctx, p, want)
}

// twoGateways is the drivers of gatewayDrivers, with the stand-in a for the provider gw and b for gw2.
func twoGateways(a, b *gate) drivers.Set {
	set := gatewayDrivers(a, nil)
	set["agentgateway"] = gates{"gw": {a, nil}, "gw2": {b, nil}}
	return set
}

// withGw2 adds the provider gw2, a second gateway.
func withGw2(p *v1alpha1.Platform) {
	p.Spec.Providers["gw2"] = v1alpha1.Provider{Driver: "agentgateway", URL: "https://gw2.example.net"}
}

func platformOf(t *testing.T, change func(*v1alpha1.Platform)) {
	t.Helper()
	edit(t, &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}}, change)
}

// isThere fails the test if a record isn't there.
func isThere(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		recordOf(t, name)
	}
}

// sentHasNoRights says whether the newest deploy of each part gives no Org a right.
func sentHasNoRights(g *gate) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, part := range []string{"models", "tools"} {
		if in := g.rendered[g.sent[part]]; len(in.Orgs) > 0 {
			return fmt.Errorf("the newest deploy of the part %s has %v", part, allows(in))
		}
	}
	return nil
}

// audiencesAre waits until the copies have a configuration in each part whose Orgs, and there are some, all have this audience.
func audiencesAre(t *testing.T, g *gate, models, tools string) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		g.mu.Lock()
		defer g.mu.Unlock()
		for part, want := range map[string]string{"models": models, "tools": tools} {
			orgs := g.rendered[g.has[part]].Orgs
			if len(orgs) == 0 {
				return fmt.Errorf("the part %s has no Org", part)
			}
			for _, o := range orgs {
				if o.Token.Audience != want {
					return fmt.Errorf("the part %s takes tokens for %s, and not for %s", part, o.Token.Audience, want)
				}
			}
		}
		return nil
	})
}

// The audience of a gateway's tokens is its provider's `audience`, or its name if there's none, and the part. So a token for one works at no
// other. A change of it is deployed at once, and gives nobody more.
//
// Rule: docs/CONTROLLER.md#the-audience-of-a-gateway
func TestTheAudienceOfAGatewaysTokens(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t, withGw2, func(p *v1alpha1.Platform) { p.Spec.Use.Models, p.Spec.Use.Tools = "gw2", "gw2" })
	a, b := newGate(), newGate()
	newWorldUsing(t, "gw-audience-a", &v1alpha1.OrgUse{Models: "gw", Tools: "gw"})
	newWorld(t, "gw-audience-b")
	cluster.Start(t, twoGateways(a, b), loops.Platform, loops.Gateways)
	audiencesAre(t, a, "gw-models", "gw-tools")
	audiencesAre(t, b, "gw2-models", "gw2-tools")
	gatewaysAre(t, "True", "GatewaysDeployed")

	platformOf(t, func(p *v1alpha1.Platform) {
		gw := p.Spec.Providers["gw"]
		gw.Audience = "shop"
		p.Spec.Providers["gw"] = gw
	})
	audiencesAre(t, a, "shop-models", "shop-tools")
	gatewaysAre(t, "True", "GatewaysDeployed")
	liveIs(t, a, map[string][]string{"gw-audience-a": {"helper:orders.get_order"}})
	audiencesAre(t, b, "gw2-models", "gw2-tools")
	a.mu.Lock()
	defer a.mu.Unlock()
	for hash, in := range a.rendered {
		for org, has := range allows(in) {
			if org != "gw-audience-a" || (in.Part == "tools" && !slices.Equal(has, []string{"helper:orders.get_order"})) {
				t.Errorf("the configuration %s gives %s %v", hash, org, has)
			}
		}
	}
}

// Two gateways get one audience. The one that has it live keeps its Orgs' rights, and still loses those that are taken away. The other gives
// nobody any, until one of them gets another audience.
//
// Rule: docs/CONTROLLER.md#the-audience-of-a-gateway
func TestTwoGatewaysWithOneAudience(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t, withGw2)
	a, b := newGate(), newGate()
	stays, moves := newWorld(t, "gw-shared-a"), newWorld(t, "gw-shared-b")
	stays.grant(t, map[string][]string{"helper": {"orders.get_order", "orders.issue_refund"}})
	cluster.Start(t, twoGateways(a, b), loops.Platform, loops.Gateways)
	liveIs(t, a, map[string][]string{"gw-shared-a": {"helper:orders.get_order,orders.issue_refund"}, "gw-shared-b": {"helper:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")

	audience := func(is string) {
		platformOf(t, func(p *v1alpha1.Platform) {
			gw2 := p.Spec.Providers["gw2"]
			gw2.Audience = is
			p.Spec.Providers["gw2"] = gw2
		})
	}
	audience("gw")
	becomes(t, &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}}, "ConfigValid", "False", "SameAudience")
	edit(t, moves.org, func(o *v1alpha1.Org) { o.Spec.Use = &v1alpha1.OrgUse{Models: "gw2", Tools: "gw2"} })
	stays.grant(t, map[string][]string{"helper": {"orders.get_order"}})
	liveIs(t, a, map[string][]string{"gw-shared-a": {"helper:orders.get_order"}})
	time.Sleep(time.Second)
	b.mu.Lock()
	for hash, in := range b.rendered {
		if len(in.Orgs) > 0 {
			t.Errorf("the second gateway's configuration %s gives rights: %v", hash, allows(in))
		}
	}
	b.mu.Unlock()

	audience("shop")
	audiencesAre(t, b, "shop-models", "shop-tools")
	liveIs(t, b, map[string][]string{"gw-shared-b": {"helper:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	audiencesAre(t, a, "gw-models", "gw-tools")
}

// An Org that moves to another gateway gets its rights there. The first gateway gets a configuration without them, and the Org's record of
// it goes only when that's live.
func TestAnOrgThatMovesToAnotherGateway(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t, withGw2)
	a, b := newGate(), newGate()
	w := newWorld(t, "gw-move")
	cluster.Start(t, twoGateways(a, b), loops.Platform, loops.Gateways)
	liveIs(t, a, map[string][]string{"gw-move": {"helper:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")

	a.set(func(g *gate) { g.lag = true })
	n := a.deployed("tools")
	edit(t, w.org, func(o *v1alpha1.Org) { o.Spec.Use = &v1alpha1.OrgUse{Models: "gw2", Tools: "gw2"} })
	liveIs(t, b, map[string][]string{"gw-move": {"helper:orders.get_order"}})
	deploysAre(t, a, n+1)
	testcluster.Eventually(t, func() error { return sentHasNoRights(a) })
	// The copies of gw don't take it yet: the Org's rights are still there, and so is its record.
	looksAgain(t, a, 5)
	liveIs(t, a, map[string][]string{"gw-move": {"helper:orders.get_order"}})
	isThere(t, "live-gw-move--gw", "live-gw-move--gw2")
	gatewaysAre(t, "Unknown", "Deploying")

	a.set(func(g *gate) { g.lag = false })
	liveIs(t, a, map[string][]string{})
	recordIsGone(t, "live-gw-move--gw")
	gatewaysAre(t, "True", "GatewaysDeployed")
	isThere(t, "live-gw-move--gw2")
}

// A provider that the Platform stops using, and still names, gets a configuration without rights. When that's live, its records go. That's
// so also when the provider's driver isn't a gateway's any more: the driver of the last deploy takes the rights away, with the settings
// of the last deploy. The stand-in refuses the new settings, as agentgateway's driver does.
func TestAProviderThatThePlatformStopsUsing(t *testing.T) {
	for _, c := range []struct {
		name, org, says string
		change          func(p *v1alpha1.Platform)
	}{
		{"it's still a gateway", "gw-stop-a", "0 of 2 copies of the gateway", func(p *v1alpha1.Platform) { p.Spec.Use.Models, p.Spec.Use.Tools = "gw2", "gw2" }},
		{"its driver isn't a gateway's", "gw-stop-b", "the driver agentgateway takes the rights away from the last configuration", func(p *v1alpha1.Platform) {
			p.Spec.Use.Models, p.Spec.Use.Tools = "gw2", "gw2"
			p.Spec.Providers["gw"] = v1alpha1.Provider{Driver: "openai-compatible", URL: "https://gw.example.net/v1", Credential: &v1alpha1.Secret{Name: "gw-stop"}}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			loops.QuickGateways(t, 0)
			putSecret(t, "gw-stop", "gw.example.net,gw2.example.net", "api-key")
			gatewayPlatform(t, withGw2)
			a, b := newGate(), newGate()
			newWorld(t, c.org)
			cluster.Start(t, twoGateways(a, b), loops.Platform, loops.Gateways)
			liveIs(t, a, map[string][]string{c.org: {"helper:orders.get_order"}})
			gatewaysAre(t, "True", "GatewaysDeployed")
			gw, _ := recordOf(t, "live--gw")
			if got := field(gw, "parts", "tools", "target", "driver"); got != "agentgateway" {
				t.Errorf("the gateway's record doesn't name the driver: %v", gw)
			}

			a.set(func(g *gate) { g.lag = true })
			n := a.deployed("tools")
			platformOf(t, c.change)
			liveIs(t, b, map[string][]string{c.org: {"helper:orders.get_order"}})
			deploysAre(t, a, n+1)
			testcluster.Eventually(t, func() error { return sentHasNoRights(a) })
			looksAgain(t, a, 5)
			liveIs(t, a, map[string][]string{c.org: {"helper:orders.get_order"}})
			isThere(t, "live--gw", "live-"+c.org+"--gw")
			gatewaysSay(t, "Unknown", "Deploying", c.says)

			a.set(func(g *gate) { g.lag = false })
			liveIs(t, a, map[string][]string{})
			recordIsGone(t, "live-"+c.org+"--gw")
			recordIsGone(t, "live--gw")
			gatewaysAre(t, "True", "GatewaysDeployed")
		})
	}
}

// A provider that's taken out of the Platform keeps its last configuration, with its rights. GatewaysDeployed is False, and says to put the
// provider back. With the provider back, the loop takes the rights away, and then forgets the provider.
func TestAProviderThatIsTakenOutKeepsItsRights(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t, withGw2)
	a, b := newGate(), newGate()
	newWorld(t, "gw-taken-out")
	cluster.Start(t, twoGateways(a, b), loops.Platform, loops.Gateways)
	liveIs(t, a, map[string][]string{"gw-taken-out": {"helper:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")

	var was v1alpha1.Provider
	n := a.deployed("tools")
	platformOf(t, func(p *v1alpha1.Platform) {
		was = p.Spec.Providers["gw"]
		p.Spec.Use.Models, p.Spec.Use.Tools = "gw2", "gw2"
		delete(p.Spec.Providers, "gw")
	})
	liveIs(t, b, map[string][]string{"gw-taken-out": {"helper:orders.get_order"}})
	gatewaysSay(t, "False", "NotFound", "Its last configuration can still be live, with its rights. Put the provider back")
	looksAgain(t, b, 5)
	gatewaysAre(t, "False", "NotFound")
	if got := a.deployed("tools"); got != n {
		t.Errorf("%d deploys to a provider that isn't there", got-n)
	}
	liveIs(t, a, map[string][]string{"gw-taken-out": {"helper:orders.get_order"}})
	isThere(t, "live--gw", "live-gw-taken-out--gw")

	platformOf(t, func(p *v1alpha1.Platform) { p.Spec.Providers["gw"] = was })
	liveIs(t, a, map[string][]string{})
	recordIsGone(t, "live-gw-taken-out--gw")
	recordIsGone(t, "live--gw")
	gatewaysAre(t, "True", "GatewaysDeployed")
}

// A provider whose settings or gateway driver change keeps its configuration where the last deploy put it. The loop takes the rights away
// there first, with the driver and settings of the last deploy. Only then does it deploy at the new place, and its Orgs get their rights there.
func TestAProviderWhoseSettingsChange(t *testing.T) {
	for _, c := range []struct {
		name, org string
		drivers   func(a, b *gate) drivers.Set
		change    func(p *v1alpha1.Platform)
		target    string // the driver of the new place
	}{
		{"another namespace", "gw-ns", func(a, b *gate) drivers.Set {
			set := gatewayDrivers(a, nil)
			set["agentgateway"] = gates{"gw@loopstrata-gateways": {a, nil}, "gw@ns2": {b, nil}}
			return set
		}, func(p *v1alpha1.Platform) {
			gw := p.Spec.Providers["gw"]
			gw.Config = map[string]any{"namespace": "ns2"}
			p.Spec.Providers["gw"] = gw
		}, "agentgateway"},
		{"another gateway driver", "gw-driver", func(a, b *gate) drivers.Set {
			set := gatewayDrivers(a, nil)
			set["agentgateway"] = gates{"gw": {a, nil}}
			set["akamai-ai-api-manager"] = gateDriver{b, nil}
			return set
		}, func(p *v1alpha1.Platform) {
			p.Spec.Providers["gw"] = v1alpha1.Provider{Driver: "akamai-ai-api-manager", URL: "https://gw.example.net", Credential: &v1alpha1.Secret{Name: "gw-akamai"}, Config: map[string]any{"project": "acme"}}
		}, "akamai-ai-api-manager"},
	} {
		t.Run(c.name, func(t *testing.T) {
			loops.QuickGateways(t, 0)
			putSecret(t, "gw-akamai", "gw.example.net", "deploy-key")
			gatewayPlatform(t)
			a, b := newGate(), newGate()
			newWorld(t, c.org)
			cluster.Start(t, c.drivers(a, b), loops.Platform, loops.Gateways)
			liveIs(t, a, map[string][]string{c.org: {"helper:orders.get_order"}})
			gatewaysAre(t, "True", "GatewaysDeployed")

			a.set(func(g *gate) { g.lag = true })
			n := a.deployed("tools")
			platformOf(t, c.change)
			deploysAre(t, a, n+1)
			testcluster.Eventually(t, func() error { return sentHasNoRights(a) })
			looksAgain(t, a, 5)
			// The old place keeps the rights until its copies take the configuration without them. The new place gets nothing meanwhile.
			liveIs(t, a, map[string][]string{c.org: {"helper:orders.get_order"}})
			isThere(t, "live--gw", "live-"+c.org+"--gw")
			gatewaysSay(t, "Unknown", "Deploying", "the provider's driver or settings changed. Its Orgs get rights at the new place after the driver agentgateway takes the rights away")
			if got := b.deployed("tools"); got != 0 {
				t.Errorf("%d deploys at the new place before the old one had no rights", got)
			}

			a.set(func(g *gate) { g.lag = false })
			liveIs(t, a, map[string][]string{})
			liveIs(t, b, map[string][]string{c.org: {"helper:orders.get_order"}})
			gatewaysAre(t, "True", "GatewaysDeployed")
			gw, _ := recordOf(t, "live--gw")
			if got := field(gw, "parts", "tools", "target", "driver"); got != c.target {
				t.Errorf("the gateway's record names the driver %v, and not %s: %v", got, c.target, gw)
			}
		})
	}
}

// The driver left out the only Org, so the live configuration has no rights already. When the settings change, there's nothing to take away, and the Org
// gets its rights at the new place. Such a change is what the refusal asks for: a policy with limits is refused until the settings have a counter.
func TestSettingsThatChangeAfterTheDriverLeftOutEachOrg(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	a, b := newGate(), newGate()
	a.drops = true
	newWorld(t, "gw-dropped")
	set := gatewayDrivers(a, nil)
	set["agentgateway"] = gates{"gw@loopstrata-gateways": {a, nil}, "gw@ns2": {b, nil}}
	cluster.Start(t, set, loops.Platform, loops.Gateways)
	gatewaysAre(t, "True", "GatewaysDeployed")
	if r, _ := recordOf(t, "live-gw-dropped--gw"); field(r, "parts", "tools", "live", "left") == nil {
		t.Fatalf("the record doesn't say that the Org was left out: %v", r)
	}
	liveIs(t, a, map[string][]string{})

	platformOf(t, func(p *v1alpha1.Platform) {
		gw := p.Spec.Providers["gw"]
		gw.Config = map[string]any{"namespace": "ns2"}
		p.Spec.Providers["gw"] = gw
	})
	liveIs(t, b, map[string][]string{"gw-dropped": {"helper:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
}

// A provider whose driver isn't a gateway's any more, while an Org still uses it: the driver of the last deploy takes the rights away, with
// the settings of the last deploy. When that's live, the records go, and the Org gets no rights. The Platform's own check refuses that
// driver for the part, so GatewaysDeployed waits for DriversFound. The loop's own verdict, WrongPart with "Meanwhile", isn't shown.
func TestAProviderThatIsNoGatewayWhileAnOrgUsesIt(t *testing.T) {
	loops.QuickGateways(t, 0)
	putSecret(t, "gw-no-gw-key", "gw.example.net", "api-key")
	gatewayPlatform(t, withGw2)
	a, b := newGate(), newGate()
	newWorld(t, "gw-no-gateway")
	cluster.Start(t, twoGateways(a, b), loops.Platform, loops.Gateways)
	liveIs(t, a, map[string][]string{"gw-no-gateway": {"helper:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")

	a.set(func(g *gate) { g.lag = true })
	n := a.deployed("tools")
	platformOf(t, func(p *v1alpha1.Platform) {
		p.Spec.Providers["gw"] = v1alpha1.Provider{Driver: "openai-compatible", URL: "https://gw.example.net/v1", Credential: &v1alpha1.Secret{Name: "gw-no-gw-key"}}
	})
	deploysAre(t, a, n+1)
	testcluster.Eventually(t, func() error { return sentHasNoRights(a) })
	gatewaysAre(t, "Unknown", "Waiting")
	looksAgain(t, a, 5)
	liveIs(t, a, map[string][]string{"gw-no-gateway": {"helper:orders.get_order"}})
	isThere(t, "live--gw", "live-gw-no-gateway--gw")

	a.set(func(g *gate) { g.lag = false })
	liveIs(t, a, map[string][]string{})
	recordIsGone(t, "live-gw-no-gateway--gw")
	recordIsGone(t, "live--gw")
	gatewaysAre(t, "Unknown", "Waiting")
	if got := a.deployed("tools"); got != n+1 {
		t.Errorf("%d deploys after the one without rights", got-n-1)
	}
}

// If this program has no driver for the last deploy, the loop can't take the rights away. GatewaysDeployed is False, deploys nothing at
// the new place, and keeps the records.
func TestAGatewayWhoseLastDriverIsNotInTheProgram(t *testing.T) {
	loops.QuickGateways(t, 0)
	putSecret(t, "gw-lost-driver", "gw.example.net", "deploy-key")
	gatewayPlatform(t)
	a, b := newGate(), newGate()
	newWorld(t, "gw-lost-driver")
	t.Run("first", func(t *testing.T) {
		cluster.Start(t, gatewayDrivers(a, nil), loops.Platform, loops.Gateways)
		liveIs(t, a, map[string][]string{"gw-lost-driver": {"helper:orders.get_order"}})
		gatewaysAre(t, "True", "GatewaysDeployed")
	})
	t.Run("next", func(t *testing.T) {
		platformOf(t, func(p *v1alpha1.Platform) {
			p.Spec.Providers["gw"] = v1alpha1.Provider{Driver: "akamai-ai-api-manager", URL: "https://gw.example.net", Credential: &v1alpha1.Secret{Name: "gw-lost-driver"}, Config: map[string]any{"project": "acme"}}
		})
		set := gatewayDrivers(a, nil)
		delete(set, "agentgateway")
		set["akamai-ai-api-manager"] = gateDriver{b, nil}
		cluster.Start(t, set, loops.Platform, loops.Gateways)
		gatewaysSay(t, "False", "WrongPart", "this program has no gateway driver agentgateway, which made the last configuration. "+
			"Its last configuration can still be live, with its rights. Correct this")
		isThere(t, "live--gw", "live-gw-lost-driver--gw")
		if got := b.deployed("tools"); got != 0 {
			t.Errorf("%d deploys at the new place while the old one can still have rights", got)
		}
	})
}

// --- each policy once ---

// An Org's record has each policy once, and two at most. While the part models deploys a policy, the part tools takes away what a newer one
// takes away, and waits to give the rest.
func TestARecordHasEachPolicyOnce(t *testing.T) {
	loops.QuickGateways(t, 0)
	m := modelPlatform(t)
	g := newGate()
	w := newWorld(t, "gw-once")
	roles := map[string]any{"orders.get_order": []string{"customer"}, "orders.issue_refund": []string{"customer"}}
	grant := func(ops []string, models []string) {
		t.Helper()
		policy(t, w.org, w.tool, w.agents, map[string]any{"roles": roles, "agents": map[string]any{"helper": map[string]any{"tools": ops, "models": models}}}, nil)
	}
	held := func() (map[string]any, map[string]string) {
		t.Helper()
		r, _ := recordOf(t, "live-gw-once--gw")
		policies, _ := r["policies"].(map[string]any)
		refs := map[string]string{}
		for _, part := range []string{"models", "tools"} {
			for _, state := range []string{"live", "deploying"} {
				if ref, ok := field(r, "parts", part, state, "policy").(string); ok {
					refs[part+" "+state] = ref
				}
			}
		}
		return policies, refs
	}
	grant([]string{"orders.get_order"}, []string{})
	cluster.Start(t, gatewayDrivers(g, nil), loops.Platform, loops.Gateways)
	liveIs(t, g, map[string][]string{"gw-once": {"helper:orders.get_order"}})
	gatewaysAre(t, "True", "GatewaysDeployed")
	if policies, refs := held(); len(policies) != 1 || refs["models live"] != refs["tools live"] || policies[refs["tools live"]] == nil {
		t.Errorf("the record has %d policies, and the parts name %v", len(policies), refs)
	}

	// The part models doesn't go live. The part tools does.
	g.set(func(g *gate) { g.slow = "models" })
	n := g.deployed("models")
	grant([]string{"orders.get_order", "orders.issue_refund"}, []string{m.Name})
	liveIs(t, g, map[string][]string{"gw-once": {"helper:orders.get_order,orders.issue_refund"}})
	testcluster.Eventually(t, func() error {
		if got := g.deployed("models"); got != n+1 {
			return fmt.Errorf("%d deploys of the part models", got-n)
		}
		return nil
	})
	// A third policy. The part tools takes get_order away at once, but its record doesn't name the third policy yet.
	grant([]string{"orders.issue_refund"}, []string{m.Name})
	liveIs(t, g, map[string][]string{"gw-once": {"helper:orders.issue_refund"}})
	looksAgain(t, g, 5)
	policies, refs := held()
	if len(policies) != 2 || refs["tools live"] != refs["models deploying"] || refs["models live"] == refs["models deploying"] {
		t.Errorf("the record has %d policies, and the parts name %v", len(policies), refs)
	}
	for ref, p := range policies {
		if ops := field(p, "spec", "agents", "helper", "tools"); fmt.Sprint(ops) == "[orders.issue_refund]" {
			t.Errorf("the record has the third policy, %s, while the part models deploys the second", ref)
		}
	}

	// The part models goes live. Then both parts name the third policy, and the record has only that.
	g.set(func(g *gate) { g.slow = "" })
	gatewaysAre(t, "True", "GatewaysDeployed")
	testcluster.Eventually(t, func() error {
		policies, refs := held()
		ref := refs["tools live"]
		if len(policies) != 1 || len(refs) != 2 || refs["models live"] != ref || fmt.Sprint(field(policies[ref], "spec", "agents", "helper", "tools")) != "[orders.issue_refund]" {
			return fmt.Errorf("the record has %d policies, and the parts name %v", len(policies), refs)
		}
		return nil
	})
	liveIs(t, g, map[string][]string{"gw-once": {"helper:orders.issue_refund"}})
}
