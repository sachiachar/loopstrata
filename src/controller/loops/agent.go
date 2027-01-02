package loops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/checks"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/routes"
	"loopstrata.org/controller/status"
)

// Agent gives each `service` Agent its client at the identity provider, with the credential in the identity broker's namespace. Then it says
// whether the agent has its rights, and whether the live gateways and the broker's routes have them too. If so, it starts the agent: release.go.
// docs/CONTROLLER.md#agent. Once an Agent is deleted, agentgone.go removes all of this.
func Agent(mgr ctrl.Manager, k *engine.Kit) error {
	g := newAgents()
	return agentsWith(g.run, g.cleanUp)(mgr, k)
}

func newAgents() *agents {
	return &agents{known: map[types.UID]account{}, starts: starts{under: map[string]time.Time{}, failed: map[string]attempt{}, up: map[string]time.Time{}, crashes: map[string][]time.Time{}, left: map[string]time.Time{},
		listed: map[string]time.Time{}, hung: map[string]time.Time{}, taken: map[string]time.Time{}, still: map[types.UID]time.Time{}, reach: map[types.UID][]drivers.Reach{}}}
}

// agentsWith is the loop with all that wakes it.
func agentsWith(run func(context.Context, *engine.Kit, *v1alpha1.Agent) (time.Duration, error), cleanUp engine.CleanUp[*v1alpha1.Agent]) engine.Loop {
	conditions := func(o client.Object) any { return o.(v1alpha1.Object).Head().Conditions }
	return engine.ForWithCleanUp("agent", run, cleanUp, &v1alpha1.Platform{},
		engine.Status{Object: &v1alpha1.Org{}, Reads: func(o client.Object) any {
			return []any{o.(*v1alpha1.Org).Status.Scopes, holds(o.(*v1alpha1.Org), "IdentityReady"), holds(o.(*v1alpha1.Org), "TracesReady")}
		}},
		engine.Status{Object: &v1alpha1.AccessPolicy{}, Reads: conditions},
		engine.Status{Object: &v1alpha1.Tool{}, Reads: func(o client.Object) any { return o.(*v1alpha1.Tool).Status.Found }},
		&v1alpha1.Agent{}, &v1alpha1.Model{}, &v1alpha1.EgressProfile{}, &v1alpha1.Knowledge{}, &v1alpha1.Memory{}, &v1alpha1.Eval{}, &v1alpha1.Hold{})
}

// The loop's times. Tests make them shorter, in export_test.go.
var (
	// agentLooks is how often the loop looks at an Agent whose rights aren't live yet, and agentIdle at one whose are. No watch shows the
	// gateways' records.
	agentLooks, agentIdle = 10 * time.Second, time.Minute
	// accountLooks is how often the identity provider is asked about a client when nothing changed: a person can change it there.
	accountLooks = 10 * time.Minute
)

// agents is the loop. It remembers what the identity provider was last asked, so that it isn't asked at each look. A new controller asks again.
type agents struct {
	mu     sync.Mutex
	known  map[types.UID]account
	starts starts
	where  where
}

type account struct {
	of     string // the hash of all that the client depends on
	secret string // the version of the Secret that has its credential
	at     time.Time
}

func (g *agents) asked(a types.UID) account {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.known[a]
}

func (g *agents) remember(a types.UID, is account) {
	g.mu.Lock()
	defer g.mu.Unlock()
	maps.DeleteFunc(g.known, func(_ types.UID, old account) bool { return is.at.Sub(old.at) > 2*accountLooks }) // of Agents that are gone
	g.known[a] = is
}

