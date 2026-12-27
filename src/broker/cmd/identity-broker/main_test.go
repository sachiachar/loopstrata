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
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/go-logr/logr"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/yaml"
	clientscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"loopstrata.org/broker/exchange"
	"loopstrata.org/broker/serve"
	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/routes"
	"loopstrata.org/requestid"
)

const (
	root   = "../../../.."
	traces = "4bf92f3577b34da6a3ce929d0e0e4736"
)

var (
	admin  client.Client // may do everything
	broker *rest.Config  // the broker's own account and rights
	one    *world        // the program, which all tests share
)

// Without KUBEBUILDER_ASSETS, the tests are skipped, but not in CI.
func TestMain(m *testing.M) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CI") != "" {
			fmt.Println("KUBEBUILDER_ASSETS isn't set")
			os.Exit(1)
		}
		fmt.Println("KUBEBUILDER_ASSETS isn't set, so these tests are skipped")
		os.Exit(0)
	}
	ctrl.SetLogger(logr.Discard())
	env := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join(root, "crds")}, ErrorIfCRDPathMissing: true}
	code := 1
	dir, err := os.MkdirTemp("", "broker")
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	if config, err := env.Start(); err != nil {
		fmt.Println("the API server doesn't start:", err)
	} else if err := prepare(config); err != nil {
		fmt.Println("the API server can't be prepared:", err)
	} else if one, err = newWorld(dir); err != nil {
		fmt.Println("the broker doesn't start:", err)
	} else {
		code = m.Run()
		if err := one.end(); err != nil {
			fmt.Println("the broker's end:", err)
			code = 1
		}
	}
	if err := env.Stop(); err != nil {
		fmt.Println("the API server doesn't stop:", err)
		code = 1
	}
	os.RemoveAll(dir)
	os.Exit(code)
}

func prepare(config *rest.Config) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := v1alpha1.AddToScheme(clientscheme.Scheme); err != nil {
		return err
	}
	config = rest.CopyConfig(config)
	config.QPS = -1
	var err error
	if admin, err = client.New(config, client.Options{Scheme: clientscheme.Scheme}); err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(root, "policies", "identity-broker-rights.yaml"))
	if err != nil {
		return err
	}
	defer f.Close()
	for d := yaml.NewYAMLOrJSONDecoder(f, 4096); ; {
		u := &unstructured.Unstructured{}
		if err := d.Decode(&u.Object); err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		if err := admin.Create(ctx, u); err != nil {
			return err
		}
	}
	token := &authenticationv1.TokenRequest{}
	if err := admin.SubResource("token").Create(ctx, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "identity-broker", Namespace: routes.Namespace}}, token); err != nil {
		return err
	}
	broker = &rest.Config{Host: config.Host, BearerToken: token.Status.Token, TLSClientConfig: rest.TLSClientConfig{CAData: config.CAData}}
	return nil
}

// buffer is a log that's read while others write.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) { b.mu.Lock(); defer b.mu.Unlock(); return b.b.Write(p) }
func (b *buffer) String() string              { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

// world is the program, with stand-ins for Substrate's issuer, an identity provider and a gateway.
type world struct {
	address        string // the broker's
	health         string
	client         *http.Client
	substrate      *httptest.Server
	provider       *httptest.Server
	gateway        *httptest.Server
	proofs         *ecdsa.PrivateKey // Substrate's
	key            *ecdh.PublicKey   // the broker's
	proxy          ed25519.PrivateKey
	log, decisions *buffer
	stop           func()
	ended          chan error

	mu        sync.Mutex
	exchanges map[string]int                             // by the agent's client
	answers   map[string]func(jwt map[string]any) string // how the provider answers this client. "" for its usual answer
	calls     map[string][]*http.Request                 // that reached the gateway, by their path
	bodies    map[string][]string
	secrets   []string // that no log may have
}

func newWorld(dir string) (*world, error) {
	w := &world{log: &buffer{}, decisions: &buffer{}, exchanges: map[string]int{}, answers: map[string]func(map[string]any) string{}, calls: map[string][]*http.Request{}, bodies: map[string][]string{}}
	var err error
	if w.proofs, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		return nil, err
	}
	w.substrate = httptest.NewTLSServer(http.HandlerFunc(func(o http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "openid-configuration") {
			fmt.Fprintf(o, `{"issuer": %q, "jwks_uri": %q}`, w.substrate.URL, w.substrate.URL+"/keys")
			return
		}
		json.NewEncoder(o).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: w.proofs.Public(), KeyID: "one", Algorithm: "ES256", Use: "sig"}}})
	}))
	w.provider = httptest.NewTLSServer(http.HandlerFunc(w.exchange))
	w.gateway = httptest.NewTLSServer(http.HandlerFunc(w.serve))

	own, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	w.key = own.PublicKey()
	if _, w.proxy, err = ed25519.GenerateKey(rand.Reader); err != nil {
		return nil, err
	}
	private, _ := x509.MarshalPKCS8PrivateKey(own)
	public, _ := x509.MarshalPKIXPublicKey(w.proxy.Public())
	mine, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	about := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "broker"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	cert, err := x509.CreateCertificate(rand.Reader, about, about, mine.Public(), mine)
	if err != nil {
		return nil, err
	}
	certKey, _ := x509.MarshalPKCS8PrivateKey(mine)
	file := func(name, kind string, der []byte) string {
		path := filepath.Join(dir, name)
		if e := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); e != nil {
			err = e
		}
		return path
	}
	s := settings{namespace: routes.Namespace, address: free(), health: free(), certificate: file("cert", "CERTIFICATE", cert), key: file("cert.key", "PRIVATE KEY", certKey),
		issuer: w.substrate.URL, issuerAuthorities: file("substrate", "CERTIFICATE", w.substrate.Certificate().Raw), audience: "loopstrata-broker",
		authorities: file("others", "CERTIFICATE", w.gateway.Certificate().Raw), brokerKeys: list{file("own", "PRIVATE KEY", private)}, proxyKeys: list{file("proxy", "PUBLIC KEY", public)},
		longest: 5 * time.Minute, exchange: exchange.Settings{Keep: 5 * time.Minute, PerMinute: 30}, serve: serve.Settings{PerSandbox: 10, PerReplica: 40}, bodySizeInMiB: 1, memoryInMiB: 4}
	s.kubeconfig = filepath.Join(dir, "kubeconfig")
	if e := clientcmd.WriteToFile(clientcmdapi.Config{CurrentContext: "c", Contexts: map[string]*clientcmdapi.Context{"c": {Cluster: "c", AuthInfo: "u"}},
		Clusters:  map[string]*clientcmdapi.Cluster{"c": {Server: broker.Host, CertificateAuthorityData: broker.CAData}},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{"u": {Token: broker.BearerToken}}}, s.kubeconfig); e != nil {
		err = e
	}
	if err != nil {
		return nil, err
	}
	w.address, w.health = "https://"+s.address, "http://"+s.health
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}))
	w.client = &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, Timeout: time.Minute}

	ctx, cancel := context.WithCancel(context.Background())
	w.stop, w.ended = cancel, make(chan error, 1)
	go func() { w.ended <- run(ctx, s, slog.New(slog.NewJSONHandler(w.log, nil)), w.decisions) }()
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if a, err := http.Get(w.health + "/readyz"); err == nil {
			a.Body.Close()
			if a.StatusCode == http.StatusOK {
				return w, nil
			}
		}
		select {
		case err := <-w.ended:
			return nil, err
		default:
		}
		if time.Now().After(end) {
			return nil, fmt.Errorf("it isn't ready: %s", w.log)
		}
	}
}

