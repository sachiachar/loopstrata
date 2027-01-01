package try

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/config"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/gateways/agentgateway"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/reader"
	"loopstrata.org/controller/status"
	"loopstrata.org/controller/testcluster"
)

// The step tool-keys is for tool-keys.sh. A Tool is at a server outside the cluster, over https, and the gateway adds its key. The server gives back the
// headers that it got: tests/agentgateway/outside. As in limits-loops, our kinds are in an API server of this pod's own, and the gateway is the cluster's.
//
// Stand-ins: the identity provider, the sandboxes, the issuer of tokens and the server outside. The reader is the real one, in this process.

const keysStep = "tool-keys"

// unmarked is the cluster's API server for the driver. The cluster's admission policy lets only the installed controller put an owner's mark on a
// Secret, and this test isn't it. So a Secret gets the mark under another name there, and the driver sees its own.
type unmarked struct{ client.Client }

const ownerMark, otherMark = "loopstrata.org/owner", "lt-365/owner"

func rename(s *corev1.Secret, from, to string) {
	if v, is := s.Labels[from]; is {
		s.Labels = maps.Clone(s.Labels)
		delete(s.Labels, from)
		s.Labels[to] = v
	}
}

func (u unmarked) Get(ctx context.Context, k client.ObjectKey, o client.Object, opts ...client.GetOption) error {
	err := u.Client.Get(ctx, k, o, opts...)
	if s, is := o.(*corev1.Secret); is && err == nil {
		rename(s, otherMark, ownerMark)
	}
	return err
}

func (u unmarked) Create(ctx context.Context, o client.Object, opts ...client.CreateOption) error {
	if s, is := o.(*corev1.Secret); is {
		rename(s, ownerMark, otherMark)
		defer rename(s, otherMark, ownerMark)
	}
	return u.Client.Create(ctx, o, opts...)
}

func (u unmarked) Update(ctx context.Context, o client.Object, opts ...client.UpdateOption) error {
	if s, is := o.(*corev1.Secret); is {
		rename(s, ownerMark, otherMark)
		defer rename(s, otherMark, ownerMark)
	}
	return u.Client.Update(ctx, o, opts...)
}

// --- a server whose certificate no authority signed ---

// badTLS is the stand-in standin-tls. At /seen it says how many connections it got, and how many requests came through one.
func badTLS() error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	about := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), DNSNames: []string{"*.nip.io"}}
	der, err := x509.CreateCertificate(rand.Reader, about, about, &key.PublicKey, key)
	if err != nil {
		return err
	}
	var hellos, requests atomic.Int64
	s := &http.Server{Addr: ":9000", TLSConfig: &tls.Config{
		Certificates:       []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { hellos.Add(1); return nil, nil },
	}, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/seen" {
			fmt.Fprintf(w, "%d %d", hellos.Load()-1, requests.Load()) // without this one
			hellos.Add(-1)
			return
		}
		requests.Add(1)
	})}
	return s.ListenAndServeTLS("", "")
}

func seenTLS(t *testing.T, at string) (hellos, requests int) {
	t.Helper()
	c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} // only to ask the stand-in
	r, err := c.Get(at + "/seen")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	if _, err := fmt.Sscan(string(b), &hellos, &requests); err != nil {
		t.Fatalf("%q: %v", b, err)
	}
	return hellos, requests
}

// --- the step ---

type keyed struct {
	*limited
	outside string
}

// arrived calls the tool, and gives the headers that the server outside got, or why there was no answer.
func (k keyed) arrived(ip, org string) (map[string]string, string) {
	k.t.Helper()
	c := claims(org, "tools", "agent-"+org+"--a", "customer")
	c["aud"] = "agw-tools"
	tok := token(k.t, org, c)
	ok, said := ran(ip, org, "search", tok, "arrived")
	if !ok {
		return nil, said
	}
	var h map[string]string
	if err := json.Unmarshal([]byte(said), &h); err != nil {
		k.t.Fatalf("the server outside says something else: %v", err)
	}
	// Neither the token nor a piece of it may leave.
	for _, piece := range strings.Split(tok, ".") {
		if strings.Contains(said, piece) {
			k.t.Error("the server outside got a piece of the user's token")
		}
	}
	return h, ""
}

