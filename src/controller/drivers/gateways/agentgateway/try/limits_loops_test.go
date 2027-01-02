package try

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/config"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/gateways/agentgateway"
	"loopstrata.org/controller/drivers/modelservices"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/status"
	"loopstrata.org/controller/testcluster"
)

// The step limits-loops is for limits.sh too. Here nobody gives the driver its limits: they're in Orgs and AccessPolicies, and the controller's own
// loops bring them to the gateway. The cluster can have a Platform already, and there's only one in a cluster. So our kinds are in an API server of
// this pod's own, with our CRDs, admission policies and rights. The gateway, its copies and the counter are the cluster's.
//
// Stand-ins: the identity provider, the sandboxes, the issuer of tokens and the model service. The test writes each Agent's identity client in its
// status, because the Agents' loop isn't here.

const loopsStep = "limits-loops"

// private is that API server. Only this step and tool-keys have one.
var private *testcluster.Cluster

// issuers is an identity provider whose tokens the stand-in issuer signs. What isn't written here isn't called.
type issuers struct{ drivers.Identity }

func (issuers) Hosts(drivers.Provider) []string               { return nil }
func (issuers) Check(context.Context, drivers.Provider) error { return nil }
func (issuers) KeepOrg(_ context.Context, _ drivers.Provider, o drivers.Org, _ []string) (string, error) {
	return o.Name, nil
}
func (issuers) SignIn(_ drivers.Provider, _ drivers.Org, place string) (drivers.SignIn, error) {
	return drivers.SignIn{Issuer: issuerAt + place}, nil
}
func (issuers) Token(_ drivers.Provider, _ drivers.Org, place, audience string) (drivers.Token, error) {
	return drivers.Token{Issuer: issuerAt + place, Keys: issuerAt + place + "/jwks", Audience: audience, Agent: "azp", Roles: "realm_access.roles"}, nil
}

// A field with the name Sandboxes would hide the method Sandboxes.
type sandboxDriver = drivers.Sandboxes

type noSandboxes struct{ sandboxDriver }

func (noSandboxes) Hosts(drivers.Provider) []string               { return nil }
func (noSandboxes) Check(context.Context, drivers.Provider) error { return nil }
func (noSandboxes) KeepSpace(_ context.Context, _ drivers.Provider, o drivers.Org) (string, error) {
	return o.Marked(), nil
}
func (noSandboxes) LetRead(context.Context, drivers.Provider, string, string) error { return nil }

var (
	_ drivers.Tokens    = issuers{}
	_ drivers.Sandboxes = noSandboxes{}
)

