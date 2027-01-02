package loops_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/routes"
	"loopstrata.org/controller/status"
	"loopstrata.org/controller/testcluster"
)

// --- what these tests use ---

// office is an Org with the Agent helper and the Tool orders. What the loops write for it in the broker's namespace goes when the test ends.
type office struct {
	world
	agent *v1alpha1.Agent
	login *login
	gate  *gate
	ate   *ate
}

// agentLoops is the loops that an Agent's rights go through.
var agentLoops = []engine.Loop{loops.Platform, loops.AccessPolicy, loops.Gateways, loops.Agent, loops.Routes}

func newOffice(t *testing.T, name string, change func(*v1alpha1.AgentSpec)) office {
	t.Helper()
	loops.QuickAgents(t)
	t.Cleanup(func() {
		for _, o := range []client.Object{&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "policy-" + name, Namespace: testcluster.Namespace}},
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "routes-" + name, Namespace: "loopstrata-broker"}},
			&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name + "--helper", Namespace: "loopstrata-broker"}}} {
			if err := client.IgnoreNotFound(cluster.Admin.Delete(context.Background(), o)); err != nil {
				t.Error(err)
			}
		}
	})
	o := gatewayOrg(t, name, nil)
	orgStatus(t, o, map[string]string{"identity": "org/" + name, "sandboxes": name + "-space"})
	w := office{world: world{org: o, tool: gatewayTool(t, o)}, login: &login{places: map[string]place{}}, gate: newGate(), ate: newProducts().ate}
	w.agent = newAgent(t, name, "helper", change)
	return w
}

// orgStatus writes what the Org's loop found.
func orgStatus(t *testing.T, o *v1alpha1.Org, scopes map[string]string) {
	t.Helper()
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
		t.Fatal(err)
	}
	o.Status.Scopes = scopes
	o.Status.ObservedGeneration = o.Generation
	o.Status.Conditions = nil
	for _, c := range []string{"IdentityReady", "SandboxesReady", "TracesReady"} {
		o.Status.Conditions = append(o.Status.Conditions, status.Condition{Type: c, Status: "True", Reason: c, ObservedGeneration: o.Generation, LastTransitionTime: time.Now().UTC().Format(time.RFC3339)})
	}
	writeStatus(t, o)
}

// newAgent is a service that needs orders.get_order, unless it's changed.
func newAgent(t *testing.T, org, name string, change func(*v1alpha1.AgentSpec)) *v1alpha1.Agent {
	t.Helper()
	a := &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: org}, Spec: v1alpha1.AgentSpec{Archetype: "service",
		Image: "registry.example.net/agent@sha256:" + strings.Repeat("a", 64), Needs: &v1alpha1.AgentNeeds{Tools: []string{"orders.get_order"}}}}
	if change != nil {
		change(&a.Spec)
	}
	put(t, cluster.Git, a)
	return a
}

func (w office) drivers(f *fuse) drivers.Set {
	return drivers.Set{"keycloak": loginDriver{w.login, f}, "agentgateway": gateDriver{w.gate, f}, "openai-compatible": service{}, "substrate": ateDriver{w.ate, f}}
}

// secret is the Agent's credential as it's stored. It's nil if there's none.
func (w office) secret(t *testing.T) *corev1.Secret {
	t.Helper()
	s := &corev1.Secret{}
	err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: "loopstrata-broker", Name: w.org.Name + "--helper"}, s)
	if apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		t.Fatal(err)
	}
	return s
}

// routes is the Org's record for the broker. It's nil if there's none. It must be one that the broker can use.
func (w office) routes(t *testing.T) *routes.Routes {
	t.Helper()
	cm := &corev1.ConfigMap{}
	err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: "loopstrata-broker", Name: "routes-" + w.org.Name}, cm)
	if apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		t.Fatal(err)
	}
	r := &routes.Routes{}
	if err := json.Unmarshal([]byte(cm.Data["record"]), r); err != nil || r.Good() != nil {
		t.Fatalf("the broker can't use %s: %v, %v", cm.Data["record"], err, r.Good())
	}
	if cm.Labels["loopstrata.org/owner"] != string(w.org.UID) || strings.Contains(cm.Data["record"], password) {
		t.Errorf("the record has the labels %v, or a secret", cm.Labels)
	}
	return r
}

// says waits for a condition, and checks that no secret is in the status.
func (w office) says(t *testing.T, condition, is, reason, words string) {
	t.Helper()
	testcluster.Eventually(t, func() error {
		m := becomes(t, w.agent, condition, is, reason)
		if !strings.Contains(m, words) {
			return fmt.Errorf("%s says %q, and not %q", condition, m, words)
		}
		return nil
	})
	if b, _ := json.Marshal(w.agent.Status); strings.Contains(string(b), password) {
		t.Errorf("a secret is in the status: %s", b)
	}
}

