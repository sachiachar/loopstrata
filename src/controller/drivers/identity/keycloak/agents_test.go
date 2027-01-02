package keycloak

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/testlog"
)

// accounts is the clients and the client scopes of a realm in the stand-in. It answers as 26.8.3 did.
type accounts struct {
	clients []*oidcClient
	scopes  []*clientScope
	made    int
}

func (a *accounts) serve(answer func(int, any), r *http.Request, path []string) bool {
	if path[0] != "clients" && path[0] != "client-scopes" {
		return false
	}
	a.made++
	number := fmt.Sprint(a.made)
	read := func(into any) { _ = json.NewDecoder(r.Body).Decode(into) }
	call := r.Method + " " + strings.Join(append([]string{path[0]}, path[min(2, len(path)):]...), "/")
	var c *oidcClient
	var s *clientScope
	if len(path) > 1 {
		if i := slices.IndexFunc(a.clients, func(c *oidcClient) bool { return c.ID == path[1] }); path[0] == "clients" && i >= 0 {
			c = a.clients[i]
		}
		if i := slices.IndexFunc(a.scopes, func(s *clientScope) bool { return s.ID == path[1] }); path[0] == "client-scopes" && i >= 0 {
			s = a.scopes[i]
		}
		if c == nil && s == nil {
			answer(404, words)
			return true
		}
	}
	mappers := func() *[]mapper {
		if c != nil {
			return &c.Mappers
		}
		return &s.Mappers
	}
	switch {
	case len(path) == 1 && call == "GET clients":
		found := []*oidcClient{}
		for _, c := range a.clients {
			if strings.Contains(strings.ToLower(c.ClientID), strings.ToLower(r.FormValue("clientId"))) && r.FormValue("search") == "true" {
				found = append(found, c)
			}
		}
		first, _ := strconv.Atoi(r.FormValue("first"))
		most, _ := strconv.Atoi(r.FormValue("max"))
		found = found[min(first, len(found)):]
		answer(200, found[:min(most, len(found))])
	case len(path) == 1 && call == "POST clients":
		c := &oidcClient{}
		read(c)
		if slices.ContainsFunc(a.clients, func(o *oidcClient) bool { return o.ClientID == c.ClientID }) {
			answer(409, words)
			return true
		}
		if c.DefaultScopes == nil {
			c.DefaultScopes = []string{"profile", "email", "roles"}
		}
		if c.ServiceAccount {
			c.DefaultScopes = append(c.DefaultScopes, "service_account")
		}
		c.OptionalScopes = slices.DeleteFunc(c.OptionalScopes, func(n string) bool { return a.scope(n) == nil })
		c.ID, c.Secret = "client-"+number, "made-up-"+number
		a.clients = append(a.clients, c)
		answer(201, nil)
	case len(path) == 1 && call == "GET client-scopes":
		answer(200, append([]*clientScope{}, a.scopes...))
	case len(path) == 1:
		s := &clientScope{}
		read(s)
		if a.scope(s.Name) != nil {
			answer(409, words)
			return true
		}
		s.ID = "scope-" + number
		for i := range s.Mappers {
			s.Mappers[i].ID = fmt.Sprint("mapper-", number, "-", i)
			if s.Mappers[i].Kind == "oidc-audience-mapper" {
				s.Mappers[i].Config["userinfo.token.claim"] = "false" // Keycloak adds it
			}
		}
		a.scopes = append(a.scopes, s)
		answer(201, nil)
	case call == "DELETE clients":
		a.clients = slices.DeleteFunc(a.clients, func(o *oidcClient) bool { return o == c })
		answer(204, nil)
	case call == "PUT clients":
		// The scopes stay, whatever the call says. So do the attributes that it doesn't name.
		defaults, optional, attributes := c.DefaultScopes, c.OptionalScopes, maps.Clone(c.Attributes)
		read(c)
		if c.Public {
			c.Secret = ""
		}
		maps.Copy(attributes, c.Attributes)
		c.DefaultScopes, c.OptionalScopes, c.Attributes = defaults, optional, attributes
		answer(204, nil)
	case call == "POST clients/client-secret":
		c.Secret = "made-up-" + number
		answer(200, map[string]string{"type": "secret", "value": c.Secret})
	case strings.HasPrefix(call, "PUT clients/optional-client-scopes/"), strings.HasPrefix(call, "DELETE clients/optional-client-scopes/"),
		strings.HasPrefix(call, "DELETE clients/default-client-scopes/"):
		list := &c.OptionalScopes
		if path[2] == "default-client-scopes" {
			list = &c.DefaultScopes
		}
		i := slices.IndexFunc(a.scopes, func(s *clientScope) bool { return s.ID == path[3] })
		if i < 0 {
			answer(404, words)
			return true
		}
		*list = slices.DeleteFunc(*list, func(n string) bool { return n == a.scopes[i].Name })
		if r.Method == http.MethodPut {
			*list = append(*list, a.scopes[i].Name)
		}
		answer(204, nil)
	case r.Method == http.MethodPost && strings.HasSuffix(call, "/protocol-mappers/models"):
		var m mapper
		read(&m)
		m.ID = "mapper-" + number
		if slices.ContainsFunc(*mappers(), func(o mapper) bool { return o.Name == m.Name }) {
			answer(409, words)
			return true
		}
		*mappers() = append(*mappers(), m)
		answer(201, nil)
	case r.Method == http.MethodDelete && strings.Contains(call, "/protocol-mappers/models/"):
		*mappers() = slices.DeleteFunc(*mappers(), func(o mapper) bool { return o.ID == path[4] })
		answer(204, nil)
	default:
		answer(405, words)
	}
	return true
}

