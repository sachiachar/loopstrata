package try

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/identity/keycloak"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/status"
)

// The run with two customers, on a real cluster: the whole controller with a real Keycloak, agentgateway and Langfuse. tests/two-customers/run.sh
// starts TestTwoCustomers in a pod once for each step. It uses the joint run's helpers and its steps remove, cut and heal, but with users:
// each call has the token of a person who signed in, exchanged for one of an agent, as the identity broker does it.
//
// Each Org's project and key in Langfuse are the test's, because nothing else makes them yet. In the steps that call the gateways directly, the
// broker's part is the test's too. The steps of two_agents_test.go go the whole way instead: agent-proxy, a sandbox, the broker and the gateways.

const (
	langfuseHost = "web.lt-langfuse.svc.cluster.local"
	langfuseAt   = "http://" + langfuseHost + ":3000"
	person       = "ada" // each Org has a user of this name: two people. The same goes for ben, the helper
)

type two struct {
	*joint
	idp   *keycloak.Driver
	login drivers.Provider
	orgs  map[string]drivers.Org
	place map[string]string
	agent map[string]drivers.AgentClient // by the joint run's name for it, agent-<org>--<agent>
}

// One step of the run with two customers on a real cluster, with a real Keycloak, agentgateway, Langfuse and Substrate.
func TestTwoCustomers(t *testing.T) {
	steps := map[string]func(*two){"two-keys": twoKeys, "two-rights": twoRights, "two-traces": twoTraces, "two-stop": twoStop,
		"two-tools": twoTools, "two-reach": twoReach, "two-bad": twoBad, "two-take": twoTake, "two-first": twoFirst,
		"two-mcp": twoMCP, "two-mcptake": twoMCPTake, "two-mcpgone": twoMCPGone,
		"two-agents": twoAgents, "two-roll": twoRoll, "two-crash": twoCrash, "two-taken": twoTaken, "two-hold": twoHold,
		"two-remove": func(w *two) { jointRemove(w.joint) }, "two-cut": func(w *two) { jointCut(w.joint) }, "two-heal": func(w *two) { jointHeal(w.joint) }}
	if steps[role] == nil {
		t.Skip("not a step of the run with two customers")
	}
	w := &two{joint: startJoint(t), idp: keycloak.New(), orgs: map[string]drivers.Org{}, place: map[string]string{}, agent: map[string]drivers.AgentClient{}}
	for _, org := range orgs {
		o := &v1alpha1.Org{}
		w.get(o, "", org)
		w.orgs[org], w.place[org] = drivers.Org{Name: org, UID: o.UID}, o.Status.Scopes["identity"]
	}
	if role != "two-keys" {
		w.signUp()
	}
	steps[role](w)
}

// --- people and agents in Keycloak ---

// signUp makes sure of each agent's client, and of a user and a front end for each Org. Each step does it, so that no secret is kept.
func (w *two) signUp() {
	w.t.Helper()
	s := &corev1.Secret{}
	w.get(s, systemNS, "login")
	w.login = drivers.Provider{Name: "login", URL: keycloakAt, Credential: drivers.NewCredential(s)}
	for _, org := range orgs {
		var mappers []any
		for _, name := range []string{"a", "b"} {
			a := &v1alpha1.Agent{}
			w.get(a, org, name)
			// As a loop does it: a call that got no answer is made again.
			var c drivers.AgentClient
			w.until("the client of "+org+"'s agent "+name, time.Minute, func() (bool, string) {
				var err error
				c, err = w.idp.KeepAgent(w.ctx, w.login, w.orgs[org], w.place[org], drivers.Agent{Name: name, UID: a.UID}, audiences[:2], false)
				return err == nil, fmt.Sprint(err)
			})
			w.agent["agent-"+org+"--"+name] = c
			mappers = append(mappers, map[string]any{"name": name, "protocol": "openid-connect", "protocolMapper": "oidc-audience-mapper",
				"config": map[string]any{"included.client.audience": c.Audience, "access.token.claim": "true"}})
		}
		w.kc(w.place[org]+"/clients", map[string]any{"clientId": "front", "secret": os.Getenv("CLIENT_SECRET"), "directAccessGrantsEnabled": true, "protocolMappers": mappers})
		for user, role := range map[string]string{person: "customer", helper: "support"} {
			w.kc(w.place[org]+"/users", map[string]any{"username": user, "enabled": true, "firstName": user, "lastName": org, "email": user + "@" + org + ".example.net",
				"credentials": []any{map[string]any{"type": "password", "value": os.Getenv("CLIENT_SECRET")}}})
			w.giveRole(org, user, role)
		}
	}
	// The id can have a user behind it, as `<client> <user>`. Without one, it's ada.
	w.ask = func(org, id, audience string) string {
		id, user, _ := strings.Cut(id, " ")
		code, v := w.exchange(org, id, audience, w.user(org, cmp.Or(user, person)))
		if code != http.StatusOK || v == "" {
			w.t.Errorf("no token for %s of %s: %d", id, org, code)
		}
		return v
	}
}