// has waits until both copies send this value in this header, and gives the time that took. While it waits, each call may have the old value or the new
// one, or be refused, and nothing else.
func (k keyed) has(what, org, header, value string, old ...string) {
	k.t.Helper()
	began := time.Now()
	for both := 0; both < 2; time.Sleep(200 * time.Millisecond) {
		if time.Since(began) > 2*time.Minute {
			k.t.Fatalf("%s: not in both copies after 2 minutes", what)
		}
		both = 0
		for _, ip := range k.ips {
			h, _ := k.arrived(ip, org)
			switch got := h[header]; {
			case h == nil:
			case got == value:
				both++
			case !slices.Contains(old, got):
				k.t.Fatalf("%s: the header %s has neither the old value nor the new one", what, header)
			}
		}
	}
	result(k.t, what+": both copies send it after", since(began))
}

func (k keyed) refused(what, org string) {
	k.t.Helper()
	began := time.Now()
	for {
		_, first := k.arrived(k.ips[0], org)
		_, second := k.arrived(k.ips[1], org)
		if first != "" && second != "" {
			result(k.t, what+": both copies refuse the call after", since(began)+", with "+first)
			return
		}
		if time.Since(began) > 2*time.Minute {
			k.t.Fatalf("%s: a copy still calls the server", what)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func toolKeys(t *testing.T) {
	cfg, err := config.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	direct, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	kube := unmarked{direct}
	k := keyed{&limited{run: &run{t: t, ctx: t.Context(), kube: kube, d: agentgateway.New(kube)}}, os.Getenv("OUTSIDE")}
	for _, ip := range k.copies() {
		k.ips = append(k.ips, ip)
	}
	host := strings.TrimPrefix(k.outside, "https://")
	first, second, third := os.Getenv("KEY_1"), os.Getenv("KEY_2"), os.Getenv("KEY_3")
	if first == "" || second == "" || third == "" || host == k.outside {
		t.Fatal("OUTSIDE or the keys are missing")
	}

	r := httptest.NewServer(reader.New(mustServers(t), nil).Handler(slog.New(slog.DiscardHandler)))
	t.Cleanup(r.Close)
	private.Reader = r.URL

	platform := &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.PlatformSpec{
		Use: v1alpha1.PlatformUse{Identity: "login", Models: "agw", Tools: "agw"},
		Providers: map[string]v1alpha1.Provider{
			"login": {Driver: "keycloak", URL: "https://stand-in.example.net", Credential: &v1alpha1.Secret{Name: "login"}},
			"agw":   {Driver: "agentgateway", URL: "http://" + gwHost, Config: map[string]any{"namespace": gatewayNS}},
		}}}
	k.create(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "login", Namespace: testcluster.Namespace, Annotations: map[string]string{drivers.HostsAnnotation: "stand-in.example.net"}},
		Data: map[string][]byte{"client-id": []byte("x"), "client-secret": []byte("x")}}, private.Admin)
	k.create(platform, private.Git)
	tools, policies := map[string]*v1alpha1.Tool{}, map[string]*v1alpha1.AccessPolicy{}
	for _, org := range orgs {
		k.create(&v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: org}, Spec: v1alpha1.OrgSpec{Roles: []string{"customer"}}}, private.Git)
	}
	private.Start(t, drivers.Set{"keycloak": issuers{}, "substrate": noSandboxes{}, "agentgateway": agentgateway.New(kube)},
		loops.Platform, loops.Org, loops.Tool, loops.AccessPolicy, loops.Gateways)
	secret := func(name, hosts, value string) {
		k.create(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "acme", Annotations: map[string]string{drivers.HostsAnnotation: hosts}},
			Data: map[string][]byte{"token": []byte(value)}}, private.Admin)
	}
	bearer, none := "Bearer ", ""
	credential := func(name string) *v1alpha1.BackendCredential {
		return &v1alpha1.BackendCredential{Header: "Authorization", Prefix: &bearer, Secret: v1alpha1.SecretKey{Name: name, Key: "token"}}
	}
	for _, org := range orgs {
		a := &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: org}, Spec: v1alpha1.AgentSpec{Archetype: "service", Port: 8080,
			Image: "registry.example.com/agent@sha256:" + strings.Repeat("0", 64), Resources: &v1alpha1.AgentResources{CPU: "1", Memory: "1Gi"}}}
		k.create(a, private.Git)
		a.Status.IdentityClient = "agent-" + org + "--a"
		if err := private.Status.Status().Update(k.ctx, a); err != nil {
			t.Fatal(err)
		}
		tools[org] = &v1alpha1.Tool{ObjectMeta: metav1.ObjectMeta{Name: "search", Namespace: org}, Spec: v1alpha1.ToolSpec{Description: "A server outside.", ActsAs: "agent",
			Backend:    v1alpha1.ToolBackend{MCP: &v1alpha1.ToolBackendMCP{URL: k.outside + "/api/mcp", Credential: credential("first")}},
			Operations: map[string]v1alpha1.ToolOperation{"arrived": {Effect: "read"}}}}
		k.create(tools[org], private.Git)
		policies[org] = &v1alpha1.AccessPolicy{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: org}, Spec: v1alpha1.AccessPolicySpec{
			Agents: map[string]v1alpha1.AgentGrant{"a": {Tools: []string{"search.arrived"}}}, Roles: map[string][]string{"search.arrived": {"customer"}}}}
	}
	both := host + "," + gwHost
	secret("first", both, first)

	// The real reader lists the tools of the server outside, without a key.
	for _, org := range orgs {
		k.becomes(tools[org], "OperationsFound", status.True, "", time.Minute)
		k.create(policies[org], private.Git)
	}
	result(t, "The reader lists the tools of a server outside", "OperationsFound for both Orgs")

	tool := tools["acme"]
	missing := func(org string) {
		t.Helper()
		k.becomes(tools[org], "Published", status.False, "a cluster admin hasn't allowed", 2*time.Minute)
	}
	missing("acme")
	missing("globex") // it names a Secret of the same name, which is in Acme's namespace only
	k.refused("No cluster admin allowed the Secret", "acme")

	allow := func(secret string) *rbacv1.RoleBinding {
		t.Helper()
		named := metav1.ObjectMeta{Name: "tool-key-" + secret, Namespace: "acme"}
		k.create(&rbacv1.Role{ObjectMeta: named, Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"secrets"}, ResourceNames: []string{secret}, Verbs: []string{"get"}}}}, private.Admin)
		b := &rbacv1.RoleBinding{ObjectMeta: named, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: named.Name},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: "controller", Namespace: testcluster.Namespace}}}
		k.create(b, private.Admin)
		return b
	}
	binding := allow("first")
	k.has("A cluster admin allows the Secret", "acme", "authorization", "Bearer "+first)
	k.becomes(tool, "Published", status.True, "", time.Minute)
	h, _ := k.arrived(k.ips[0], "acme")
	result(t, "The headers that the server outside gets", strings.Join(slices.Sorted(maps.Keys(h)), ", "))
	for _, name := range []string{"user-agent", "loopstrata-tool-call", "traceparent"} {
		result(t, "The header "+name, h[name])
	}
	k.refused("The other Org, whose Tool names a Secret of the same name", "globex")

	// A new value in the same Secret.
	s := &corev1.Secret{}
	if err := private.Admin.Get(k.ctx, types.NamespacedName{Namespace: "acme", Name: "first"}, s); err != nil {
		t.Fatal(err)
	}
	s.Data["token"] = []byte(second)
	if err := private.Admin.Update(k.ctx, s); err != nil {
		t.Fatal(err)
	}
	k.has("A new value in the same Secret", "acme", "authorization", "Bearer "+second, "Bearer "+first)

	// Another Secret, and another header without a prefix.
	secret("second", both, third)
	allow("second")
	change(k.limited, tool, func(o *v1alpha1.Tool) {
		o.Spec.Backend.MCP.Credential = &v1alpha1.BackendCredential{Header: "x-api-key", Prefix: &none, Secret: v1alpha1.SecretKey{Name: "second", Key: "token"}}
	})
	k.has("Another Secret, in the header x-api-key", "acme", "x-api-key", third, "")
	if h, _ = k.arrived(k.ips[1], "acme"); h["authorization"] != "" {
		t.Error("the header Authorization is still there")
	}

	// A Secret that doesn't name the server's host.
	secret("elsewhere", "other.example.net,"+gwHost, first)
	allow("elsewhere")
	change(k.limited, tool, func(o *v1alpha1.Tool) { o.Spec.Backend.MCP.Credential = credential("elsewhere") })
	k.becomes(tool, "Published", status.False, "", 2*time.Minute)
	if c := k.said(tool, "Published"); c.Reason != "HostNotAllowed" {
		t.Errorf("the reason is %s", c.Reason)
	}
	k.refused("A Secret that doesn't name the server's host", "acme")

	change(k.limited, tool, func(o *v1alpha1.Tool) { o.Spec.Backend.MCP.Credential = credential("first") })
	k.has("The first Secret again", "acme", "authorization", "Bearer "+second)
	if err := private.Admin.Delete(k.ctx, binding); err != nil {
		t.Fatal(err)
	}
	k.refused("The cluster admin takes the right away", "acme")
	missing("acme")

	// Nothing that the controller stored or said has a key.
	stored := ""
	for _, l := range []client.ObjectList{&corev1.ConfigMapList{}, &corev1.EventList{}, &v1alpha1.ToolList{}, &v1alpha1.AccessPolicyList{}, &v1alpha1.PlatformList{}} {
		if err := private.Admin.List(k.ctx, l); err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(l)
		stored += string(b)
	}
	found := 0
	for _, key := range []string{first, second, third} {
		found += strings.Count(stored, key)
	}
	k.is("Keys in the controller's ConfigMaps, Events and statuses", fmt.Sprint(found), "0")
	k.badCertificate(first)
}