func (a *accounts) scope(name string) *clientScope {
	if i := slices.IndexFunc(a.scopes, func(s *clientScope) bool { return s.Name == name }); i >= 0 {
		return a.scopes[i]
	}
	return nil
}

func (a *accounts) client(name string) *oidcClient {
	if i := slices.IndexFunc(a.clients, func(c *oidcClient) bool { return c.ClientID == name }); i >= 0 {
		return a.clients[i]
	}
	return nil
}

// audiencesOf is what a client can get tokens for, as Keycloak works it out: from each scope that it has, and from its own mappers.
func (a *accounts) audiencesOf(c *oidcClient) []string {
	var all []string
	from := func(ms []mapper) {
		for _, m := range ms {
			if m.Kind == "oidc-audience-mapper" {
				all = append(all, m.Config["included.custom.audience"]+m.Config["included.client.audience"])
			}
		}
	}
	from(c.Mappers)
	for _, n := range slices.Concat(c.DefaultScopes, c.OptionalScopes) {
		if s := a.scope(n); s != nil {
			from(s.Mappers)
		}
	}
	return slices.Sorted(slices.Values(all))
}

const helperID = "agent-acme--helper-11111111"

var (
	helper = drivers.Agent{Name: "helper", UID: "11111111-aaaa"}
	both   = []string{"agw-models", "agw-tools"}
)

// withRealm starts with the Org's realm.
func withRealm(t *testing.T) (*standIn, *place, *Driver, drivers.Provider) {
	t.Helper()
	s, d, p := start(t)
	if _, err := d.KeepOrg(t.Context(), p, acme, []string{"customer"}); err != nil {
		t.Fatal(err)
	}
	r := s.realms["acme"]
	for _, n := range []string{"profile", "email", "roles", "service_account"} {
		r.scopes = append(r.scopes, &clientScope{ID: "id-" + n, Name: n})
	}
	s.writes = nil
	return s, r, d, p
}