// --- the tests ---

// An Agent gets a client of its own at the identity provider. The broker gets its credential in a Secret, and a record with the
// addresses and audiences of the Org's gateways. To look again asks nothing and writes nothing.
//
// Rule: docs/CONTROLLER.md#what-the-controller-does-for-the-identity-broker
func TestAnAgentGetsItsClientAndItsRoutes(t *testing.T) {
	loops.QuickGateways(t, 0)
	modelPlatform(t)
	w := newOffice(t, "ag-new", func(s *v1alpha1.AgentSpec) { s.Needs.Models = []string{"gw-model"} })
	spec := granting(getOnly)
	helper := spec.Agents["helper"]
	helper.Models = []string{"gw-model"}
	spec.Agents["helper"] = helper
	newPolicy(t, w.world, spec)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
	for _, c := range []string{"IdentityReady", "Granted", "Recoverable"} {
		if conditionOf(w.agent, c).Status != "True" {
			t.Errorf("%s is %+v", c, conditionOf(w.agent, c))
		}
	}
	w.says(t, "Ready", "True", "Ready", "") // release_test.go has what it started

	is, there := w.login.accountOf("ag-new", "helper")
	if !there || is.agent != w.agent.UID || !slices.Equal(is.audiences, []string{"gw-models", "gw-tools"}) {
		t.Fatalf("its client is %+v", is)
	}
	if w.agent.Status.IdentityClient != is.id || w.agent.Status.Audience != "for-"+is.id {
		t.Errorf("the status has the client %q and the audience %q", w.agent.Status.IdentityClient, w.agent.Status.Audience)
	}
	s := w.secret(t)
	if s == nil || string(s.Data["id"]) != is.id || string(s.Data["secret"]) != is.secret || len(s.Data) != 2 ||
		s.Labels["loopstrata.org/owner"] != string(w.agent.UID) || s.Annotations["loopstrata.org/hosts"] != "auth.example.net" {
		t.Fatal("its Secret isn't as the broker needs it")
	}
	r := w.routes(t)
	if r == nil {
		t.Fatal("the broker has no record")
	}
	if r.Org != "ag-new" || r.OrgUID != w.org.UID || r.Space != "ag-new-space" || r.Issuer != "https://auth.example.net/org/ag-new" || r.Audit ||
		len(r.Agents) != 1 || r.Agents["helper"] != (routes.Agent{UID: w.agent.UID, Audience: w.agent.Status.Audience}) {
		t.Errorf("the record is %+v", r)
	}
	if r.Tools == nil || r.Tools.URL != "https://gw.example.net/tools/ag-new" || r.Tools.Audience != "gw-tools" || r.Tools.Requests.User.Form["audience"] != "gw-tools" {
		t.Errorf("the Tools are %+v", r.Tools)
	}
	if r.Models == nil || r.Models.Audience != "gw-models" || len(r.Models.Models) != 1 ||
		r.Models.Models["gw-model"] != (routes.Model{Call: "chat/completions", URL: "https://gw.example.net/models/ag-new/gw-model/v1/chat/completions"}) {
		t.Errorf("the Models are %+v", r.Models)
	}

	// To look again asks the identity provider nothing, and writes nothing.
	asks, version := w.login.asks(), w.agent.ResourceVersion
	time.Sleep(2 * time.Second)
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.agent), w.agent); err != nil {
		t.Fatal(err)
	}
	if now := w.login.asks(); now != asks || w.agent.ResourceVersion != version || w.secret(t).ResourceVersion != s.ResourceVersion {
		t.Errorf("it asked %d times more, or wrote something, while nothing changed", now-asks)
	}
}

// The broker's Secret must have what the identity provider has. A lost one is made again with a new secret: nobody can read the old one.
//
// Rule: docs/CONTROLLER.md#what-the-controller-does-for-the-identity-broker
func TestACredentialThatIsLostOrChanged(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-secret", nil)
	newPolicy(t, w.world, granting(getOnly))
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
	right := func(than string) string {
		t.Helper()
		var is account
		testcluster.Eventually(t, func() error {
			is, _ = w.login.accountOf("ag-secret", "helper")
			s := w.secret(t)
			if s == nil || string(s.Data["secret"]) != is.secret || string(s.Data["id"]) != is.id || s.Annotations["loopstrata.org/hosts"] != "auth.example.net" {
				return errors.New("the Secret doesn't have what the identity provider has")
			}
			if is.secret == than {
				return errors.New("it's the old secret")
			}
			return nil
		})
		return is.secret
	}
	first := right("")
	if err := cluster.Admin.Delete(t.Context(), w.secret(t)); err != nil {
		t.Fatal(err)
	}
	second := right(first)
	for what, change := range map[string]func(*corev1.Secret){
		"another value":  func(s *corev1.Secret) { s.Data["secret"] = []byte("x") },
		"another host":   func(s *corev1.Secret) { s.Annotations["loopstrata.org/hosts"] = "evil.example.net" },
		"one key more":   func(s *corev1.Secret) { s.Data["more"] = []byte("x") },
		"no annotations": func(s *corev1.Secret) { s.Annotations = nil },
	} {
		s := w.secret(t)
		change(s)
		if err := cluster.Controller.Update(t.Context(), s); err != nil {
			t.Fatal(err)
		}
		if got := right(""); got != second {
			t.Errorf("%s: it made a new secret, and the old one was good", what)
		}
		testcluster.Eventually(t, func() error {
			if n := len(w.secret(t).Data); n != 2 {
				return fmt.Errorf("%s: it has %d keys", what, n)
			}
			return nil
		})
	}
}

