package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	"loopstrata.org/proxy/serve"
	"loopstrata.org/proxy/state"
	"loopstrata.org/requestid"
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
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "globex"}},
		&v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "globex"}, Spec: v1alpha1.OrgSpec{Roles: []string{"support"}}},
	} {
		if err := admin.Create(ctx, o); err != nil {
			return err
		}
	}
	// Agents with sandboxes that serve, as the controller will write it. The first check of each comes at any time within 15 seconds.
	for name, agents := range map[string]map[string][]string{"acme": {"helper": {"a", "b", "c", "d", "e", "f", "g", "h"}, "slow": {"slow"}}, "globex": {"busy": {"a", "b"}}} {
		if err := serves(ctx, name, agents); err != nil {
			return err
		}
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

func serves(ctx context.Context, name string, agents map[string][]string) error {
	org, one := &v1alpha1.Org{}, int64(1)
	if err := admin.Get(ctx, client.ObjectKey{Name: name}, org); err != nil {
		return err
	}
	org.Status.Scopes = map[string]string{"sandboxes": name + "-space"}
	org.Status.Conditions = []status.Condition{{Type: "AuditReady", Status: "True", Reason: "Ready", LastTransitionTime: "2026-12-25T00:00:00Z"}}
	if err := admin.Status().Update(ctx, org); err != nil {
		return err
	}
	for agent, boxes := range agents {
		a := &v1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Namespace: name, Name: agent},
			Spec: v1alpha1.AgentSpec{Archetype: "service", Image: "registry.example.net/helper@sha256:" + strings.Repeat("a", 64), Port: 8080}}
		if err := admin.Create(ctx, a); err != nil {
			return err
		}
		a.Status.Audience = name + "-" + agent
		a.Status.Revisions = &v1alpha1.AgentStatusRevisions{Current: &v1alpha1.AgentStatusRevisionsCurrent{Number: &one, Template: "v1", Port: 8080, Sandboxes: boxes}}
		if err := admin.Status().Update(ctx, a); err != nil {
			return err
		}
	}
	return nil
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

// free is an address for a program that starts soon. Its port is below those that a system gives by itself, to a connection or to a test that asks
// for any port. So nothing takes it before the program does.
func free(t *testing.T) string {
	t.Helper()
	for range 100 {
		port := 20000 + mathrand.IntN(10000)
		if _, was := given.LoadOrStore(port, true); was {
			continue
		}
		l, err := net.Listen("tcp", fmt.Sprint("127.0.0.1:", port))
		if err != nil {
			continue // another program has it
		}
		defer l.Close()
		return l.Addr().String()
	}
	t.Fatal("no port is free")
	return ""
}

var given sync.Map // the ports that free gave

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

// place is what the program needs, for one Org's agents.
type place struct {
	program, pair, edge    string // files
	brokerKey, signingKey  string
	kubeconfig, contextKey string
	trusted                *x509.CertPool
	router                 *router
	opener                 *requestid.Opener
	users                  map[string]string // a user's token for each agent
	args                   []string          // without the addresses
}

