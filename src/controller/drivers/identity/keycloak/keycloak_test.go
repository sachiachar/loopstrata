package keycloak

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"loopstrata.org/controller/drivers"
)

// The stand-in for Keycloak answers as 26.8.3 did, also where it refuses. try/ has the tests with the real one.

const (
	id     = "control+ler %"
	secret = "a+b %&:/=~é" // each sign in these two means something else where it isn't escaped
	words  = "secret words"
)

type standIn struct {
	mu     sync.Mutex
	realms map[string]*place
	tokens int
	calls  []string // method and path
	writes []string
	// instead answers a call in its place, if it gives true.
	instead func(w http.ResponseWriter, r *http.Request) bool
	made    map[string]any // what the last realm was made with
}

// idOf is a role's id. Keycloak's are UUIDs, and say nothing of the name.
func idOf(role string) string { return fmt.Sprintf("%x", role) }

type place struct {
	mark  string
	roles []string
	// others is a realm that the controller didn't make.
	others bool
	accounts
}

func (s *standIn) set(change func()) { s.mu.Lock(); defer s.mu.Unlock(); change() }

func (s *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/auth") // as an older Keycloak has it
	call := r.Method + " " + path
	s.calls = append(s.calls, call)
	if s.instead != nil && s.instead(w, r) {
		return
	}
	answer := func(status int, what any) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(what)
	}
	if call == "POST /realms/master/protocol/openid-connect/token" {
		user, password, _ := r.BasicAuth()
		user, _ = url.QueryUnescape(user)
		password, _ = url.QueryUnescape(password)
		if user != id || password != secret || r.FormValue("grant_type") != "client_credentials" {
			answer(401, map[string]string{"error": "unauthorized_client", "error_description": words})
			return
		}
		s.tokens++
		answer(200, map[string]any{"access_token": fmt.Sprint("token-", s.tokens), "expires_in": 60})
		return
	}
	if r.Header.Get("Authorization") != fmt.Sprint("Bearer token-", s.tokens) {
		answer(401, words)
		return
	}
	if r.Method != http.MethodGet {
		s.writes = append(s.writes, call)
	}
	if r.ContentLength > 0 && r.Header.Get("Content-Type") != "application/json" {
		answer(415, words)
		return
	}
	parts := strings.Split(strings.TrimPrefix(path, "/admin/realms"), "/")[1:]
	if len(parts) == 0 && r.Method == http.MethodPost {
		var m struct {
			Realm      string
			Attributes map[string]string
			Roles      struct{ Realm []role }
		}
		s.made = map[string]any{}
		text := json.NewDecoder(r.Body)
		_ = text.Decode(&s.made)
		again, _ := json.Marshal(s.made)
		_ = json.Unmarshal(again, &m)
		if s.realms[m.Realm] != nil {
			answer(409, words)
			return
		}
		p := &place{mark: m.Attributes[mark], roles: builtIn(m.Realm)}
		for _, r := range m.Roles.Realm {
			p.roles = append(p.roles, r.Name)
		}
		s.realms[m.Realm] = p
		answer(201, nil)
		return
	}
	p := s.realms[parts[0]]
	switch {
	case p == nil:
		answer(404, words)
	case len(parts) == 1 && p.others && r.Method == http.MethodGet:
		answer(200, map[string]any{"realm": parts[0], "bruteForceProtected": false})
	case len(parts) == 1 && r.Method == http.MethodGet:
		answer(200, map[string]any{"id": "an-id", "realm": parts[0], "attributes": map[string]string{mark: p.mark, "other": "x"},
			"defaultRole": role{ID: idOf("default-roles-" + parts[0])}})
	case len(parts) == 1 && r.Method == http.MethodDelete:
		delete(s.realms, parts[0])
		w.WriteHeader(204)
	case p.others:
		answer(403, words)
	case p.accounts.serve(answer, r, parts[1:]):
	case parts[1] == "roles" && r.Method == http.MethodGet:
		all := []role{}
		for _, n := range p.roles {
			all = append(all, role{ID: idOf(n), Name: n})
		}
		answer(200, all)
	case parts[1] == "roles":
		var new role
		_ = json.NewDecoder(r.Body).Decode(&new)
		if slices.Contains(p.roles, new.Name) {
			answer(409, words)
			return
		}
		p.roles = append(p.roles, new.Name)
		answer(201, nil)
	case parts[1] == "roles-by-id":
		if parts[2] == idOf("default-roles-"+parts[0]) {
			answer(400, words)
			return
		}
		p.roles = slices.DeleteFunc(p.roles, func(n string) bool { return idOf(n) == parts[2] })
		w.WriteHeader(204)
	}
}