func (g *agents) run(ctx context.Context, k *engine.Kit, a *v1alpha1.Agent) (time.Duration, error) {
	world, err := k.World(ctx)
	if err != nil {
		return 0, err
	}
	judged, _, err := engine.CheckIn(world, a)
	if err != nil {
		return 0, err
	}
	if archetype := cmp.Or(a.Spec.Archetype, "service"); archetype != "service" {
		judged.False("IdentityReady", "NotInThisVersion", "agents of the archetype "+archetype+" come after version 1")
	}
	if _, wrong := judged["IdentityReady"]; wrong { // nothing is made
		return agentIdle, k.WriteStatus(ctx, a, a, judged)
	}

	// The copy in memory can still have an Agent that's gone. The driver would delete the client of a newer one of that name for it.
	live := &v1alpha1.Agent{}
	if err := k.Live.Get(ctx, client.ObjectKeyFromObject(a), live); err != nil {
		return 0, client.IgnoreNotFound(err)
	}
	if live.UID != a.UID || live.Generation != a.Generation || !live.DeletionTimestamp.IsZero() {
		return 0, nil // its own change wakes the loop
	}
	platform, o := &v1alpha1.Platform{}, &v1alpha1.Org{}
	if err := errors.Join(k.Get(ctx, types.NamespacedName{Name: "default"}, platform), k.Get(ctx, types.NamespacedName{Name: a.Namespace}, o)); err != nil {
		return 0, err
	}

	// The status is the API server's too. An old copy could have a revision that serves no more, and what the loop does follows from it.
	before, after := live.DeepCopyObject().(*v1alpha1.Agent), live.DeepCopyObject().(*v1alpha1.Agent) // limit writes a part of the status first, so `live` changes
	if after.Status.HeldBy, err = holdsOn(ctx, k, a); err != nil {
		return 0, err
	}
	rel, egress := g.newRelease(ctx, k, world, platform, o, live, after)
	_, known := errors.AsType[*drivers.Error](egress)
	if egress != nil && !known {
		return 0, egress
	}

	again, err := g.allowed(ctx, k, world, platform, o, after, judged)
	if err != nil {
		return 0, err
	}
	may := holds(o, "TracesReady") // the last of what an agent needs of its Org
	first := ""                    // the first condition that isn't True
	for _, c := range []string{"IdentityReady", "Granted", "Recoverable", "GatewaysReady"} {
		if first == "" && judged[c].Status != status.True {
			first, may = c, false
		}
	}
	look := agentLooks
	switch {
	case egress != nil:
		_ = judged.Judge("RevisionReady", egress) // the loop looks again by itself, and never waits long for a right that was taken away
		if j := judged[first]; first != "" {      // the status shows no later condition
			j.Message = strings.TrimPrefix(j.Message+"; "+judged["RevisionReady"].Message, "; ")
			judged[first] = j
		}
	case rel.space == "":
		judged["RevisionReady"] = waits("the Org has no space for sandboxes yet")
	default:
		if first == "" && !may {
			judged["RevisionReady"] = waits("the Org isn't TracesReady, so nothing new is released")
		}
		look = rel.run(ctx, judged, may && rel.keys == nil)
		if rel.keys != nil { // no watch shows a Secret
			was := judged["RevisionReady"].Message
			_ = judged.Judge("RevisionReady", rel.keys)
			j := judged["RevisionReady"]
			if was != "" {
				j.Message += ". " + was
			}
			judged["RevisionReady"] = j
			if first != "" { // the status shows no later condition
				shown := judged[first]
				shown.Message = strings.TrimPrefix(shown.Message+"; "+j.Message, "; ")
				judged[first] = shown
			}
			look = min(look, agentLooks)
		}
		if j := judged[first]; first != "" && judged["RevisionReady"].Reason == connectionsOpen { // the status shows no later condition
			j.Message = strings.TrimPrefix(j.Message+"; "+judged["RevisionReady"].Message, "; ")
			judged[first] = j
		}
		if first != "" {
			look = min(look, agentLooks)
		}
	}
	after.Status.Endpoint = ""
	if or(after.Status.Revisions).Current != nil {
		after.Status.Endpoint = "https://" + k.Settings.AgentProxy + "/" + a.Namespace + "/" + a.Name
	}
	judged.True(status.Ready)
	if err := k.WriteStatus(ctx, live, after, judged); err != nil {
		return 0, errors.Join(err, again)
	}
	k.Record(ctx, live, eventsOf(before, after)...)
	return look, again
}