func newPlace(t *testing.T, org string, agents ...string) *place {
	t.Helper()
	if cluster == nil {
		t.Skip("KUBEBUILDER_ASSETS isn't set")
	}
	dir := t.TempDir()
	p := &place{program: filepath.Join(dir, "agent-proxy"), kubeconfig: filepath.Join(dir, "kubeconfig"), pair: filepath.Join(dir, "pair.pem"), edge: filepath.Join(dir, "edge.pem"), contextKey: contextKey(t, dir)}
	if out, err := exec.Command("go", "build", "-o", p.program, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	c := clientcmdapi.NewConfig()
	c.Clusters["test"] = &clientcmdapi.Cluster{Server: cluster.Host, CertificateAuthorityData: cluster.CAData}
	c.AuthInfos["proxy"] = &clientcmdapi.AuthInfo{Token: token(t, "loopstrata-proxy", "agent-proxy")}
	c.Contexts["test"], c.CurrentContext = &clientcmdapi.Context{Cluster: "test", AuthInfo: "proxy"}, "test"
	if err := clientcmd.WriteToFile(*c, p.kubeconfig); err != nil {
		t.Fatal(err)
	}
	p.trusted = certify(t, p.pair, 1)
	p.router = newRouter(t, p.pair, p.trusted)
	p.brokerKey, p.signingKey, p.opener = keys(t, dir)
	authority := filepath.Join(dir, "issuers.pem")
	certify(t, p.edge, 2)
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issuer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: k.Public(), KeyID: "one", Use: "sig"}}})
	}))
	t.Cleanup(issuer.Close)
	if err := os.WriteFile(authority, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: issuer.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	p.users = signIn(t, issuer.URL, k, org, agents...)
	p.args = []string{"--host", "agents.example.net", "--host-certificate", p.pair, "--host-key", p.pair, "--edge-authority", p.edge,
		"--issuer-authorities", authority, "--kubeconfig", p.kubeconfig, "--router", p.router.address, "--broker-key", p.brokerKey, "--signing-key", p.signingKey, "--context-key", p.contextKey, "--certificate", p.pair, "--router-authorities", p.pair}
	return p
}