// A Secret with another mark, or none, is neither used nor changed, and the identity provider is asked for nothing.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestACredentialThatIsNotTheAgents(t *testing.T) {
	for what, labels := range map[string]map[string]string{"another": {"loopstrata.org/owner": "somebody"}, "none": nil} {
		t.Run(what, func(t *testing.T) {
			loops.QuickGateways(t, 0)
			gatewayPlatform(t)
			w := newOffice(t, "ag-mark-"+what, nil)
			newPolicy(t, w.world, granting(getOnly))
			theirs := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: w.org.Name + "--helper", Namespace: "loopstrata-broker", Labels: labels}, Data: map[string][]byte{"id": []byte("theirs")}}
			by := cluster.Admin // the admission policies let only the controller mark a Secret
			if labels != nil {
				by = cluster.Controller
			}
			if err := by.Create(t.Context(), theirs); err != nil { // newOffice removes it
				t.Fatal(err)
			}
			cluster.Start(t, w.drivers(nil), agentLoops...)
			w.says(t, "IdentityReady", "False", "NotOurs", "Secret "+theirs.Name)
			if w.login.asks() > 0 || w.secret(t).ResourceVersion != theirs.ResourceVersion || w.agent.Status.IdentityClient != "" {
				t.Error("it went on with another's Secret")
			}
			if r := w.routes(t); r != nil && len(r.Agents) > 0 {
				t.Errorf("the broker knows the agents %v", r.Agents)
			}
		})
	}
}

// An Agent that's made again gets nothing of the first: not its credential, and not its rights.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAnAgentMadeAgainGetsNothingOfTheFirst(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-again", nil)
	p := newPolicy(t, w.world, granting(getOnly))
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
	first, old := w.secret(t), w.agent.UID
	remove(t, w.agent)
	goes(t, w.agent)
	testcluster.Eventually(t, func() error {
		if r := w.routes(t); r == nil || len(r.Agents) > 0 {
			return errors.New("the broker still knows the agent that's gone")
		}
		return nil
	})
	w.agent = newAgent(t, w.org.Name, "helper", nil)
	w.says(t, "Granted", "False", "NewOwner", "an earlier Agent")
	if is, _ := w.login.accountOf(w.org.Name, "helper"); is.agent != w.agent.UID || is.agent == old || is.secret == string(first.Data["secret"]) {
		t.Errorf("it has the client %+v", is.id)
	}
	if !slices.Equal(w.agent.Status.MissingGrants, []string{"orders.get_order"}) {
		t.Errorf("missingGrants is %v", w.agent.Status.MissingGrants)
	}
	changePolicy(t, p, granting(both))
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
}