// end stops the program, and searches its logs.
func (w *world) end() error {
	counts := w.metrics()
	w.stop()
	if err := <-w.ended; err != nil {
		return err
	}
	for what, text := range map[string]string{"log": w.log.String(), "decision log": w.decisions.String(), "metrics": counts} {
		if text == "" {
			return fmt.Errorf("the %s is empty", what)
		}
		w.mu.Lock()
		for _, s := range w.secrets {
			if len(s) > 8 && strings.Contains(text, s) {
				return fmt.Errorf("the %s has a secret, which begins with %.12s", what, s)
			}
		}
		w.mu.Unlock()
	}
	return nil
}

func (w *world) metrics() string {
	a, err := http.Get(w.health + "/metrics")
	if err != nil {
		return ""
	}
	defer a.Body.Close()
	b, _ := io.ReadAll(a.Body)
	return string(b)
}

func free() string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// token is a made-up one. Nobody here checks its signature.
func token(claims map[string]any) string {
	b, _ := json.Marshal(claims)
	part := base64.RawURLEncoding.EncodeToString
	return part([]byte(`{"alg":"RS256"}`)) + "." + part(b) + "." + part([]byte(rand.Text()))
}

// exchange is the identity provider's token address, /<org>/token.
func (w *world) exchange(o http.ResponseWriter, r *http.Request) {
	id, secret, _ := r.BasicAuth()
	r.ParseForm()
	w.mu.Lock()
	w.exchanges[id]++
	other := w.answers[id]
	w.mu.Unlock()
	org := strings.Split(r.URL.Path, "/")[1]
	f := r.PostForm
	if secret != "s%2Bcret+of+"+id || f.Get("grant_type") != "exchange" || !strings.HasPrefix(f.Get("scope"), "for ") {
		o.WriteHeader(401)
		fmt.Fprint(o, `{"error":"invalid_client"}`)
		return
	}
	var user map[string]any
	b, _ := base64.RawURLEncoding.DecodeString(strings.Split(f.Get("subject_token"), ".")[1])
	json.Unmarshal(b, &user)
	claims := map[string]any{"iss": w.provider.URL + "/" + org, "aud": strings.TrimPrefix(f.Get("scope"), "for "), "sub": user["sub"], "azp": id, "exp": time.Now().Add(time.Hour).Unix()}
	if other != nil {
		if said := other(claims); said != "" {
			if strings.HasPrefix(said, `{"error"`) {
				o.WriteHeader(400)
			}
			fmt.Fprint(o, said)
			return
		}
	}
	t := token(claims)
	w.hide(t)
	json.NewEncoder(o).Encode(map[string]any{"access_token": t, "expires_in": 3600})
}

func (w *world) hide(s ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.secrets = append(w.secrets, s...)
}

// serve is the gateway. The last part of the path says how it answers.
func (w *world) serve(o http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	w.mu.Lock()
	w.calls[r.URL.Path] = append(w.calls[r.URL.Path], r)
	w.bodies[r.URL.Path] = append(w.bodies[r.URL.Path], string(b))
	w.mu.Unlock()
	h := o.Header()
	h.Set("Content-Type", "application/json")
	parts := strings.Split(r.URL.Path, "/")
	switch parts[3] {
	case "moves":
		h.Set("Location", "https://other.example.net/")
		o.WriteHeader(302)
	case "forbids":
		h.Set("WWW-Authenticate", "Bearer realm=x")
		o.WriteHeader(403)
		fmt.Fprint(o, `{"no":"grant"}`)
	case "breaks":
		fmt.Fprint(o, "the first half")
		http.NewResponseController(o).Flush()
		panic(http.ErrAbortHandler)
	case "thinks": // it begins its answer, and says no more until the call ends
		fmt.Fprint(o, "begin\n")
		http.NewResponseController(o).Flush()
		<-r.Context().Done()
	case "busy":
		h.Set("Retry-After", "7")
		o.WriteHeader(429)
	case "waits": // without a word, until the call ends
		<-r.Context().Done()
	case "streams":
		for i := range 3 {
			fmt.Fprintf(o, "data: %d\n", i)
			http.NewResponseController(o).Flush()
			select {
			case <-time.After(time.Second):
			case <-r.Context().Done():
				return
			}
		}
	default:
		h.Set("Mcp-Session-Id", "a-session")
		h.Set("Set-Cookie", "a=b")
		h.Set("X-Internal", "yes")
		fmt.Fprintf(o, `{"echo":%q}`, b)
	}
}

func (w *world) seen(path string) []*http.Request {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.calls[path])
}

func (w *world) exchanged(client string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.exchanges[client]
}

// place is an Org with two agents, as the controller will write them.
type place struct {
	name string
	r    *routes.Routes
	cm   *corev1.ConfigMap
}