// holdsOn is the names of the Holds that stop an Agent, its Org's included. agent-proxy refuses for each one that's there, so each counts here.
func holdsOn(ctx context.Context, k *engine.Kit, a *v1alpha1.Agent) (names []string, err error) {
	all := &v1alpha1.HoldList{}
	if err := k.List(ctx, all, client.InNamespace(a.Namespace)); err != nil {
		return nil, err
	}
	for _, h := range all.Items {
		if h.Spec.Agent == a.Name || or(h.Spec.Org) {
			names = append(names, h.Name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// allowed judges what comes before a release: the client, the rights, and whether the gateways and the broker have them. `again` says that
// trying again soon helps.
func (g *agents) allowed(ctx context.Context, k *engine.Kit, world []checks.Resource, platform *v1alpha1.Platform, o *v1alpha1.Org, after *v1alpha1.Agent, judged engine.Judged) (again, err error) {
	if !holds(o, "IdentityReady") || o.Status.Scopes["identity"] == "" {
		judged["IdentityReady"] = waits("the Org isn't IdentityReady")
		return nil, nil
	}
	again = judged.Judge("IdentityReady", g.account(ctx, k, platform, o, after))
	if judged["IdentityReady"].Reason == "NotOurs" { // the gateways and the broker must not know the agent by what's another's
		after.Status.IdentityClient, after.Status.Audience = "", ""
	}
	if judged["IdentityReady"].Status != status.True {
		return again, nil
	}
	if err := granted(ctx, k, world, o, after, judged); err != nil {
		return nil, err
	}
	judged.True("Recoverable") // a service keeps nothing that a sandbox could lose
	if _, wrong := judged["GatewaysReady"]; !wrong {
		if judged["GatewaysReady"], err = gatewaysReady(ctx, k, platform, o, after); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// waits is a condition that waits for something else than the one before it.
func waits(format string, args ...any) status.Judged {
	return status.Judged{Status: status.Unknown, Reason: waiting, Message: fmt.Sprintf(format, args...)}
}

// --- the client ---

// account keeps the Agent's client, and its credential in the broker's namespace. It writes the client's id and audience in the status of `a`,
// and nothing there if it fails: what was found before stays, since the agent may serve with it.
func (g *agents) account(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, o *v1alpha1.Org, a *v1alpha1.Agent) error {
	provider := cmp.Or(or(o.Spec.Use).Identity, platform.Spec.Use.Identity)
	place := o.Status.Scopes["identity"]
	var audiences []string
	for _, part := range gatewayParts {
		if gw := gatewayFor(platform, o, part); gw != "" {
			audiences = append(audiences, checks.Audience(gw, platform.Spec.Providers[gw].Audience, part))
		}
	}

	// First the Secret: one that's another's must stop this before the provider is asked for anything.
	there, err := credentialOf(ctx, k, a)
	if err != nil {
		return err
	}
	of := hashOf([]any{o.UID, provider, targetOf(platform.Spec.Providers[provider]), place, audiences})
	if was := g.asked(a.UID); there != nil && was.of == of && was.secret == there.ResourceVersion && now().Sub(was.at) < accountLooks &&
		a.Status.IdentityClient != "" && a.Status.Audience != "" {
		return nil
	}

	d, p, err := reach[drivers.Identity](ctx, k, platform, provider, "identity")
	if err != nil {
		return err
	}
	whose, who := drivers.Org{Name: o.Name, UID: o.UID}, drivers.Agent{Name: a.Name, UID: a.UID}
	var made drivers.AgentClient
	hosts := map[string]bool{}
	if err := engine.Ask(ctx, longestStep, "keep the Agent's account", func(ctx context.Context) (err error) {
		if made, err = d.KeepAgent(ctx, p, whose, place, who, audiences, there == nil); err != nil {
			return err
		}
		bare := p
		bare.Credential = drivers.Credential{}
		for _, audience := range audiences {
			to, err := d.TokenRequests(bare, whose, place, audience)
			if err != nil {
				return err
			}
			u, err := url.Parse(to.Address)
			if err != nil || u.Hostname() == "" {
				return drivers.Refused("the identity provider's driver gives no address for tokens")
			}
			hosts[u.Hostname()] = true
		}
		return nil
	}); err != nil {
		return err
	}
	if made.ID == "" || made.Audience == "" || made.Secret == "" {
		return drivers.Refused("the identity provider's driver gives a client without an id, an audience or a secret")
	}
	version, err := putCredential(ctx, k, a, there, made, strings.Join(slices.Sorted(maps.Keys(hosts)), ","))
	if err != nil {
		return err
	}
	a.Status.IdentityClient, a.Status.Audience = made.ID, made.Audience
	g.remember(a.UID, account{of, version, now()})
	return nil
}

// credentialOf is the Agent's Secret as it is now. It's nil if there's none. One of an earlier Agent of this name is NotOurs, as any other's.
func credentialOf(ctx context.Context, k *engine.Kit, a *v1alpha1.Agent) (*corev1.Secret, error) {
	there := &corev1.Secret{}
	name := routes.SecretOf(a.Namespace, a.Name)
	if err := k.Live.Get(ctx, types.NamespacedName{Namespace: routes.Namespace, Name: name}, there); apierrors.IsNotFound(err) {
		return nil, nil
	} else if err != nil {
		return nil, writtenAtBroker(err, "read the Secret "+name)
	}
	return there, engine.Ours(there, a.UID, "Secret "+name+" in namespace "+routes.Namespace)
}

// putCredential writes the Secret if something in it is wrong, and gives its version.
func putCredential(ctx context.Context, k *engine.Kit, a *v1alpha1.Agent, there *corev1.Secret, made drivers.AgentClient, hosts string) (string, error) {
	want := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: routes.SecretOf(a.Namespace, a.Name), Namespace: routes.Namespace,
			Labels: map[string]string{routes.OwnerLabel: string(a.UID)}, Annotations: map[string]string{drivers.HostsAnnotation: hosts}},
		Data: map[string][]byte{routes.ClientID: []byte(made.ID), routes.ClientSecret: []byte(string(made.Secret))},
	}
	if there == nil {
		if err := k.Create(ctx, want); err != nil {
			return "", writtenAtBroker(err, "make the Secret "+want.Name)
		}
		return want.ResourceVersion, nil
	}
	if maps.Equal(there.Labels, want.Labels) && maps.Equal(there.Annotations, want.Annotations) && maps.EqualFunc(there.Data, want.Data, slices.Equal) {
		return there.ResourceVersion, nil
	}
	want.ResourceVersion, want.Type = there.ResourceVersion, there.Type
	if err := k.Update(ctx, want); err != nil {
		return "", writtenAtBroker(err, "change the Secret "+want.Name)
	}
	return want.ResourceVersion, nil
}

// writtenAtBroker turns what the API server answered about the broker's namespace into words of our own. Neither a status nor the log has its
// text: that can hold what's in the Secret.
func writtenAtBroker(err error, what string) error {
	switch {
	case err == nil:
		return nil
	case apierrors.IsForbidden(err), apierrors.IsNotFound(err):
		// Again: a new RoleBinding takes a moment until the API server knows it.
		return &drivers.Error{Reason: "Refused", Again: true, Message: "the API server doesn't let the controller " + what + " in the namespace " + routes.Namespace +
			": install policies/identity-broker-rights.yaml, and look at the quotas"}
	case apierrors.IsInvalid(err):
		return drivers.Refused("the API server doesn't let the controller %s in the namespace %s: it isn't valid, or nobody may change it. If it's there, delete it", what, routes.Namespace)
	}
	return drivers.TryAgain("the API server didn't %s in the namespace %s, or somebody else changed it at the same time", what, routes.Namespace)
}

// --- the rights ---

// granted judges Granted. The shared checks read the AccessPolicy as it's written. What counts is the version in force, and only for the Agent
// and the Tools that it was accepted for.
func granted(ctx context.Context, k *engine.Kit, world []checks.Resource, o *v1alpha1.Org, a *v1alpha1.Agent, judged engine.Judged) error {
	a.Status.MissingGrants = nil
	models, tools := or(a.Spec.Needs).Models, or(a.Spec.Needs).Tools // a fallback is one of these Models
	var egress []string
	for _, e := range a.Spec.Egress {
		if !slices.Contains(o.Spec.DefaultEgress, e) {
			egress = append(egress, e)
		}
	}
	missing := func(r checks.Rights) (out []string) {
		for _, need := range []struct {
			kind       string
			want, have []string
		}{{"", tools, r.Tools}, {"", models, r.Models}, {"egress ", egress, r.Egress}} {
			for _, n := range need.want {
				if !slices.Contains(need.have, n) {
					out = append(out, need.kind+n)
				}
			}
		}
		return out
	}

	policies := &v1alpha1.AccessPolicyList{}
	if err := k.List(ctx, policies, client.InNamespace(o.Name)); err != nil {
		return err
	}
	found := &v1alpha1.ToolList{}
	if err := k.List(ctx, found, client.InNamespace(o.Name)); err != nil {
		return err
	}
	if judged["Granted"].Reason == "NotGranted" { // as it's written now. The message has the same names
		var rights checks.Rights
		if len(policies.Items) > 0 {
			spec, _, err := specOf(&policies.Items[0])
			if err != nil {
				return err
			}
			effects := publishedIn(world, o.Name)
			for _, t := range found.Items {
				for op, is := range t.Spec.Operations {
					effects[t.Name+"."+op] = is.Effect
				}
			}
			rights = checks.RightsOf(spec, a.Name, func(op string) string { return effects[op] })
		}
		a.Status.MissingGrants = missing(rights)
	}
	if _, wrong := judged["Granted"]; wrong {
		return nil
	}
	if len(policies.Items) == 0 { // and it needs nothing, or the checks would have said so
		judged.True("Granted")
		return nil
	}

	// A version that isn't judged yet can bring the grant. One that was refused doesn't.
	// One that's being deleted never will.
	open := !judgedNow(&policies.Items[0], "Enforceable") && policies.Items[0].DeletionTimestamp.IsZero()
	_, inForce, err := policyOf(ctx, k, o)
	if e, known := errors.AsType[*drivers.Error](err); err != nil && !known {
		return err
	} else if known {
		judged["Granted"] = waits("no AccessPolicy of the Org's is in force: %s", e.Message)
		return nil
	}
	if inForce == nil {
		inForce = &policyRecord{}
	}
	published := publishedIn(world, o.Name)
	apis, err := apisOf(ctx, k, o.Name, found.Items)
	if err != nil {
		return err
	}
	var rights checks.Rights
	uid, there := inForce.Agents[a.Name]
	if there && uid == a.UID {
		rights = inForce.rightsOf(a.Name, inForce.effects(found.Items, apis, published))
	}
	lacks := missing(rights)
	switch {
	case len(lacks) > 0 && open:
		judged["Granted"] = waits("the AccessPolicy isn't accepted yet, and the version in force doesn't grant %s", strings.Join(lacks, ", "))
		return nil
	case len(lacks) > 0 && there && uid != a.UID:
		judged.False("Granted", "NewOwner", "the AccessPolicy in force was accepted for an earlier Agent of this name, so this one gets nothing. The security owner grants it by changing the AccessPolicy")
	case len(lacks) > 0:
		reason := "NotGranted"
		for _, t := range found.Items {
			if wrong, _ := inForce.approves(&t, apis[t.UID]); wrong == "NewOwner" && slices.ContainsFunc(lacks, func(op string) bool { return strings.HasPrefix(op, t.Name+".") }) {
				reason = wrong
			}
		}
		judged.False("Granted", reason, "the AccessPolicy in force doesn't grant "+strings.Join(lacks, ", ")+". Its conditions say why. The security owner grants it by changing the AccessPolicy")
	}
	roles, _ := inForce.Spec["roles"].(map[string]any)
	for _, op := range rights.Tools {
		tool, _, _ := strings.Cut(op, ".")
		if some, _ := roles[op].([]any); inForce.Tools[tool].ActsAs == "agent" && len(some) == 0 {
			judged.False("Granted", "NoRole", op+" acts as the agent, and no role may use it, so no user can ask for it")
		}
	}
	a.Status.MissingGrants = lacks
	judged.True("Granted")
	return nil
}

// judgedNow says whether a loop has judged a condition of the present spec, for or against.
func judgedNow(o v1alpha1.Object, condition string) bool {
	return slices.ContainsFunc(o.Head().Conditions, func(c status.Condition) bool {
		return c.Type == condition && c.Status != status.Unknown && c.ObservedGeneration == o.GetGeneration()
	})
}

// gatewaysReady says whether the live gateways allow all that the Agent needs, and whether the identity broker can bring its calls there. A
// deploy under way doesn't matter: the live one does.
func gatewaysReady(ctx context.Context, k *engine.Kit, platform *v1alpha1.Platform, o *v1alpha1.Org, a *v1alpha1.Agent) (status.Judged, error) {
	models, tools := or(a.Spec.Needs).Models, or(a.Spec.Needs).Tools
	needs := map[string][]string{"models": models, "tools": tools}
	var said []verdict
	for _, part := range gatewayParts {
		if len(needs[part]) == 0 {
			continue
		}
		at, err := atGateway(ctx, k, platform, o, part)
		if err != nil {
			return status.Judged{}, err
		}
		if at == nil {
			said = append(said, verdict{status.False, "NoProvider", "neither the Platform nor the Org uses a gateway for the part " + part})
			continue
		}
		said = append(said, at.about(at.allows(platform, a, needs[part])))
	}
	if out := sum(said); len(said) > 0 && out.Status != status.True {
		return out, nil
	}

	// The broker refuses an agent that its routes don't have, also one without needs.
	r, err := routesAt(ctx, k, o)
	if e, known := errors.AsType[*drivers.Error](err); err != nil && !known {
		return status.Judged{}, err
	} else if known {
		return status.Judged{Status: status.False, Reason: e.Reason, Message: e.Message}, nil
	}
	if r != nil && r.Agents[a.Name] == (routes.Agent{UID: a.UID, Audience: a.Status.Audience}) &&
		(len(tools) == 0 || r.Tools != nil) && (len(models) == 0 || r.Models != nil && !slices.ContainsFunc(models, func(m string) bool { return r.Models.Models[m].URL == "" })) {
		return status.Judged{Status: status.True, Reason: "GatewaysReady"}, nil
	}
	_, lacks, err := routesOf(ctx, k, platform, o)
	if err != nil {
		return status.Judged{}, err
	}
	for _, what := range append([]string{"", "models", "tools"}, models...) {
		e := lacks[what]
		if what != "" && needs[what] == nil && !slices.Contains(models, what) {
			continue
		}
		if e != nil {
			return status.Judged{Status: status.False, Reason: e.Reason, Message: "the identity broker gets no route: " + e.Message}, nil
		}
	}
	return waits("the identity broker's routes don't have it yet"), nil
}

// allows is the verdict on an agent's needs in the live configuration of a gateway.
func (at *orgAt) allows(platform *v1alpha1.Platform, a *v1alpha1.Agent, needs []string) verdict {
	if at.wrong != nil {
		return *at.wrong
	}
	lacks := needs
	if live := at.org.Live; live != nil {
		for _, r := range live.Rules.Agents {
			if r.Name == a.Name && r.UID == a.UID && r.Client == a.Status.IdentityClient {
				lacks = slices.DeleteFunc(slices.Clone(needs), func(n string) bool { return slices.Contains(r.Models, n) || slices.Contains(r.Operations, n) })
			}
		}
		// What the driver left out is in the rules all the same.
		names := map[string]bool{"Org " + a.Namespace: true, "Agent " + a.Namespace + "/" + a.Name: true}
		for _, n := range needs {
			tool, _, is := strings.Cut(n, ".")
			if is {
				names["Tool "+a.Namespace+"/"+tool] = true
			} else {
				names["Model "+n], names["Model "+a.Namespace+"/"+n] = true, true
			}
		}
		var out []left
		for _, l := range append(slices.Clone(live.Left), live.Down...) {
			if names[l.What] {
				out = append(out, l)
			}
		}
		if len(out) > 0 {
			return verdict{status.False, out[0].Reason, "nobody can use these at the gateway: " + leftNames(out) + ". " + inTheLog}
		}
	}
	switch {
	case len(lacks) == 0:
		return at.isLive()
	case at.org.Refused != nil:
		return at.org.Refused.verdict()
	}
	v := at.waiting(platform)
	v.message += ": " + strings.Join(lacks, ", ")
	return v
}