func keep(t *testing.T, d *Driver, p drivers.Provider, a drivers.Agent, audiences []string, renew bool) drivers.AgentClient {
	t.Helper()
	got, err := d.KeepAgent(t.Context(), p, acme, "acme", a, audiences, renew)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// good checks an Agent's client: its marks, its settings and what it can get tokens for.
func (r *place) good(t *testing.T, id string, a drivers.Agent, audiences ...string) {
	t.Helper()
	c := r.client(id)
	if c == nil {
		t.Fatalf("no client %s", id)
	}
	if c.Attributes[mark] != string(acme.UID) || c.Attributes[agentMark] != string(a.UID) || c.Attributes[exchange] != "true" || !c.Enabled {
		t.Errorf("attributes %v, enabled %v", c.Attributes, c.Enabled)
	}
	if c.clientSettings != tokensOnly || !slices.Equal(c.DefaultScopes, []string{ownScope}) || len(c.Mappers) != 0 {
		t.Errorf("settings %+v, scopes %v, mappers %v", c.clientSettings, c.DefaultScopes, c.Mappers)
	}
	if got := r.audiencesOf(c); !slices.Equal(got, audiences) {
		t.Errorf("tokens for %v, and not %v", got, audiences)
	}
}

// An Agent gets a client of its own, with its marks, in one write. A second run changes nothing and gives the same secret.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAnAgentGetsAClient(t *testing.T) {
	s, r, d, p := withRealm(t)
	got := keep(t, d, p, helper, both, true)
	c := r.client(helperID)
	r.good(t, helperID, helper, both...)
	if got != (drivers.AgentClient{ID: helperID, Audience: helperID, Secret: drivers.SecretText(c.Secret)}) || c.Secret == "" {
		t.Errorf("%s %s", got.ID, got.Audience)
	}
	// The client and its marks come in one write. Nothing makes a second secret for a new one.
	if len(s.writes) != 3 || s.writes[2] != "POST /admin/realms/acme/clients" {
		t.Errorf("wrote %v", s.writes)
	}
	for _, a := range both {
		scope := r.scope("loopstrata-" + a)
		if scope.Attributes[mark] != string(acme.UID) || len(scope.Mappers) != 3 {
			t.Errorf("%+v", scope)
		}
	}
	s.set(func() { s.writes = nil })
	if again := keep(t, d, p, helper, []string{"agw-tools", "agw-models", "agw-tools"}, false); again != got || len(s.writes) != 0 {
		t.Errorf("again: the same %v, wrote %v", again == got, s.writes)
	}
}

// An Agent that's deleted and made again gets a new client and a new secret, and the old client goes. This also holds if both uids start
// the same.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAnAgentThatsMadeAgainGetsAnotherClient(t *testing.T) {
	_, r, d, p := withRealm(t)
	old := keep(t, d, p, helper, both, false)
	// Another Agent whose name starts the same stays.
	two := drivers.Agent{Name: "helper-two", UID: "33333333-aaaa"}
	keep(t, d, p, two, both, false)
	r.client(helperID).Enabled = false // also if somebody has switched the old one off
	again := drivers.Agent{Name: "helper", UID: "22222222-aaaa"}
	got := keep(t, d, p, again, both, false)
	if got.ID == old.ID || got.Audience == old.Audience || got.Secret == old.Secret {
		t.Error("the new Agent has something of the old one's")
	}
	if r.client(old.ID) != nil || len(r.clients) != 2 {
		t.Errorf("the old client is there: %d clients", len(r.clients))
	}
	r.good(t, "agent-acme--helper-22222222", again, both...)
	r.good(t, "agent-acme--helper-two-33333333", two, both...)

	// Two uids can start the same. Then the id is the same, and the client and its secret are new.
	like := drivers.Agent{Name: "helper", UID: "22222222-bbbb"}
	before := r.client(got.ID).ID
	if last := keep(t, d, p, like, both, false); last.Secret == got.Secret || r.client(last.ID).ID == before {
		t.Error("it's the earlier Agent's client")
	}
	r.good(t, "agent-acme--helper-22222222", like, both...)
}

// A client without the marks of this Org and this Agent is never used, changed, listed or deleted.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAClientThatIsNotTheAgentsStaysAsItIs(t *testing.T) {
	for name, marks := range map[string]map[string]string{
		"no mark":             nil,
		"another Org's":       {mark: "77aa11bb", agentMark: string(helper.UID)},
		"no Agent's mark":     {mark: string(acme.UID)},
		"no Org's mark":       {agentMark: string(helper.UID)},
		"another Agent's uid": {mark: string(acme.UID), agentMark: "44444444"},
	} {
		t.Run(name, func(t *testing.T) {
			s, r, d, p := withRealm(t)
			c := &oidcClient{ID: "theirs", ClientID: helperID, Secret: "theirs", Enabled: true, Attributes: marks}
			r.clients = append(r.clients, c)
			before := *c
			_, err := d.KeepAgent(t.Context(), p, acme, "acme", helper, both, true)
			is(t, err, "NotOurs", false, string(helper.UID))
			is(t, d.RemoveAgent(t.Context(), p, acme, "acme", helper), "NotOurs", false, string(acme.UID))
			if len(s.writes) != 0 || !reflect.DeepEqual(*c, before) {
				t.Errorf("wrote %v", s.writes)
			}
			if all, err := d.Agents(t.Context(), p, acme, "acme"); err != nil || len(all) != 0 {
				t.Errorf("%v %v", all, err)
			}
		})
	}
}