// badCertificate gives the driver a Tool whose public name leads back into the cluster, to a server with a certificate that no authority signed. The reader
// refuses such a name, so the loops never get this far: this is for a name that changes after that.
func (k keyed) badCertificate(key string) {
	t, ip := k.t, os.Getenv("TLS_IP")
	at := "https://" + strings.ReplaceAll(ip, ".", "-") + ".nip.io:9000"
	a := reader.New(mustServers(t), nil).ReadTools(k.ctx, reader.Question{Address: at + "/mcp", Org: "acme", Operations: []string{"arrived"}})
	k.is("The reader, with a public name that leads into the cluster", a.Refused+" "+a.Why, "address private")

	p := drivers.Provider{Name: "aside", URL: "http://" + gwHost, Config: map[string]any{"namespace": gatewayNS, "gateway": "gateway", "port": int64(80)}}
	host := strings.TrimSuffix(strings.TrimPrefix(at, "https://"), ":9000")
	in := drivers.Accepted{Part: "tools", Orgs: []drivers.Rules{{
		Org:    drivers.Org{Name: "initech", UID: "uid-of-initech"},
		Token:  drivers.Token{Issuer: issuerAt + "initech", Keys: issuerAt + "initech/jwks", Audience: "agw-tools", Agent: "azp", Roles: "realm_access.roles"},
		Agents: []drivers.Rights{{Name: "a", UID: "uid-of-initech-a", Client: "agent-initech--a", Operations: []string{"search.arrived"}}},
		Roles:  map[string][]string{"search.arrived": {"customer"}},
		Tools:  []drivers.Tool{{Name: "search", UID: "uid-of-search", Backend: "mcp", ActsAs: "agent", URL: at + "/mcp", Credential: true, Operations: map[string]string{"arrived": "arrived"}}},
	}}, ToolKeys: []drivers.ToolKey{{Tool: "uid-of-search", Header: "Authorization", Prefix: "Bearer ", Key: "token", Version: "1",
		Credential: drivers.NewCredential(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "x", Annotations: map[string]string{drivers.HostsAnnotation: host + "," + gwHost}}, Data: map[string][]byte{"token": []byte(key)}})}}}
	k.p = p
	k.goes(in, "A Tool at a server with a wrong certificate")
	before, _ := seenTLS(t, "https://"+ip+":9000")
	for _, ip := range k.ips {
		if _, said := k.arrived(ip, "initech"); said == "" {
			t.Error("a call to a server with a wrong certificate has an answer")
		} else {
			result(t, "A call to a server with a wrong certificate", said)
		}
	}
	after, requests := seenTLS(t, "https://"+ip+":9000")
	if after == before {
		t.Error("the gateway didn't reach the server, so this shows nothing about the certificate")
	}
	k.is("That server got connections, and requests through one", fmt.Sprint(after > before, " ", requests), "true 0")
}

func mustServers(t *testing.T) []string {
	t.Helper()
	s, err := reader.Nameservers("/etc/resolv.conf")
	if err != nil {
		t.Fatal(err)
	}
	return s
}