func newPlace(t *testing.T, name string) *place {
	t.Helper()
	issuer := one.provider.URL + "/" + name
	to := func(audience string) routes.Gateway {
		return routes.Gateway{Audience: audience, Requests: drivers.TokenRequests{Address: issuer + "/token",
			User: drivers.TokenRequest{TokenIn: "subject_token", Form: map[string]string{"grant_type": "exchange", "scope": "for " + audience}}}}
	}
	p := &place{name: name, r: &routes.Routes{Format: 1, Org: name, OrgUID: types.UID(name + "-uid"), Space: name + "-space", Issuer: issuer, User: "claims.sub",
		Models: &routes.Models{Gateway: to("models"), Models: map[string]routes.Model{}},
		Tools:  &routes.Tools{Gateway: to("tools"), URL: one.gateway.URL + "/tools/" + name + "/all"},
		Agents: map[string]routes.Agent{"helper": {UID: types.UID(name + "-helper-uid"), Audience: name + "-helper"}, "other": {UID: types.UID(name + "-other-uid"), Audience: name + "-other"}}}}
	for _, m := range []string{"fast", "moves", "forbids", "breaks", "waits", "streams", "thinks", "busy"} {
		p.r.Models.Models[m] = routes.Model{Call: "chat/completions", URL: one.gateway.URL + "/models/" + name + "/" + m + "/v1/chat/completions"}
	}
	create(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}})
	for agent, a := range p.r.Agents {
		create(t, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: routes.Namespace, Name: routes.SecretOf(name, agent), Labels: map[string]string{routes.OwnerLabel: string(a.UID)},
			Annotations: map[string]string{drivers.HostsAnnotation: "127.0.0.1"}}, StringData: map[string]string{"id": "client-" + name + "-" + agent, "secret": "s+cret of client-" + name + "-" + agent}})
	}
	p.cm = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: routes.Namespace, Name: routes.Prefix + name}, Data: map[string]string{routes.Key: p.text()}}
	create(t, p.cm)
	p.eventually(t, 200, "")
	return p
}

func (p *place) text() string { b, _ := json.Marshal(p.r); return string(b) }

func (p *place) client(agent string) string { return "client-" + p.name + "-" + agent }

func (p *place) rewrite(t *testing.T) {
	t.Helper()
	p.cm.Data[routes.Key] = p.text()
	if err := admin.Update(t.Context(), p.cm); err != nil {
		t.Fatal(err)
	}
}

func create(t *testing.T, o client.Object) {
	t.Helper()
	if err := admin.Create(t.Context(), o); err != nil {
		t.Fatal(err)
	}
}

// ask is a call that's good. A test changes it.
type ask struct {
	method, path, body string
	proof              map[string]any
	id                 requestid.ID
	user               map[string]any // the user's token
	edit               func(*http.Request)
	text               func(id string) string // changes the id
}

func (p *place) ask(user string) *ask {
	now := time.Now()
	box := p.r.Space + "/helper--v1-a1b2c3"
	return &ask{method: "POST", path: "/model/chat/completions", body: `{"model": "fast", "messages": [{"content": "what-ada-says"}]}`,
		proof: map[string]any{"iss": one.substrate.URL, "sub": "actor/" + box, "aud": []string{"loopstrata-broker"}, "nbf": now.Add(-time.Minute).Unix(), "exp": now.Add(time.Minute).Unix()},
		user:  map[string]any{"iss": p.r.Issuer, "aud": []string{p.name + "-helper"}, "sub": user, "exp": now.Add(time.Hour).Unix()},
		id:    requestid.ID{Sandbox: box, Trace: traces, Issued: now.Unix(), Expires: now.Unix() + 300, Org: string(p.r.OrgUID), Agent: p.name + "-helper-uid", Policy: "hash-1"}}
}

func (a *ask) send(t *testing.T) (*http.Response, error) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), a.method, one.address+a.path, strings.NewReader(a.body))
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: jose.JSONWebKey{Key: one.proofs, KeyID: "one"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	proof, err := jwt.Signed(signer).Claims(a.proof).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	if a.id.Token == "" {
		a.id.Token = token(a.user)
	}
	with, err := requestid.NewSealer(one.key, one.proxy)
	if err != nil {
		t.Fatal(err)
	}
	id, err := with.Seal(a.id)
	if err != nil {
		t.Fatal(err)
	}
	if a.text != nil {
		id = a.text(id)
	}
	one.hide(proof, a.id.Token, id)
	r.Header.Set("Authorization", "Bearer "+proof)
	r.Header.Set(requestid.Header, id)
	r.Header.Set("Content-Type", "application/json")
	if a.edit != nil {
		a.edit(r)
	}
	return one.client.Do(r)
}

// answer is the status and the whole body.
func (a *ask) answer(t *testing.T) (int, string, http.Header) {
	t.Helper()
	r, err := a.send(t)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return r.StatusCode, string(b), r.Header
}

// eventually waits until a call gets this answer: a change takes a moment to arrive.
func (p *place) eventually(t *testing.T, status int, answer string) {
	t.Helper()
	var s int
	var b string
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if s, b, _ = p.ask("eve").answer(t); s == status && strings.Contains(b, answer) {
			return
		}
	}
	t.Fatalf("the answer is %d %s, and not %d %s", s, b, status, answer)
}

func TestAModelsCall(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "model-call")
	at := "/models/model-call/fast/v1/chat/completions"
	before := len(one.seen(at))
	a := p.ask("ada")
	a.edit = func(r *http.Request) {
		maps.Copy(r.Header, http.Header{"X-Forwarded-For": {"10.0.0.1"}, "Cookie": {"a=b"}, "Accept": {"text/event-stream"}, "X-Request-Id": {"x"}, "User-Agent": {"mine"}})
	}
	status, body, h := a.answer(t)
	if status != 200 || !strings.Contains(body, "what-ada-says") {
		t.Fatalf("the answer is %d %s", status, body)
	}
	if h.Get("Cache-Control") != "no-store" || h.Get("Set-Cookie")+h.Get("X-Internal") != "" || h.Get("Content-Type") != "application/json" {
		t.Errorf("the answer's headers are %v", h)
	}
	calls := one.seen(at)[before:]
	if len(calls) != 1 {
		t.Fatalf("%d calls", len(calls))
	}
	got := calls[0].Header
	var names []string
	for name := range got {
		names = append(names, name)
	}
	slices.Sort(names)
	if want := []string{"Accept", "Authorization", "Content-Length", "Content-Type", "Traceparent", "User-Agent"}; !slices.Equal(names, want) {
		t.Errorf("the gateway got the headers %v, and not %v", names, want)
	}
	if !strings.HasPrefix(got.Get("Traceparent"), "00-"+traces+"-") {
		t.Errorf("the traceparent is %s", got.Get("Traceparent"))
	}
	claims := map[string]any{}
	b, _ := base64.RawURLEncoding.DecodeString(strings.Split(got.Get("Authorization"), ".")[1])
	json.Unmarshal(b, &claims)
	if claims["sub"] != "ada" || claims["azp"] != p.client("helper") || claims["aud"] != "models" {
		t.Errorf("the gateway got a token of %v", claims)
	}
	// With v1/ in the path, and the agent's own traceparent.
	a = p.ask("ada")
	parent := "00-" + traces + "-00f067aa0ba902b7-01"
	a.path, a.edit = "/model/v1/chat/completions", func(r *http.Request) { r.Header.Set("Traceparent", parent) }
	if status, body, _ := a.answer(t); status != 200 {
		t.Errorf("the answer is %d %s", status, body)
	}
	if calls := one.seen(at); calls[len(calls)-1].Header.Get("Traceparent") != parent {
		t.Error("the agent's traceparent didn't arrive")
	}
}

