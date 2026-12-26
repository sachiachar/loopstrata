package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-logr/logr"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/yaml"
	clientscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/status"
	"loopstrata.org/proxy/state"
)

const root = "../../../.."

var (
	cluster *rest.Config
	admin   client.Client
)

// Without KUBEBUILDER_ASSETS, the tests are skipped, but not in CI.
func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CI") != "" {
			fmt.Println("KUBEBUILDER_ASSETS isn't set")
			os.Exit(1)
		}
		os.Exit(m.Run())
	}
	ctrl.SetLogger(logr.Discard())
	env := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join(root, "crds")}, ErrorIfCRDPathMissing: true}
	code := 1
	var err error
	if cluster, err = env.Start(); err != nil {
		fmt.Println("the API server doesn't start:", err)
	} else if err = prepare(); err != nil {
		fmt.Println("the API server can't be prepared:", err)
	} else {
		code = m.Run()
	}
	if err := env.Stop(); err != nil {
		fmt.Println("the API server doesn't stop:", err)
		code = 1
	}
	os.Exit(code)
}

func prepare() (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err = v1alpha1.AddToScheme(clientscheme.Scheme); err != nil {
		return err
	}
	if admin, err = client.New(cluster, client.Options{Scheme: clientscheme.Scheme}); err != nil {
		return err
	}
	for _, o := range []client.Object{
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "loopstrata-system"}},
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: "loopstrata-system", Name: "controller"}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}},
		&v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "acme"}, Spec: v1alpha1.OrgSpec{Roles: []string{"support"}}},
	} {
		if err := admin.Create(ctx, o); err != nil {
			return err
		}
	}
	// An agent with sandboxes that serve, as the controller will write it. The first check of each comes at any time within 15 seconds.
	org, one := &v1alpha1.Org{}, int64(1)
	if err := admin.Get(ctx, client.ObjectKey{Name: "acme"}, org); err != nil {
		return err
	}
	org.Status.Scopes = map[string]string{"sandboxes": "acme-space"}
	org.Status.Conditions = []status.Condition{{Type: "AuditReady", Status: "True", Reason: "Ready", LastTransitionTime: "2026-12-25T00:00:00Z"}}
	if err := admin.Status().Update(ctx, org); err != nil {
		return err
	}
	a := &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Namespace: "acme", Name: "helper"},
		Spec: v1alpha1.AgentSpec{Archetype: "service", Image: "registry.example.net/helper@sha256:" + strings.Repeat("a", 64), Port: 8080}}
	if err := admin.Create(ctx, a); err != nil {
		return err
	}
	a.Status.Audience = "acme-helper"
	a.Status.Revisions = &v1alpha1.AgentStatusRevisions{Current: &v1alpha1.AgentStatusRevisionsCurrent{Number: &one, Template: "v1", Port: 8080, Sandboxes: []string{"a", "b", "c", "d", "e", "f", "g", "h"}}}
	if err := admin.Status().Update(ctx, a); err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(root, "policies", "agent-proxy-rights.yaml"))
	if err != nil {
		return err
	}
	defer f.Close()
	for d := yaml.NewYAMLOrJSONDecoder(f, 4096); ; {
		u := &unstructured.Unstructured{}
		if err := d.Decode(&u.Object); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if err := admin.Create(ctx, u); err != nil {
			return err
		}
	}
}

func token(t *testing.T, namespace, account string, audiences ...string) string {
	t.Helper()
	r := &authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{Audiences: audiences}}
	if err := admin.SubResource("token").Create(t.Context(), &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: account}}, r); err != nil {
		t.Fatal(err)
	}
	return r.Status.Token
}

// certify writes a certificate that signs itself, with its key, as Substrate's signer gives a pod one.
func certify(t *testing.T, file string, serial int64) *x509.CertPool {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "agent-proxy"}, DNSNames: []string{"localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, c, c, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	b := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret})...)
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(b)
	return pool
}

func free(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) { o.mu.Lock(); defer o.mu.Unlock(); return o.b.Write(p) }
func (o *output) String() string              { o.mu.Lock(); defer o.mu.Unlock(); return o.b.String() }

func eventually(t *testing.T, what string, so func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if so() {
			return
		}
	}
	t.Fatal("this never came: ", what)
}

