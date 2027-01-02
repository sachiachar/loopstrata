package drivers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func credential(hosts string) Credential {
	return NewCredential(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "login", Annotations: map[string]string{HostsAnnotation: hosts}},
		Data: map[string][]byte{"password": []byte("hunter2"), "empty": {}}})
}

// A credential's value is given only for a host that its Secret names, in full. A similar name, a wildcard and an address in the place
// of a name are refused. So is a key that's missing or empty.
//
// Rule: docs/CONTROLLER.md#where-a-secret-may-be-sent
// Rule: SECURITY.md#what-counts
func TestAValueGoesOnlyToAHostThatItsSecretNames(t *testing.T) {
	for _, c := range []struct {
		hosts, to string
		goes      bool
	}{
		{"auth.example.net", "https://auth.example.net/token", true},
		{"auth.example.net", "https://AUTH.example.net:8443", true},
		{" other.example.net , Auth.example.net ", "https://auth.example.net", true},
		{"", "https://auth.example.net", false},
		{",", "https:///path", false},
		{"auth.example.net", "https://evil.example.com", false},
		{"auth.example.net", "https://auth.example.net.evil.example.com", false},
		{"auth.example.net", "https://auth.example.net@evil.example.com", false},
		{"auth.example.net", "https://example.net", false},
		{"*.example.net", "https://auth.example.net", false},
		{"https://auth.example.net", "https://auth.example.net", false}, // an address isn't a host
	} {
		to, err := url.Parse(c.to)
		if err != nil {
			t.Fatal(err)
		}
		v, err := credential(c.hosts).Value("password", to)
		if c.goes != (err == nil && v == "hunter2") || !c.goes && v != "" {
			t.Errorf("%q, to %s: %q, %v", c.hosts, c.to, v, err)
		}
		if e, ok := errors.AsType[*Error](err); !c.goes && (!ok || e.Reason != "HostNotAllowed" || e.Again) {
			t.Errorf("%q, to %s: %v", c.hosts, c.to, err)
		}
	}
	if err := credential("a,b").Allows("a", "c"); err == nil || !strings.Contains(err.Error(), "the host c ") {
		t.Errorf("one host of two isn't named: %v", err)
	}
	to, _ := url.Parse("https://a")
	for _, key := range []string{"user", "empty"} {
		if v, err := credential("a").Value(key, to); err == nil || !strings.Contains(err.Error(), "CredentialMissing") {
			t.Errorf("%s: %q, %v", key, v, err)
		}
	}
}

// No way to print or log a credential, or a provider that holds one, shows its value.
//
// Rule: SECURITY.md#what-counts
func TestACredentialIsNeverPrinted(t *testing.T) {
	c := credential("auth.example.net")
	p := Provider{Name: "login", Credential: c}
	inside := struct{ p Provider }{p} // such as a driver that keeps its provider
	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "credential", c, "provider", p, "pointer", &p)
	slog.New(slog.NewTextHandler(&log, nil)).Info("x", "credential", c, "provider", p, "pointer", &p)
	j, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	all := log.String() + string(j)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		all += fmt.Sprintf(verb+verb+verb+verb+verb, c, p, &p, inside, &inside)
	}
	if (Credential{}).Has("password") {
		t.Error("an empty one has a value")
	}
	for _, shown := range []string{"hunter2", fmt.Sprint([]byte("hunter2")), fmt.Sprintf("%x", "hunter2"), "0x68"} {
		if strings.Contains(all, shown) {
			t.Errorf("shows %s: %s", shown, all)
		}
	}
}