func TestAToolsCall(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "tool-call")
	at := "/tools/tool-call/all"
	for body, long := range map[string]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"files_read"}}`: "true",
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`:                                "",
		`{"jsonrpc":"2.0","id":1,"result":{"method":"tools/call"}}`:                     "",
	} {
		a := p.ask("ada")
		a.path, a.body = "/mcp", body
		a.edit = func(r *http.Request) {
			r.Header.Set("Mcp-Session-Id", "s")
			r.Header.Set("Mcp-Protocol-Version", "2025-06-18")
		}
		status, _, h := a.answer(t)
		if status != 200 || h.Get("Mcp-Session-Id") != "a-session" {
			t.Errorf("%s: %d %v", body, status, h)
		}
		calls := one.seen(at)
		if got := calls[len(calls)-1].Header; got.Get(serve.ToolCall) != long || got.Get("Mcp-Session-Id") != "s" || got.Get("Mcp-Protocol-Version") != "2025-06-18" {
			t.Errorf("%s: the gateway got %v", body, got)
		}
	}
	for _, method := range []string{"GET", "DELETE"} {
		a := p.ask("ada")
		a.method, a.path, a.body = method, "/mcp", ""
		if status, body, _ := a.answer(t); status != 200 {
			t.Errorf("%s: %d %s", method, status, body)
		}
		if calls := one.seen(at); calls[len(calls)-1].Method != method {
			t.Errorf("the gateway didn't get a %s", method)
		}
	}
}