// user is the token that a front end has, once the Org's user has signed in.
func (w *two) user(org, name string) string {
	return w.form(w.place[org], url.Values{"grant_type": {"password"}, "client_id": {"front"}, "client_secret": {os.Getenv("CLIENT_SECRET")},
		"username": {name}, "password": {os.Getenv("CLIENT_SECRET")}, "scope": {"openid"}})
}

// exchange does the identity broker's part, only with what the driver gives: the user's token becomes one for a gateway, as the agent id.
func (w *two) exchange(org, id, audience, user string) (int, string) {
	r, err := w.idp.TokenRequests(drivers.Provider{Name: w.login.Name, URL: w.login.URL}, w.orgs[org], w.place[org], audience)
	if err != nil {
		w.t.Error(err)
		return 0, ""
	}
	form := url.Values{}
	for k, v := range r.User.Form {
		form.Set(k, v)
	}
	form.Set(r.User.TokenIn, user)
	req, _ := http.NewRequestWithContext(w.ctx, http.MethodPost, r.Address, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c := w.agent[id]
	req.SetBasicAuth(url.QueryEscape(c.ID), url.QueryEscape(string(c.Secret)))
	a, err := plain.Do(req)
	if err != nil {
		w.t.Error("Keycloak gives no answer")
		return 0, ""
	}
	defer a.Body.Close()
	var got struct {
		Token string `json:"access_token"`
	}
	_ = json.NewDecoder(io.LimitReader(a.Body, 1<<16)).Decode(&got)
	return a.StatusCode, got.Token
}

// --- Langfuse ---

// langfuse makes one call. It gives the status and the answer.
func (w *two) langfuse(by *http.Client, method, path, contentType, authorization string, body []byte) (int, []byte) {
	w.t.Helper()
	req, _ := http.NewRequestWithContext(w.ctx, method, langfuseAt+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	if strings.Contains(path, "/otel/") {
		req.Header.Set("x-langfuse-ingestion-version", "4")
	}
	a, err := by.Do(req)
	if err != nil {
		w.t.Fatal("Langfuse gives no answer")
	}
	defer a.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(a.Body, 1<<20))
	return a.StatusCode, out
}

// twoKeys does what a person does in Langfuse's pages: two keys for each Org's project. One only sends, and goes in the Secret of the Org's
// provider. The other can read, for the step two-traces. run.sh has made both projects.
func twoKeys(w *two) {
	t := w.t
	jar, _ := cookiejar.New(nil)
	admin := &http.Client{Jar: jar, Timeout: 30 * time.Second}
	var csrf struct {
		Token string `json:"csrfToken"`
	}
	_, text := w.langfuse(admin, http.MethodGet, "/api/auth/csrf", "application/json", "", nil)
	if err := json.Unmarshal(text, &csrf); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"csrfToken": {csrf.Token}, "email": {"admin@example.net"}, "password": {os.Getenv("LANGFUSE_ADMIN")}, "json": {"true"}, "callbackUrl": {langfuseAt}}
	if code, _ := w.langfuse(admin, http.MethodPost, "/api/auth/callback/credentials", "application/x-www-form-urlencoded", "", []byte(form.Encode())); code != http.StatusOK {
		t.Fatalf("the admin can't sign in at Langfuse: %d", code)
	}
	key := func(project, role string) (public, secret string) {
		ask := map[string]any{"projectId": project, "name": "try"}
		if role != "" {
			ask["role"] = role
		}
		body, _ := json.Marshal(map[string]any{"json": ask})
		code, text := w.langfuse(admin, http.MethodPost, "/api/trpc/projectApiKeys.create", "application/json", "", body)
		var got struct {
			Result struct {
				Data struct {
					JSON struct{ PublicKey, SecretKey string }
				}
			}
		}
		if err := json.Unmarshal(text, &got); code != http.StatusOK || err != nil || got.Result.Data.JSON.SecretKey == "" {
			t.Fatalf("Langfuse makes no key for %s: %d", project, code)
		}
		return got.Result.Data.JSON.PublicKey, got.Result.Data.JSON.SecretKey
	}
	readers := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "readers", Namespace: "lt-run"}, Data: map[string][]byte{}}
	for _, org := range orgs {
		project := org + "-" + string(w.orgs[org].UID)
		public, secret := key(project, "APPLICATION")
		s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "traces-" + org, Namespace: systemNS, Annotations: map[string]string{drivers.HostsAnnotation: langfuseHost}},
			Data: map[string][]byte{"public-key": []byte(public), "secret-key": []byte(secret)}}
		if err := w.kube.Create(w.ctx, s); err != nil {
			t.Fatal(err)
		}
		public, secret = key(project, "")
		readers.Data[org] = []byte("Basic " + base64.StdEncoding.EncodeToString([]byte(public+":"+secret)))
	}
	if err := w.kube.Create(w.ctx, readers); err != nil {
		t.Fatal(err)
	}
}