// A record of the gateways' loop holds these types as JSON: lowerCamelCase names, and a Credential's Secret and hosts, never its value.
func TestTheGatewaysTypesHaveTheirJSONNames(t *testing.T) {
	m := Model{Name: "fast", UID: "m-1", Upstream: "fast-1", API: "openai-chat", Service: Service{
		Name: "in-house", Driver: "openai-compatible", URL: "https://llm.example.net/v1", Auth: "api-key", Credential: credential("llm.example.net"), Version: "7"}}
	r := Rules{Org: Org{Name: "acme", UID: "o-1"}, Token: Token{Issuer: "https://auth.example.net/realms/acme", Keys: "https://auth.example.net/keys",
		Audience: "loopstrata-tools", Agent: "azp", Roles: "realm_access.roles"},
		Needs: []string{"rate-limits"}, TokensPerDay: 9, Agents: []Rights{{Name: "helper", UID: "a-1", Client: "helper-client", Models: []string{"fast"}, Operations: []string{"orders.get_order"},
			Limits: Limits{UserRequestsPerMinute: 1, UserTokensPerDay: 2, TokensPerDay: 3}}},
		Roles: map[string][]string{"orders.get_order": {"customer"}},
		Tools: []Tool{{Name: "orders", UID: "t-1", Backend: "openapi", URL: "https://orders.example.net", ActsAs: "user", Credential: true, Operations: map[string]string{"get_order": "get_order"},
			API: &API{Hash: "d-1", Server: "https://api.example.net/v1", Calls: map[string]Call{"get_order": {Method: "GET", Path: "/orders"}}}}}}
	b, err := json.Marshal(Accepted{Part: "models", Orgs: []Rules{r}, Models: []Model{m}, Documents: map[string][]byte{"d-1": []byte("the document")}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"part":"models","orgs":[{"org":{"name":"acme","uid":"o-1"},` +
		`"token":{"issuer":"https://auth.example.net/realms/acme","keys":"https://auth.example.net/keys","audience":"loopstrata-tools","agent":"azp","roles":"realm_access.roles"},` +
		`"needs":["rate-limits"],"tokensPerDay":9,"agents":[{"name":"helper","uid":"a-1","client":"helper-client","models":["fast"],"operations":["orders.get_order"],` +
		`"limits":{"userRequestsPerMinute":1,"userTokensPerDay":2,"tokensPerDay":3}}],` +
		`"roles":{"orders.get_order":["customer"]},` +
		`"tools":[{"name":"orders","uid":"t-1","backend":"openapi","url":"https://orders.example.net","actsAs":"user","credential":true,"operations":{"get_order":"get_order"},` +
		`"api":{"hash":"d-1","server":"https://api.example.net/v1","calls":{"get_order":{"method":"GET","path":"/orders"}}}}]}],` +
		`"models":[{"name":"fast","uid":"m-1","upstream":"fast-1","api":"openai-chat","service":{"name":"in-house","driver":"openai-compatible","url":"https://llm.example.net/v1",` +
		`"auth":"api-key","credential":{"secret":"login","hosts":["llm.example.net"]},"version":"7"}}]}`
	if string(b) != want {
		t.Errorf("the JSON is\n%s\nand not\n%s", b, want)
	}
	if strings.Contains(string(b), "hunter2") {
		t.Error("it holds the Secret's value")
	}
}

type plain struct{ Driver }
type login struct{ Identity }

// The program says that it has a driver for a part only if that driver can do the part. A driver's name alone isn't enough.
func TestASetHasADriverForAPart(t *testing.T) {
	s := Set{"plain": plain{}, "login": login{}}
	for _, c := range []struct {
		name, part string
		has        bool
	}{
		{"login", "identity", true}, {"plain", "identity", false}, {"plain", "sandboxes", false}, {"login", "sandboxes", false},
		{"plain", "models", true}, // no interface yet
		{"other", "models", false}, {"other", "identity", false},
	} {
		if s.Has(c.name, c.part) != c.has {
			t.Errorf("%s for %s isn't %v", c.name, c.part, c.has)
		}
	}
	if (Set{}).Has("keycloak", "identity") {
		t.Error("a program without drivers has one")
	}
}

// A marked name is the Org's name with the first part of its uid. So an Org that's made again gets another name.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAMarkedNameHasPartOfTheUID(t *testing.T) {
	if got := (Org{"acme", "3f9c21ab-0000-4000-8000-000000000000"}).Marked(); got != "acme-3f9c21ab" {
		t.Error(got)
	}
}

// A secret that a driver gives back is shown as `(a secret)`, in JSON and however it's printed. The code can still read it.
//
// Rule: SECURITY.md#what-counts
func TestASecretTextShowsNothing(t *testing.T) {
	c := AgentClient{ID: "agent-acme--helper-11111111", Secret: "not-this"}
	text, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, shown := range []string{string(text), fmt.Sprint(c), fmt.Sprintf("%+v %#v %q %s", c, c, c.Secret, &c.Secret), fmt.Sprint([]any{c.Secret, &c})} {
		if strings.Contains(shown, "not-this") || !strings.Contains(shown, "(a secret)") {
			t.Error(shown)
		}
	}
	if string(c.Secret) != "not-this" {
		t.Error("the secret itself is gone")
	}
}