// The real program, in a process of its own, with the proxy's own rights.
func TestTheProgram(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "acme", "helper", "slow")
	program, kubeconfig, pair, edge, trusted, router, brokerKey, signingKey, opener, users := p.program, p.kubeconfig, p.pair, p.edge, p.trusted, p.router, p.brokerKey, p.signingKey, p.opener, p.users
	dir, user := filepath.Dir(program), users["helper"]
	forController, forHealth, forUsers := free(t), free(t), free(t)
	args := append(p.args, "--user-address", forUsers, "--controller-address", forController, "--health-address", forHealth)

	for name, more := range map[string][]string{"no certificate": {"--certificate", filepath.Join(dir, "none")}, "no place at a sandbox": {"--per-sandbox", "0"},
		"a word too much": {"hello"}, "no account": {"--controller-account", ""}, "no host": {"--host", ""},
		"no word about the edge": {"--edge-authority", ""}, "more than 5 minutes": {"--longest-request", "5m1s"}, "no certificate for users": {"--host-key", ""},
		"tokens without a life": {"--token-life", "0s"}, "no place for a user": {"--per-user", "0"}, "no issuers' authorities": {"--issuer-authorities", kubeconfig},
		"no broker's key": {"--broker-key", ""}, "no key of its own": {"--signing-key", ""}, "no key for the conversations": {"--context-key", ""}, "another file as that key": {"--context-key", signingKey}, "the two keys the wrong way round": {"--broker-key", signingKey, "--signing-key", brokerKey}} {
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
	counts := func() string {
		a, err := http.Get("http://" + forHealth + "/metrics")
		if err != nil {
			return ""
		}
		defer a.Body.Close()
		b, _ := io.ReadAll(a.Body)
		return string(b)
	}
	if get("/state") != 404 {
		t.Error("the port without a token says the state")
	}

	eventually(t, "it asks a sandbox if it answers", func() bool { return router.checks.Load() > 0 })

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
	to := func(c *http.Client, agent, method, path string) (int, string) {
		r, _ := http.NewRequest(method, "https://"+forUsers+"/acme/"+agent+"/"+path, strings.NewReader(`{"message":{"messageId":"1","contextId":"order-42","role":"ROLE_USER","parts":[{"text":"private"}]}}`))
		r.Header = http.Header{"Authorization": {"Bearer " + users[agent]}, "A2a-Version": {"1.0"}, "Content-Type": {"application/json"}}
		a, err := c.Do(r)
		if err != nil {
			return 0, err.Error()
		}
		defer a.Body.Close()
		b, _ := io.ReadAll(a.Body)
		return a.StatusCode, string(b)
	}
	sends := func(c *http.Client, method, path string) (int, string) { return to(c, "helper", method, path) }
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
	// A message reaches the agent. It has no token, and an id that only the broker can open, for this sandbox.
	eventually(t, "the agent's reply", func() bool {
		status, body := sends(through(edge), "POST", "message:send")
		return status == 200 && body == `{"message":{"messageId":"m1","role":"ROLE_AGENT","parts":[{"text":"hi"}],"contextId":"order-42"}}`
	})
	eventually(t, "the metrics have the reply", func() bool {
		return strings.Contains(counts(), `loopstrata_proxy_requests_total{agent="helper",answer="Answered",org="acme"} `)
	})
	for _, name := range []string{"loopstrata_proxy_view_age_seconds ", "loopstrata_proxy_issuers_unread 0", "loopstrata_proxy_added_seconds_count ", "go_goroutines "} {
		if !strings.Contains(counts(), "\n"+name) {
			t.Error("the metrics have no", name)
		}
	}
	// They're on the port for the node and the collector only.
	for name, r := range map[string]func() (*http.Response, error){
		"controller's": func() (*http.Response, error) { return asks.Get("https://" + forController + "/metrics") },
		"users'":       func() (*http.Response, error) { return through(edge).Get("https://" + forUsers + "/metrics") },
	} {
		a, err := r()
		if err != nil {
			t.Fatal(err)
		}
		if a.Body.Close(); a.StatusCode == 200 {
			t.Errorf("the %s port has the metrics", name)
		}
	}
	got := router.last()
	org, agent := &v1alpha1.Org{}, &v1alpha1.Agent{}
	if err := errors.Join(admin.Get(t.Context(), client.ObjectKey{Name: "acme"}, org), admin.Get(t.Context(), client.ObjectKey{Namespace: "acme", Name: "helper"}, agent)); err != nil {
		t.Fatal(err)
	}
	header := got.header.Get(requestid.Header)
	id, err := opener.Open(header, requestid.Caller{Sandbox: got.sandbox, Org: string(org.UID), Agent: string(agent.UID)}, time.Now())
	if err != nil {
		t.Fatalf("%v %#v", err, err)
	}
	if id.Token != user || id.Policy != "one" || id.Trace != strings.Split(got.header.Get("Traceparent"), "-")[1] || id.Eval != "" || id.Expires-id.Issued > 300 || id.Expires-id.Issued < 290 {
		t.Errorf("the id has %+v", id)
	}
	if all := fmt.Sprint(got.header); strings.Contains(all, user) || got.header.Get("Authorization") != "" || !strings.Contains(got.body, "private") {
		t.Error("the agent got", all, got.body)
	}
	// The agent gets another id for the conversation, and the user got their own back.
	if !strings.Contains(got.body, `"contextId":"`) || strings.Contains(got.body, "order-42") {
		t.Error("the agent got", got.body)
	}

	// A request that's under way when the program is told to stop.
	late := make(chan string, 1)
	go func() {
		c := through(edge)
		c.Timeout = time.Minute
		status, body := to(c, "slow", "POST", "message:send")
		late <- fmt.Sprint(status, " ", body)
	}()
	select {
	case <-router.slow:
	case <-time.After(20 * time.Second):
		t.Fatal("the slow agent gets no message")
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
	for _, secret := range []string{user, header, "private", "ada-id", "It's wrong", controller} {
		if text := counts(); text == "" || strings.Contains(text, secret) {
			t.Errorf("there are no metrics, or they have %.12s", secret)
		}
	}
	if get("/healthz") != 200 || !names() {
		t.Error("it answers nobody while it stops")
	}
	select {
	case err := <-ended:
		t.Error("it ended before the last answer:", err)
	case <-time.After(time.Until(told.Add(drain + 2*time.Second))):
	}
	close(router.answer)
	select {
	case a := <-late:
		if a != `200 {"message":{"messageId":"m1","role":"ROLE_AGENT","parts":[{"text":"hi"}],"contextId":"order-42"}}` {
			t.Error("the request that was under way got", a)
		}
	case <-time.After(5 * time.Second):
		t.Error("the request that was under way got no answer")
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Error("it ended with", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("it doesn't end")
	}
	if d := decisions.String(); !strings.HasPrefix(d, `{"log":"decision",`) || strings.Contains(d, user) {
		t.Error("there's no entry in the decision log")
	}
	for _, line := range strings.Split(log.String(), "\n") {
		if strings.Contains(line, `"level":"ERROR"`) && !strings.Contains(line, "too old") || strings.Contains(line, "forbidden") || strings.Contains(line, "It's wrong") || strings.Contains(line, controller) || strings.Contains(line, user) || strings.Contains(line, "private") || strings.Contains(line, "ada-id") || strings.Contains(line, header) {
			t.Error("the log has", line)
		}
	}
}

// keys writes the public key of the broker and the proxy's own, and gives what the broker opens ids with.
func contextKey(t *testing.T, dir string) string {
	t.Helper()
	file := filepath.Join(dir, "context.key")
	if err := os.WriteFile(file, []byte(strings.Repeat("0a", 32)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func keys(t *testing.T, dir string) (broker, own string, o *requestid.Opener) {
	t.Helper()
	b, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if o, err = requestid.NewOpener([]*ecdh.PrivateKey{b}, []ed25519.PublicKey{public}, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	broker, own = filepath.Join(dir, "broker.pem"), filepath.Join(dir, "own.pem")
	one, err := x509.MarshalPKIXPublicKey(b.PublicKey())
	two, wrong := x509.MarshalPKCS8PrivateKey(private)
	if err := errors.Join(err, wrong, os.WriteFile(broker, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: one}), 0o600),
		os.WriteFile(own, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: two}), 0o600)); err != nil {
		t.Fatal(err)
	}
	return broker, own, o
}

// router plays Substrate's router, and the agents behind it. The agent slow waits for answer.
type router struct {
	address      string
	checks       atomic.Int64
	slow, answer chan struct{}
	delay        time.Duration // of an agent's answer
	mu           sync.Mutex
	got          received
	times        map[string]int // how often each message came, by its text
}

type received struct {
	sandbox, body string
	header        http.Header
}

func (r *router) last() received { r.mu.Lock(); defer r.mu.Unlock(); return r.got }

func newRouter(t *testing.T, pair string, clients *x509.CertPool) *router {
	t.Helper()
	own, err := tls.LoadX509KeyPair(pair, pair)
	if err != nil {
		t.Fatal(err)
	}
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{own}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clients})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	_, port, _ := net.SplitHostPort(l.Addr().String())
	r := &router{address: "localhost:" + port, slow: make(chan struct{}, 1), answer: make(chan struct{}), times: map[string]int{}}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go r.serve(c)
		}
	}()
	return r
}