// Each of these fails only one check. The agent never learns which.
func TestWhatIsRefused(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "refusals")
	b := newPlace(t, "refusals-b")
	flip := func(s string, part int) string { // changes one part of an id
		parts := strings.Split(s, ".")
		c := []byte(parts[part])
		c[3] ^= 1
		if part >= 3 && !strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_", rune(c[3])) {
			c[3] = 'B' // not A: that's one of the characters that lead here, and then nothing would change
		}
		parts[part] = string(c)
		return strings.Join(parts, ".")
	}
	header := func(name string, values ...string) func(*ask) {
		return func(a *ask) { a.edit = func(r *http.Request) { r.Header[http.CanonicalHeaderKey(name)] = values } }
	}
	twice := func(name string) func(*ask) {
		return func(a *ask) {
			a.edit = func(r *http.Request) { r.Header[name] = append(r.Header[name], r.Header[name][0]) }
		}
	}
	joined := func(name string) func(*ask) {
		return func(a *ask) {
			a.edit = func(r *http.Request) { r.Header.Set(name, r.Header.Get(name)+", "+r.Header.Get(name)) }
		}
	}
	now := time.Now()
	for what, c := range map[string]struct {
		change func(*ask)
		status int
		answer string
		why    string // in the decision log
	}{
		"no proof":                      {header("Authorization"), 403, "NotSignedIn", "no proof"},
		"the placeholder as a proof":    {header("Authorization", "Bearer none"), 403, "NotSignedIn", "proof's form"},
		"two proofs":                    {twice("Authorization"), 403, "NotSignedIn", "no proof"},
		"two proofs in one header":      {joined("Authorization"), 403, "NotSignedIn", "no proof"},
		"a long proof":                  {header("Authorization", "Bearer "+strings.Repeat("a", 8<<10)), 403, "NotSignedIn", "no proof"},
		"a proof of another issuer":     {func(a *ask) { a.proof["iss"] = "https://idp.example.net" }, 403, "NotSignedIn", "proof's issuer"},
		"a proof for another":           {func(a *ask) { a.proof["aud"] = []string{"another"} }, 403, "NotSignedIn", "proof's audience"},
		"an old proof":                  {func(a *ask) { a.proof["exp"] = now.Unix() - 1 }, 403, "NotSignedIn", "proof's time"},
		"a proof without an end":        {func(a *ask) { delete(a.proof, "exp") }, 403, "NotSignedIn", "proof's time"},
		"an early proof":                {func(a *ask) { a.proof["nbf"] = now.Unix() + 60 }, 403, "NotSignedIn", "proof's time"},
		"a proof of a sandbox's host":   {func(a *ask) { a.proof["sub"] = "worker-for-actor/refusals-space/helper--v1-a1b2c3" }, 403, "NotSignedIn", "proof's subject"},
		"an unknown space":              {func(a *ask) { a.proof["sub"] = "actor/nobody/helper--v1-a1b2c3" }, 403, "NotSignedIn", "sandbox"},
		"an unknown agent":              {func(a *ask) { a.proof["sub"] = "actor/refusals-space/nobody--v1-a1b2c3" }, 403, "NotSignedIn", "sandbox"},
		"a sandbox that isn't ours":     {func(a *ask) { a.proof["sub"] = "actor/refusals-space/helper" }, 403, "NotSignedIn", "sandbox"},
		"another sandbox of the agent":  {func(a *ask) { a.proof["sub"] = "actor/refusals-space/helper--v1-a1b2c3-2" }, 403, "NotSignedIn", "id's sandbox"},
		"another agent's sandbox":       {func(a *ask) { a.proof["sub"] = "actor/refusals-space/other--v1-a1b2c3" }, 403, "NotSignedIn", "id's sandbox"},
		"another Org's sandbox":         {func(a *ask) { a.proof["sub"] = "actor/refusals-b-space/helper--v1-a1b2c3" }, 403, "NotSignedIn", "id's sandbox"},
		"no id":                         {header(requestid.Header), 403, "NotSignedIn", "no id"},
		"two ids":                       {twice(requestid.Header), 403, "NotSignedIn", "no id"},
		"a long id":                     {header(requestid.Header, strings.Repeat("a", 13<<10)), 403, "NotSignedIn", "no id"},
		"an id with another broker's":   {func(a *ask) { a.text = func(s string) string { return flip(s, 1) } }, 403, "NotSignedIn", "id's broker's key"},
		"an id with another proxy's":    {func(a *ask) { a.text = func(s string) string { return flip(s, 2) } }, 403, "NotSignedIn", "id's proxy's key"},
		"a changed id":                  {func(a *ask) { a.text = func(s string) string { return flip(s, 3) } }, 403, "NotSignedIn", "id's signature"},
		"a changed signature":           {func(a *ask) { a.text = func(s string) string { return flip(s, 4) } }, 403, "NotSignedIn", "id's signature"},
		"an id that has expired":        {func(a *ask) { a.id.Issued, a.id.Expires = now.Unix()-100, now.Unix()-1 }, 403, "NotSignedIn", "id's expired"},
		"an id with a long life":        {func(a *ask) { a.id.Expires = a.id.Issued + 301 }, 403, "NotSignedIn", "id's life"},
		"an id of an earlier Org":       {func(a *ask) { a.id.Org = "an-earlier-uid" }, 403, "NotSignedIn", "id's org"},
		"an id of an earlier Agent":     {func(a *ask) { a.id.Agent = "an-earlier-uid" }, 403, "NotSignedIn", "id's agent"},
		"another agent's id":            {func(a *ask) { a.id.Agent = string(p.r.Agents["other"].UID) }, 403, "NotSignedIn", "id's agent"},
		"a user's token of another Org": {func(a *ask) { a.user["iss"] = b.r.Issuer }, 403, "NotSignedIn", "token's issuer"},
		"a user's token for another":    {func(a *ask) { a.user["aud"] = "refusals-other" }, 403, "NotSignedIn", "token's audience"},
		"a user's token that has ended": {func(a *ask) { a.user["exp"] = now.Unix() - 1 }, 403, "NotSignedIn", "token's time"},
		"a user's token without an end": {func(a *ask) { delete(a.user, "exp") }, 403, "NotSignedIn", "token's form"},
		"a user's token without a user": {func(a *ask) { delete(a.user, "sub") }, 403, "NotSignedIn", "token's user"},
		"a user's token that's no JWT":  {func(a *ask) { a.id.Token = "opaque-token-of-ada" }, 403, "NotSignedIn", "token's form"},
		"another trace":                 {header("Traceparent", "00-"+strings.Repeat("a", 32)+"-00f067aa0ba902b7-01"), 400, "BadRequest", ""},
		"a bad traceparent":             {header("Traceparent", "a"), 400, "BadRequest", ""},
		"a header of ours":              {header(serve.ToolCall, "true"), 400, "BadRequest", ""},
		"two content types":             {header("Content-Type", "a/b", "c/d"), 400, "BadRequest", ""},
		"an upgrade":                    {header("Upgrade", "websocket"), 400, "BadRequest", ""},
		"a query":                       {func(a *ask) { a.path += "?a=b" }, 400, "BadRequest", ""},
		"another method":                {func(a *ask) { a.method = "PUT" }, 405, "MethodNotAllowed", ""},
		"a GET for a model":             {func(a *ask) { a.method, a.body = "GET", "" }, 405, "MethodNotAllowed", ""},
		"another path":                  {func(a *ask) { a.path = "/other" }, 404, "NotFound", ""},
		"another format's path":         {func(a *ask) { a.path = "/model/messages" }, 404, "NotFound", ""},
		"a path with dots":              {func(a *ask) { a.path = "/model/x/../chat/completions" }, 404, "NotFound", ""},
		"a path with a coded slash":     {func(a *ask) { a.path = "/model/chat%2Fcompletions" }, 404, "NotFound", ""},
		"the whoami of the test broker": {func(a *ask) { a.path = "/whoami" }, 404, "NotFound", ""},
		"a Model that nobody has":       {func(a *ask) { a.body = `{"model": "slow"}` }, 403, "NotGranted", "model"},
		"a Model's name with a path":    {func(a *ask) { a.body = `{"model": "../refusals-b/fast"}` }, 400, "BadRequest", ""},
		"two Models":                    {func(a *ask) { a.body = `{"model": "fast", "model": "slow"}` }, 400, "BadRequest", ""},
		"no Model":                      {func(a *ask) { a.body = `{"Model": "fast"}` }, 400, "BadRequest", ""},
		"a body that isn't JSON":        {func(a *ask) { a.body = "model=fast" }, 400, "BadRequest", ""},
		"two JSON texts":                {func(a *ask) { a.body = `{"model": "fast"} {"model": "slow"}` }, 400, "BadRequest", ""},
		"a list of MCP requests":        {func(a *ask) { a.path, a.body = "/mcp", `[{"method": "tools/call"}]` }, 400, "BadRequest", ""},
		"null for MCP":                  {func(a *ask) { a.path, a.body = "/mcp", "null" }, 400, "BadRequest", ""},
		"two MCP methods":               {func(a *ask) { a.path, a.body = "/mcp", `{"method": "tools/list", "method": "tools/call"}` }, 400, "BadRequest", ""},
		"a body that's too large":       {func(a *ask) { a.body = `{"model": "fast", "a": "` + strings.Repeat("a", 1<<20) + `"}` }, 413, "TooLarge", ""},
		"a large body without its size": {func(a *ask) {
			a.body = `{"model": "fast", "a": "` + strings.Repeat("a", 1<<20) + `"}`
			a.edit = func(r *http.Request) { r.ContentLength = -1 }
		}, 413, "TooLarge", ""},
		"a gateway that sends elsewhere": {func(a *ask) { a.body = `{"model": "moves"}` }, 502, "NoAnswer", ""},
	} {
		t.Run(what, func(t *testing.T) {
			a := p.ask("ada")
			a.id.JTI = ""
			// The trace finds the entry in the decision log, for the refusals that know it.
			c.change(a)
			from := len(one.decisions.String())
			status, body, _ := a.answer(t)
			if status != c.status || body != `{"error":"`+c.answer+`"}` {
				t.Fatalf("the answer is %d %s", status, body)
			}
			if entry := one.decisions.String()[from:]; c.why != "" && !strings.Contains(entry, fmt.Sprintf(`"reason":%q,"why":%q`, c.answer, c.why)) {
				t.Errorf("the decision log has no such refusal: %s", entry)
			}
		})
	}
	if n := len(one.seen("/models/refusals/fast/v1/chat/completions")); n != 1 {
		t.Errorf("%d calls reached the gateway, and only newPlace's should have", n)
	}
	if n := one.exchanged(p.client("other")) + one.exchanged(b.client("helper")); n != 1 {
		t.Errorf("%d exchanges as others, and only newPlace's should have been", n)
	}
	for line := range strings.Lines(one.decisions.String()) {
		if strings.Contains(line, `"NotSignedIn"`) && (strings.Contains(line, `"user"`) || strings.Contains(line, `"agent"`)) {
			t.Errorf("a refusal without a good proof and id names somebody: %s", line)
		}
	}
}

