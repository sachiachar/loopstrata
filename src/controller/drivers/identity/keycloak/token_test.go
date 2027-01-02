package keycloak

import (
	"slices"
	"testing"

	"cel.dev/cel-go/cel"

	"loopstrata.org/controller/drivers"
)

// Token calls nobody, so these tests need no stand-in.

// The gateways check an Org's tokens with the issuer and the keys of the Org's own realm. This holds for any form of Keycloak's address.
//
// Rule: docs/DRIVERS.md#an-issuer-for-each-org
func TestATokenOfTheOrgsRealm(t *testing.T) {
	for address, issuer := range map[string]string{
		"https://login.example.net":       "https://login.example.net/realms/acme",
		"https://login.example.net/":      "https://login.example.net/realms/acme",
		"https://login.example.net/auth/": "https://login.example.net/auth/realms/acme",
		"http://keycloak.login.svc:8080":  "http://keycloak.login.svc:8080/realms/acme",
	} {
		for _, audience := range []string{"agw-models", "shop-tools"} {
			got, err := New().Token(provider(address, "login.example.net", secret), acme, "acme", audience)
			if err != nil {
				t.Fatalf("%s, %s: %v", address, audience, err)
			}
			want := drivers.Token{Issuer: issuer, Keys: issuer + "/protocol/openid-connect/certs", Audience: audience,
				Agent: "azp", Roles: "realm_access.roles"}
			if got != want {
				t.Errorf("%s, %s: %+v, and not %+v", address, audience, got, want)
			}
		}
	}
}

// The driver gives no issuer for a realm that isn't the Org's, whatever the status says.
//
// Rule: docs/DRIVERS.md#an-issuer-for-each-org
// Rule: SECURITY.md#what-counts
func TestNoTokenForARealmThatIsntTheOrgs(t *testing.T) {
	p := provider("https://login.example.net", "login.example.net", secret)
	for _, place := range []string{"", "globex", "master", "../acme", "acme/..", "acme?x=1", "ac me"} {
		got, err := New().Token(p, acme, place, "agw-models")
		is(t, err, "Refused", false, "acme has no realm of its own")
		if got != (drivers.Token{}) {
			t.Errorf("%q gives %+v", place, got)
		}
	}
	// No Org can have the realm of Keycloak's own admins, also if status says so.
	_, err := New().Token(p, drivers.Org{Name: master, UID: "uid"}, master, "agw-models")
	is(t, err, "Refused", false, "no realm of its own")
}

// Without an audience, the driver gives no rule to check a token. Such a rule would accept a token that's for another gateway.
func TestNoTokenWithoutAnAudience(t *testing.T) {
	got, err := New().Token(provider("https://login.example.net", "", secret), acme, "acme", "")
	is(t, err, "Refused", false, "without an audience")
	if got != (drivers.Token{}) {
		t.Errorf("it gives %+v", got)
	}
}

// An address with a user, a query or anything else that an issuer can't have is refused.
func TestNoIssuerFromAnAddressThatCantBeOne(t *testing.T) {
	for _, address := range []string{
		"", "login.example.net", "ftp://login.example.net", "https://", "https://user:words@login.example.net",
		"https://login.example.net?realm=globex", "https://login.example.net/#x", "https://login.example.net/?", "https://%zz",
	} {
		got, err := New().Token(provider(address, "login.example.net", secret), acme, "acme", "agw-tools")
		is(t, err, "Refused", false, "can't be used as the start of an issuer")
		if got != (drivers.Token{}) {
			t.Errorf("%q gives %+v", address, got)
		}
	}
}

// --- how agent-proxy checks a user's token ---

// evaluate runs an expression of the record, as agent-proxy must.
func evaluate(t *testing.T, expression string, claims map[string]any) (any, error) {
	t.Helper()
	env, err := cel.NewEnv(cel.Variable("claims", cel.MapType(cel.StringType, cel.DynType)))
	if err != nil {
		t.Fatal(err)
	}
	ast, issues := env.Compile(expression)
	if issues.Err() != nil {
		t.Fatal(issues.Err())
	}
	program, err := env.Program(ast)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := program.Eval(map[string]any{"claims": claims})
	if err != nil {
		return nil, err
	}
	return out.Value(), nil
}

// `agent-proxy` gets expressions that find the Org, the user and the roles in a token. They also tell a person from an agent. A claim
// that's missing never counts as a yes.
//
// Rule: docs/CONTROLLER.md#how-a-users-token-is-checked
func TestHowToCheckATokenOfTheOrgsUsers(t *testing.T) {
	how, err := New().SignIn(drivers.Provider{URL: "https://login.example.net/auth/"}, acme, "acme")
	if err != nil {
		t.Fatal(err)
	}
	const issuer = "https://login.example.net/auth/realms/acme"
	if how.Issuer != issuer || how.Keys != issuer+"/protocol/openid-connect/certs" || !slices.Equal(how.Algorithms, []string{"RS256"}) || how.Org.Is != issuer {
		t.Errorf("%+v", how)
	}
	ada := map[string]any{"iss": issuer, "sub": "1b2c", "preferred_username": "ada", "realm_access": map[string]any{"roles": []any{"customer"}}}
	for expression, want := range map[string]any{how.Org.From: issuer, how.User: "1b2c", how.Person: true} {
		if got, err := evaluate(t, expression, ada); err != nil || got != want {
			t.Errorf("%s gives %v, %v, and not %v", expression, got, err, want)
		}
	}
	if got, err := evaluate(t, how.Roles+" == ['customer']", ada); err != nil || got != true {
		t.Errorf("%s: %v, %v", how.Roles, got, err)
	}
	if got, err := evaluate(t, how.Person, map[string]any{"preferred_username": "service-account-agent-helper"}); err != nil || got != false {
		t.Errorf("an agent's own token is a person's: %v, %v", got, err)
	}
	// What's missing never counts as a yes.
	for _, expression := range []string{how.Org.From, how.User, how.Roles, how.Person} {
		if got, err := evaluate(t, expression, map[string]any{}); err == nil {
			t.Errorf("%s gives %v for a token without the claim", expression, got)
		}
	}
}

// The driver gives no way to check a user's token for a realm that isn't the Org's.
//
// Rule: docs/CONTROLLER.md#how-a-users-token-is-checked
// Rule: SECURITY.md#what-counts
func TestNoSignInForARealmThatIsntTheOrgs(t *testing.T) {
	for _, place := range []string{"", "globex", "master", "../acme"} {
		got, err := New().SignIn(drivers.Provider{URL: "https://login.example.net"}, acme, place)
		is(t, err, "Refused", false, "acme has no realm of its own")
		if got.Issuer != "" {
			t.Errorf("%q gives %+v", place, got)
		}
	}
	_, err := New().SignIn(drivers.Provider{URL: "https://user:words@login.example.net"}, acme, "acme")
	is(t, err, "Refused", false, "can't be used as the start of an issuer")
}