func hexOf(n int) string { b := make([]byte, n); _, _ = rand.Read(b); return hex.EncodeToString(b) }

// twoTraces sends a trace for each Org, with the key that the controller put in the Org's namespace.
func twoTraces(w *two) {
	t := w.t
	readers := &corev1.Secret{}
	w.get(readers, "lt-run", "readers")
	keys, traces := map[string]string{}, map[string]string{}
	began := time.Now()
	for _, org := range orgs {
		w.condition(org, "TracesReady")
		s := &corev1.Secret{}
		w.get(s, org, "traces")
		keys[org], traces[org] = headerIn(s), hexOf(16)
		span := map[string]any{"traceId": traces[org], "spanId": hexOf(8), "name": "try", "kind": 1,
			"startTimeUnixNano": fmt.Sprint(began.Add(-time.Second).UnixNano()), "endTimeUnixNano": fmt.Sprint(began.UnixNano())}
		body, _ := json.Marshal(map[string]any{"resourceSpans": []any{map[string]any{"scopeSpans": []any{map[string]any{"spans": []any{span}}}}}})
		if code, _ := w.langfuse(plain, http.MethodPost, "/api/public/otel/v1/traces", "application/json", keys[org], body); code != http.StatusOK {
			t.Fatalf("Langfuse doesn't take the trace of %s: %d", org, code)
		}
	}
	if keys[orgs[0]] == keys[orgs[1]] {
		t.Error("both Orgs have the same key")
	}
	read := func(key, trace string) (int, bool) {
		code, text := w.langfuse(plain, http.MethodGet, "/api/public/v2/observations?traceId="+trace+"&fromStartTime="+url.QueryEscape(began.Add(-time.Hour).UTC().Format(time.RFC3339)), "application/json", key, nil)
		return code, strings.Contains(string(text), trace)
	}
	// First both must have arrived. Before that, not to see one shows nothing.
	for _, org := range orgs {
		w.until("the trace of "+org, 2*time.Minute, func() (bool, string) {
			code, there := read(string(readers.Data[org]), traces[org])
			return code == http.StatusOK && there, fmt.Sprint(code)
		})
		result(t, "A trace sent with "+org+"'s key, in its own project", "It arrived within "+secs(began, time.Now()))
	}
	for i, org := range orgs {
		other := orgs[1-i]
		if code, there := read(string(readers.Data[other]), traces[org]); code != http.StatusOK || there {
			t.Errorf("the trace of %s, in the project of %s: %d, there: %t", org, other, code, there)
		} else {
			result(t, "The trace of "+org+", looked for in the project of "+other, "Not there")
		}
		for _, whose := range orgs {
			code, there := read(keys[org], traces[whose])
			if code != http.StatusForbidden || there {
				t.Errorf("the key that %s sends with reads the trace of %s: %d, there: %t", org, whose, code, there)
			}
			result(t, "The trace of "+whose+", read with the key that "+org+" sends with", fmt.Sprint(code))
		}
	}
}

// --- rights ---