func (r *router) serve(c net.Conn) {
	defer c.Close()
	in := bufio.NewReader(c)
	q, err := http.ReadRequest(in)
	if err != nil || q.Method != http.MethodConnect {
		return
	}
	sandbox := q.Header.Get("Ate-Target-Actor")
	io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
	for {
		if q, err = http.ReadRequest(in); err != nil {
			return
		}
		body, _ := io.ReadAll(q.Body)
		if q.URL.Path == "/healthz" {
			r.checks.Add(1)
			io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
			continue
		}
		if sandbox == "acme-space/slow" {
			r.slow <- struct{}{}
			<-r.answer
		} else {
			r.mu.Lock()
			r.got = received{sandbox, string(body), q.Header}
			r.times[textOf(body)]++
			delay := r.delay
			r.mu.Unlock()
			time.Sleep(delay)
		}
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 74\r\n\r\n{\"message\":{\"messageId\":\"m1\",\"role\":\"ROLE_AGENT\",\"parts\":[{\"text\":\"hi\"}]}}")
	}
}

func textOf(message []byte) string {
	var m struct {
		Message struct{ Parts []struct{ Text string } }
	}
	if json.Unmarshal(message, &m) != nil || len(m.Message.Parts) == 0 {
		return ""
	}
	return m.Message.Parts[0].Text
}