func TestWhatTheExchangeSays(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		says   func(map[string]any) string
		status int
		answer string
	}{
		"ex-expired":  {func(map[string]any) string { return `{"error":"invalid_grant","error_description":"x"}` }, 403, "NotSignedIn"},
		"ex-client":   {func(map[string]any) string { return `{"error":"unauthorized_client"}` }, 503, "NotReady"},
		"ex-nothing":  {func(map[string]any) string { return `{}` }, 503, "NotReady"},
		"ex-long":     {func(map[string]any) string { return `{"a":"` + strings.Repeat("a", 65<<10) + `"}` }, 503, "NotReady"},
		"ex-opaque":   {func(map[string]any) string { return `{"access_token":"opaque"}` }, 503, "NotReady"},
		"ex-refresh":  {func(c map[string]any) string { return `{"access_token":"` + token(c) + `","refresh_token":"r"}` }, 503, "NotReady"},
		"ex-user":     {func(c map[string]any) string { c["sub"] = "bob"; return "" }, 503, "NotReady"},
		"ex-issuer":   {func(c map[string]any) string { c["iss"] = "https://login.example.net"; return "" }, 503, "NotReady"},
		"ex-audience": {func(c map[string]any) string { c["aud"] = []string{"tools"}; return "" }, 503, "NotReady"},
		"ex-ended":    {func(c map[string]any) string { c["exp"] = time.Now().Unix() - 1; return "" }, 503, "NotReady"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newPlace(t, name)
			one.mu.Lock()
			one.answers[p.client("helper")] = c.says
			one.mu.Unlock()
			if status, body, _ := p.ask("ada").answer(t); status != c.status || body != `{"error":"`+c.answer+`"}` {
				t.Errorf("the answer is %d %s", status, body)
			}
			if n := len(one.seen("/models/" + name + "/fast/v1/chat/completions")); n != 1 {
				t.Errorf("%d calls reached the gateway", n)
			}
		})
	}
}

// The same user's calls share a token, and a gateway's refusal asks for no other.
func TestOneExchangeForManyCalls(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "share")
	before := one.exchanged(p.client("helper"))
	user := token(p.ask("ada").user)
	var all sync.WaitGroup
	for range 10 {
		all.Go(func() {
			a := p.ask("ada")
			a.id.Token = user
			if status, body, _ := a.answer(t); status != 200 {
				t.Errorf("%d %s", status, body)
			}
		})
	}
	all.Wait()
	a := p.ask("ada")
	a.id.Token, a.body = user, `{"model": "forbids"}`
	if status, body, h := a.answer(t); status != 403 || body != `{"no":"grant"}` || h.Get("WWW-Authenticate") != "" {
		t.Errorf("a gateway's refusal arrives as %d %s %v", status, body, h)
	}
	if n := one.exchanged(p.client("helper")) - before; n != 1 {
		t.Errorf("%d exchanges for one token", n)
	}
	// Another audience, another agent and another user each need one of their own.
	a = p.ask("ada")
	a.id.Token, a.path, a.body = user, "/mcp", `{"method": "tools/list"}`
	a.answer(t)
	if n := one.exchanged(p.client("helper")) - before; n != 2 {
		t.Errorf("%d exchanges for two gateways", n)
	}
}

func TestAHold(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "held")
	user := token(p.ask("ada").user)
	call := func(eval string) (int, string) {
		a := p.ask("ada")
		a.id.Token, a.id.Eval = user, eval
		s, b, _ := a.answer(t)
		return s, b
	}
	if s, b := call(""); s != 200 {
		t.Fatal(s, b)
	}
	had := one.exchanged(p.client("helper"))
	hold := func(name string, spec v1alpha1.HoldSpec) *v1alpha1.Hold {
		spec.Reason, spec.By = "a-reason-of-somebody", "ada"
		h := &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: name}, Spec: spec}
		create(t, h)
		return h
	}
	yes := true
	other := hold("other", v1alpha1.HoldSpec{Agent: "other"})
	h := hold("mine", v1alpha1.HoldSpec{Agent: "helper"})
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) { // with ada's token, which is kept until the Hold arrives
		if s, b := call(""); s == 403 && b == `{"error":"Held"}` {
			break
		} else if time.Now().After(end) {
			t.Fatalf("a Hold doesn't stop the agent: %d %s", s, b)
		}
	}
	exchanges := one.exchanged(p.client("helper"))
	if s, b, _ := p.ask("bob").answer(t); s != 403 || one.exchanged(p.client("helper")) != exchanges {
		t.Errorf("a held agent's call gets %d %s, after an exchange", s, b)
	}
	if s, b := call("current"); s != 403 {
		t.Errorf("an Eval of what serves gets %d %s", s, b)
	}
	if s, b := call("candidate"); s != 200 {
		t.Errorf("an Eval of a new revision gets %d %s", s, b)
	}
	if n := one.exchanged(p.client("helper")); n != had+1 {
		t.Errorf("%d exchanges after the Hold, so it kept the token", n-had)
	}
	hold("org", v1alpha1.HoldSpec{Org: &yes})
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if s, _ := call("candidate"); s == 403 {
			break
		} else if time.Now().After(end) {
			t.Fatal("an Eval passes a Hold on the Org")
		}
	}
	if err := admin.DeleteAllOf(t.Context(), &v1alpha1.Hold{}, client.InNamespace(p.name)); err != nil {
		t.Fatal(err)
	}
	p.eventually(t, 200, "")
	_, _ = other, h
	if strings.Contains(one.log.String()+one.decisions.String(), "a-reason-of-somebody") {
		t.Error("a log has a Hold's reason")
	}
}

// A Hold that comes while the token is exchanged stops the call too.
func TestAHoldDuringTheExchange(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "late-hold")
	at := "/models/late-hold/fast/v1/chat/completions"
	before := len(one.seen(at))
	one.mu.Lock()
	one.answers[p.client("helper")] = func(map[string]any) string {
		h := &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: "h"}, Spec: v1alpha1.HoldSpec{Agent: "helper", Reason: "x", By: "x"}}
		if err := admin.Create(context.Background(), h); err != nil {
			t.Error(err)
		}
		for end := time.Now().Add(9 * time.Second); time.Now().Before(end) && !strings.Contains(one.log.String(), `"a Hold applies","org":"late-hold"`); {
			time.Sleep(10 * time.Millisecond)
		}
		return ""
	}
	one.mu.Unlock()
	if s, b, _ := p.ask("ada").answer(t); s != 403 || b != `{"error":"Held"}` || len(one.seen(at)) != before {
		t.Errorf("the answer is %d %s, and the gateway got %d calls", s, b, len(one.seen(at))-before)
	}
}

