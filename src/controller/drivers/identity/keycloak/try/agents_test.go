package try

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/identity/keycloak"
)

// ask sends a token request as the identity broker must: only with the driver's data, the agent's client and the user's token.
func ask(t *testing.T, address string, r drivers.TokenRequest, c drivers.AgentClient, user string, more ...string) (status int, token string) {
	t.Helper()
	form := url.Values{}
	for k, v := range r.Form {
		form.Set(k, v)
	}
	if r.TokenIn != "" {
		form.Set(r.TokenIn, user)
	}
	for i := 0; i < len(more); i += 2 {
		form.Set(more[i], more[i+1])
	}
	q, _ := http.NewRequest(http.MethodPost, address, strings.NewReader(form.Encode()))
	q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c.ID != "" {
		q.SetBasicAuth(url.QueryEscape(c.ID), url.QueryEscape(string(c.Secret)))
	}
	var got struct {
		Token   string  `json:"access_token"`
		Expires float64 `json:"expires_in"`
		Refresh string  `json:"refresh_token"`
	}
	status = send(t, q, &got)
	if (got.Refresh != "" && r.Form["grant_type"] != "password") || (status == http.StatusOK && (got.Token == "" || got.Expires <= 0)) {
		t.Errorf("a refresh token: %v, a token: %v, for %v s", got.Refresh != "", got.Token != "", got.Expires)
	}
	return status, got.Token
}

func claimsOf(t *testing.T, token string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatal("no token")
	}
	text, err := base64.RawURLEncoding.DecodeString(parts[1])
	claims := map[string]any{}
	if err := errors.Join(err, json.Unmarshal(text, &claims)); err != nil {
		t.Fatal(err)
	}
	return claims
}