// An Agent is Granted only if the policy in force gives all that it asks for. Else its status names what's missing. An Agent that loses
// a right keeps its client. A Tool that's made again isn't the one that was approved.
//
// Rule: docs/CONTROLLER.md#accesspolicy
// Rule: docs/CONTROLLER.md#when-a-right-is-taken-away
func TestWhatAnAgentIsGranted(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	for _, name := range []string{"ag-standard", "ag-extra"} {
		put(t, cluster.Git, &v1alpha1.EgressProfile{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.EgressProfileSpec{Rules: []v1alpha1.EgressProfileRule{{HTTPS: &v1alpha1.Destination{Hosts: []string{"files.example.net"}}}}}})
	}
	w := newOffice(t, "ag-rights", func(s *v1alpha1.AgentSpec) { s.Egress = []string{"ag-standard", "ag-extra"} })
	edit(t, w.org, func(o *v1alpha1.Org) { o.Spec.DefaultEgress = []string{"ag-standard"} })
	orgStatus(t, w.org, w.org.Status.Scopes)
	cluster.Start(t, w.drivers(nil), agentLoops...)

	// Without a policy it gets its client, and no right.
	w.says(t, "Granted", "False", "NotGranted", "orders.get_order")
	if !slices.Equal(w.agent.Status.MissingGrants, []string{"orders.get_order", "egress ag-extra"}) || w.agent.Status.IdentityClient == "" {
		t.Errorf("missingGrants is %v", w.agent.Status.MissingGrants)
	}
	p := newPolicy(t, w.world, granting(getOnly))
	testcluster.Eventually(t, func() error {
		w.says(t, "Granted", "False", "NotGranted", "egress ag-extra")
		if !slices.Equal(w.agent.Status.MissingGrants, []string{"egress ag-extra"}) {
			return fmt.Errorf("missingGrants is %v", w.agent.Status.MissingGrants)
		}
		return nil
	})
	all := granting(getOnly)
	helper := all.Agents["helper"]
	helper.Egress = []string{"ag-extra"}
	all.Agents["helper"] = helper
	changePolicy(t, p, all)
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
	if len(w.agent.Status.MissingGrants) > 0 {
		t.Errorf("missingGrants is %v", w.agent.Status.MissingGrants)
	}

	// A right that's taken away takes Granted away, and the agent keeps its client.
	client := w.agent.Status.IdentityClient
	less := granting(map[string][]string{"helper": {"orders.issue_refund"}})
	less.Agents["helper"] = v1alpha1.AgentGrant{Tools: []string{"orders.issue_refund"}, Egress: []string{"ag-extra"}}
	changePolicy(t, p, less)
	w.says(t, "Granted", "False", "NotGranted", "orders.get_order")
	if w.agent.Status.IdentityClient != client || conditionOf(w.agent, "IdentityReady").Status != "True" || w.routes(t).Agents["helper"].UID != w.agent.UID {
		t.Error("it lost its client with a right")
	}
	// A Tool that's made again isn't the one that was approved.
	changePolicy(t, p, all)
	becomes(t, p, "Enforceable", "True", "Enforceable") // GatewaysReady can still be true from before. A policy that's accepted after the Tool is gone has no uid of it
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
	remove(t, w.tool)
	w.says(t, "Granted", "False", "NotGranted", "orders.get_order")
	w.tool = gatewayTool(t, w.org)
	w.says(t, "Granted", "False", "NewOwner", "orders.get_order")
}

// A new AccessPolicy can bring the grant. So until it's judged, nobody says that the Agent has no right.
func TestAnAgentWhosePolicyIsNotJudgedYet(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-unjudged", nil)
	newPolicy(t, w.world, granting(getOnly))
	t.Run("without its loop", func(t *testing.T) {
		cluster.Start(t, w.drivers(nil), loops.Platform, loops.Gateways, loops.Agent, loops.Routes)
		w.says(t, "Granted", "Unknown", "Waiting", "the AccessPolicy isn't accepted yet, and the version in force doesn't grant orders.get_order")
	})
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
}

// Other archetypes come later, so nothing is made for them.
//
// Rule: docs/CONTROLLER.md#what-version-1-covers
func TestAnAgentThatIsNoServiceGetsNothing(t *testing.T) {
	for _, archetype := range []string{"session", "task"} {
		t.Run(archetype, func(t *testing.T) {
			loops.QuickGateways(t, 0)
			gatewayPlatform(t)
			w := newOffice(t, "ag-"+archetype, func(s *v1alpha1.AgentSpec) { s.Archetype = archetype })
			newPolicy(t, w.world, granting(getOnly))
			cluster.Start(t, w.drivers(nil), agentLoops...)
			w.says(t, "IdentityReady", "False", "NotInThisVersion", archetype)
			if w.login.asks() > 0 || w.secret(t) != nil || w.agent.Status.IdentityClient != "" {
				t.Error("something was made for it")
			}
		})
	}
}

// While the identity provider is down, a new Agent waits, and one that has a client keeps it.
//
// Rule: docs/CONTROLLER.md#when-something-is-down
func TestAnAgentWhileTheIdentityProviderIsDown(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-down", nil)
	newPolicy(t, w.world, granting(getOnly))
	w.login.set(func() { w.login.down = true })
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "IdentityReady", "False", "NoAnswer", "")
	if w.secret(t) != nil {
		t.Error("it has a credential from nowhere")
	}
	w.login.set(func() { w.login.down = false })
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
	had := w.agent.Status
	w.login.set(func() { w.login.down = true })
	if err := cluster.Admin.Delete(t.Context(), w.secret(t)); err != nil { // so that it must ask
		t.Fatal(err)
	}
	w.says(t, "IdentityReady", "False", "NoAnswer", "")
	if w.agent.Status.IdentityClient != had.IdentityClient || w.agent.Status.Audience != had.Audience || w.routes(t).Agents["helper"].Audience != had.Audience {
		t.Error("it lost its client while the provider was down")
	}
}

// What the gateway's driver leaves out, nobody can use. So the Agent isn't GatewaysReady, with the driver's reason.
func TestAnAgentWhoseToolIsLeftOut(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-left", nil)
	w.gate.leaves = true
	newPolicy(t, w.world, granting(getOnly))
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "GatewaysReady", "False", "NotSupported", "Tool ag-left/orders (NotSupported). The controller's log says why")
}