// The real program, in a process of its own, with the proxy's own rights.
func TestTheProgram(t *testing.T) {
	if cluster == nil {
		t.Skip("KUBEBUILDER_ASSETS isn't set")
	}
	dir := t.TempDir()
	program, kubeconfig, pair := filepath.Join(dir, "agent-proxy"), filepath.Join(dir, "kubeconfig"), filepath.Join(dir, "pair.pem")
	if out, err := exec.Command("go", "build", "-o", program, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	c := clientcmdapi.NewConfig()
	c.Clusters["test"] = &clientcmdapi.Cluster{Server: cluster.Host, CertificateAuthorityData: cluster.CAData}
	c.AuthInfos["proxy"] = &clientcmdapi.AuthInfo{Token: token(t, "loopstrata-proxy", "agent-proxy")}
	c.Contexts["test"], c.CurrentContext = &clientcmdapi.Context{Cluster: "test", AuthInfo: "proxy"}, "test"
	if err := clientcmd.WriteToFile(*c, kubeconfig); err != nil {
		t.Fatal(err)
	}
	trusted := certify(t, pair, 1)
	forController, forHealth := free(t), free(t)
	router, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer router.Close()
	asked := make(chan struct{}, 1)
	go func() {
		for {
			c, err := router.Accept()
			if err != nil {
				return
			}
			c.Close()
			select {
			case asked <- struct{}{}:
			default:
			}
		}
	}()
	forUsers, edge, authority := free(t), filepath.Join(dir, "edge.pem"), filepath.Join(dir, "issuers.pem")
	certify(t, edge, 2)
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issuer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: k.Public(), KeyID: "one", Use: "sig"}}})
	}))
	defer issuer.Close()
	if err := os.WriteFile(authority, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: issuer.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	user := signIn(t, issuer.URL, k)
	args := []string{"--host", "agents.example.net", "--user-address", forUsers, "--host-certificate", pair, "--host-key", pair, "--edge-authority", edge,
		"--issuer-authorities", authority, "--kubeconfig", kubeconfig, "--controller-address", forController, "--health-address", forHealth, "--router", router.Addr().String(), "--certificate", pair, "--router-authorities", pair}

	for name, more := range map[string][]string{"no certificate": {"--certificate", filepath.Join(dir, "none")}, "no place at a sandbox": {"--per-sandbox", "0"},
		"a word too much": {"hello"}, "no account": {"--controller-account", ""}, "no host": {"--host", ""},
		"no word about the edge": {"--edge-authority", ""}, "more than 5 minutes": {"--longest-request", "5m1s"}, "no certificate for users": {"--host-key", ""},
		"tokens without a life": {"--token-life", "0s"}, "no place for a user": {"--per-user", "0"}, "no issuers' authorities": {"--issuer-authorities", kubeconfig}} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		out, err := exec.CommandContext(ctx, program, append(args, more...)...).CombinedOutput()
		if err == nil || ctx.Err() != nil {
			t.Errorf("%s: it starts: %s", name, out)
		}
		cancel()
	}

	cmd, log := exec.Command(program, args...), &output{}
	decisions := &output{}
	cmd.Stdout, cmd.Stderr = decisions, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	t.Cleanup(func() {
		cmd.Process.Kill()
		if t.Failed() {
			t.Log(log)
		}
	})
	get := func(path string) int {
		a, err := http.Get("http://" + forHealth + path)
		if err != nil {
			return 0
		}
		a.Body.Close()
		return a.StatusCode
	}
	eventually(t, "it's ready", func() bool { return get("/readyz") == 200 && get("/healthz") == 200 })
	if get("/state") != 404 {
		t.Error("the port without a token says the state")
	}

	select {
	case <-asked:
	case <-time.After(20 * time.Second):
		t.Error("it doesn't ask the sandbox if it answers")
	}

	asks := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: trusted, ServerName: "localhost"}, DisableKeepAlives: true}}
	ask := func(token string) (int, string) {
		r, _ := http.NewRequest("GET", "https://"+forController+"/state", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		a, err := asks.Do(r)
		if err != nil {
			return 0, err.Error()
		}
		defer a.Body.Close()
		b, _ := io.ReadAll(a.Body)
		return a.StatusCode, string(b)
	}
	controller := token(t, "loopstrata-system", "controller", state.Audience)
	eventually(t, "the controller is let in", func() bool { status, _ := ask(controller); return status == 200 })
	for name, x := range map[string]string{
		"the controller's token for the API server": token(t, "loopstrata-system", "controller"),
		"another account": token(t, "loopstrata-proxy", "agent-proxy", state.Audience),
		"nothing":         "",
	} {
		if status, body := ask(x); status != 401 || strings.Contains(body, "replica") {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}

	if c, err := tls.Dial("tcp", forController, &tls.Config{RootCAs: trusted, ServerName: "localhost", MaxVersion: tls.VersionTLS12}); err == nil {
		c.Close()
		t.Error("it takes TLS 1.2")
	}

	// Users come through the edge only.
	through := func(own string) *http.Client {
		c := &tls.Config{RootCAs: trusted, ServerName: "localhost"}
		if own != "" {
			mine, err := tls.LoadX509KeyPair(own, own)
			if err != nil {
				t.Fatal(err)
			}
			c.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &mine, nil }
		}
		return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: c, DisableKeepAlives: true}}
	}
	sends := func(c *http.Client, method, path string) (int, string) {
		r, _ := http.NewRequest(method, "https://"+forUsers+"/acme/helper/"+path, strings.NewReader(`{"message":{"messageId":"1","role":"ROLE_USER","parts":[{"text":"private"}]}}`))
		r.Header = http.Header{"Authorization": {"Bearer " + user}, "A2a-Version": {"1.0"}, "Content-Type": {"application/json"}}
		a, err := c.Do(r)
		if err != nil {
			return 0, err.Error()
		}
		defer a.Body.Close()
		b, _ := io.ReadAll(a.Body)
		return a.StatusCode, string(b)
	}
	const card = ".well-known/agent-card.json"
	for name, own := range map[string]string{"without a certificate": "", "with another's": pair} {
		if status, _ := sends(through(own), "GET", card); status != 0 {
			t.Errorf("%s, it answers %d", name, status)
		}
	}
	eventually(t, "the card", func() bool {
		status, body := sends(through(edge), "GET", card)
		return status == 200 && strings.Contains(body, "https://agents.example.net/acme/helper")
	})
	// Without the request's id, the agent couldn't act for the user.
	if status, body := sends(through(edge), "POST", "message:send"); status != 503 || !strings.Contains(body, "NOT_READY") {
		t.Error("a message gets", status, body)
	}

	hold := &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: "acme", Name: "stop"}, Spec: v1alpha1.HoldSpec{Agent: "helper", Reason: "It's wrong.", By: "ada"}}
	if err := admin.Create(t.Context(), hold); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Delete(context.Background(), hold) })
	host, _ := os.Hostname()
	names := func() bool {
		_, body := ask(controller)
		var s struct {
			Replica string
			Holds   []struct{ Org, Name, UID string }
		}
		return json.Unmarshal([]byte(body), &s) == nil && s.Replica == host && len(s.Holds) == 1 && s.Holds[0].Org == "acme" && s.Holds[0].Name == "stop" && s.Holds[0].UID == string(hold.UID)
	}
	eventually(t, "the Hold", names)

	// Told to stop, it isn't ready, and still answers the controller. Then it ends well.
	told := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it isn't ready", func() bool { return get("/readyz") == 503 })
	if status, body := sends(through(edge), "GET", card); status != 403 || !strings.Contains(body, "HELD") {
		t.Error("while it stops, a user gets", status, body)
	}
	if get("/healthz") != 200 || !names() {
		t.Error("it answers nobody while it stops")
	}
	select {
	case err := <-ended:
		if took := time.Since(told); err != nil || took < drain-time.Second {
			t.Errorf("it ended after %s: %v", took, err)
		}
	case <-time.After(drain + 10*time.Second):
		t.Error("it doesn't end")
	}
	if d := decisions.String(); !strings.HasPrefix(d, `{"log":"decision",`) || strings.Contains(d, user) {
		t.Error("there's no entry in the decision log")
	}
	for _, line := range strings.Split(log.String(), "\n") {
		if strings.Contains(line, `"level":"ERROR"`) && !strings.Contains(line, "too old") || strings.Contains(line, "forbidden") || strings.Contains(line, "It's wrong") || strings.Contains(line, controller) || strings.Contains(line, user) || strings.Contains(line, "private") || strings.Contains(line, "ada-id") {
			t.Error("the log has", line)
		}
	}
}