// start gives a stand-in with the realm master, the driver, and the provider.
func start(t *testing.T) (*standIn, *Driver, drivers.Provider) {
	t.Helper()
	s := &standIn{realms: map[string]*place{master: {others: true}}}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	return s, New(), provider(server.URL, "127.0.0.1", secret)
}

func provider(address, hosts, secret string) drivers.Provider {
	return drivers.Provider{Name: "login", URL: address, Credential: drivers.NewCredential(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "login", Annotations: map[string]string{drivers.HostsAnnotation: hosts}},
		Data:       map[string][]byte{"client-id": []byte(id), "client-secret": []byte(secret)}})}
}

var acme = drivers.Org{Name: "acme", UID: "3f9c21ab-0000"}

func (s *standIn) rolesOf(realm string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(slices.Values(slices.DeleteFunc(slices.Clone(s.realms[realm].roles), func(r string) bool { return slices.Contains(builtIn(realm), r) })))
}

// is checks an error's reason, whether to try again, and that it shows nothing of what Keycloak said.
func is(t *testing.T, err error, reason string, again bool, says string) {
	t.Helper()
	e, ok := errors.AsType[*drivers.Error](err)
	if !ok || e.Reason != reason || e.Again != again || !strings.Contains(e.Message, says) {
		t.Errorf("%v, and not %s (again: %v) with %q", err, reason, again, says)
	}
	for _, hidden := range []string{words, secret, "token-", "http://", "https://"} {
		if strings.Contains(fmt.Sprint(err), hidden) {
			t.Errorf("shows %q: %v", hidden, err)
		}
	}
}

// An Org gets a realm with its mark, its roles and safe settings in one write. A second run writes nothing.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAnOrgGetsItsRealmInOneWrite(t *testing.T) {
	s, d, p := start(t)
	if err := d.Check(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		place, err := d.KeepOrg(t.Context(), p, acme, []string{"customer", "team/support"})
		if err != nil || place != "acme" {
			t.Fatal(place, err)
		}
	}
	if got := s.rolesOf("acme"); s.realms["acme"].mark != string(acme.UID) || !slices.Equal(got, []string{"customer", "team/support"}) {
		t.Errorf("%s, %v", s.realms["acme"].mark, got)
	}
	if !slices.Equal(s.writes, []string{"POST /admin/realms"}) {
		t.Errorf("wrote %v", s.writes)
	}
	if s.made["enabled"] != true || s.made["registrationAllowed"] != false || s.made["bruteForceProtected"] != true || s.made["sslRequired"] != "external" {
		t.Errorf("made with %v", s.made)
	}
	if s.tokens != 3 {
		t.Errorf("%d tokens for 3 steps: an old one mustn't be used again", s.tokens)
	}
}

// The realm has the Org's roles and no others, and Keycloak's own roles stay. It does no harm if somebody else makes or deletes a role
// at the same time.
func TestRolesFollowTheOrg(t *testing.T) {
	s, d, p := start(t)
	s.realms["acme"] = &place{mark: string(acme.UID), roles: append(builtIn("acme"), "customer", "by/hand", "old")}
	if _, err := d.KeepOrg(t.Context(), p, acme, []string{"customer", "auditor"}); err != nil {
		t.Fatal(err)
	}
	if got := s.rolesOf("acme"); !slices.Equal(got, []string{"auditor", "customer"}) {
		t.Error(got)
	}
	if got := s.realms["acme"].roles; !slices.Equal(got[:3], builtIn("acme")) {
		t.Errorf("Keycloak's own roles: %v", got)
	}

	// Somebody else makes one and removes another, after the driver read the list.
	s.instead = func(w http.ResponseWriter, r *http.Request) bool {
		switch r.Method {
		case http.MethodPost:
			if strings.HasSuffix(r.URL.Path, "/roles") {
				w.WriteHeader(409)
				return true
			}
		case http.MethodDelete:
			w.WriteHeader(404)
			return true
		}
		return false
	}
	if _, err := d.KeepOrg(t.Context(), p, acme, []string{"new"}); err != nil {
		t.Error(err)
	}
}