// An operation that acts as the agent needs a role. The policy in force counts, and not one that was refused.
func TestAnAgentWhoseOperationNoRoleMayUse(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-norole", nil)
	edit(t, w.tool, func(tl *v1alpha1.Tool) { tl.Spec.ActsAs = "agent" })
	toolStatus(t, w.tool, []string{"get_order", "issue_refund"}, true)
	spec := granting(getOnly)
	spec.Roles = nil
	p := newPolicy(t, w.world, spec)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	becomes(t, p, "Enforceable", "True", "Enforceable")
	w.says(t, "Granted", "False", "NoRole", "orders.get_order acts as the agent")
	// A policy that gives the role and is refused changes nothing.
	refused := granting(getOnly)
	helper := refused.Agents["helper"]
	helper.PerUser = &v1alpha1.Rate{RequestsPerMinute: 10}
	refused.Agents["helper"] = helper
	changePolicy(t, p, refused)
	becomes(t, p, "Enforceable", "False", "NotSupported")
	w.says(t, "Granted", "False", "NoRole", "orders.get_order acts as the agent")
	changePolicy(t, p, granting(getOnly))
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
}

// silent is a gateway's driver that can't say where the gateway is.
type silent struct{ drivers.Gateway }

// GatewaysReady says what an Agent lacks: an address of the gateway, an address with https, or a deploy that the gateway takes. The
// broker's record leaves out only the addresses that are wrong or not known.
//
// Rule: docs/CONTROLLER.md#what-the-controller-does-for-the-identity-broker
func TestWhyAnAgentIsNotGatewaysReady(t *testing.T) {
	models := func(s *v1alpha1.AgentSpec) { s.Needs = &v1alpha1.AgentNeeds{Models: []string{"gw-model"}} }
	spec := v1alpha1.AccessPolicySpec{Agents: map[string]v1alpha1.AgentGrant{"helper": {Models: []string{"gw-model"}}}}
	for name, c := range map[string]struct {
		set    func(w office, all drivers.Set)
		reason string
		words  string
		lacks  func(*routes.Routes) bool
	}{
		"no-address": {func(w office, all drivers.Set) { all["agentgateway"] = silent{gateDriver{w.gate, nil}} }, "NotSupported", "can't say where the gateway is",
			func(r *routes.Routes) bool { return r.Models == nil && r.Tools == nil }},
		"bad-address": {func(w office, _ drivers.Set) { w.gate.modelAt = "http://gw.example.net/v1" }, "HostNotAllowed", "https",
			func(r *routes.Routes) bool { return r.Models != nil && len(r.Models.Models) == 0 && r.Tools != nil }},
		"refused": {func(w office, _ drivers.Set) { w.gate.refuseAll = true }, "DeployFailed", "the gateway refused this Org's change", nil},
	} {
		t.Run(name, func(t *testing.T) {
			loops.QuickGateways(t, 0)
			modelPlatform(t)
			w := newOffice(t, "ag-"+name, models)
			all := w.drivers(nil)
			c.set(w, all)
			newPolicy(t, w.world, spec)
			cluster.Start(t, all, agentLoops...)
			w.says(t, "GatewaysReady", "False", c.reason, c.words)
			if r := w.routes(t); c.lacks != nil && (r == nil || !c.lacks(r) || r.Agents["helper"].UID != w.agent.UID) {
				t.Errorf("the record is %+v", r)
			}
		})
	}
}

// The controller may lack its rights in the broker's namespace. The Agent says so, and goes on when they're there.
func TestAnAgentWithoutTheBrokersNamespace(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-norights", nil)
	newPolicy(t, w.world, granting(getOnly))
	b := &rbacv1.RoleBinding{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: "loopstrata-broker", Name: "controller"}, b); err != nil {
		t.Fatal(err)
	}
	if err := cluster.Admin.Delete(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	again := sync.OnceFunc(func() {
		b.ResourceVersion, b.UID = "", ""
		if err := cluster.Admin.Create(context.Background(), b); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(again)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "IdentityReady", "False", "Refused", "policies/identity-broker-rights.yaml")
	if w.login.asks() > 0 {
		t.Error("it made a client whose credential it can't keep")
	}
	again()
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
}

// The broker must not go on with a record that's no longer true, and another's record stays as it is.
//
// Rule: docs/CONTROLLER.md#what-the-controller-does-for-the-identity-broker
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestTheBrokersRecordFollowsTheOrg(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-routes", nil)
	newPolicy(t, w.world, granting(getOnly))
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")

	orgStatus(t, w.org, map[string]string{"identity": "org/ag-routes"}) // its space is another's
	testcluster.Eventually(t, func() error {
		if w.routes(t) != nil {
			return errors.New("the record is still there")
		}
		return nil
	})
	w.says(t, "GatewaysReady", "False", "NotFound", "no space for sandboxes")

	theirs := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "routes-ag-routes", Namespace: "loopstrata-broker", Labels: map[string]string{"loopstrata.org/owner": "somebody"}}, Data: map[string]string{"record": "{}"}}
	put(t, cluster.Admin, theirs)
	orgStatus(t, w.org, map[string]string{"identity": "org/ag-routes", "sandboxes": "ag-routes-space"})
	w.says(t, "GatewaysReady", "False", "NotOurs", "ConfigMap routes-ag-routes")
	now := &corev1.ConfigMap{}
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(theirs), now); err != nil || now.ResourceVersion != theirs.ResourceVersion {
		t.Errorf("another's record was changed, %v", err)
	}
	if err := cluster.Admin.Delete(t.Context(), theirs); err != nil {
		t.Fatal(err)
	}
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
	if r := w.routes(t); r == nil || r.Space != "ag-routes-space" {
		t.Errorf("the record is %+v", r)
	}
}