// limitsLoops: people write limits in Orgs and AccessPolicies. The controller's own loops bring them to the gateway, and they hold
// there.
func limitsLoops(t *testing.T) {
	cfg, err := config.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	kube, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	w := &limited{run: &run{t: t, ctx: t.Context(), kube: kube}, audience: "agw-models"}
	for _, ip := range w.copies() {
		w.ips = append(w.ips, ip)
	}
	if len(w.ips) != 2 {
		t.Fatalf("the gateway has %d copies, and not 2", len(w.ips))
	}

	// What people write.
	config := map[string]any{"namespace": gatewayNS}
	withCounter := map[string]any{"namespace": gatewayNS, "counter": map[string]any{"namespace": os.Getenv("COUNTER_NAMESPACE")}}
	platform := &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.PlatformSpec{
		Use: v1alpha1.PlatformUse{Identity: "login", Models: "agw"},
		Providers: map[string]v1alpha1.Provider{
			"login":    {Driver: "keycloak", URL: "https://stand-in.example.net", Credential: &v1alpha1.Secret{Name: "login"}},
			"agw":      {Driver: "agentgateway", URL: "http://" + gwHost, Config: config},
			"in-house": {Driver: "openai-compatible", URL: modelAt, Config: map[string]any{"auth": "none"}},
		}}}
	acme := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "acme"}, Spec: v1alpha1.OrgSpec{Roles: []string{"customer"},
		Limits: &v1alpha1.OrgLimits{ModelTokensPerDay: 5000, PerUser: &v1alpha1.Rate{RequestsPerMinute: 20}}}}
	globex := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "globex"}, Spec: v1alpha1.OrgSpec{Roles: []string{"customer"}}}
	policyOf := func(org string, agents map[string]v1alpha1.AgentGrant) *v1alpha1.AccessPolicy {
		return &v1alpha1.AccessPolicy{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: org}, Spec: v1alpha1.AccessPolicySpec{Agents: agents}}
	}
	m1 := []string{"m1"}
	// Acme's agent a has the Org's limit for each user. Its agent b has one of its own instead.
	ofAcme := policyOf("acme", map[string]v1alpha1.AgentGrant{
		"a": {Models: m1, Budget: &v1alpha1.Budget{ModelTokensPerDay: 1000}},
		"b": {Models: m1, PerUser: &v1alpha1.Rate{ModelTokensPerDay: 100}}})
	ofGlobex := policyOf("globex", map[string]v1alpha1.AgentGrant{"a": {Models: m1, PerUser: &v1alpha1.Rate{RequestsPerMinute: 20, ModelTokensPerDay: 100}}})

	w.create(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "login", Namespace: testcluster.Namespace, Annotations: map[string]string{drivers.HostsAnnotation: "stand-in.example.net"}},
		Data: map[string][]byte{"client-id": []byte("x"), "client-secret": []byte("x")}}, private.Admin)
	for _, o := range []client.Object{platform, &v1alpha1.Model{ObjectMeta: metav1.ObjectMeta{Name: "m1"}, Spec: v1alpha1.ModelSpec{Provider: "in-house", Upstream: "made-up-1"}}, acme, globex} {
		w.create(o, private.Git)
	}
	private.Start(t, drivers.Set{"keycloak": issuers{}, "substrate": noSandboxes{}, "agentgateway": agentgateway.New(kube), "openai-compatible": modelservices.OpenAICompatible()},
		loops.Platform, loops.Org, loops.Model, loops.AccessPolicy, loops.Gateways)
	for org, names := range map[string][]string{"acme": {"a", "b"}, "globex": {"a"}} {
		for _, name := range names {
			a := &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: org}, Spec: v1alpha1.AgentSpec{Archetype: "service", Port: 8080,
				Image: "registry.example.com/agent@sha256:" + strings.Repeat("0", 64), Resources: &v1alpha1.AgentResources{CPU: "1", Memory: "1Gi"}}}
			w.create(a, private.Git)
			a.Status.IdentityClient = "agent-" + org + "--" + name
			if err := private.Status.Status().Update(w.ctx, a); err != nil {
				t.Fatal(err)
			}
		}
	}
	w.create(ofAcme, private.Git)
	w.create(ofGlobex, private.Git)

	// Refuse, never weaken: without the setting, no call goes through.
	for _, p := range []*v1alpha1.AccessPolicy{ofAcme, ofGlobex} {
		w.becomes(p, "Enforceable", status.False, "counter", time.Minute)
	}
	w.is("Without the setting `counter`: a call for each Org", fmt.Sprint(w.ask(0, "acme", "a", "ann", "hi"), " ", w.ask(0, "globex", "a", "ann", "hi")), "404 404")

	setCounter := func(c map[string]any) time.Time {
		return change(w, platform, func(p *v1alpha1.Platform) {
			agw := p.Spec.Providers["agw"]
			agw.Config = c
			p.Spec.Providers["agw"] = agw
		})
	}
	began := setCounter(withCounter)
	for _, p := range []*v1alpha1.AccessPolicy{ofAcme, ofGlobex} {
		w.becomes(p, "Published", status.True, "", 2*time.Minute)
	}
	w.becomes(platform, "GatewaysDeployed", status.True, "", time.Minute)
	result(t, "With `counter`: both AccessPolicies Published, GatewaysDeployed True, after", since(began))

	w.early()
	codes := map[int]int{}
	for i := range 30 {
		codes[w.ask(i, "acme", "a", "ann", "hi")]++
	}
	w.is("The Org's limit, 20 requests a minute for each user: 30 calls over two copies", fmt.Sprint(codes), "map[200:20 429:10]")
	w.is("Another user, and the same agent and user of the other Org", fmt.Sprint(w.ask(0, "acme", "a", "ben", "hi"), " ", w.ask(1, "globex", "a", "ann", "hi")), "200 200")
	w.is("The policy's limit, 100 tokens a day for each user: 30 for each answer", w.six("globex", "a", "carl", "tokens 30"), "200 200 200 200 429 429")

	_ = w.ask(0, "acme", "a", "eve", "tokens 1000")
	time.Sleep(time.Second)
	w.is("An agent's `budget` is spent: another user of it, the Org's other agent, the other Org",
		fmt.Sprint(w.ask(1, "acme", "a", "fay", "hi"), " ", w.ask(1, "acme", "b", "fay", "hi"), " ", w.ask(1, "globex", "a", "fay", "hi")), "429 200 200")
	_ = w.ask(0, "acme", "b", "eve", "tokens 5000")
	time.Sleep(time.Second)
	w.is("The Org's `modelTokensPerDay` is spent: its other agent, the other Org", fmt.Sprint(w.ask(1, "acme", "b", "gus", "hi"), " ", w.ask(1, "globex", "a", "gus", "hi")), "429 200")

	began = change(w, acme, func(o *v1alpha1.Org) { o.Spec.Limits.ModelTokensPerDay = 1_000_000 })
	w.until(func() bool {
		return w.ask(0, "acme", "b", "gus", "hi") == http.StatusOK && w.ask(1, "acme", "b", "gus", "hi") == http.StatusOK
	}, 3*time.Minute)
	took := since(began)
	w.is("The Org gets a higher `modelTokensPerDay`, after "+took+": agent b, and agent a, whose own budget is spent",
		fmt.Sprint(w.ask(0, "acme", "b", "gus", "hi"), " ", w.ask(1, "acme", "a", "gus", "hi")), "200 429")

	perMinute := func(most int64) string {
		began := change(w, ofGlobex, func(p *v1alpha1.AccessPolicy) { p.Spec.Agents["a"].PerUser.RequestsPerMinute = most })
		w.becomes(ofGlobex, "Published", status.True, "", 2*time.Minute)
		return since(began)
	}
	took = perMinute(3)
	w.early()
	w.is("A lower limit in the policy, 3 a minute, Published after "+took+": six calls", w.six("globex", "a", "hal", "hi"), "200 200 200 429 429 429")
	result(t, "A higher limit in the policy, Published after", perMinute(100000))

	// The setting goes away while the policies need it. Fay's agent has spent its budget. It must not get a call through, whatever the loops do.
	began = setCounter(config)
	for _, p := range []*v1alpha1.AccessPolicy{ofAcme, ofGlobex} {
		w.becomes(p, "Enforceable", status.False, "counter", 2*time.Minute)
	}
	spent, others := map[int]int{}, map[int]int{}
	for i := 0; time.Since(began) < 100*time.Second; i++ { // longer than the loops' 30 s for changes that wait, and their next looks
		spent[w.ask(i, "acme", "a", "fay", "hi")]++
		others[w.ask(i, "globex", "a", "ben", "hi")]++
		time.Sleep(4 * time.Second)
	}
	if spent[http.StatusOK] > 0 {
		t.Errorf("without `counter`, an agent without budget left got %d calls through", spent[http.StatusOK])
	}
	result(t, "`counter` is taken out of the Platform, for 100 s: an agent whose budget is spent, and the other Org", fmt.Sprint(spent, " ", others))
	w.tells(platform, "GatewaysDeployed")
	began = setCounter(withCounter)
	for _, p := range []*v1alpha1.AccessPolicy{ofAcme, ofGlobex} {
		w.becomes(p, "Published", status.True, "", 2*time.Minute)
	}
	result(t, "`counter` is back: both AccessPolicies Published after", since(began))
	// Published means that each copy has the rules, so calls pass at once, also after a deploy without any rights.
	w.is("`counter` is back: the first call for each Org after Published", w.both("ida"), "200 200")
	w.is("`counter` is back: a new user, and the agent whose budget is spent", w.both("ida")+" "+fmt.Sprint(w.ask(0, "acme", "a", "fay", "hi")), "200 200 429")

	// limits.sh stops the counter, and starts it again.
	t.Log("NOW stop ratelimit")
	at := w.until(func() bool { return w.both("ida") == "500 500" }, 2*time.Minute)
	w.is("Without ratelimit, after "+at+": both copies", w.both("ida"), "500 500")
	w.becomes(platform, "Reachable", status.False, "the counter ratelimit in", 3*time.Minute)
	w.tells(platform, "GatewaysDeployed")
	t.Log("NOW start ratelimit")
	at = w.until(func() bool { return w.both("ida") == "200 200" }, 2*time.Minute)
	w.is("With ratelimit again, after "+at+": both copies, and a user who had spent the tokens", w.both("ida")+" "+fmt.Sprint(w.ask(0, "globex", "a", "carl", "hi")), "200 200 429")
	w.becomes(platform, "Reachable", status.True, "", 3*time.Minute)
}