// A client scope without the Org's mark isn't used or changed, and the Agent gets no client.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAClientScopeThatIsNotTheOrgsStaysAsItIs(t *testing.T) {
	s, r, d, p := withRealm(t)
	r.scopes = append(r.scopes, &clientScope{ID: "theirs", Name: "loopstrata-agw-models"})
	_, err := d.KeepAgent(t.Context(), p, acme, "acme", helper, both, false)
	is(t, err, "NotOurs", false, "client scope loopstrata-agw-models")
	if len(s.writes) != 0 {
		t.Errorf("wrote %v", s.writes)
	}
}

// If a person switched an Agent's client off, the driver doesn't switch it on again.
func TestAClientThatSomebodySwitchedOffStaysOff(t *testing.T) {
	s, r, d, p := withRealm(t)
	keep(t, d, p, helper, both, false)
	s.set(func() { r.client(helperID).Enabled, s.writes = false, nil })
	_, err := d.KeepAgent(t.Context(), p, acme, "acme", helper, both, true)
	is(t, err, "Refused", false, "switched off")
	if len(s.writes) != 0 || r.client(helperID).Enabled {
		t.Errorf("wrote %v", s.writes)
	}
}

// The gateways that an Agent's token is for follow the Org's: new ones are added, and old ones taken away.
func TestTheAudiencesFollow(t *testing.T) {
	_, r, d, p := withRealm(t)
	for _, audiences := range [][]string{both, {"agw-models"}, {"shop-models", "shop-tools"}, nil, {"agw-tools"}} {
		keep(t, d, p, helper, audiences, false)
		r.good(t, helperID, helper, audiences...)
	}
}

// A change by hand that gives an Agent's client more or less than it should have is put back. A client that was public gets a new
// secret, and an attribute that isn't the driver's stays.
func TestWhatSomebodyChangedIsPutBack(t *testing.T) {
	evil := mapper{ID: "evil", Name: "evil", Protocol: "openid-connect", Kind: "oidc-audience-mapper", Config: map[string]string{"included.custom.audience": "other", "access.token.claim": "true"}}
	for name, change := range map[string]func(*place, *oidcClient){
		"public":            func(_ *place, c *oidcClient) { c.Public, c.Secret = true, "" },
		"passwords":         func(_ *place, c *oidcClient) { c.Password = true },
		"a browser's flow":  func(_ *place, c *oidcClient) { c.Standard = true },
		"no exchange":       func(_ *place, c *oidcClient) { c.Attributes[exchange] = "false" },
		"a default scope":   func(_ *place, c *oidcClient) { c.DefaultScopes = append(c.DefaultScopes, "roles") },
		"an optional scope": func(_ *place, c *oidcClient) { c.OptionalScopes = append(c.OptionalScopes, "email") },
		"a missing scope":   func(_ *place, c *oidcClient) { c.OptionalScopes = c.OptionalScopes[:1] },
		"a mapper":          func(_ *place, c *oidcClient) { c.Mappers = append(c.Mappers, evil) },
		"a mapper in a scope": func(r *place, _ *oidcClient) {
			s := r.scope("loopstrata-agw-models")
			s.Mappers = append(s.Mappers, evil)
		},
		"a changed audience in a scope": func(r *place, _ *oidcClient) {
			r.scope("loopstrata-agw-models").Mappers[0].Config["included.custom.audience"] = "other"
		},
		"a second audience in a mapper": func(r *place, _ *oidcClient) {
			r.scope("loopstrata-agw-models").Mappers[0].Config["included.client.audience"] = "other"
		},
		"a scope that's gone": func(r *place, c *oidcClient) {
			r.scopes = slices.DeleteFunc(r.scopes, func(s *clientScope) bool { return s.Name == "loopstrata-agw-models" })
			c.OptionalScopes = []string{"loopstrata-agw-tools"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, r, d, p := withRealm(t)
			first := keep(t, d, p, helper, both, false)
			s.set(func() { r.client(helperID).Attributes["theirs"] = "x"; change(r, r.client(helperID)) })
			if got := keep(t, d, p, helper, both, false); (got == first) == (name == "public") || string(got.Secret) != r.client(helperID).Secret {
				t.Error("only a client that was public gets another secret")
			}
			r.good(t, helperID, helper, both...)
			if len(r.scope("loopstrata-agw-models").Mappers) != 3 || r.client(helperID).Attributes["theirs"] != "x" {
				t.Errorf("%+v", r.scope("loopstrata-agw-models"))
			}
		})
	}
}

