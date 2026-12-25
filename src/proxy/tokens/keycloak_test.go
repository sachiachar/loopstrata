package tokens

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/identity/keycloak"
	"loopstrata.org/proxy/view"
)

// This runs with a real Keycloak, which tests/keycloak/run.sh starts. The record is the one that Keycloak's driver gives. Nothing here prints
// a password or a token.
func TestTokensOfARealKeycloak(t *testing.T) {
	address := os.Getenv("KEYCLOAK_URL")
	if address == "" {
		t.Skip("KEYCLOAK_URL isn't set: tests/keycloak/run.sh sets it")
	}
	authority, err := os.ReadFile(os.Getenv("KEYCLOAK_CERTIFICATE"))
	if err != nil {
		t.Fatal(err)
	}
	password := os.Getenv("KEYCLOAK_ADMIN_PASSWORD")
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(authority)
	http1 := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	do := func(r *http.Request, want int, into any) {
		t.Helper()
		a, err := http1.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Body.Close()
		if a.StatusCode != want {
			t.Fatalf("%s %s: %s", r.Method, r.URL.Path, a.Status)
		}
		if into != nil {
			if err := json.NewDecoder(a.Body).Decode(into); err != nil {
				t.Fatal(err)
			}
		}
	}
	type got struct {
		Access string `json:"access_token"`
		ID     string `json:"id_token"`
	}
	token := func(realm string, form url.Values) (out got) {
		t.Helper()
		r, _ := http.NewRequest(http.MethodPost, address+"/realms/"+realm+"/protocol/openid-connect/token", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		do(r, http.StatusOK, &out)
		return out
	}
	root := token("master", url.Values{"grant_type": {"password"}, "client_id": {"admin-cli"}, "username": {"root"}, "password": {password}}).Access
	admin := func(method, path string, body any, want int, into any) {
		t.Helper()
		b, _ := json.Marshal(body)
		r, _ := http.NewRequest(method, address+"/admin/realms"+path, bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer "+root)
		r.Header.Set("Content-Type", "application/json")
		do(r, want, into)
	}

	// Two Orgs' realms. In each, a front end's client gets tokens for the agent `helper`, and another client doesn't.
	forHelper := map[string]any{"name": "for-helper", "protocol": "openid-connect", "protocolMapper": "oidc-audience-mapper",
		"config": map[string]string{"included.client.audience": "helper", "access.token.claim": "true", "id.token.claim": "false"}}
	client := func(name string, mappers ...any) map[string]any {
		return map[string]any{"clientId": name, "secret": password, "publicClient": false, "directAccessGrantsEnabled": true, "serviceAccountsEnabled": true, "protocolMappers": mappers}
	}
	user := func(name string, roles ...string) map[string]any {
		return map[string]any{"username": name, "enabled": true, "firstName": "A", "lastName": "B", "email": name + "@example.net", "realmRoles": roles,
			"credentials": []any{map[string]any{"type": "password", "value": password}}}
	}
	for _, realm := range []string{"proxy-a", "proxy-b"} {
		admin(http.MethodPost, "", map[string]any{"realm": realm, "enabled": true, "roles": map[string]any{"realm": []any{map[string]any{"name": "support"}}},
			"clients": []any{client("helper"), client("front", forHelper), client("elsewhere")}, "users": []any{user("ada", "support"), user("service-account-ben")}}, http.StatusCreated, nil)
		t.Cleanup(func() { admin(http.MethodDelete, "/"+realm, nil, http.StatusNoContent, nil) })
	}

	record := func(realm string) *view.SignIn {
		how, err := keycloak.New().SignIn(drivers.Provider{URL: address}, drivers.Org{Name: realm, UID: "u"}, realm)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(how)
		s := &view.SignIn{}
		if err := json.Unmarshal(b, s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := record("proxy-a"), record("proxy-b")
	c, err := New(Settings{Authorities: authority}, silent)
	if err != nil {
		t.Fatal(err)
	}
	c.look = 100 * time.Millisecond
	ended, stop := make(chan struct{}), t.Context()
	go func() { c.Run(stop, always(a, b)); close(ended) }()
	t.Cleanup(func() { <-ended })

	as := func(name, client string) url.Values {
		return url.Values{"grant_type": {"password"}, "scope": {"openid"}, "client_id": {client}, "client_secret": {password}, "username": {name}, "password": {password}}
	}
	ada := token("proxy-a", as("ada", "front"))
	eventually(t, "the user isn't let in", func() bool { _, err := c.Check(ask(ada.Access), a, "helper"); return err == nil })
	u, err := c.Check(ask(ada.Access), a, "helper")
	if err != nil || u.ID == "" || !slices.Contains(u.Roles, "support") {
		t.Fatalf("the user is refused, or has no role: %v", err)
	}
	t.Logf("a user's token for one agent has %d bytes, and the roles %v", len(ada.Access), u.Roles)
	itself := url.Values{"grant_type": {"client_credentials"}, "client_id": {"front"}, "client_secret": {password}}
	for what, r := range map[string]struct {
		token string
		how   *view.SignIn
		why   string
	}{
		"a user of another Org":          {token("proxy-b", as("ada", "front")).Access, a, "key"},
		"this user at another Org":       {ada.Access, b, "key"},
		"a token that's for no agent":    {token("proxy-a", as("ada", "elsewhere")).Access, a, "audience"},
		"the front end's own ID token":   {ada.ID, a, "audience"},
		"a client that asked for itself": {token("proxy-a", itself).Access, a, "person"},
		"a user with a client's name":    {token("proxy-a", as("service-account-ben", "front")).Access, a, "person"},
	} {
		if _, err := c.Check(ask(r.token), r.how, "helper"); why(t, err) != r.why {
			t.Errorf("%s: refused by %q, and not by %q", what, why(t, err), r.why)
		}
	}

	// Keycloak gets a new key, and signs with it. The old one stays valid.
	var realm struct{ ID string }
	admin(http.MethodGet, "/proxy-a", nil, http.StatusOK, &realm)
	admin(http.MethodPost, "/proxy-a/components", map[string]any{"name": "newer", "providerId": "rsa-generated", "providerType": "org.keycloak.keys.KeyProvider", "parentId": realm.ID,
		"config": map[string][]string{"priority": {"200"}, "enabled": {"true"}, "active": {"true"}, "algorithm": {"RS256"}, "keySize": {"2048"}}}, http.StatusCreated, nil)
	newer := token("proxy-a", as("ada", "front")).Access
	if _, err := c.Check(ask(newer), a, "helper"); why(t, err) != "key" {
		t.Errorf("a key that nobody has read: %q", why(t, err))
	}
	start := time.Now()
	for {
		if _, err := c.Check(ask(newer), a, "helper"); err == nil {
			break
		} else if time.Since(start) > 15*time.Second {
			t.Fatal(fmt.Sprintf("after 15 seconds, the new key is refused by %q", why(t, err)))
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Logf("the new key counts after %s", time.Since(start).Round(100*time.Millisecond))
	if _, err := c.Check(ask(ada.Access), a, "helper"); err != nil {
		t.Errorf("the old key is refused by %q", why(t, err))
	}
}