func since(began time.Time) string { return fmt.Sprintf("%.1f s", time.Since(began).Seconds()) }

// create waits for what must be there first, such as the Org's namespace, which the Orgs' loop makes.
func (w *limited) create(o client.Object, by client.Client) {
	w.t.Helper()
	var err error
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if err = by.Create(w.ctx, o); err == nil {
			return
		}
	}
	w.t.Fatalf("%T %s: %v", o, o.GetName(), err)
}

// change is what Argo CD does with a change in git. It gives the time of it.
func change[T client.Object](w *limited, o T, how func(T)) time.Time {
	w.t.Helper()
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := private.Git.Get(w.ctx, client.ObjectKeyFromObject(o), o); err != nil {
			return err
		}
		how(o)
		return private.Git.Update(w.ctx, o)
	}); err != nil {
		w.t.Fatal(err)
	}
	return time.Now()
}

func (w *limited) said(o v1alpha1.Object, condition string) status.Condition {
	w.t.Helper()
	if err := private.Admin.Get(w.ctx, client.ObjectKeyFromObject(o), o); err != nil {
		w.t.Fatal(err)
	}
	return says(o, condition)
}

// becomes waits until a condition is so for the newest spec, with these words in its message.
func (w *limited) becomes(o v1alpha1.Object, condition, is, words string, most time.Duration) {
	w.t.Helper()
	var c status.Condition
	for end := time.Now().Add(most); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if c = w.said(o, condition); c.Status == is && strings.Contains(c.Message, words) {
			if is != status.True {
				w.tells(o, condition)
			}
			return
		}
	}
	for _, c := range o.Head().Conditions { // the cause can be in another one
		w.t.Logf("%s %s: %s %s", o.GetNamespace(), o.GetName(), c.Type, text(c))
	}
	w.t.Fatalf("%T %s %s: %s isn't %s after %s: %s", o, o.GetNamespace(), o.GetName(), condition, is, most, text(c))
}

// tells prints a condition as a person reads it.
func (w *limited) tells(o v1alpha1.Object, condition string) {
	w.t.Helper()
	result(w.t, strings.TrimSpace(fmt.Sprintf("%s %s %s", strings.TrimPrefix(fmt.Sprintf("%T", o), "*v1alpha1."), o.GetNamespace(), o.GetName()))+" says "+condition, text(w.said(o, condition)))
}