// When a new secret is asked for, the client keeps its name and the old secret is gone.
func TestANewSecretStopsTheOldOne(t *testing.T) {
	_, r, d, p := withRealm(t)
	old := keep(t, d, p, helper, both, false)
	got := keep(t, d, p, helper, both, true)
	if got.ID != old.ID || got.Secret == old.Secret || string(got.Secret) != r.client(helperID).Secret {
		t.Error("the secret isn't a new one")
	}
}

// A stop at any write, and a lost answer. In between, the client never has more than it should, and the next try puts all in order.
func TestAStopBetweenTwoWrites(t *testing.T) {
	for _, lost := range []bool{false, true} { // the write itself fails, or only its answer is lost
		for stop := 1; ; stop++ {
			s, r, d, p := withRealm(t)
			keep(t, d, p, drivers.Agent{Name: "helper", UID: "00000000-old"}, []string{"agw-models", "old"}, false)
			writes := 0
			s.set(func() {
				s.instead = func(w http.ResponseWriter, q *http.Request) bool {
					if q.Method == http.MethodGet || strings.HasPrefix(q.URL.Path, "/realms/") {
						return false
					}
					if writes++; writes != stop {
						return false
					}
					if lost {
						r.accounts.serve(func(int, any) {}, q, strings.Split(strings.TrimPrefix(q.URL.Path, "/admin/realms/acme/"), "/"))
					}
					w.WriteHeader(503)
					return true
				}
			})
			_, err := d.KeepAgent(t.Context(), p, acme, "acme", helper, both, false)
			if writes < stop {
				if err != nil {
					t.Fatal(err)
				}
				if stop < 4 {
					t.Fatalf("only %d writes: the test stopped nothing", writes)
				}
				break
			}
			is(t, err, "NoAnswer", true, "")
			if c := r.client(helperID); c != nil {
				for _, a := range r.audiencesOf(c) {
					if !slices.Contains(both, a) {
						t.Errorf("stop %d: tokens for %s", stop, a)
					}
				}
			}
			keep(t, d, p, helper, both, false)
			r.good(t, helperID, helper, both...)
			if len(r.clients) != 1 {
				t.Errorf("stop %d: %d clients", stop, len(r.clients))
			}
		}
	}
}

// Only the deleted Agent's client goes. To remove it again does no harm.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAnAgentsClientIsRemoved(t *testing.T) {
	s, r, d, p := withRealm(t)
	keep(t, d, p, helper, both, false)
	keep(t, d, p, drivers.Agent{Name: "other", UID: "55555555"}, both, false)
	for range 2 {
		if err := d.RemoveAgent(t.Context(), p, acme, "acme", helper); err != nil {
			t.Fatal(err)
		}
	}
	if r.client(helperID) != nil || len(r.clients) != 1 {
		t.Errorf("%d clients", len(r.clients))
	}
	if n := s.writes[len(s.writes)-1]; !strings.HasPrefix(n, "DELETE /admin/realms/acme/clients/client-") {
		t.Errorf("wrote %s", n)
	}
}