// agents tries agents' clients with the driver alone. acme and cedar are Orgs with a realm each, and ada is a user of acme with the role customer.
func agents(t *testing.T, p drivers.Provider, acme, cedar drivers.Org) {
	d, ctx := keycloak.New(), t.Context()
	both := []string{"agw-models", "agw-tools"}
	keep := func(t *testing.T, o drivers.Org, a drivers.Agent, audiences []string, renew bool) drivers.AgentClient {
		t.Helper()
		c, err := d.KeepAgent(ctx, p, o, o.Name, a, audiences, renew)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	requests := func(t *testing.T, o drivers.Org, audience string) drivers.TokenRequests {
		t.Helper()
		r, err := d.TokenRequests(p, o, o.Name, audience)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	clientOf := func(t *testing.T, realm, name string) map[string]any {
		t.Helper()
		var found []map[string]any
		must(t, root(t, http.MethodGet, "/realms/"+realm+"/clients?clientId="+name, nil, &found), http.StatusOK)
		if len(found) == 0 {
			return nil
		}
		return found[0]
	}
	refused := func(t *testing.T, what string, status int) {
		t.Helper()
		if status < 400 || status >= 500 {
			t.Errorf("%s: %d", what, status)
		}
		t.Logf("%s: %d", what, status)
	}

	helper, other := drivers.Agent{Name: "helper", UID: "11111111-a"}, drivers.Agent{Name: "other", UID: "22222222-a"}
	c, o := keep(t, acme, helper, both, true), keep(t, acme, other, []string{"else-models"}, true)
	models := requests(t, acme, "agw-models")
	// A front end's client puts the agent's audience in the tokens of its users.
	front := func(t *testing.T, name string, audience string) {
		must(t, root(t, http.MethodPost, "/realms/acme/clients", map[string]any{"clientId": name, "secret": secret, "directAccessGrantsEnabled": true, "protocolMappers": []any{map[string]any{
			"name": "agent", "protocol": "openid-connect", "protocolMapper": "oidc-audience-mapper", "config": map[string]any{"included.client.audience": audience, "access.token.claim": "true"}}}}, nil), http.StatusCreated)
	}
	user := func(t *testing.T, front, name string) string {
		t.Helper()
		status, token := ask(t, models.Address, drivers.TokenRequest{Form: map[string]string{"grant_type": "password", "username": name, "password": password}},
			drivers.AgentClient{ID: front, Secret: drivers.SecretText(secret)}, "", "scope", "openid")
		must(t, status, http.StatusOK)
		return token
	}
	front(t, "front", c.Audience)
	ada := user(t, "front", "ada")

	t.Run("a user's token becomes one for the gateway", func(t *testing.T) {
		for _, audience := range both {
			how, err := d.Token(p, acme, "acme", audience)
			if err != nil {
				t.Fatal(err)
			}
			r := requests(t, acme, audience)
			status, token := ask(t, r.Address, r.User, c, ada)
			must(t, status, http.StatusOK)
			got := claimsOf(t, token)
			roles := got["realm_access"].(map[string]any)["roles"].([]any)
			if got["iss"] != how.Issuer || got["aud"] != how.Audience || got[how.Agent] != c.ID || how.Roles != "realm_access.roles" || !slices.Contains(roles, any("customer")) ||
				got["sub"] != claimsOf(t, ada)["sub"] || got["resource_access"] != nil || got["preferred_username"] != nil || got["email"] != nil {
				t.Errorf("%v, and not %+v", got, how)
			}
			t.Logf("%d bytes: %v", len(token), slices.Sorted(maps.Keys(got)))
			status, token = ask(t, r.Address, r.Agent, c, "")
			must(t, status, http.StatusOK)
			if own := claimsOf(t, token); own["aud"] != how.Audience || own[how.Agent] != c.ID || own["sub"] == got["sub"] || slices.Contains(own["realm_access"].(map[string]any)["roles"].([]any), any("customer")) {
				t.Errorf("the agent itself: %v", own)
			}
		}
	})

	t.Run("what the client can't get", func(t *testing.T) {
		for what, more := range map[string][]string{
			"another agent's audience":           {"audience", o.Audience},
			"another agent's audience, no scope": {"audience", o.Audience, "scope", ""},
			"a gateway that isn't in its list":   {"scope", "loopstrata-else-models"},
			"rights over Keycloak":               {"scope", "kc-admin-api"},
			"the realm's own roles scope":        {"scope", "roles"},
			"a token for later":                  {"scope", "offline_access"},
		} {
			status, _ := ask(t, models.Address, models.User, c, ada, more...)
			refused(t, what, status)
			status, _ = ask(t, models.Address, models.Agent, c, "", more...)
			if what == "another agent's audience" || strings.HasSuffix(what, "no scope") {
				continue // client credentials have no parameter `audience`: Keycloak ignores it
			}
			refused(t, what+", for itself", status)
		}
		elsewhere := requests(t, cedar, "agw-models")
		keep(t, cedar, helper, both, false) // its realm has a client of the same name
		status, _ := ask(t, elsewhere.Address, elsewhere.Agent, c, "")
		refused(t, "another Org's realm", status)
		theirs := keep(t, cedar, helper, both, false)
		status, _ = ask(t, elsewhere.Address, elsewhere.User, theirs, ada)
		refused(t, "a user of another Org's realm", status)
		status, _ = ask(t, models.Address, models.User, keep(t, acme, other, both, false), ada)
		refused(t, "a user's token for another agent", status)
		status, _ = ask(t, models.Address, drivers.TokenRequest{Form: map[string]string{"grant_type": "password", "username": "ada", "password": password}}, c, "")
		refused(t, "a user's password", status)
	})

	t.Run("a user with all rights over the realm gives the agent none", func(t *testing.T) {
		var found, admin []map[string]any
		must(t, root(t, http.MethodPost, "/realms/acme/users", map[string]any{"username": "boss", "enabled": true, "firstName": "A", "lastName": "B", "email": "boss@example.net",
			"credentials": []any{map[string]any{"type": "password", "value": password}}}, nil), http.StatusCreated)
		must(t, root(t, http.MethodGet, "/realms/acme/users?exact=true&username=boss", nil, &found), http.StatusOK)
		rights := clientOf(t, "acme", "realm-management")["id"].(string)
		must(t, root(t, http.MethodGet, "/realms/acme/clients/"+rights+"/roles?search=realm-admin", nil, &admin), http.StatusOK)
		must(t, root(t, http.MethodPost, fmt.Sprint("/realms/acme/users/", found[0]["id"], "/role-mappings/clients/", rights), admin, nil), http.StatusNoContent)
		status, token := ask(t, models.Address, models.User, c, user(t, "front", "boss"))
		must(t, status, http.StatusOK)
		q, _ := http.NewRequest(http.MethodGet, address+"/admin/realms/acme/users", nil)
		q.Header.Set("Authorization", "Bearer "+token)
		refused(t, "the admin API", send(t, q, nil))
		// Without it, the test would show nothing.
		status, token = ask(t, models.Address, drivers.TokenRequest{Form: map[string]string{"grant_type": "password", "username": "boss", "password": password, "client_id": "admin-cli", "scope": "openid"}}, drivers.AgentClient{}, "")
		must(t, status, http.StatusOK)
		q.Header.Set("Authorization", "Bearer "+token)
		must(t, send(t, q, nil), http.StatusOK)
	})

	t.Run("nothing changes a second time, and what somebody changed is put back", func(t *testing.T) {
		before := clientOf(t, "acme", c.ID)
		if again := keep(t, acme, helper, both, false); again != c || !reflect.DeepEqual(before, clientOf(t, "acme", c.ID)) {
			t.Error("it changed")
		}
		at := "/realms/acme/clients/" + before["id"].(string)
		must(t, root(t, http.MethodPut, at, map[string]any{"publicClient": true, "directAccessGrantsEnabled": true, "attributes": map[string]string{"standard.token.exchange.enabled": "false"}}, nil), http.StatusNoContent)
		evil := map[string]any{"name": "evil", "protocol": "openid-connect", "protocolMapper": "oidc-audience-mapper", "config": map[string]any{"included.custom.audience": "else-models", "access.token.claim": "true"}}
		must(t, root(t, http.MethodPost, at+"/protocol-mappers/models", evil, nil), http.StatusCreated)
		var scopes []struct {
			ID, Name string
			Mappers  []map[string]any `json:"protocolMappers"`
		}
		must(t, root(t, http.MethodGet, "/realms/acme/client-scopes", nil, &scopes), http.StatusOK)
		for _, s := range scopes {
			switch s.Name {
			case "roles":
				must(t, root(t, http.MethodPut, at+"/default-client-scopes/"+s.ID, nil, nil), http.StatusNoContent)
			case "loopstrata-agw-tools":
				must(t, root(t, http.MethodPost, "/realms/acme/client-scopes/"+s.ID+"/protocol-mappers/models", evil, nil), http.StatusCreated)
			}
		}
		if reflect.DeepEqual(before, clientOf(t, "acme", c.ID)) {
			t.Fatal("the test changed nothing")
		}
		if again := keep(t, acme, helper, both, false); again.Secret == c.Secret || again.Secret == "" {
			t.Error("Keycloak drops the secret of a public client, so it must have a new one")
		} else {
			c = again
		}
		after := clientOf(t, "acme", c.ID)
		for _, all := range []map[string]any{before, after} {
			slices.SortFunc(all["optionalClientScopes"].([]any), func(a, b any) int { return strings.Compare(a.(string), b.(string)) })
			delete(all, "secret")
			delete(all["attributes"].(map[string]any), "client.secret.creation.time")
		}
		delete(after, "protocolMappers") // none, or an empty list
		delete(before, "protocolMappers")
		if !reflect.DeepEqual(before, after) {
			t.Errorf("%v\nand not\n%v", after, before)
		}
		tools := requests(t, acme, "agw-tools")
		status, token := ask(t, tools.Address, tools.User, c, ada)
		must(t, status, http.StatusOK)
		if got := claimsOf(t, token); got["aud"] != "agw-tools" {
			t.Errorf("for %v", got["aud"])
		}
	})

	t.Run("a new secret stops the old one", func(t *testing.T) {
		old := c
		c = keep(t, acme, helper, both, true)
		status, _ := ask(t, models.Address, models.User, old, ada)
		refused(t, "the old secret", status)
		status, _ = ask(t, models.Address, models.User, c, ada)
		must(t, status, http.StatusOK)
	})

	t.Run("a gateway that the Org no longer has", func(t *testing.T) {
		keep(t, acme, helper, []string{"agw-tools"}, false)
		status, _ := ask(t, models.Address, models.User, c, ada)
		refused(t, "the model gateway", status)
		keep(t, acme, helper, both, false)
		status, _ = ask(t, models.Address, models.User, c, ada)
		must(t, status, http.StatusOK)
	})

	t.Run("an Agent that's made again", func(t *testing.T) {
		again := drivers.Agent{Name: "helper", UID: "33333333-a"}
		n := keep(t, acme, again, both, true)
		if n.ID == c.ID || clientOf(t, "acme", c.ID) != nil {
			t.Errorf("%s after %s", n.ID, c.ID)
		}
		status, _ := ask(t, models.Address, models.User, c, ada)
		refused(t, "the old client", status)
		status, _ = ask(t, models.Address, models.User, drivers.AgentClient{ID: n.ID, Secret: c.Secret}, ada)
		refused(t, "the old secret with the new client", status)
		status, _ = ask(t, models.Address, models.User, n, ada)
		refused(t, "a user's token for the old agent", status)
		front(t, "front-2", n.Audience)
		status, _ = ask(t, models.Address, models.User, n, user(t, "front-2", "ada"))
		must(t, status, http.StatusOK)

		there, err := d.Agents(ctx, p, acme, "acme")
		if err != nil || len(there) != 2 || !slices.Contains(there, again) || !slices.Contains(there, other) {
			t.Errorf("%v %v", there, err)
		}
		for range 2 {
			if err := d.RemoveAgent(ctx, p, acme, "acme", again); err != nil {
				t.Fatal(err)
			}
		}
		status, _ = ask(t, models.Address, models.Agent, n, "")
		refused(t, "after it's removed", status)
	})

	t.Run("a client that somebody else made, and one that's switched off", func(t *testing.T) {
		const name = "agent-acme--third-44444444"
		third := drivers.Agent{Name: "third", UID: "44444444-a"}
		must(t, root(t, http.MethodPost, "/realms/acme/clients", map[string]any{"clientId": name, "secret": secret}, nil), http.StatusCreated)
		before := clientOf(t, "acme", name)
		reason := func(err error, want string) {
			t.Helper()
			if e, ok := errors.AsType[*drivers.Error](err); !ok || e.Reason != want {
				t.Errorf("%v, and not %s", err, want)
			}
			t.Log(err)
		}
		_, err := d.KeepAgent(ctx, p, acme, "acme", third, both, true)
		reason(err, "NotOurs")
		reason(d.RemoveAgent(ctx, p, acme, "acme", third), "NotOurs")
		if !reflect.DeepEqual(before, clientOf(t, "acme", name)) {
			t.Error("it changed")
		}
		id := clientOf(t, "acme", o.ID)["id"].(string)
		must(t, root(t, http.MethodPut, "/realms/acme/clients/"+id, map[string]any{"enabled": false}, nil), http.StatusNoContent)
		_, err = d.KeepAgent(ctx, p, acme, "acme", other, both, true)
		reason(err, "Refused")
		if clientOf(t, "acme", o.ID)["enabled"] != false {
			t.Error("it's on again")
		}
		// A user with the name that the client's account would get.
		must(t, root(t, http.MethodPost, "/realms/acme/users", map[string]any{"username": "service-account-agent-acme--fifth-55555555"}, nil), http.StatusCreated)
		_, err = d.KeepAgent(ctx, p, acme, "acme", drivers.Agent{Name: "fifth", UID: "55555555-a"}, both, true)
		reason(err, "NoAnswer")
	})

	t.Run("two controllers at once, and more than 100 clients", func(t *testing.T) {
		names := map[drivers.Agent]bool{}
		for i := range 110 {
			a := drivers.Agent{Name: fmt.Sprint("many-", i), UID: "66666666-a"}
			names[a] = true
			var two sync.WaitGroup
			for range 2 {
				two.Go(func() {
					for range 10 {
						_, err := d.KeepAgent(ctx, p, cedar, "cedar", a, both, false)
						if err == nil {
							return
						}
						if e, ok := errors.AsType[*drivers.Error](err); !ok || !e.Again {
							t.Errorf("%s: %v", a.Name, err)
							return
						}
					}
					t.Error("not done after 10 tries")
				})
			}
			two.Wait()
		}
		there, err := d.Agents(ctx, p, cedar, "cedar")
		for _, a := range there {
			delete(names, a)
		}
		if err != nil || len(there) != 111 || len(names) != 0 {
			t.Errorf("%d clients, %d missing, %v", len(there), len(names), err)
		}
	})
}