// A person with rights over the realm can give the default role another name. Keycloak never deletes it, so to try would fail for ever.
func TestTheDefaultRoleStaysUnderAnyName(t *testing.T) {
	s, d, p := start(t)
	s.realms["acme"] = &place{mark: string(acme.UID), roles: []string{"renamed"}}
	s.instead = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/acme") {
			fmt.Fprintf(w, `{"id": "x", "attributes": {%q: %q}, "defaultRole": {"id": %q}}`, mark, acme.UID, idOf("renamed"))
			return true
		}
		return false
	}
	if _, err := d.KeepOrg(t.Context(), p, acme, []string{"a"}); err != nil || !slices.Equal(s.rolesOf("acme"), []string{"a", "renamed"}) {
		t.Error(err, s.rolesOf("acme"))
	}
	// Every user of the realm has it, so it can't be one of the Org's.
	s.writes = nil
	_, err := d.KeepOrg(t.Context(), p, acme, []string{"b", "renamed"})
	is(t, err, "Refused", false, "a role renamed of its own")
	if len(s.writes) > 0 {
		t.Errorf("wrote %v", s.writes)
	}
}

// A realm that somebody imported has the roles' ids from the file, and those can be any text.
//
// Rule: SECURITY.md#what-counts
func TestARolesIdNeverLeadsToAnotherRealm(t *testing.T) {
	for _, bad := range []string{"../../globex", "..", ".", "", "%2e%2e/%2e%2e/globex", "..%2f..%2fglobex", "a/b", "x?y", "x#y", "x;y", `..\..\globex`} {
		s, d, p := start(t)
		s.realms["acme"] = &place{mark: string(acme.UID), roles: []string{"a", "evil"}}
		s.realms["globex"] = &place{mark: "another"}
		s.instead = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/acme/roles") {
				_ = json.NewEncoder(w).Encode([]role{{ID: idOf("a"), Name: "a"}, {ID: bad, Name: "evil"}})
				return true
			}
			return false
		}
		place, err := d.KeepOrg(t.Context(), p, acme, []string{"a"})
		is(t, err, "Refused", false, "to remove a role from realm acme")
		if place != "" || len(s.writes) > 0 || strings.Contains(strings.Join(s.calls, " "), "DELETE") {
			t.Errorf("%q: %q, called %v", bad, place, s.calls)
		}
	}
}

// A realm with another mark, with none, or without rights over it isn't used or changed. The message doesn't show another Org's uid.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
// Rule: SECURITY.md#what-counts
func TestARealmThatIsNotTheOrgsStaysAsItIs(t *testing.T) {
	for name, c := range map[string]struct {
		there place
		uid   types.UID
		says  string
	}{
		"another Org's": {place{mark: "77aa11bb-0000", roles: []string{"x"}}, acme.UID, "realm acme has another owner, or none"},
		"nobody's":      {place{roles: []string{"x"}}, acme.UID, "realm acme has another owner, or none"},
		"made by somebody else": {place{mark: string(acme.UID), others: true, roles: []string{"x"}}, acme.UID, "no rights over realm acme, so it can't see whose it is. It was left as it is. To give it to the Org, set its attribute loopstrata.org/owner to " +
			string(acme.UID) + ", and give the controller's service account the roles of the client acme-realm"},
		"nobody's, for an Org without a uid": {place{roles: []string{"x"}}, "", "another owner"},
	} {
		t.Run(name, func(t *testing.T) {
			s, d, p := start(t)
			s.realms["acme"] = &c.there
			place, err := d.KeepOrg(t.Context(), p, drivers.Org{Name: "acme", UID: c.uid}, []string{"a"})
			is(t, err, "NotOurs", false, c.says)
			if place != "" || len(s.writes) > 0 || !slices.Equal(s.realms["acme"].roles, []string{"x"}) {
				t.Errorf("%q, wrote %v", place, s.writes)
			}
			if c.there.mark == "77aa11bb-0000" && strings.Contains(err.Error(), c.there.mark) {
				t.Error("shows another Org's uid")
			}
		})
	}
}