// The controller is killed after each single write. The next one goes on, and the end is the same, but for the secret: it's a new one if nobody
// has the old one.
func TestTheAgentsLoopCanBeKilledAnywhere(t *testing.T) {
	loops.QuickGateways(t, 0)
	run := func(name string, writes int) (killed bool, is string) {
		t.Run(name, func(t *testing.T) {
			gatewayPlatform(t)
			f := newFuse(writes)
			w := newOffice(t, "akill-"+name, nil)
			newPolicy(t, w.world, granting(getOnly))
			settled := func() error {
				if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.agent), w.agent); err != nil {
					return err
				}
				if c := conditionOf(w.agent, "Ready"); c.Status != "True" {
					return fmt.Errorf("Ready is %+v", c)
				}
				return nil
			}
			t.Run("first", func(t *testing.T) {
				via(f.through).Start(t, w.drivers(f), agentLoops...)
				testcluster.Eventually(t, func() error {
					if killed = f.isBurnt(); killed {
						return nil
					}
					if err := settled(); err != nil {
						return fmt.Errorf("neither killed nor at the end: %w", err)
					}
					f.mu.Lock() // that write can be the one that kills it. It has the lock until it's over
					defer f.mu.Unlock()
					killed = f.isBurnt()
					return nil
				})
			})
			if killed {
				t.Run("next", func(t *testing.T) {
					cluster.Start(t, w.drivers(nil), agentLoops...)
					testcluster.Eventually(t, settled)
				})
			}
			if err := settled(); err != nil {
				t.Fatal(err)
			}
			s, r := w.secret(t), w.routes(t)
			has, _ := w.login.accountOf(w.org.Name, "helper")
			if s == nil || r == nil || string(s.Data["secret"]) != has.secret {
				t.Fatal("the broker has no record, or not the credential that counts")
			}
			for i := range w.agent.Status.Conditions {
				w.agent.Status.Conditions[i].LastTransitionTime = ""
			}
			current := w.agent.Status.Revisions.Current
			current.Since = ""
			b, err := json.Marshal([]any{r, s.Labels, s.Annotations, string(s.Data["id"]), w.agent.Status, has.audiences, w.boxes()})
			if err != nil {
				t.Fatal(err)
			}
			is = strings.NewReplacer(string(w.org.UID), "<org>", string(w.agent.UID), "<helper>", string(w.agent.UID[:8]), "<helper8>", w.org.Name, "<name>", current.Template, "<template>").Replace(string(b))
		})
		return killed, is
	}
	_, want := run("never", 1000)
	n := 1
	for ; n < 60; n++ {
		killed, got := run(fmt.Sprintf("after-%d", n), n)
		if got != want {
			t.Errorf("killed after write %d, the end is\n%s\nand not\n%s", n, got, want)
		}
		if !killed {
			break
		}
	}
	t.Logf("killed after each of %d writes", n-1)
	if n-1 < 10 {
		t.Error("that's fewer than 10, so it left some out")
	}
}

