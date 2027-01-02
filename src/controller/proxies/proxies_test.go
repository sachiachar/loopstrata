package proxies

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newAuthority(t *testing.T) authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	is := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, is, is, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return authority{cert, key}
}

func (a authority) gives(t *testing.T, until time.Time, ids ...string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	is := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: time.Now().Add(-time.Hour), NotAfter: until}
	for _, id := range ids {
		u, err := url.Parse(id)
		if err != nil {
			t.Fatal(err)
		}
		is.URIs = append(is.URIs, u)
	}
	der, err := x509.CreateCertificate(rand.Reader, is, a.cert, key.Public(), a.key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func pod(name, account, ip string, phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: Namespace}, Spec: corev1.PodSpec{ServiceAccountName: account}, Status: corev1.PodStatus{PodIP: ip, Phase: phase}}
}

// at is a client of one replica, which has this certificate and gives this answer. calls counts what reached it.
func at(t *testing.T, trusted authority, shows tls.Certificate, answer http.HandlerFunc) (c *Client, calls *atomic.Int64) {
	t.Helper()
	calls = &atomic.Int64{}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); answer(w, r) }))
	s.TLS = &tls.Config{Certificates: []tls.Certificate{shows}}
	s.StartTLS()
	t.Cleanup(s.Close)
	host, port, err := net.SplitHostPort(s.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	c = &Client{fake.NewClientBuilder().WithObjects(pod("one", account, host, corev1.PodRunning)).Build(), filepath.Join(dir, "ca"), filepath.Join(dir, "token"), port}
	if err := errors.Join(os.WriteFile(c.authorities, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: trusted.cert.Raw}), 0o600), os.WriteFile(c.token, []byte("my-token\n"), 0o600)); err != nil {
		t.Fatal(err)
	}
	return c, calls
}

func good(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer my-token" || r.URL.Path != "/state" || r.Method != http.MethodGet {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	_, _ = w.Write([]byte(`{"replica":"one","age":1,"refusesAll":false,"holds":[],"agents":[{"org":"acme","agent":"helper","uid":"u1","template":"helper--v1-abcdef","sandboxes":[{"name":"helper--v1-abcdef"},{"name":"helper--v1-abcdef-2","failingFor":41}]},{"org":"acme","agent":"new","uid":"u2","sandboxes":[]}]}`))
}

// A replica of `agent-proxy` says to which sandboxes it sends each Agent's requests. One with an old view doesn't count as knowing it.
//
// Rule: docs/AGENT-PROXY.md#the-address-for-the-controller
func TestWhereAReplicaSends(t *testing.T) {
	ca := newAuthority(t)
	c, _ := at(t, ca, ca.gives(t, time.Now().Add(time.Hour), identity), good)
	states, err := c.Ask(t.Context())
	if err != nil || len(states) != 1 || states[0].Replica != "one" {
		t.Fatalf("it says %+v, %v", states, err)
	}
	for uid, want := range map[string]string{"u1": "helper--v1-abcdef", "u2": "", "u3": ""} {
		if got, known := states[0].Serves(types.UID(uid)); got.Template != want || !known || (want != "") != slices.Equal(got.Sandboxes, []Sandbox{{Name: want}, {Name: want + "-2", FailingFor: 41}}) {
			t.Errorf("%s goes to %+v, %t", uid, got, known)
		}
	}
	if a, _ := states[0].Serves("u1"); !a.Sends("helper--v1-abcdef-2") || a.Sends("helper--v2-abcdef") {
		t.Error("a sandbox that doesn't answer isn't on the list, or one that nobody sends to is")
	}
	states[0].RefusesAll, states[0].Agents = true, nil
	if _, known := states[0].Serves("u1"); known {
		t.Error("a replica with an old view knows where it sends")
	}
}

