package keycloak

import (
	"slices"
	"testing"

	"cel.dev/cel-go/cel"

	"loopstrata.org/controller/drivers"
)

// Token calls nobody, so these tests need no stand-in.

func TestATokenOfTheOrgsRealm(t *testing.T) {
	for address, issuer := range map[string]string{
		"https://login.example.net":       "https://login.example.net/realms/acme",
		"https://login.example.net/":      "https://login.example.net/realms/acme",
		"https://login.example.net/auth/": "https://login.example.net/auth/realms/acme",
		"http://keycloak.login.svc:8080":  "http://keycloak.login.svc:8080/realms/acme",
	} {
		for _, part := range []string{"models", "tools"} {
			got, err := New().Token(provider(address, "login.example.net", secret), acme, "acme", part)
			if err != nil {
				t.Fatalf("%s, %s: %v", address, part, err)
			}
			want := drivers.Token{Issuer: issuer, Keys: issuer + "/protocol/openid-connect/certs", Audience: "loopstrata-" + part,
				Agent: "azp", Roles: "realm_access.roles"}
			if got != want {
				t.Errorf("%s, %s: %+v, and not %+v", address, part, got, want)
			}
		}
	}
}

func TestEachPartHasItsOwnAudience(t *testing.T) {
	models, _ := New().Token(provider("https://login.example.net", "", secret), acme, "acme", "models")
	tools, _ := New().Token(provider("https://login.example.net", "", secret), acme, "acme", "tools")
	if models.Audience == "" || models.Audience == tools.Audience {
		t.Errorf("a token for the model gateway would be good for the tool gateway: %q and %q", models.Audience, tools.Audience)
	}
}

func TestNoTokenForARealmThatIsntTheOrgs(t *testing.T) {
	p := provider("https://login.example.net", "login.example.net", secret)
	for _, place := range []string{"", "globex", "master", "../acme", "acme/..", "acme?x=1", "ac me"} {
		got, err := New().Token(p, acme, place, "models")
		is(t, err, "Refused", false, "acme has no realm of its own")
		if got != (drivers.Token{}) {
			t.Errorf("%q gives %+v", place, got)
		}
	}
	// No Org can have the realm of Keycloak's own admins, also if status says so.
	_, err := New().Token(p, drivers.Org{Name: master, UID: "uid"}, master, "models")
	is(t, err, "Refused", false, "no realm of its own")
}

func TestNoTokenForAnotherPart(t *testing.T) {
	for _, part := range []string{"", "identity", "code", "Models"} {
		_, err := New().Token(provider("https://login.example.net", "", secret), acme, "acme", part)
		is(t, err, "NotSupported", false, "models and tools only")
	}
}

func TestNoIssuerFromAnAddressThatCantBeOne(t *testing.T) {
	for _, address := range []string{
		"", "login.example.net", "ftp://login.example.net", "https://", "https://user:words@login.example.net",
		"https://login.example.net?realm=globex", "https://login.example.net/#x", "https://login.example.net/?", "https://%zz",
	} {
		got, err := New().Token(provider(address, "login.example.net", secret), acme, "acme", "tools")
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