// Only the Org's own realm is deleted. One that isn't there is done.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestARealmGoesWithItsOrg(t *testing.T) {
	s, d, p := start(t)
	s.realms["globex"] = &place{mark: "77aa11bb-0000"}
	if _, err := d.KeepOrg(t.Context(), p, acme, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	s.writes = nil
	for range 2 {
		if err := d.RemoveOrg(t.Context(), p, acme); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(s.writes, []string{"DELETE /admin/realms/acme"}) || s.realms["acme"] != nil || s.realms["globex"] == nil || s.realms[master] == nil {
		t.Errorf("wrote %v, and there are %v", s.writes, s.realms)
	}
}

// A realm with another mark or none is never deleted, and Keycloak's own realm never is.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestARealmThatIsNotTheOrgsIsNeverDeleted(t *testing.T) {
	for name, c := range map[string]struct {
		org    string
		there  place
		uid    types.UID
		reason string
	}{
		"another Org's":                      {"acme", place{mark: "77aa11bb-0000"}, acme.UID, "NotOurs"},
		"nobody's":                           {"acme", place{}, acme.UID, "NotOurs"},
		"made by somebody else":              {"acme", place{mark: string(acme.UID), others: true}, acme.UID, "NotOurs"},
		"nobody's, for an Org without a uid": {"acme", place{}, "", "NotOurs"},
		"Keycloak's own":                     {master, place{mark: string(acme.UID)}, acme.UID, "Refused"},
	} {
		t.Run(name, func(t *testing.T) {
			s, d, p := start(t)
			s.realms[c.org] = &c.there
			is(t, d.RemoveOrg(t.Context(), p, drivers.Org{Name: c.org, UID: c.uid}), c.reason, false, "")
			if len(s.writes) > 0 || s.realms[c.org] == nil {
				t.Errorf("wrote %v", s.writes)
			}
		})
	}
}

// A realm that's already gone counts as deleted. If Keycloak refuses or doesn't answer, the driver says so.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestADeletionThatKeycloakAnswersOtherwise(t *testing.T) {
	for status, c := range map[int]struct {
		reason string
		again  bool
	}{404: {"", false}, 403: {"Refused", false}, 503: {"NoAnswer", true}} {
		s, d, p := start(t)
		s.realms["acme"] = &place{mark: string(acme.UID)}
		s.instead = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodDelete {
				http.Error(w, words, status)
			}
			return r.Method == http.MethodDelete
		}
		if err := d.RemoveOrg(t.Context(), p, acme); c.reason != "" {
			is(t, err, c.reason, c.again, "")
		} else if err != nil {
			t.Errorf("%d: %v", status, err)
		}
	}
}

// An Org or a role with a name that Keycloak needs for itself is refused before any call.
func TestNamesThatKeycloakNeedsAreRefused(t *testing.T) {
	s, d, p := start(t)
	_, err := d.KeepOrg(t.Context(), p, drivers.Org{Name: "master", UID: "1"}, []string{"a"})
	is(t, err, "Refused", false, "no Org can have that name")
	for _, r := range []string{"offline_access", "uma_authorization", "default-roles-acme"} {
		_, err := d.KeepOrg(t.Context(), p, acme, []string{"a", r})
		is(t, err, "Refused", false, r)
	}
	if len(s.calls) > 0 {
		t.Errorf("called %v", s.calls)
	}
	if _, err := d.KeepOrg(t.Context(), p, acme, []string{"default-roles-globex"}); err != nil {
		t.Errorf("another realm's: %v", err)
	}
}

// If somebody makes the realm between the driver's look and its write, the driver looks again. It then sees that the realm isn't the
// Org's.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestARealmThatAppearsInBetween(t *testing.T) {
	for _, status := range []int{409, 400} { // Keycloak gives both
		s, d, p := start(t)
		s.instead = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPost || r.URL.Path != "/admin/realms" {
				return false
			}
			s.realms["acme"] = &place{mark: "another"}
			http.Error(w, words, status)
			return true
		}
		_, err := d.KeepOrg(t.Context(), p, acme, []string{"a"})
		is(t, err, "NoAnswer", true, "looks again")
		_, err = d.KeepOrg(t.Context(), p, acme, []string{"a"})
		is(t, err, "NotOurs", false, "")
	}
}