// The token goes to agent-proxy only.
//
// Rule: docs/AGENT-PROXY.md#the-address-for-the-controller
// Rule: SECURITY.md#what-counts
func TestWhoIsNotAgentProxy(t *testing.T) {
	ca, soon := newAuthority(t), time.Now().Add(time.Hour)
	for what, shows := range map[string]tls.Certificate{
		"another authority":        newAuthority(t).gives(t, soon, identity),
		"another account":          ca.gives(t, soon, "spiffe://cluster.local/ns/"+Namespace+"/sa/default"),
		"another namespace":        ca.gives(t, soon, "spiffe://cluster.local/ns/acme/sa/"+account),
		"no name":                  ca.gives(t, soon),
		"two names":                ca.gives(t, soon, identity, "spiffe://cluster.local/ns/acme/sa/x"),
		"a certificate that's old": ca.gives(t, time.Now().Add(-time.Minute), identity),
	} {
		c, calls := at(t, ca, shows, good)
		if _, err := c.Ask(t.Context()); err == nil || calls.Load() != 0 {
			t.Errorf("%s: %v, and %d calls reached it", what, err, calls.Load())
		}
	}
}

// A refusal, a redirect or an answer that can't be read counts as no answer, and names the replica. The token is never shown, and no
// second address gets it.
//
// Rule: docs/AGENT-PROXY.md#the-address-for-the-controller
// Rule: SECURITY.md#what-counts
func TestAnswersThatDoNotCount(t *testing.T) {
	ca := newAuthority(t)
	for what, answer := range map[string]http.HandlerFunc{
		"a refusal": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("my-token"))
		},
		"no JSON":    func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("my-token")) },
		"no replica": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) },
		"elsewhere":  func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/other", http.StatusFound) },
	} {
		c, calls := at(t, ca, ca.gives(t, time.Now().Add(time.Hour), identity), answer)
		if _, err := c.Ask(t.Context()); err == nil || !strings.HasPrefix(err.Error(), "one: ") || strings.Contains(err.Error(), "my-token") || calls.Load() != 1 {
			t.Errorf("%s: %v, after %d calls", what, err, calls.Load())
		}
	}
	c, _ := at(t, ca, ca.gives(t, time.Now().Add(time.Hour), identity), good)
	c.token = "/nowhere"
	if _, err := c.Ask(t.Context()); err == nil || !strings.Contains(err.Error(), "no token") {
		t.Errorf("without a token: %v", err)
	}
}

// Each pod of `agent-proxy` that can still send is asked, also one that isn't ready. If one gives no answer, the whole answer doesn't
// count.
//
// Rule: docs/CONTROLLER.md#holds
func TestWhichPodsAreAsked(t *testing.T) {
	ca := newAuthority(t)
	c, calls := at(t, ca, ca.gives(t, time.Now().Add(time.Hour), identity), good)
	c.kube = fake.NewClientBuilder().WithObjects(pod("ended", account, "127.0.0.1", corev1.PodSucceeded), pod("failed", account, "127.0.0.1", corev1.PodFailed),
		pod("new", account, "", corev1.PodPending), pod("other", "default", "127.0.0.1", corev1.PodRunning)).Build()
	if states, err := c.Ask(t.Context()); err != nil || len(states) != 0 || calls.Load() != 0 {
		t.Errorf("it says %+v, %v, after %d calls", states, err, calls.Load())
	}
	c.kube = fake.NewClientBuilder().WithObjects(pod("one", account, "127.0.0.1", corev1.PodRunning), pod("starts", account, "127.0.0.1", corev1.PodPending)).Build()
	if states, err := c.Ask(t.Context()); err != nil || len(states) != 2 {
		t.Errorf("it says %+v, %v", states, err)
	}
	c.kube = fake.NewClientBuilder().WithObjects(pod("one", account, "127.0.0.1", corev1.PodRunning), pod("gone", account, "192.0.2.1", corev1.PodRunning)).Build()

	if _, err := c.Ask(t.Context()); err == nil || !strings.Contains(err.Error(), "gone: ") {
		t.Errorf("one gives no answer, and it says %v", err)
	}
}