// condition waits until an Org's condition is True. A provider's Secret that came later is seen after a minute at most.
func (w *two) condition(org, name string) {
	w.t.Helper()
	at := w.until(org+"'s "+name, 5*time.Minute, func() (bool, string) {
		o := &v1alpha1.Org{}
		w.get(o, "", org)
		c := says(o, name)
		return c.Status == status.True, text(c)
	})
	result(w.t, org+"'s "+name, "True, "+at.UTC().Format("15:04:05"))
}

// twoRights: each Org's users reach only the Models that their agent was granted. A token of the other Org, one for another gateway and
// one that wasn't exchanged are refused.
//
// Rule: SECURITY.md#what-counts
func twoRights(w *two) {
	t := w.t
	for _, org := range orgs {
		w.untilPublished(org, 5*time.Minute)
	}
	for _, org := range orgs { // the controller makes the client, and says so
		for _, name := range []string{"a", "b"} {
			w.until(org+"'s agent "+name+" has its account", 3*time.Minute, func() (bool, string) {
				a := &v1alpha1.Agent{}
				w.get(a, org, name)
				return a.Status.IdentityClient == w.agent["agent-"+org+"--"+name].ID, a.Status.IdentityClient
			})
		}
	}
	began := time.Now()
	w.until("the first calls", 5*time.Minute, func() (bool, string) {
		for _, ip := range w.copies() {
			for _, org := range orgs {
				if c := w.chat(ip, org, "m1", org, "agent-"+org+"--a"); c != http.StatusOK {
					return false, fmt.Sprint(org, " ", c)
				}
			}
		}
		return true, ""
	})
	result(t, "Both Orgs' users get through, after the controller made the agents' accounts", secs(began, time.Now()))
	for _, org := range orgs {
		w.untilPublished(org, 3*time.Minute)
		w.condition(org, "Ready")
	}
	w.untilDeployed(3 * time.Minute)
	result(t, "Both AccessPolicies Published, and the Platform's GatewaysDeployed", "True")

	w.each("Acme's user through agent a, at m1", 200, "acme", "m1", "acme", "agent-acme--a")
	w.each("Globex's user through agent a, at m1", 200, "globex", "m1", "globex", "agent-globex--a")
	w.each("Acme's user at Globex's route", 401, "globex", "m1", "acme", "agent-acme--a")
	w.each("Globex's user at Acme's route", 401, "acme", "m1", "globex", "agent-globex--a")
	w.each("Acme's user through agent b, which the policy grants m2 only, at m1", 403, "acme", "m1", "acme", "agent-acme--b")
	w.each("Acme's user through agent b, at m2", 200, "acme", "m2", "acme", "agent-acme--b")
	w.each("Globex's user at m3, which only Acme grants", 404, "globex", "m3", "globex", "agent-globex--a")
	w.each("Globex's user at Acme's route of m3", 401, "acme", "m3", "globex", "agent-globex--a")
	w.each("Globex's user through agent b, which the policy grants nothing, at m1", 403, "globex", "m1", "globex", "agent-globex--b")
	for _, ip := range w.copies() {
		if c, s := chat(ip, "acme", "m1", w.token("acme", "agent-acme--a", audiences[0]), "another"); c != 200 || !strings.HasPrefix(s, "model=made-up-1 key=right") {
			t.Errorf("the model service got %d %s", c, s)
		}
		for what, tok := range map[string]string{"No token": "", "The user's own token, not exchanged": w.user("acme", person),
			"A token of the same user and agent for the tool gateway": w.token("acme", "agent-acme--a", audiences[1])} {
			c, _ := chat(ip, "acme", "m1", tok, "m")
			result(t, what+", at the model gateway", fmt.Sprint(c))
			if c != http.StatusUnauthorized {
				t.Errorf("%s: %d", what, c)
			}
		}
	}

	refused := func(what string, code int, token string) {
		result(t, what, fmt.Sprint(code))
		if code < 400 || code >= 500 || token != "" {
			t.Errorf("%s: %d, with a token: %t", what, code, token != "")
		}
	}
	acme, globex := w.user("acme", person), w.user("globex", person)
	code, tok := w.exchange("globex", "agent-globex--a", audiences[0], acme)
	refused("Acme's user's token, exchanged by Globex's agent in Globex's realm", code, tok)
	code, tok = w.exchange("acme", "agent-acme--a", audiences[0], globex)
	refused("Globex's user's token, exchanged by Acme's agent in Acme's realm", code, tok)
	code, tok = w.exchange("acme", "agent-globex--a", audiences[0], acme)
	refused("Acme's user's token, with Globex's agent's client in Acme's realm", code, tok)
	code, tok = w.exchange("acme", "agent-acme--a", "else-models", acme)
	refused("Acme's user's token, exchanged for a gateway that isn't the Org's", code, tok)
}

