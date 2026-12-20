package keycloak

import (
	"testing"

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