// Another controller makes the realm just now. Keycloak shows it, and the rights over it come a moment later.
func TestARealmThatIsJustBeingMade(t *testing.T) {
	s, d, p := start(t)
	s.realms["acme"] = &place{mark: string(acme.UID), roles: []string{"a"}, others: true}
	looks := 0
	s.instead = func(_ http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/acme") {
			looks++
			s.realms["acme"].others = looks == 1
		}
		return false
	}
	if place, err := d.KeepOrg(t.Context(), p, acme, []string{"a"}); err != nil || place != "acme" || s.tokens != 2 {
		t.Errorf("%q, %v, %d tokens", place, err, s.tokens)
	}
}

// The wait for those rights ends with the context.
func TestTheWaitEndsWithTheContext(t *testing.T) {
	s, d, p := start(t)
	s.realms["acme"] = &place{others: true}
	ctx, cancel := context.WithTimeout(t.Context(), settle/5)
	defer cancel()
	began := time.Now()
	_, err := d.KeepOrg(ctx, p, acme, []string{"a"})
	is(t, err, "NoAnswer", true, "")
	if took := time.Since(began); took > settle*4/5 {
		t.Errorf("took %s", took)
	}
}

// The answer to the making of a realm can be lost. The next run then finds the realm as the Org's own, and makes no second one.
func TestAnAnswerThatIsLost(t *testing.T) {
	s, d, p := start(t)
	s.instead = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost || r.URL.Path != "/admin/realms" {
			return false
		}
		s.instead = nil
		s.realms["acme"] = &place{mark: string(acme.UID), roles: append(builtIn("acme"), "a")}
		panic(http.ErrAbortHandler)
	}
	_, err := d.KeepOrg(t.Context(), p, acme, []string{"a"})
	is(t, err, "NoAnswer", true, "to make realm acme")
	if place, err := d.KeepOrg(t.Context(), p, acme, []string{"a"}); err != nil || place != "acme" || len(s.writes) > 0 {
		t.Errorf("%s, %v, wrote %v", place, err, s.writes)
	}
}

// Each answer of Keycloak, at each step, gives the right reason and a message that helps. No redirect is followed, and the Org gets no
// realm in its status.
func TestWhatKeycloakRefuses(t *testing.T) {
	const token, read, roles, write = "/token", "/admin/realms/acme", "/admin/realms/acme/roles", "/admin/realms"
	for _, c := range []struct {
		at     string
		status int
		reason string
		again  bool
		says   string
	}{
		{token, 400, "Refused", false, "doesn't take the controller's credential"},
		{token, 401, "Refused", false, "doesn't take the controller's credential"},
		{token, 404, "Refused", false, "look at its path"},
		{token, 302, "Refused", false, "leads to another address"},
		{token, 403, "Refused", false, "status 403"},
		{token, 429, "NoAnswer", true, "status is 429"},
		{token, 503, "NoAnswer", true, "status is 503"},
		{read, 401, "Refused", false, "kc-admin-api"},
		{read, 403, "Refused", false, "create-realm"},
		{read, 431, "Refused", false, "lightweight access tokens"},
		{read, 500, "NoAnswer", true, "to read realm acme"},
		{read, 307, "Refused", false, "leads to another address"},
		{write, 401, "Refused", false, "kc-admin-api"},
		{write, 403, "Refused", false, "create-realm"},
		{write, 404, "Refused", false, "leaves /admin out"},
		{write, 400, "NoAnswer", true, "status 400"},
		{write, 405, "Refused", false, "status 405"},
		{write, 502, "NoAnswer", true, "to make realm acme"},
		{roles, 403, "Refused", false, "to read the roles"},
		{roles, 408, "NoAnswer", true, "to read the roles"},
	} {
		t.Run(fmt.Sprint(c.at, c.status), func(t *testing.T) {
			s, d, p := start(t)
			if c.at == roles {
				s.realms["acme"] = &place{mark: string(acme.UID)}
			}
			s.instead = func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, c.at) {
					return false
				}
				w.Header().Set("Location", "/elsewhere")
				http.Error(w, words, c.status)
				return true
			}
			place, err := d.KeepOrg(t.Context(), p, acme, []string{"a"})
			is(t, err, c.reason, c.again, c.says)
			if slices.ContainsFunc(s.calls, func(call string) bool { return strings.Contains(call, "elsewhere") }) {
				t.Error("followed the redirect")
			}
			if place != "" {
				t.Errorf("gives the place %q", place)
			}
			if c.at == token {
				is(t, d.Check(t.Context(), p), c.reason, c.again, c.says)
			}
		})
	}
}