// The copy in memory can be old. The Agent is read again before anything is made for it, and nothing is made for one that's gone, going, made
// again or changed.
func TestNothingIsMadeForAnAgentThatIsGoneOrChanged(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	instead := func(r *http.Response, code int, body []byte) {
		r.StatusCode, r.Body, r.ContentLength = code, io.NopCloser(bytes.NewReader(body)), -1
		r.Header.Del("Content-Length")
	}
	for what, change := range map[string]func(body, uid string) string{
		"gone": nil,
		"again": func(body, uid string) string {
			return strings.Replace(body, uid, "00000000-0000-0000-0000-000000000000", 1)
		},
		"going": func(body, _ string) string {
			return strings.Replace(body, `"metadata":{`, `"metadata":{"deletionTimestamp":"2026-01-01T00:00:00Z",`, 1)
		},
		"changed": func(body, _ string) string { return strings.Replace(body, `"generation":1`, `"generation":2`, 1) },
	} {
		t.Run(what, func(t *testing.T) {
			w, asked := newOffice(t, "ag-stale-"+what, nil), make(chan struct{}, 1000)
			newPolicy(t, w.world, granting(getOnly))
			via(func(r *http.Request, next http.RoundTripper) (*http.Response, error) {
				got, err := next.RoundTrip(r)
				if err != nil || r.Method != http.MethodGet || !strings.HasSuffix(r.URL.Path, "/"+w.org.Name+"/agents/helper") {
					return got, err
				}
				if change == nil {
					instead(got, http.StatusNotFound, []byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`))
				} else {
					body, _ := io.ReadAll(got.Body)
					changed := change(string(body), string(w.agent.UID))
					if changed == string(body) {
						t.Errorf("nothing was changed in %s", body)
					}
					instead(got, got.StatusCode, []byte(changed))
				}
				select {
				case asked <- struct{}{}:
				default:
				}
				return got, nil
			}).Start(t, w.drivers(nil), agentLoops...)
			select {
			case <-asked:
			case <-time.After(20 * time.Second):
				t.Fatal("the loop didn't ask the API server")
			}
			time.Sleep(time.Second)
			if w.login.asks() > 0 || w.secret(t) != nil {
				t.Error("something was made for it")
			}
		})
	}
}

// An Org can still have its place in the status when it isn't IdentityReady any more. Nothing is made there then.
func TestAnAgentWaitsForItsOrg(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-waits", nil)
	newPolicy(t, w.world, granting(getOnly))
	w.org.Status.Conditions[0].Status, w.org.Status.Conditions[0].Reason = "False", "NotOurs"
	writeStatus(t, w.org)
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "IdentityReady", "Unknown", "Waiting", "the Org isn't IdentityReady")
	if w.login.asks() > 0 || w.secret(t) != nil {
		t.Error("something was made for it")
	}
	orgStatus(t, w.org, w.org.Status.Scopes)
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
}

// When its Secret turns out to be another's, the gateways and the broker must not know the Agent by that client any more.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAnAgentWhoseCredentialBecomesAnothers(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-taken", nil)
	newPolicy(t, w.world, granting(getOnly))
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
	s := w.secret(t)
	s.Labels["loopstrata.org/owner"] = "somebody"
	if err := cluster.Controller.Update(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	w.says(t, "IdentityReady", "False", "NotOurs", "Secret "+s.Name)
	if w.agent.Status.IdentityClient != "" || w.agent.Status.Audience != "" {
		t.Errorf("the status still has the client %q and the audience %q", w.agent.Status.IdentityClient, w.agent.Status.Audience)
	}
	testcluster.Eventually(t, func() error {
		if r := w.routes(t); r == nil || len(r.Agents) > 0 {
			return fmt.Errorf("the broker's record is %+v", r)
		}
		return nil
	})
	if w.secret(t).ResourceVersion != s.ResourceVersion {
		t.Error("another's Secret was changed")
	}
}

// If a person changes an agent's client at the identity provider, no watch shows it. So the loop asks again after a while, and puts the
// client right with the same secret.
func TestAClientThatIsChangedByHand(t *testing.T) {
	forward := loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-byhand", nil)
	newPolicy(t, w.world, granting(getOnly))
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
	was, _ := w.login.accountOf(w.org.Name, "helper")
	w.login.set(func() {
		is := was
		is.audiences = []string{"evil"}
		w.login.accounts[w.org.Name+"/helper"] = is
	})
	forward(11 * time.Minute)
	testcluster.Eventually(t, func() error {
		if is, _ := w.login.accountOf(w.org.Name, "helper"); !slices.Equal(is.audiences, was.audiences) || is.secret != was.secret {
			return fmt.Errorf("the client may ask for tokens for %v", is.audiences)
		}
		return nil
	})
}

// What's live for an earlier Agent of this name isn't this one's: neither its rules at the gateway, nor the Models in the broker's record.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestWhatIsLiveForAnEarlierAgent(t *testing.T) {
	loops.QuickGateways(t, 0)
	modelPlatform(t)
	w := newOffice(t, "ag-earlier", func(s *v1alpha1.AgentSpec) { s.Needs = &v1alpha1.AgentNeeds{Models: []string{"gw-model"}} })
	spec := v1alpha1.AccessPolicySpec{Agents: map[string]v1alpha1.AgentGrant{"helper": {Models: []string{"gw-model"}}}}
	p := newPolicy(t, w.world, spec)
	t.Run("first", func(t *testing.T) {
		cluster.Start(t, w.drivers(nil), agentLoops...)
		w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
	})
	remove(t, w.agent)
	if err := letGo(w.agent); err != nil { // a person does this, so nothing is cleaned up
		t.Fatal(err)
	}
	if err := cluster.Admin.Delete(t.Context(), w.secret(t)); err != nil {
		t.Fatal(err)
	}
	w.agent = newAgent(t, w.org.Name, "helper", func(s *v1alpha1.AgentSpec) { s.Needs = &v1alpha1.AgentNeeds{Models: []string{"gw-model"}} })
	t.Run("again", func(t *testing.T) { // without the gateways' loop, so what was live stays
		cluster.Start(t, w.drivers(nil), loops.Platform, loops.AccessPolicy, loops.Agent, loops.Routes)
		w.says(t, "Granted", "False", "NewOwner", "an earlier Agent")
		testcluster.Eventually(t, func() error {
			if r := w.routes(t); r == nil || r.Agents["helper"].UID != w.agent.UID || r.Models == nil || len(r.Models.Models) > 0 {
				return fmt.Errorf("the broker's record is %+v", r)
			}
			return nil
		})
		spec.Agents["helper"] = v1alpha1.AgentGrant{Models: []string{"gw-model"}, Tools: []string{"orders.get_order"}}
		changePolicy(t, p, spec)
		w.says(t, "Granted", "True", "Granted", "")
		if c := conditionOf(w.agent, "GatewaysReady"); c.Status == "True" {
			t.Errorf("GatewaysReady is %+v, and the gateway has only the rules of the earlier Agent", c)
		}
	})
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
}

// An Agent isn't GatewaysReady until the broker's record has it with the right audience. It doesn't matter that the gateways have all
// that it needs.
//
// Rule: docs/CONTROLLER.md#what-the-controller-does-for-the-identity-broker
func TestAnAgentThatTheBrokersRecordLacks(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-unknown", nil)
	newPolicy(t, w.world, granting(getOnly))
	t.Run("first", func(t *testing.T) {
		cluster.Start(t, w.drivers(nil), agentLoops...)
		w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
	})
	cm := &corev1.ConfigMap{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: "loopstrata-broker", Name: "routes-ag-unknown"}, cm); err != nil {
		t.Fatal(err)
	}
	r := w.routes(t)
	r.Agents = map[string]routes.Agent{"helper": {UID: w.agent.UID, Audience: "another"}}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	cm.Data["record"] = string(b)
	if err := cluster.Admin.Update(t.Context(), cm); err != nil {
		t.Fatal(err)
	}
	t.Run("without its loop", func(t *testing.T) {
		cluster.Start(t, w.drivers(nil), loops.Platform, loops.AccessPolicy, loops.Gateways, loops.Agent)
		w.says(t, "GatewaysReady", "Unknown", "Waiting", "the identity broker's routes don't have it yet")
	})
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
}

// The broker serves no agent that's being deleted, refuses an Org with an audit, and gets no address of the Tools that it can't use.
//
// Rule: docs/CONTROLLER.md#what-the-controller-does-for-the-identity-broker
func TestWhatTheBrokersRecordSays(t *testing.T) {
	loops.QuickGateways(t, 0)
	gatewayPlatform(t)
	w := newOffice(t, "ag-record", nil)
	newPolicy(t, w.world, granting(getOnly))
	cluster.Start(t, w.drivers(nil), agentLoops...)
	w.says(t, "GatewaysReady", "True", "GatewaysReady", "")
	record := func(what string, is func(*routes.Routes) bool) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			if r := w.routes(t); r == nil || !is(r) {
				return fmt.Errorf("%s: the record is %+v", what, r)
			}
			return nil
		})
	}
	record("at first", func(r *routes.Routes) bool { return !r.Audit && r.Tools != nil && len(r.Agents) == 1 })

	edit(t, w.org, func(o *v1alpha1.Org) {
		o.Spec.Audit = &v1alpha1.OrgAudit{Record: "calls", Retain: "24h", Readers: []string{o.Spec.Roles[0]}}
	})
	orgStatus(t, w.org, map[string]string{"identity": "org/ag-record", "sandboxes": "ag-record-space"})
	record("with an audit", func(r *routes.Routes) bool { return r.Audit })

	w.gate.set(func(g *gate) { g.toolsAt = "http://gw.example.net/tools" })
	record("with an address that isn't https", func(r *routes.Routes) bool { return r.Tools == nil && len(r.Agents) == 1 })
	w.says(t, "GatewaysReady", "False", "HostNotAllowed", "https")

	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(w.agent), w.agent); err != nil {
		t.Fatal(err)
	}
	hold := func(names ...string) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"metadata": map[string]any{"finalizers": names}})
		if err := cluster.Git.Patch(context.Background(), w.agent, client.RawPatch(types.MergePatchType, b)); err != nil {
			t.Fatal(err)
		}
	}
	hold("example.net/test")
	remove(t, w.agent)
	defer hold()
	record("of an Agent that's being deleted", func(r *routes.Routes) bool { return len(r.Agents) == 0 })
}