// signIn writes the records of acme's sign-in and policy, and gives a user's token.
func signIn(t *testing.T, issuer string, key *ecdsa.PrivateKey) string {
	t.Helper()
	org, a := &v1alpha1.Org{}, &v1alpha1.Agent{}
	if err := admin.Get(t.Context(), client.ObjectKey{Name: "acme"}, org); err != nil {
		t.Fatal(err)
	}
	if err := admin.Get(t.Context(), client.ObjectKey{Namespace: "acme", Name: "helper"}, a); err != nil {
		t.Fatal(err)
	}
	for name, record := range map[string]string{
		"signin-acme": fmt.Sprintf(`{"format": 1, "orgUid": %q, "issuer": %q, "keys": %q, "algorithms": ["ES256"], "org": {"from": "claims.org", "is": "acme"}, "user": "claims.sub", "roles": "claims.roles", "person": "true"}`, org.UID, issuer, issuer),
		"policy-acme": fmt.Sprintf(`{"format": 1, "orgUid": %q, "hash": "one", "agents": {"helper": %q}, "spec": {"agents": {"helper": {"roles": ["support"]}}}}`, org.UID, a.UID),
	} {
		m := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "loopstrata-system", Name: name}, Data: map[string]string{"record": record}}
		if err := admin.Create(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { admin.Delete(context.Background(), m) })
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: key, KeyID: "one"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	signed, err := signer.Sign(fmt.Appendf(nil, `{"iss": %q, "aud": "acme-helper", "sub": "ada-id", "org": "acme", "roles": ["support"], "iat": %d, "exp": %d}`, issuer, now, now+600))
	if err != nil {
		t.Fatal(err)
	}
	token, err := signed.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// Without an API server, it runs, isn't ready, and lets nobody in.