// Roles that can't be changed: each is tried again at the next look, and nothing is said to be done.
func TestARoleThatCantBeChanged(t *testing.T) {
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		s, d, p := start(t)
		s.realms["acme"] = &place{mark: string(acme.UID), roles: []string{"old"}}
		s.instead = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == method && strings.HasPrefix(r.URL.Path, "/admin/realms/acme/") {
				http.Error(w, words, 503)
				return true
			}
			return false
		}
		_, err := d.KeepOrg(t.Context(), p, acme, []string{"new"})
		is(t, err, "NoAnswer", true, "role")
		s.set(func() { s.instead = nil })
		if _, err := d.KeepOrg(t.Context(), p, acme, []string{"new"}); err != nil || !slices.Equal(s.rolesOf("acme"), []string{"new"}) {
			t.Errorf("%s: %v, %v", method, err, s.rolesOf("acme"))
		}
	}
}

// The check also tries the admin API. So a credential that can sign in but has too few rights is found early.
func TestCheckTriesTheAdminAPI(t *testing.T) {
	s, d, p := start(t)
	for status, says := range map[int]string{401: "kc-admin-api", 403: "create-realm", 404: "leaves /admin out"} {
		s.instead = func(w http.ResponseWriter, r *http.Request) bool {
			if strings.HasPrefix(r.URL.Path, "/admin/") {
				http.Error(w, words, status)
				return true
			}
			return false
		}
		is(t, d.Check(t.Context(), p), "Refused", false, says)
	}
	s.instead = nil
	p = provider(p.URL, "127.0.0.1", "wrong")
	is(t, d.Check(t.Context(), p), "Refused", false, "credential")
}

// Neither the credential nor a token goes to a host that the Secret doesn't name. The driver uses no proxy.
//
// Rule: docs/CONTROLLER.md#where-a-secret-may-be-sent
func TestNothingGoesToAHostThatTheSecretDoesntName(t *testing.T) {
	s, d, p := start(t)
	other := provider(p.URL, "auth.example.net", secret)
	is(t, d.Check(t.Context(), other), "HostNotAllowed", false, "127.0.0.1")
	_, err := d.KeepOrg(t.Context(), other, acme, []string{"a"})
	is(t, err, "HostNotAllowed", false, "127.0.0.1")

	// Nor a token, if an address could differ from the one that gave it.
	base, _ := url.Parse(p.URL)
	_, err = session{Driver: d, provider: other, base: base, token: "token-1"}.admin(t.Context(), http.MethodGet, "", nil, nil, "realms")
	is(t, err, "HostNotAllowed", false, "127.0.0.1")
	if len(s.calls) > 0 {
		t.Errorf("called %v", s.calls)
	}
	if d.client.Transport.(*http.Transport).Proxy != nil {
		t.Error("a proxy can read it")
	}
}