// The size is refused before the body comes. This one never comes.
func TestALargeBodyIsntAwaited(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "large")
	a := p.ask("ada")
	never, w := io.Pipe()
	defer w.Close()
	a.edit = func(r *http.Request) { r.Body, r.ContentLength = never, 1<<30 }
	began := time.Now()
	if s, b, _ := a.answer(t); s != 413 || time.Since(began) > 5*time.Second {
		t.Errorf("%d %s after %s", s, b, time.Since(began))
	}
}

// Whatever the controller takes away counts for the next call.
func TestTheRoutesChange(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "routes")
	p.r.Audit = true
	p.rewrite(t)
	p.eventually(t, 503, "NotRecorded")
	p.r.Audit = false
	p.r.Models.Requests.Address = strings.Replace(p.r.Models.Requests.Address, "127.0.0.1", "localhost", 1) // the Secret doesn't name it
	p.rewrite(t)
	p.eventually(t, 503, "NotReady")
	p.r.Models.Requests.Address = strings.Replace(p.r.Models.Requests.Address, "localhost", "127.0.0.1", 1)
	p.rewrite(t)
	p.eventually(t, 200, "")

	secret := &corev1.Secret{}
	if err := admin.Get(t.Context(), client.ObjectKey{Namespace: routes.Namespace, Name: "routes--helper"}, secret); err != nil {
		t.Fatal(err)
	}
	secret.Labels[routes.OwnerLabel] = "an-earlier-uid"
	if err := admin.Update(t.Context(), secret); err != nil {
		t.Fatal(err)
	}
	p.eventually(t, 503, "NotReady")
	helper := p.r.Agents["helper"]
	delete(p.r.Agents, "helper")
	p.rewrite(t)
	p.eventually(t, 403, "NotSignedIn")
	p.r.Agents["helper"], p.r.Format = helper, 2
	p.rewrite(t)
	p.eventually(t, 403, "NotSignedIn")
}

// Two Orgs that name one space get nothing: nobody can tell whose the sandbox is.
func TestASpaceOfTwoOrgs(t *testing.T) {
	t.Parallel()
	p, b := newPlace(t, "space-a"), newPlace(t, "space-b")
	b.r.Space = p.r.Space
	b.rewrite(t)
	p.eventually(t, 403, "NotSignedIn")
}

func TestAnAnswerInPieces(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "pieces")
	a := p.ask("ada")
	a.body = `{"model": "streams"}`
	began := time.Now()
	r, err := a.send(t)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	lines := bufio.NewReader(r.Body)
	for i := range 3 {
		if l, err := lines.ReadString('\n'); err != nil || l != fmt.Sprintf("data: %d\n", i) {
			t.Fatal(l, err)
		}
		if at := time.Since(began); at > time.Duration(i)*time.Second+800*time.Millisecond {
			t.Errorf("piece %d came after %s", i, at)
		}
	}
	// One that breaks off must not look like the end.
	a = p.ask("ada")
	a.body = `{"model": "breaks"}`
	if r, err = a.send(t); err == nil {
		defer r.Body.Close()
		if b, err := io.ReadAll(r.Body); err == nil {
			t.Errorf("half an answer looks whole: %s", b)
		}
	}
}

// A gateway that says nothing holds a call until its id expires, and no longer.
func TestACallEndsWithItsID(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "ends")
	for model, want := range map[string]int{"waits": 502, "streams": 200} {
		a := p.ask("ada")
		a.body, a.id.Expires = `{"model": "`+model+`"}`, time.Now().Unix()+2
		began := time.Now()
		r, err := a.send(t)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.ReadAll(r.Body)
		r.Body.Close()
		if took := time.Since(began); r.StatusCode != want || took > 2500*time.Millisecond || (model == "streams") != (err != nil) {
			t.Errorf("%s: %d after %s, %v", model, r.StatusCode, took, err)
		}
	}
}

// An agent that goes away ends its call at the gateway, and gives its place back.
func TestTheLimits(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "limits")
	user := token(p.ask("ada").user)
	ctx, leave := context.WithCancel(t.Context())
	var all sync.WaitGroup
	for range 10 {
		a := p.ask("ada")
		a.id.Token, a.body = user, `{"model": "waits"}`
		a.edit = func(r *http.Request) { *r = *r.WithContext(ctx) }
		all.Go(func() {
			if r, err := a.send(t); err == nil {
				r.Body.Close()
			}
		})
	}
	at := "/models/limits/waits/v1/chat/completions"
	for end := time.Now().Add(20 * time.Second); len(one.seen(at)) < 10; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d calls wait at the gateway", len(one.seen(at)))
		}
	}
	p.eventually(t, 429, `{"error":"LimitReached"}`)
	a := p.ask("ada") // another sandbox of the same agent
	a.id.Sandbox += "-2"
	a.proof["sub"] = "actor/" + a.id.Sandbox
	if s, b, _ := a.answer(t); s != 200 {
		t.Errorf("another sandbox gets %d %s", s, b)
	}
	leave()
	all.Wait()
	for _, r := range one.seen(at) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Fatal("a call goes on at the gateway, though its agent went away")
		}
	}
	p.eventually(t, 200, "")

	// The exchanges of a minute.
	s := 0
	for range 40 {
		if s, _, _ = p.ask("ada").answer(t); s != 200 { // each has a new token
			break
		}
	}
	if s != 429 {
		t.Errorf("after 40 exchanges, the answer is %d", s)
	}
}

// A body counts until the answer ends, since the broker still holds it. The limit for all is 4 MiB here, and an Org gets 2.
func TestABodyCountsUntilTheAnswerEnds(t *testing.T) {
	p, other := newPlace(t, "p-bodies"), newPlace(t, "p-bodies-other")
	large := func() *ask {
		a := p.ask("ada")
		a.body = `{"model": "thinks", "x": "` + strings.Repeat("a", 900<<10) + `"}`
		return a
	}
	var open []*http.Response
	for range 2 {
		a := large()
		r, err := a.send(t)
		if err != nil || r.StatusCode != 200 {
			t.Fatalf("%v, %v", r, err)
		}
		open = append(open, r)
	}
	a := large()
	if s, x, _ := a.answer(t); s != 429 || x != `{"error":"LimitReached"}` {
		t.Errorf("a third body: %d %s", s, x)
	}
	if s, x, _ := other.ask("bob").answer(t); s != 200 {
		t.Errorf("another Org: %d %s", s, x)
	}
	for _, r := range open {
		r.Body.Close()
	}
	p.eventually(t, 200, "")
}