// The list has every Agent's client of the Org, over several pages, and no client that only looks like one.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestEachAgentOfTheOrgIsListed(t *testing.T) {
	_, r, d, p := withRealm(t)
	var want []drivers.Agent
	for i := range 2*page + 1 {
		a := drivers.Agent{Name: fmt.Sprint("a-", i), UID: helper.UID}
		want = append(want, a)
		r.clients = append(r.clients, &oidcClient{ClientID: clientID(acme, a), Attributes: map[string]string{mark: string(acme.UID), agentMark: string(a.UID)}})
	}
	for _, other := range []string{"front", "my-agent-acme--x-11111111", "agent-acme---11111111", "agent-acme--x-22222222"} {
		r.clients = append(r.clients, &oidcClient{ClientID: other, Attributes: map[string]string{mark: string(acme.UID), agentMark: string(helper.UID)}})
	}
	if got, err := d.Agents(t.Context(), p, acme, "acme"); err != nil || !slices.Equal(got, want) {
		t.Errorf("%d of %d, %v", len(got), len(want), err)
	}
}

// Without the Org's own realm, an Agent's name and uid, or an audience that's safe to write, nothing is sent. If the realm is another's
// by now, nothing is written.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestNoClientIsMadeForWhatCantBeRight(t *testing.T) {
	s, r, d, p := withRealm(t)
	calls := len(s.calls)
	try := func(o drivers.Org, place string, a drivers.Agent, audiences ...string) error {
		_, err := d.KeepAgent(t.Context(), p, o, place, a, audiences, false)
		return err
	}
	for _, place := range []string{"", "globex", master, "../acme"} {
		is(t, try(acme, place, helper), "Refused", false, "no realm of its own")
		is(t, d.RemoveAgent(t.Context(), p, acme, place, helper), "Refused", false, "no realm of its own")
	}
	is(t, try(acme, "acme", drivers.Agent{Name: "helper"}), "Refused", false, "without a name or a uid")
	is(t, try(acme, "acme", drivers.Agent{UID: "1"}), "Refused", false, "without a name or a uid")
	for _, a := range []string{"", "a b", `a"b`, `a\b`, "é", strings.Repeat("a", 250)} {
		is(t, try(acme, "acme", helper, "agw-models", a), "Refused", false, "audience")
	}
	if len(s.calls) != calls {
		t.Errorf("called %v", s.calls[calls:])
	}
	// The realm can be another's by now.
	is(t, try(drivers.Org{Name: "acme", UID: "a-new-one"}, "acme", helper), "NotOurs", false, "realm acme")
	r.others = true
	is(t, try(acme, "acme", helper), "NotOurs", false, "no rights over realm acme")
	if len(s.writes) != 0 {
		t.Errorf("wrote %v", s.writes)
	}
}

// An id from Keycloak that could lead to another realm's address is refused, and nothing is deleted.
//
// Rule: SECURITY.md#what-counts
func TestAClientsIdNeverLeadsToAnotherRealm(t *testing.T) {
	s, r, d, p := withRealm(t)
	r.clients = append(r.clients, &oidcClient{ID: "../../globex", ClientID: helperID, Enabled: true, Attributes: map[string]string{mark: string(acme.UID), agentMark: string(helper.UID)}})
	is(t, d.RemoveAgent(t.Context(), p, acme, "acme", helper), "Refused", false, "could lead to another address")
	if len(s.writes) != 0 {
		t.Errorf("wrote %v", s.writes)
	}
}

// If Keycloak refuses a new client because something has its name, the driver tries again. The message names the account to look for.
func TestAClientThatKeycloakWontMake(t *testing.T) {
	s, _, d, p := withRealm(t)
	s.instead = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/clients") {
			return false
		}
		w.WriteHeader(409)
		return true
	}
	_, err := d.KeepAgent(t.Context(), p, acme, "acme", helper, both, false)
	is(t, err, "NoAnswer", true, "service-account-"+helperID)
}