// twoStop: one replica of the controller, the leader, is stopped during a deploy, without time to finish. run.sh has cut one copy of the gateway
// off, so that the deploy can't be live before. It gives the copy its network back once another replica leads.
func twoStop(w *two) {
	t := w.t
	leader := func() string {
		l := &coordinationv1.Lease{}
		w.get(l, systemNS, engine.Lease)
		if l.Spec.HolderIdentity == nil {
			return ""
		}
		return *l.Spec.HolderIdentity
	}
	pods := &corev1.PodList{}
	if err := w.kube.List(w.ctx, pods, client.InNamespace(systemNS), client.MatchingLabels{"app": "controller"}); err != nil {
		t.Fatal(err)
	}
	first := leader()
	at := slices.IndexFunc(pods.Items, func(p corev1.Pod) bool { return strings.HasPrefix(first, p.Name) })
	if len(pods.Items) != 2 || at < 0 {
		t.Fatalf("not two replicas with a leader: %d, %q", len(pods.Items), first)
	}
	other := pods.Items[1-at].Name

	gone, never := w.watch("acme", "m1", "acme", "agent-acme--a"), w.watch("globex", "m2", "globex", "agent-globex--b")
	stays := w.watch("globex", "m1", "globex", "agent-globex--a")
	time.Sleep(2 * time.Second)
	w.grant("globex", "a", "m1", "m2")
	changed := w.grant("acme", "a", "m2", "m3")
	var hash string
	w.until("a deploy is under way", 4*time.Minute, func() (bool, string) {
		deploying, sent, live := w.underWay()
		hash = deploying
		return deploying != "" && sent && deploying != live, ""
	})
	if err := w.kube.Delete(w.ctx, &pods.Items[at], client.GracePeriodSeconds(0)); err != nil {
		t.Fatal(err)
	}
	stopped := time.Now()
	if w.published("acme").Status == status.True {
		t.Error("Acme's new policy was Published before the leader stopped")
	}
	next := ""
	led := w.until("another replica leads", 5*time.Minute, func() (bool, string) {
		next = leader()
		return next != "" && next != first, next
	})
	// The Deployment starts a new replica at once, and either may take the Lease once it expires.
	which := "The new replica led"
	if strings.HasPrefix(next, other) {
		which = "The replica that was there led"
	}
	published := w.untilPublished("acme", 20*time.Minute)
	w.untilPublished("globex", 3*time.Minute)
	w.untilDeployed(3 * time.Minute)
	_, _, live := w.underWay()
	time.Sleep(3 * time.Second)
	gone.stop()
	never.stop()
	stays.stop()
	last := gone.refusedBefore(t, "m1", published)
	if len(gone.last) != 2 {
		t.Errorf("before the change, only %d copies allowed m1", len(gone.last))
	}
	never.never(t, "Globex's agent b, which its policy doesn't grant m2")
	result(t, "The leading replica stopped while a deploy was under way", fmt.Sprintf("%s after %s. Acme's policy was Published after %s, and the same configuration is live: %t. m1's last call allowed began %s after the change, at the copy that was cut off. Globex's m1: %s",
		which, secs(stopped, led), secs(stopped, published), live == hash, secs(changed, last), stays.always(t, "Globex's m1")))
	w.each("Globex's user at m2, which agent a got", 200, "globex", "m2", "globex", "agent-globex--a")
	w.grant("globex", "a", "m1")
	w.grant("acme", "a", "m1", "m2", "m3")
	for _, org := range orgs {
		w.untilPublished(org, 5*time.Minute)
	}
}

// headerIn is the header Authorization in an Org's Secret for traces. Its key there has the store's host too.
func headerIn(s *corev1.Secret) string {
	for key, value := range s.Data {
		if strings.HasPrefix(key, "Authorization.") {
			return string(value)
		}
	}
	return ""
}