func TestWithoutAnAPIServer(t *testing.T) {
	dir := t.TempDir()
	kubeconfig, pair := filepath.Join(dir, "kubeconfig"), filepath.Join(dir, "pair.pem")
	c := clientcmdapi.NewConfig()
	c.Clusters["test"] = &clientcmdapi.Cluster{Server: "http://" + free(t)}
	c.Contexts["test"], c.CurrentContext = &clientcmdapi.Context{Cluster: "test"}, "test"
	if err := clientcmd.WriteToFile(*c, kubeconfig); err != nil {
		t.Fatal(err)
	}
	certify(t, pair, 1)
	health := free(t)
	program := filepath.Join(dir, "agent-proxy")
	if out, err := exec.Command("go", "build", "-o", program, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	cmd := exec.Command(program, "--host", "agents.example.net", "--user-address", free(t), "--host-certificate", pair, "--host-key", pair, "--edge-authority", "private", "--kubeconfig", kubeconfig, "--controller-address", free(t), "--health-address", health, "--router", "localhost:1", "--certificate", pair, "--router-authorities", pair)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	get := func(path string) int {
		a, err := http.Get("http://" + health + path)
		if err != nil {
			return 0
		}
		a.Body.Close()
		return a.StatusCode
	}
	eventually(t, "it runs", func() bool { return get("/healthz") == 200 })
	if s := get("/readyz"); s != 503 {
		t.Error("/readyz says", s)
	}
}

func TestTheCertificateIsReadAgain(t *testing.T) {
	file := filepath.Join(t.TempDir(), "pair.pem")
	c := &certificate{file: file, key: file}
	if _, err := c.get(nil); err == nil {
		t.Error("there's a certificate without a file")
	}
	shows := func(want int64) {
		t.Helper()
		p, err := c.get(nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := x509.ParseCertificate(p.Certificate[0]); got.SerialNumber.Int64() != want {
			t.Errorf("it shows %d, and not %d", got.SerialNumber, want)
		}
	}
	certify(t, file, 1)
	shows(1)
	certify(t, file, 2)
	shows(1) // not for each connection
	c.read = time.Now().Add(-time.Minute)
	shows(2)
	os.WriteFile(file, []byte("half a fi"), 0o600)
	c.read = time.Now().Add(-time.Minute)
	shows(2)
}

func TestTheEdgesAuthorityIsReadAgain(t *testing.T) {
	file := filepath.Join(t.TempDir(), "edge.pem")
	a := &authority{file: file}
	if _, err := a.get(); err == nil {
		t.Error("there's an authority without a file")
	}
	one := certify(t, file, 1)
	is := func(want *x509.CertPool, what string) {
		t.Helper()
		if got, err := a.get(); err != nil || got.Equal(one) != want.Equal(one) {
			t.Error(what, err)
		}
	}
	is(one, "it isn't the first")
	two := certify(t, file, 2)
	is(one, "it's read for each connection")
	a.read = time.Now().Add(-time.Minute)
	is(two, "it isn't the second")
	os.WriteFile(file, []byte("half a fi"), 0o600)
	a.read = time.Now().Add(-time.Minute)
	is(two, "a file that can't be read counts")
}