// Keycloak's address can have a path, with and without a slash at the end. An address that can't be read is refused.
func TestAnAddressWithAPath(t *testing.T) {
	_, d, p := start(t)
	for _, path := range []string{"/", "/auth", "/auth/"} {
		p := p
		p.URL += path
		if err := d.Check(t.Context(), p); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	for _, address := range []string{"http://[", "http://127.0.0.1:x"} {
		is(t, d.Check(t.Context(), provider(address, "127.0.0.1", secret)), "Refused", false, "can't be read")
	}
}

// An answer that isn't Keycloak's, has no token or is too long is refused. One that breaks off is tried again.
func TestWhatIsntKeycloak(t *testing.T) {
	long := `{"access_token": "` + strings.Repeat("x", longestAnswer) + `"}`
	for text, says := range map[string]string{"<html>" + words: "isn't Keycloak", "{}": "gives no token", `{"access_token": 5}`: "isn't Keycloak", long: "too long"} {
		s, d, p := start(t)
		s.instead = func(w http.ResponseWriter, _ *http.Request) bool { fmt.Fprint(w, text); return true }
		is(t, d.Check(t.Context(), p), "Refused", false, says)
	}
	s, d, p := start(t)
	s.instead = func(w http.ResponseWriter, _ *http.Request) bool { // half of an answer
		w.Header().Set("Content-Length", "100")
		fmt.Fprint(w, "{")
		return true
	}
	is(t, d.Check(t.Context(), p), "NoAnswer", true, "broke off")

	s, d, p = start(t)
	s.instead = func(w http.ResponseWriter, r *http.Request) bool { // more than the driver reads, and no end
		_, _ = w.Write([]byte(long))
		<-r.Context().Done()
		return true
	}
	is(t, d.Check(t.Context(), p), "Refused", false, "too long")
}

// As the program makes the driver: the test adds only whom to trust. Keycloak and most proxies choose HTTP/2 if it's offered.
func TestAServerThatSpeaksHTTP2Too(t *testing.T) {
	s := &standIn{realms: map[string]*place{master: {others: true}}}
	s.instead = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.ProtoMajor != 1 {
			t.Errorf("came over %s", r.Proto)
		}
		return false
	}
	server := httptest.NewUnstartedServer(s)
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	d, trusted := New(), x509.NewCertPool()
	trusted.AddCert(server.Certificate())
	d.client.Transport.(*http.Transport).TLSClientConfig.RootCAs = trusted
	p := provider(server.URL, "127.0.0.1", secret)
	if err := d.Check(t.Context(), p); err != nil {
		t.Error(err)
	}
	if place, err := d.KeepOrg(t.Context(), p, acme, []string{"a"}); err != nil || place != "acme" {
		t.Error(place, err)
	}
}

// A certificate that nobody trusts is refused.
func TestACertificateThatNobodyTrusts(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	is(t, New().Check(t.Context(), provider(server.URL, "127.0.0.1", secret)), "Refused", false, "certificate")
}

// A Keycloak that hangs or is down doesn't hold up the controller. The call ends in time, or at once if the controller stops.
func TestKeycloakHangsOrIsDown(t *testing.T) {
	end := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-end:
		case <-r.Context().Done():
		}
	}))
	p, began := provider(server.URL, "127.0.0.1", secret), time.Now()
	is(t, New().Check(t.Context(), p), "NoAnswer", true, "to sign the controller in")
	if took := time.Since(began); took > longestCall+2*time.Second {
		t.Errorf("took %s", took)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	began = time.Now()
	is(t, New().Check(ctx, p), "NoAnswer", true, "")
	if took := time.Since(began); took > time.Second {
		t.Errorf("goes on for %s after its context ended", took)
	}
	close(end)
	server.Close()
	is(t, New().Check(t.Context(), p), "NoAnswer", true, "")
}

// Several runs at once for three Orgs: each Org ends with its own roles, and with no other's.
func TestTwoAtOnce(t *testing.T) {
	s, d, p := start(t)
	// Each has its own token, and the stand-in takes only the newest. So here it must take any.
	s.instead = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") != "" && !strings.HasPrefix(r.Header.Get("Authorization"), "Basic") {
			r.Header.Set("Authorization", fmt.Sprint("Bearer token-", s.tokens))
		}
		return false
	}
	roles := map[string][]string{"acme": {"a"}, "birch": {"b"}, "cedar": {"c"}}
	var all sync.WaitGroup
	for name := range maps.Keys(roles) {
		for range 3 {
			all.Go(func() {
				for range 10 {
					_, err := d.KeepOrg(t.Context(), p, drivers.Org{Name: name, UID: "1"}, roles[name])
					if e, ok := errors.AsType[*drivers.Error](err); err != nil && (!ok || !e.Again) {
						t.Error(err)
					}
				}
			})
		}
	}
	all.Wait()
	for name, want := range roles {
		if got := s.rolesOf(name); !slices.Equal(got, want) {
			t.Errorf("%s has %v", name, got)
		}
	}
}
