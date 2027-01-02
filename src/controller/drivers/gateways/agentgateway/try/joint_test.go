package try

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/config"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/status"
)

// The joint run: the whole controller, as the program is, with a real agentgateway and a real Keycloak. tests/agentgateway/joint.sh makes the
// cluster, and starts TestJoint in a pod once for each step. The rights come from the AccessPolicies, and never from this test.
//
// Two things are the test's. It makes each agent's client in Keycloak, and writes that client's id in the Agent's status. It was
// written before the loop of Agents, and wasn't adapted to it yet. For that write only, it acts as the controller, with a right that the controller itself doesn't have.

const (
	keycloakAt = "http://keycloak.lt-run.svc.cluster.local:8080"
	systemNS   = "loopstrata-system"
	record     = "live--agw"
)

type joint struct {
	*run
	git    client.Client // Argo CD's account: the only one that may change our kinds
	status client.Client // writes an Agent's status, as said above
	mu     sync.Mutex
	tokens map[string]heldToken
	// ask gives a token in the place of a client's own: two_customers_test.go has users.
	ask func(org, id, audience string) string
}

type heldToken struct {
	value string
	got   time.Time
}

func startJoint(t *testing.T) *joint {
	cfg, err := config.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	as := func(user string, groups ...string) client.Client {
		c := rest.CopyConfig(cfg)
		if user != "" {
			c.Impersonate = rest.ImpersonationConfig{UserName: user, Groups: groups}
		}
		k, err := client.New(c, client.Options{Scheme: engine.Scheme()})
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	return &joint{run: &run{t: t, ctx: t.Context(), kube: as("")}, tokens: map[string]heldToken{},
		git:    as("system:serviceaccount:argocd:argocd-application-controller"),
		status: as("system:serviceaccount:loopstrata-system:controller", "lt-agent-status")}
}

// --- Keycloak ---

// kc calls Keycloak's admin API. What's there already is fine: each step makes sure of the same.
func (j *joint) kc(path string, body any) {
	j.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequestWithContext(j.ctx, http.MethodPost, keycloakAt+"/admin/realms/"+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+j.admin())
	r, err := plain.Do(req)
	if err != nil {
		j.t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusCreated && r.StatusCode != http.StatusNoContent && r.StatusCode != http.StatusConflict {
		out, _ := io.ReadAll(io.LimitReader(r.Body, 300))
		j.t.Fatalf("Keycloak, %s: %d %s", path, r.StatusCode, out)
	}
}

// admin is a token of Keycloak's admin.
func (j *joint) admin() string {
	return j.form("master", url.Values{"grant_type": {"password"}, "client_id": {"admin-cli"}, "username": {"root"}, "password": {os.Getenv("KEYCLOAK_ADMIN_PASSWORD")}})
}

func (j *joint) form(realm string, f url.Values) string {
	r, err := plain.PostForm(keycloakAt+"/realms/"+realm+"/protocol/openid-connect/token", f)
	if err != nil {
		j.t.Error(err)
		return ""
	}
	defer r.Body.Close()
	var a struct {
		Token string `json:"access_token"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&a); err != nil || a.Token == "" {
		j.t.Errorf("Keycloak gives no token in the realm %s: %d %s", realm, r.StatusCode, a.Error)
	}
	return a.Token
}

// token is a real token of the Org's realm, for a client and an audience. Keycloak's last 5 minutes, so it asks again after one.
func (j *joint) token(org, id, audience string) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	key := org + " " + id + " " + audience
	if h := j.tokens[key]; h.value != "" && time.Since(h.got) < time.Minute {
		return h.value
	}
	var v string
	if j.ask != nil {
		v = j.ask(org, id, audience)
	} else {
		v = j.form(org, url.Values{"grant_type": {"client_credentials"}, "client_id": {id}, "client_secret": {os.Getenv("CLIENT_SECRET")}, "scope": {"for-" + audience}})
	}
	j.tokens[key] = heldToken{v, time.Now()}
	return v
}

// The audiences that a client may ask for: the model gateway's first. It must refuse the others: the tool gateway's, the provider's name alone,
// and the one from before issue 185.
var audiences = []string{"agw-models", "agw-tools", "agw", "loopstrata-models"}

func (j *joint) clients() {
	for org, ids := range map[string][]string{"acme": {"agent-acme--a", "agent-acme--b", "agent-globex--a"}, "globex": {"agent-globex--a", "agent-globex--b"}} {
		var scopes []string
		for _, a := range audiences {
			scopes = append(scopes, "for-"+a)
			j.kc(org+"/client-scopes", map[string]any{"name": "for-" + a, "protocol": "openid-connect", "protocolMappers": []any{map[string]any{
				"name": "audience", "protocol": "openid-connect", "protocolMapper": "oidc-audience-mapper",
				"config": map[string]any{"included.custom.audience": a, "access.token.claim": "true"}}}})
		}
		for _, id := range ids {
			j.kc(org+"/clients", map[string]any{"clientId": id, "secret": os.Getenv("CLIENT_SECRET"), "publicClient": false, "serviceAccountsEnabled": true,
				"standardFlowEnabled": false, "directAccessGrantsEnabled": false, "optionalClientScopes": scopes})
		}
	}
}

// --- what the controller says ---

func (j *joint) get(o client.Object, ns, name string) {
	j.t.Helper()
	if err := j.kube.Get(j.ctx, types.NamespacedName{Namespace: ns, Name: name}, o); err != nil {
		j.t.Fatal(err)
	}
}

// says is one condition. For an older spec it's no answer.
func says(o v1alpha1.Object, condition string) status.Condition {
	for _, c := range o.Head().Conditions {
		if c.Type == condition && c.ObservedGeneration == o.GetGeneration() {
			return c
		}
	}
	return status.Condition{Status: "none"}
}

func text(c status.Condition) string {
	return strings.TrimSpace(c.Status + " " + c.Reason + " " + c.Message)
}

func (j *joint) published(org string) status.Condition {
	j.t.Helper()
	p := &v1alpha1.AccessPolicy{}
	j.get(p, org, "default")
	return says(p, "Published")
}

func (j *joint) deployed() status.Condition {
	j.t.Helper()
	p := &v1alpha1.Platform{}
	j.get(p, "", "default")
	return says(p, "GatewaysDeployed")
}

// until asks until ok, and gives when the question began that said so.
func (j *joint) until(what string, most time.Duration, ok func() (bool, string)) time.Time {
	j.t.Helper()
	last := ""
	for end := time.Now().Add(most); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		asked := time.Now()
		yes, now := ok()
		if yes {
			return asked
		}
		if now != last {
			j.t.Logf("%s  %s: %s", time.Now().UTC().Format("15:04:05"), what, now)
			last = now
		}
	}
	j.t.Fatalf("%s: not after %s. It says: %s", what, most, last)
	return time.Time{}
}

func (j *joint) untilPublished(org string, most time.Duration) time.Time {
	j.t.Helper()
	return j.until("policy of "+org, most, func() (bool, string) { c := j.published(org); return c.Status == status.True, text(c) })
}

func (j *joint) untilDeployed(most time.Duration) time.Time {
	j.t.Helper()
	return j.until("GatewaysDeployed", most, func() (bool, string) { c := j.deployed(); return c.Status == status.True, text(c) })
}

// grant changes which Models an Org's agent may use, in the AccessPolicy.
func (j *joint) grant(org, agent string, models ...string) time.Time {
	j.t.Helper()
	return j.policy(org, func(p *v1alpha1.AccessPolicySpec) {
		g := p.Agents[agent]
		g.Models = models
		p.Agents[agent] = g
	})
}

// policy changes an Org's AccessPolicy.
func (j *joint) policy(org string, change func(*v1alpha1.AccessPolicySpec)) time.Time {
	j.t.Helper()
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		p := &v1alpha1.AccessPolicy{}
		if err := j.git.Get(j.ctx, types.NamespacedName{Namespace: org, Name: "default"}, p); err != nil {
			return err
		}
		change(&p.Spec)
		return j.git.Update(j.ctx, p)
	}); err != nil {
		j.t.Fatal(err)
	}
	return time.Now()
}

// underWay is the hash that's being deployed for models, and whether the driver took it. And the hash that's live.
func (j *joint) underWay() (deploying string, sent bool, live string) {
	cm := &corev1.ConfigMap{}
	if err := j.kube.Get(j.ctx, types.NamespacedName{Namespace: systemNS, Name: record}, cm); err != nil {
		return "", false, ""
	}
	var r struct {
		Parts map[string]struct {
			Live      *struct{ Hash string }
			Deploying *struct {
				Hash string
				Sent bool
			}
		}
	}
	if err := json.Unmarshal([]byte(cm.Data["record"]), &r); err != nil {
		j.t.Fatal(err)
	}
	p := r.Parts["models"]
	if p.Live != nil {
		live = p.Live.Hash
	}
	if p.Deploying != nil {
		deploying, sent = p.Deploying.Hash, p.Deploying.Sent
	}
	return deploying, sent, live
}

// --- calls ---

func (j *joint) chat(ip, org, model, by, id string) int {
	c, _ := chat(ip, org, model, j.token(by, id, audiences[0]), "m")
	return c
}

// watch makes a call again and again, at each copy.
type watch struct {
	mu      sync.Mutex
	calls   int
	allowed int
	last    map[string]time.Time // when the last call that a copy allowed began
	others  map[int]int          // what else came back, but a 200
	failed  []failure
	stop    func()
	stopped time.Time
}

// failure is a call that wasn't allowed: when it began, and what came back.
type failure struct {
	began time.Time
	code  int
}

func (j *joint) watch(org, model, by, id string) *watch {
	return j.watchCalls(func(ip string) int { return j.chat(ip, org, model, by, id) })
}

// watchCalls does it with any call: 200 means that it was allowed.
func (j *joint) watchCalls(call func(ip string) int) *watch {
	ctx, cancel := context.WithCancel(j.ctx)
	var wg sync.WaitGroup
	w := &watch{last: map[string]time.Time{}, others: map[int]int{}}
	w.stop = sync.OnceFunc(func() { cancel(); wg.Wait(); w.stopped = time.Now() })
	for name, ip := range j.copies() {
		wg.Go(func() {
			for ctx.Err() == nil {
				began := time.Now()
				code := call(ip)
				w.mu.Lock()
				w.calls++
				if code == http.StatusOK {
					w.allowed++
					w.last[name] = began
				} else {
					w.others[code]++
					w.failed = append(w.failed, failure{began, code})
				}
				w.mu.Unlock()
				time.Sleep(50 * time.Millisecond)
			}
		})
	}
	j.t.Cleanup(w.stop)
	return w
}

// refusedBefore checks that no copy allowed a call that began at or after `at`. It gives the last one, over all copies.
func (w *watch) refusedBefore(t *testing.T, what string, at time.Time) time.Time {
	t.Helper()
	var last time.Time
	for name, l := range w.last {
		if !l.Before(at) {
			t.Errorf("%s: %s allowed a call that began %.3f s after the question that said Published", what, name, l.Sub(at).Seconds())
		}
		if l.After(last) {
			last = l
		}
	}
	return last
}

func (w *watch) never(t *testing.T, what string) {
	t.Helper()
	if w.allowed > 0 || w.calls == 0 {
		t.Errorf("%s: %d of %d calls were allowed", what, w.allowed, w.calls)
	}
}

func (w *watch) always(t *testing.T, what string) string {
	t.Helper()
	if w.allowed != w.calls || w.calls == 0 {
		t.Errorf("%s: only %d of %d calls were allowed: %v", what, w.allowed, w.calls, w.others)
	}
	return fmt.Sprintf("%d of %d calls allowed", w.allowed, w.calls)
}

func (j *joint) each(what string, want int, org, model, by, id string) {
	j.t.Helper()
	got := map[int]bool{}
	for name, ip := range j.copies() {
		c := j.chat(ip, org, model, by, id)
		got[c] = true
		if c != want {
			j.t.Errorf("%s, at %s: %d, and not %d", what, name, c, want)
		}
	}
	result(j.t, what, fmt.Sprint(slices.Sorted(maps.Keys(got))))
}

// --- the steps ---

// One step of the joint run: the controller's loops with a real agentgateway and a real Keycloak.
func TestJoint(t *testing.T) {
	steps := map[string]func(*joint){"joint-rights": jointRights, "joint-remove": jointRemove, "joint-restart": jointRestart,
		"joint-left": jointLeft, "joint-cut": jointCut, "joint-heal": jointHeal}
	if steps[role] == nil {
		t.Skip("not a step of the joint run")
	}
	steps[role](startJoint(t))
}

// soon is the most that a healthy copy may still allow a right after it was taken away: issue 183.
const soon = 5 * time.Second

func secs(from, to time.Time) string { return fmt.Sprintf("%.1f s", to.Sub(from).Seconds()) }

// jointRights: with the loops and a real Keycloak, each Org's agents reach only the Models that their policy grants. Before an Agent has
// its client, it reaches nothing.
//
// Rule: SECURITY.md#what-counts
func jointRights(j *joint) {
	t := j.t
	// Before the agents have a client, the policies are accepted and give nothing.
	j.untilPublished("acme", 5*time.Minute)
	j.clients()
	j.each("Acme's agent a at its Model, before its Agent has an identity client", http.StatusNotFound, "acme", "m1", "acme", "agent-acme--a")
	for _, org := range orgs {
		for _, name := range []string{"a", "b"} {
			a := &v1alpha1.Agent{}
			j.get(a, org, name)
			a.Status.IdentityClient = "agent-" + org + "--" + name
			if err := j.status.Status().Update(j.ctx, a); err != nil {
				t.Fatal(err)
			}
		}
	}
	began := time.Now()
	j.until("the agents' first call", 5*time.Minute, func() (bool, string) {
		for _, ip := range j.copies() {
			for _, org := range orgs {
				if c := j.chat(ip, org, "m1", org, "agent-"+org+"--a"); c != http.StatusOK {
					return false, fmt.Sprint(org, " ", c)
				}
			}
		}
		return true, ""
	})
	result(t, "Both Orgs' agents get their rights, after their identity clients are in status", secs(began, time.Now()))
	for _, org := range orgs {
		j.untilPublished(org, 3*time.Minute)
	}
	j.untilDeployed(3 * time.Minute)
	result(t, "Both AccessPolicies Published, and the Platform's GatewaysDeployed", "True")

	j.each("Acme's agent a at its Model", 200, "acme", "m1", "acme", "agent-acme--a")
	j.each("Globex's agent a at its Model", 200, "globex", "m1", "globex", "agent-globex--a")
	j.each("Acme's agent a at Globex's route", 401, "globex", "m1", "acme", "agent-acme--a")
	j.each("Globex's agent a at Acme's route", 401, "acme", "m1", "globex", "agent-globex--a")
	j.each("A client named agent-globex--a in Acme's realm, at Globex's route", 401, "globex", "m1", "acme", "agent-globex--a")
	j.each("The same client at Acme's route", 403, "acme", "m1", "acme", "agent-globex--a")
	j.each("Acme's agent b, which the policy grants m2 only, at m1", 403, "acme", "m1", "acme", "agent-acme--b")
	j.each("Acme's agent b at m2", 200, "acme", "m2", "acme", "agent-acme--b")
	j.each("Globex's agent a at m3, which only Acme grants", 404, "globex", "m3", "globex", "agent-globex--a")
	j.each("Globex's agent a at Acme's route of m3", 401, "acme", "m3", "globex", "agent-globex--a")
	for _, ip := range j.copies() {
		if c, s := chat(ip, "acme", "m1", j.token("acme", "agent-acme--a", audiences[0]), "another"); c != 200 || !strings.HasPrefix(s, "model=made-up-1 key=right") {
			t.Errorf("the model service got %d %s", c, s)
		}
		if c, _ := chat(ip, "acme", "m1", "", "m"); c != http.StatusUnauthorized {
			t.Errorf("no token: %d", c)
		}
		for _, a := range audiences[1:] {
			c, _ := chat(ip, "acme", "m1", j.token("acme", "agent-acme--a", a), "m")
			result(t, "A token for the audience "+a+", at the model gateway", fmt.Sprint(c))
			if c != http.StatusUnauthorized {
				t.Errorf("the audience %s: %d", a, c)
			}
		}
	}
	// Nothing changes, so nothing is written: longer than the loop's look.
	before := j.versions()
	time.Sleep(70 * time.Second)
	if after := j.versions(); !maps.Equal(before, after) {
		t.Errorf("the controller wrote while nothing changed: %v, then %v", before, after)
	}
	result(t, "70 s without a change", fmt.Sprintf("none of %d objects at the gateway was written", len(before)))
}

// jointRemove: a Model is taken away from an agent while calls go on, five times. The calls to it are refused before the status says
// Published, and the other calls never fail.
//
// Rule: SECURITY.md#what-counts
func jointRemove(j *joint) {
	t := j.t
	for round := 1; round <= 5; round++ {
		gone, stays := j.watch("acme", "m1", "acme", "agent-acme--a"), j.watch("acme", "m2", "acme", "agent-acme--a")
		other := j.watch("globex", "m1", "globex", "agent-globex--a")
		time.Sleep(2 * time.Second)
		changed := j.grant("acme", "a", "m2", "m3")
		var notTrue time.Time
		at := j.until("policy of acme", 5*time.Minute, func() (bool, string) {
			if notTrue.IsZero() && j.deployed().Status != status.True {
				notTrue = time.Now()
			}
			c := j.published("acme")
			return c.Status == status.True, text(c)
		})
		time.Sleep(3 * time.Second)
		gone.stop()
		stays.stop()
		other.stop()
		last := gone.refusedBefore(t, "m1", at)
		if len(gone.last) != 2 {
			t.Errorf("before the change, only %d copies allowed m1", len(gone.last))
		}
		if took := last.Sub(changed); took > soon {
			t.Errorf("round %d: m1 was still allowed %s after the change", round, took)
		}
		said := "GatewaysDeployed was never seen as not True"
		if !notTrue.IsZero() {
			said = "GatewaysDeployed stopped saying True after " + secs(changed, notTrue)
		}
		result(t, fmt.Sprintf("m1 taken away from Acme's agent a, round %d", round), fmt.Sprintf("The last call allowed began %s after the change. Published after %s, %s after that call. %s. Its m2: %s. Globex's m1: %s",
			secs(changed, last), secs(changed, at), secs(last, at), said, stays.always(t, "Acme's m2"), other.always(t, "Globex's m1")))
		j.grant("acme", "a", "m1", "m2", "m3")
		j.untilPublished("acme", 5*time.Minute)
		j.untilDeployed(3 * time.Minute)
		j.each("m1 given back", 200, "acme", "m1", "acme", "agent-acme--a")
	}
}

// jointRestart: Acme loses m1, and Globex gets m2. joint.sh has cut one copy of the gateway off, so the deploy can't be live. It kills both
// replicas with SIGKILL once the driver took the deploy, and gives the copy its network back later. The Lease stays the dead leader's until it expires.
func jointRestart(j *joint) {
	t := j.t
	leader := func() string {
		l := &coordinationv1.Lease{}
		j.get(l, systemNS, engine.Lease)
		if l.Spec.HolderIdentity == nil {
			return ""
		}
		return *l.Spec.HolderIdentity
	}
	first := leader()
	gone, never := j.watch("acme", "m1", "acme", "agent-acme--a"), j.watch("globex", "m2", "globex", "agent-globex--b")
	// Globex's change only adds a right, so it waits for others. Acme's takes one away, so both are deployed at once.
	j.grant("globex", "a", "m1", "m2")
	changed := j.grant("acme", "a", "m2", "m3")
	var killed time.Time
	j.until("both replicas are killed", 4*time.Minute, func() (bool, string) {
		pods := &corev1.PodList{}
		if err := j.kube.List(j.ctx, pods, client.InNamespace(systemNS), client.MatchingLabels{"app": "controller"}); err != nil {
			t.Fatal(err)
		}
		dead := 0
		for _, p := range pods.Items {
			for _, c := range p.Status.ContainerStatuses {
				ended := c.LastTerminationState.Terminated
				if ended == nil {
					ended = c.State.Terminated
				}
				if ended != nil && ended.ExitCode == 137 {
					dead++
					killed = ended.FinishedAt.Time
				}
			}
		}
		return dead == 2, fmt.Sprint(dead)
	})
	hash, sent, live := j.underWay()
	if hash == "" || !sent || hash == live {
		t.Errorf("after the kill, no deploy was under way: %q, sent: %t, live: %q", hash, sent, live)
	}
	if c := j.published("acme"); c.Status == status.True {
		t.Error("Acme's new policy was Published before the kill")
	}
	if now := leader(); now != first {
		t.Errorf("the Lease was given up: %s, then %s", first, now)
	}
	at := j.untilPublished("acme", 20*time.Minute)
	j.untilPublished("globex", 3*time.Minute)
	j.untilDeployed(3 * time.Minute)
	if now := leader(); now == first || now == "" {
		t.Errorf("no new leader: %s", now)
	}
	_, _, after := j.underWay()
	time.Sleep(3 * time.Second)
	gone.stop()
	never.stop()
	last := gone.refusedBefore(t, "m1", at)
	never.never(t, "Globex's agent b, which its policy doesn't grant m2")
	result(t, "Both replicas killed with SIGKILL while a deploy was under way", fmt.Sprintf("One copy was cut off, so the deploy was sent and not live. Published %.0f s after the kill, and the same configuration is live: %t. m1's last call allowed began %s after the change",
		at.Sub(killed).Seconds(), after == hash, secs(changed, last)))
	j.each("Globex's agent a at m2, which it got", 200, "globex", "m2", "globex", "agent-globex--a")
	j.grant("globex", "a", "m1")
	j.grant("acme", "a", "m1", "m2", "m3")
	for _, org := range orgs {
		j.untilPublished(org, 5*time.Minute)
	}
}

// jointLeft: the driver sends no path of a model service's address, so a Model of a service with one is left out. Globex's policy says so, and
// Acme's change goes on.
func jointLeft(j *joint) {
	t := j.t
	j.grant("globex", "b", "elsewhere")
	j.grant("acme", "b", "m2", "m3")
	c := j.published("globex")
	j.until("Globex's policy, with what was left out", 5*time.Minute, func() (bool, string) {
		c = j.published("globex")
		return c.Status == status.False, text(c)
	})
	result(t, "Globex grants a Model whose service has a path in its address", text(c))
	j.untilPublished("acme", 5*time.Minute)
	j.each("Acme's change in the same deploy: agent b gets m3", 200, "acme", "m3", "acme", "agent-acme--b")
	j.each("Globex's agent b at the Model that was left out", 404, "globex", "elsewhere", "globex", "agent-globex--b")
	j.grant("globex", "b")
	j.untilPublished("globex", 5*time.Minute)
	j.untilDeployed(3 * time.Minute)
}

// jointCut: joint.sh has cut the copy CUT_POD off from agentgateway's controller. While that copy can still allow a right that's taken
// away, the status never says Published. The other copy refuses soon.
//
// Rule: SECURITY.md#what-counts
func jointCut(j *joint) {
	t := j.t
	victim := os.Getenv("CUT_POD")
	if j.copies()[victim] == "" {
		t.Fatalf("no copy %s", victim)
	}
	gone := j.watch("acme", "m1", "acme", "agent-acme--a")
	changed := j.grant("acme", "a", "m2", "m3")
	var notTrue time.Time
	policy, platform := map[string]int{}, map[string]int{}
	for end := changed.Add(150 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		p, d := j.published("acme"), j.deployed()
		policy[p.Status+" "+p.Reason]++
		platform[d.Status+" "+d.Reason]++
		if p.Status == status.True {
			t.Fatalf("Acme's new policy is Published while %s was cut off", victim)
		}
		if d.Status != status.True && notTrue.IsZero() {
			notTrue = time.Now()
		} else if d.Status == status.True && !notTrue.IsZero() {
			t.Fatalf("GatewaysDeployed is True again while %s was cut off", victim)
		}
	}
	gone.stop()
	if notTrue.IsZero() {
		t.Fatal("GatewaysDeployed stayed True")
	}
	// That deploy is still open. Another right that's taken away now doesn't wait for it.
	second := j.watch("acme", "m2", "acme", "agent-acme--a")
	time.Sleep(2 * time.Second)
	again := j.grant("acme", "a", "m3")
	for end := again.Add(20 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		if p := j.published("acme"); p.Status == status.True && p.ObservedGeneration > 0 {
			t.Fatalf("Acme's second policy is Published while %s was cut off", victim)
		}
	}
	second.stop()
	if len(second.last) != 2 || time.Since(second.last[victim]) > soon {
		t.Errorf("the copies didn't both allow m2 before, or the one that's cut off lost it, so this shows nothing: %v", second.last)
	}
	for name, l := range second.last {
		if name == victim {
			continue
		}
		if l.Sub(again) > soon {
			t.Errorf("the healthy copy still allowed m2 %s after the change", l.Sub(again))
		}
		result(t, "m2 taken away too, while that deploy was open", fmt.Sprintf("The healthy copy's last call allowed began %s after the change. The cut-off copy still allowed it after 20 s", secs(again, l)))
	}

	stale := gone.stopped.Sub(gone.last[victim])
	if stale > 5*time.Second {
		t.Errorf("the copy that's cut off stopped allowing m1, so this shows nothing")
	}
	for name, l := range gone.last {
		if name != victim && l.Sub(changed) > soon {
			t.Errorf("the healthy copy still allowed m1 %s after the change", l.Sub(changed))
		}
		if name != victim {
			result(t, "m1 taken away from Acme's agent a, one copy cut off", fmt.Sprintf("The healthy copy's last call allowed began %s after the change. The cut-off copy still allowed it after 150 s. Acme's Published: %v. GatewaysDeployed: %v, not True after %s. It says: %s",
				secs(changed, l), policy, platform, secs(changed, notTrue), j.deployed().Message))
		}
	}
}

// jointHeal: joint.sh has given the copy its network back. The status says Published only once no copy allows the right any more.
//
// Rule: SECURITY.md#what-counts
func jointHeal(j *joint) {
	t := j.t
	gone := j.watch("acme", "m1", "acme", "agent-acme--a")
	began := time.Now()
	at := j.untilPublished("acme", 20*time.Minute)
	deployed := j.untilDeployed(3 * time.Minute)
	time.Sleep(3 * time.Second)
	gone.stop()
	last := gone.refusedBefore(t, "m1", at)
	said := "no copy allowed m1 any more"
	if !last.IsZero() {
		said = "the last call allowed began " + secs(began, last) + " after the network came back"
	}
	result(t, "The copy's network given back", fmt.Sprintf("Published after %s, GatewaysDeployed after %s, and %s", secs(began, at), secs(began, deployed), said))
	j.each("m1 at both copies: no agent has it, so it has no route", 404, "acme", "m1", "acme", "agent-acme--a")
	j.each("m2 at both copies: only agent b has it", 403, "acme", "m2", "acme", "agent-acme--a")
}
