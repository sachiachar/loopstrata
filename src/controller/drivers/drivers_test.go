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

type plain struct{ Driver }
type login struct{ Identity }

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
	if (Set{}).Has("casdoor", "identity") {
		t.Error("a program without drivers has one")
	}
}

func TestAMarkedNameHasPartOfTheUID(t *testing.T) {
	if got := (Org{"acme", "3f9c21ab-0000-4000-8000-000000000000"}).Marked(); got != "acme-3f9c21ab" {
		t.Error(got)
	}
}