// signIn writes the records of the Org's sign-in and policy, and gives a user's token for each agent.
func signIn(t *testing.T, issuer string, key *ecdsa.PrivateKey, name string, agents ...string) map[string]string {
	t.Helper()
	org := &v1alpha1.Org{}
	if err := admin.Get(t.Context(), client.ObjectKey{Name: name}, org); err != nil {
		t.Fatal(err)
	}
	uids, roles := map[string]string{}, map[string]any{}
	for _, agent := range agents {
		a := &v1alpha1.Agent{}
		if err := admin.Get(t.Context(), client.ObjectKey{Namespace: name, Name: agent}, a); err != nil {
			t.Fatal(err)
		}
		uids[agent], roles[agent] = string(a.UID), map[string]any{"roles": []string{"support"}}
	}
	policy, err := json.Marshal(map[string]any{"format": 1, "orgUid": org.UID, "hash": "one", "agents": uids, "spec": map[string]any{"agents": roles}})
	if err != nil {
		t.Fatal(err)
	}
	for file, record := range map[string]string{
		"signin-" + name: fmt.Sprintf(`{"format": 1, "orgUid": %q, "issuer": %q, "keys": %q, "algorithms": ["ES256"], "org": {"from": "claims.org", "is": %q}, "user": "claims.sub", "roles": "claims.roles", "person": "true"}`, org.UID, issuer, issuer, name),
		"policy-" + name: string(policy),
	} {
		m := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "loopstrata-system", Name: file}, Data: map[string]string{"record": record}}
		if err := admin.Create(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { admin.Delete(context.Background(), m) })
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: key, KeyID: "one"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	now, tokens := time.Now().Unix(), map[string]string{}
	for _, agent := range agents {
		signed, err := signer.Sign(fmt.Appendf(nil, `{"iss": %q, "aud": %q, "sub": "ada-id", "org": %q, "roles": ["support"], "iat": %d, "exp": %d}`, issuer, name+"-"+agent, name, now, now+600))
		if err != nil {
			t.Fatal(err)
		}
		if tokens[agent], err = signed.CompactSerialize(); err != nil {
			t.Fatal(err)
		}
	}
	return tokens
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
	brokerKey, signingKey, _ := keys(t, dir)
	health := free(t)
	program := filepath.Join(dir, "agent-proxy")
	if out, err := exec.Command("go", "build", "-o", program, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	cmd := exec.Command(program, "--host", "agents.example.net", "--user-address", free(t), "--host-certificate", pair, "--host-key", pair, "--edge-authority", "private", "--broker-key", brokerKey, "--signing-key", signingKey, "--context-key", contextKey(t, dir), "--kubeconfig", kubeconfig, "--controller-address", free(t), "--health-address", health, "--router", "localhost:1", "--certificate", pair, "--router-authorities", pair)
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

func TestTheKeysForIDsAreReadAgain(t *testing.T) {
	dir, log := t.TempDir(), &output{}
	broker, own, one := keys(t, dir)
	s := &sealer{broker: broker, own: own, log: slog.New(slog.NewTextHandler(log, nil))}
	asks := serve.Asks{Sandbox: "space/one", Token: "ada.token", Trace: "abc", Expires: time.Now().Add(time.Minute), Org: "org", Agent: "agent", Policy: "one"}
	opens := func(with *requestid.Opener, what string) {
		t.Helper()
		text, err := s.seal(asks)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := with.Open(text, requestid.Caller{Sandbox: "space/one", Org: "org", Agent: "agent"}, time.Now()); err != nil {
			t.Errorf("%s: %#v", what, err)
		}
	}
	again := func() { s.read = time.Now().Add(-time.Minute) }
	opens(one, "the first keys")
	again()
	opens(one, "the same keys")
	if n := strings.Count(log.String(), "the keys for"); n != 1 {
		t.Error("the same keys are in the log", n, "times")
	}
	_, _, two := keys(t, dir)
	opens(one, "it reads them for each request")
	again()
	opens(two, "the new keys")
	if n := strings.Count(log.String(), "the keys for"); n != 2 {
		t.Error("new keys are in the log", n-1, "times")
	}
	os.WriteFile(own, []byte("half a fi"), 0o600)
	again()
	opens(two, "a file that can't be read")
	if !strings.Contains(log.String(), "can't be read") || strings.Contains(log.String(), "half a fi") {
		t.Error("the log has", log)
	}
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