// Calls of one Org that say no length and send nothing leave room for another Org.
func TestCallsThatSendNothingStopOnlyTheirOrg(t *testing.T) {
	p, other := newPlace(t, "p-silent"), newPlace(t, "p-silent-other")
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	for range 4 {
		a := p.ask("ada")
		a.edit = func(r *http.Request) {
			*r = *r.WithContext(ctx)
			body, _ := io.Pipe()
			r.Body, r.ContentLength = body, -1
		}
		go func() {
			if r, err := a.send(t); err == nil {
				r.Body.Close()
			}
		}()
	}
	p.eventually(t, 429, `{"error":"LimitReached"}`)
	if s, x, _ := other.ask("bob").answer(t); s != 200 {
		t.Errorf("another Org: %d %s", s, x)
	}
}

func TestAnAgentReadsHowLongToWait(t *testing.T) {
	a := newPlace(t, "p-busy").ask("ada")
	a.body = `{"model": "busy"}`
	r, err := a.send(t)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if r.StatusCode != 429 || r.Header.Get("Retry-After") != "7" {
		t.Errorf("%d, Retry-After %q", r.StatusCode, r.Header.Get("Retry-After"))
	}
}

// The other tests run with these rights, so none is missing. None is too wide either.
func TestTheBrokerMayNotDoMore(t *testing.T) {
	t.Parallel()
	c, err := client.New(broker, client.Options{Scheme: clientscheme.Scheme})
	if err != nil {
		t.Fatal(err)
	}
	p := newPlace(t, "rights")
	ctx := t.Context()
	for what, err := range map[string]error{
		"read an Org's Secrets":    c.List(ctx, &corev1.SecretList{}, client.InNamespace(p.name)),
		"read the controller's":    c.List(ctx, &corev1.SecretList{}, client.InNamespace("loopstrata-system")),
		"read Agents":              c.List(ctx, &v1alpha1.AgentList{}),
		"read Orgs":                c.List(ctx, &v1alpha1.OrgList{}),
		"change the routes":        c.Update(ctx, p.cm.DeepCopy()),
		"make a Secret":            c.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: routes.Namespace, Name: "mine"}}),
		"make a Hold":              c.Create(ctx, &v1alpha1.Hold{ObjectMeta: metav1.ObjectMeta{Namespace: p.name, Name: "h"}, Spec: v1alpha1.HoldSpec{Agent: "helper", Reason: "x", By: "x"}}),
		"delete an agent's Secret": c.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: routes.Namespace, Name: "rights--helper"}}),
	} {
		if !apierrors.IsForbidden(err) {
			t.Errorf("it may %s: %v", what, err)
		}
	}
}

// The metrics count each answer and each exchange. They name only an Org and an agent of a good proof.
func TestTheMetrics(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "metrics")
	has := func(lines ...string) {
		t.Helper()
		for _, line := range lines {
			for end := time.Now().Add(5 * time.Second); !strings.Contains(one.metrics(), "\n"+line+"\n"); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(end) {
					t.Errorf("the metrics don't have %s", line)
					break
				}
			}
		}
	}
	calls := func(gateway, answer, status string) string {
		return fmt.Sprintf(`loopstrata_broker_calls_total{agent="helper",answer=%q,gateway=%q,org="metrics",status=%q} 1`, answer, gateway, status)
	}
	sends := func(change func(*ask)) {
		t.Helper()
		a := p.ask("ada-of-metrics")
		change(a)
		if r, err := a.send(t); err == nil {
			io.Copy(io.Discard, r.Body)
			r.Body.Close()
		}
	}
	for _, name := range []string{"forbids", "breaks", "moves", "made-up-model"} {
		sends(func(a *ask) { a.body = `{"model": "` + name + `"}` })
	}
	sends(func(a *ask) { a.path, a.body = "/mcp", `{"method": "tools/list"}` })
	sends(func(a *ask) { a.id.Issued, a.id.Expires = a.id.Issued-100, a.id.Issued-1 })
	sends(func(a *ask) { a.proof["sub"] = "actor/made-up-space/made-up-agent--v1-a1b2c3" })
	sends(func(a *ask) { a.path = "/made-up-path" })
	has(calls("models", "Passed", "4xx"), calls("models", "BrokeOff", ""), calls("models", "NoAnswer", "5xx"), calls("models", "NotGranted", "4xx"),
		calls("tools", "Passed", "2xx"), calls("models", "NotSignedIn", "4xx"),
		`loopstrata_broker_refusals_total{answer="NotGranted",org="metrics",why="model"} 1`,
		`loopstrata_broker_refusals_total{answer="NoAnswer",org="metrics",why="a redirect"} 1`,
		`loopstrata_broker_calls_under_way{org="metrics"} 0`, "loopstrata_broker_calls_under_way_limit 40", "loopstrata_broker_proof_keys_ready 1")

	a := p.ask("ada-of-metrics") // it has a place until its answer ends
	a.body = `{"model": "thinks"}`
	r, err := a.send(t)
	if err != nil {
		t.Fatal(err)
	}
	has(`loopstrata_broker_calls_under_way{org="metrics"} 1`)
	r.Body.Close()
	has(`loopstrata_broker_calls_under_way{org="metrics"} 0`)

	one.mu.Lock()
	one.answers[p.client("helper")] = func(map[string]any) string { return `{"error":"invalid_grant"}` }
	one.mu.Unlock()
	sends(func(*ask) {})
	has(`loopstrata_broker_exchanges_total{answer="NotSignedIn",org="metrics"} 1`)
	text := one.metrics()
	for _, name := range []string{`loopstrata_broker_exchanges_total{answer="Exchanged",org="metrics"} `, `loopstrata_broker_added_seconds_count{gateway="tools"} `,
		"loopstrata_broker_view_age_seconds ", "go_goroutines "} {
		if !strings.Contains(text, "\n"+name) {
			t.Error("the metrics have no", name)
		}
	}
	for _, secret := range []string{"made-up", "of-metrics", "a1b2c3", traces, "metrics-space"} {
		if strings.Contains(text, secret) {
			t.Error("the metrics have", secret)
		}
	}
	a = p.ask("ada-of-metrics")
	a.method, a.path, a.body = "GET", "/metrics", ""
	if status, _, _ := a.answer(t); status != 404 {
		t.Error("the agents' port answers /metrics with", status)
	}
}