// The identity broker gets the exact requests for a user's token and for an Agent's own. There are none for a realm that isn't the
// Org's, or for an unsafe audience.
//
// Rule: docs/DRIVERS.md#token-requests
func TestTheTokenRequests(t *testing.T) {
	p := provider("https://login.example.net/auth/", "", secret) // no host: it sends nothing
	got, err := New().TokenRequests(p, acme, "acme", "agw-models")
	if err != nil {
		t.Fatal(err)
	}
	text, _ := json.Marshal(got)
	const want = `{"address":"https://login.example.net/auth/realms/acme/protocol/openid-connect/token",` +
		`"user":{"form":{"grant_type":"urn:ietf:params:oauth:grant-type:token-exchange","scope":"loopstrata-agw-models","subject_token_type":"urn:ietf:params:oauth:token-type:access_token"},"tokenIn":"subject_token"},` +
		`"agent":{"form":{"grant_type":"client_credentials","scope":"loopstrata-agw-models"}}}`
	if string(text) != want {
		t.Errorf("%s", text)
	}
	_, err = New().TokenRequests(p, acme, "globex", "agw-models")
	is(t, err, "Refused", false, "no realm of its own")
	_, err = New().TokenRequests(p, acme, "acme", "a b")
	is(t, err, "Refused", false, "audience")
}

// The log is the record of what the controller did here: a line for each write, and none if there was nothing to do.
//
// Rule: docs/CONTROLLER.md#the-log-of-changes
func TestEachChangeIsInTheLog(t *testing.T) {
	s, d, p := start(t)
	ctx, lines := testlog.Debug(t.Context()) // with the line for each call, so that these show no secret either
	all := func(roles []string, audiences []string, renew bool) {
		t.Helper()
		if _, err := d.KeepOrg(ctx, p, acme, roles); err != nil {
			t.Fatal(err)
		}
		if _, err := d.KeepAgent(ctx, p, acme, "acme", helper, audiences, renew); err != nil {
			t.Fatal(err)
		}
	}
	written := 0
	check := func(what string, some bool, words ...string) {
		t.Helper()
		text := strings.Join(lines(), "\n")
		if n := strings.Count(text, "changed a provider"); n != len(s.writes) || n > written != some {
			t.Errorf("%s: %d lines for %d writes, and %d before:\n%s", what, n, len(s.writes), written, text)
		}
		written = len(s.writes)
		for _, w := range words {
			if !strings.Contains(text, w) {
				t.Errorf("%s: no %q in\n%s", what, w, text)
			}
		}
		for _, never := range []string{secret, "token-", s.realms["acme"].client(helperID).Secret} {
			if strings.Contains(text, never) {
				t.Errorf("%s: a secret is in the log:\n%s", what, text)
			}
		}
	}
	all([]string{"customer"}, both, false)
	check("new", true, "called a provider", "POST /admin/realms to make realm acme", "make realm acme", "make client "+helperID, "make client scope loopstrata-agw-models")
	all([]string{"customer"}, both, false)
	check("the same again", false)
	all([]string{"buyer"}, both[:1], true)
	check("changed", true, "make role buyer in realm acme", "remove a role from realm acme, at realms/acme/roles-by-id/"+idOf("customer"), "renew the secret of client "+helperID)
	if err := d.RemoveAgent(ctx, p, acme, "acme", helper); err != nil {
		t.Fatal(err)
	}
	if text := strings.Join(lines(), "\n"); !strings.Contains(text, "remove client "+helperID) {
		t.Error(text)
	}
}

// A write whose answer was lost could have been done, and the next try writes nothing. So the log must say so now. One that's refused did nothing.
//
// Rule: docs/CONTROLLER.md#the-log-of-changes
func TestALostAnswerIsInTheLog(t *testing.T) {
	for status, want := range map[int]string{0: "perhaps changed a provider", 503: "perhaps changed a provider", 429: "", 403: "", 409: ""} {
		s, d, p := start(t)
		s.instead = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Path != "/admin/realms" {
				return false
			}
			if status == 0 {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(words))
			return true
		}
		ctx, lines := testlog.Into(t.Context())
		if _, err := d.KeepOrg(ctx, p, acme, nil); err == nil {
			t.Fatal("no error")
		}
		text := strings.Join(lines(), "\n")
		if want == "" && text != "" || !strings.Contains(text, want) || strings.Contains(text, words) {
			t.Errorf("%d: the log has %q, and not %q", status, text, want)
		}
	}
}
