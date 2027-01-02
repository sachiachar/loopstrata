//go:debug x509usefallbackroots=1

// Package try runs the controller with the driver against a real Langfuse. tests/langfuse/run.sh sets it up. Without it, the test is skipped.
//
// The API server is real too, with the controller's own rights. Only the identity provider, the gateways and the sandboxes are stand-ins.
package try

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/traces/langfuse"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/testcluster"
)

var (
	cluster *testcluster.Cluster

	control = os.Getenv("LANGFUSE_CONTROL")
	address = "http://127.0.0.1:" + os.Getenv("PORT")
)

func TestMain(m *testing.M) {
	if control == "" {
		fmt.Println("LANGFUSE_CONTROL isn't set, so nothing is tested with a real Langfuse: run tests/langfuse/run.sh")
		os.Exit(0)
	}
	testcluster.Main(m, &cluster)
}

// --- the stand-ins ---

// What isn't written here isn't called.
type standIn struct {
	drivers.Identity
	sandboxDriver
}

// A field with the name Sandboxes would hide the method Sandboxes.
type sandboxDriver = drivers.Sandboxes

var (
	_ drivers.Identity  = standIn{}
	_ drivers.Sandboxes = standIn{}
)

func (standIn) Hosts(drivers.Provider) []string               { return nil }
func (standIn) Check(context.Context, drivers.Provider) error { return nil }
func (standIn) KeepOrg(_ context.Context, _ drivers.Provider, o drivers.Org, _ []string) (string, error) {
	return o.Name, nil
}
func (standIn) SignIn(drivers.Provider, drivers.Org, string) (drivers.SignIn, error) {
	return drivers.SignIn{Issuer: "https://login.example.net"}, nil
}
func (standIn) KeepSpace(_ context.Context, _ drivers.Provider, o drivers.Org) (string, error) {
	return o.Marked(), nil
}
func (standIn) LetRead(context.Context, drivers.Provider, string, string) error { return nil }

// --- Langfuse ---

// langfuseDoes starts or stops Langfuse, with tests/langfuse/control.sh: up, stop or start.
func langfuseDoes(t *testing.T, action, project string) {
	t.Helper()
	if out, err := exec.Command(control, action, project).CombinedOutput(); err != nil {
		t.Fatalf("control.sh %s: %v %s", action, err, out)
	}
}

// send makes a call, and gives the status and the answer.
func send(t *testing.T, by *http.Client, method, path string, header http.Header, body []byte) (int, []byte) {
	t.Helper()
	r, err := http.NewRequest(method, address+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header = header
	a, err := by.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	text, _ := io.ReadAll(a.Body)
	return a.StatusCode, text
}

func asJSON(more ...string) http.Header {
	h := http.Header{"Content-Type": {"application/json"}}
	for i := 0; i < len(more); i += 2 {
		h.Set(more[i], more[i+1])
	}
	return h
}

type key struct{ public, secret string }

func (k key) header() string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(k.public+":"+k.secret))
}

// started waits until Langfuse answers.
func started(t *testing.T) {
	t.Helper()
	for began := time.Now(); ; time.Sleep(time.Second) {
		if a, err := http.Get(address + "/api/public/ready"); err == nil {
			a.Body.Close()
			if a.StatusCode == http.StatusOK {
				break
			}
		}
		if time.Since(began) > 4*time.Minute {
			t.Fatal("Langfuse doesn't start")
		}
	}
}

// admin signs in as a person does.
func admin(t *testing.T) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	var csrf struct {
		Token string `json:"csrfToken"`
	}
	_, text := send(t, c, http.MethodGet, "/api/auth/csrf", http.Header{}, nil)
	if err := json.Unmarshal(text, &csrf); err != nil {
		t.Fatal(err)
	}
	form := url.Values{"csrfToken": {csrf.Token}, "email": {"admin@example.net"}, "password": {os.Getenv("ADMIN")}, "json": {"true"}, "callbackUrl": {address}}
	if status, _ := send(t, c, http.MethodPost, "/api/auth/callback/credentials", http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}, []byte(form.Encode())); status != http.StatusOK {
		t.Fatalf("the admin can't sign in: %d", status)
	}
	return c
}

// newKey makes a key of a project, with the call that the page for it makes. Without a role, it has all rights.
func newKey(t *testing.T, by *http.Client, project, role string) key {
	t.Helper()
	ask := map[string]any{"projectId": project, "name": "try"}
	if role != "" {
		ask["role"] = role
	}
	body, _ := json.Marshal(map[string]any{"json": ask})
	status, text := send(t, by, http.MethodPost, "/api/trpc/projectApiKeys.create", asJSON(), body)
	var got struct {
		Result struct {
			Data struct {
				JSON struct{ PublicKey, SecretKey string }
			}
		}
	}
	if err := json.Unmarshal(text, &got); status != http.StatusOK || err != nil || got.Result.Data.JSON.SecretKey == "" {
		t.Fatalf("Langfuse makes no key: %d", status)
	}
	return key{got.Result.Data.JSON.PublicKey, got.Result.Data.JSON.SecretKey}
}

// newProject makes another project in the same Langfuse, as a person can. Langfuse chooses its id.
func newProject(t *testing.T, by *http.Client, organization string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"json": map[string]any{"orgId": organization, "name": "another"}})
	status, text := send(t, by, http.MethodPost, "/api/trpc/projects.create", asJSON(), body)
	var got struct {
		Result struct {
			Data struct{ JSON struct{ ID string } }
		}
	}
	if err := json.Unmarshal(text, &got); status != http.StatusOK || err != nil || got.Result.Data.JSON.ID == "" {
		t.Fatalf("Langfuse makes no project: %d %s", status, text)
	}
	return got.Result.Data.JSON.ID
}

func random(n int) string { b := make([]byte, n); _, _ = rand.Read(b); return hex.EncodeToString(b) }

// --- the cluster ---

func putCredential(t *testing.T, name, hosts string, k key) {
	t.Helper()
	create(t, cluster.Admin, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testcluster.Namespace, Annotations: map[string]string{drivers.HostsAnnotation: hosts}},
		Data: map[string][]byte{"public-key": []byte(k.public), "secret-key": []byte(k.secret), "client-id": []byte("x"), "client-secret": []byte("x"), "deploy-key": []byte("x")}})
}

func create(t *testing.T, by client.Client, o client.Object) {
	t.Helper()
	if err := by.Create(t.Context(), o); err != nil {
		t.Fatal(err)
	}
}

func change[T v1alpha1.Object](t *testing.T, o T, how func(T)) {
	t.Helper()
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if err := cluster.Git.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
			return err
		}
		how(o)
		return cluster.Git.Update(t.Context(), o)
	}); err != nil {
		t.Fatal(err)
	}
}

// is waits until a condition is so for the newest spec, and prints it. A trace store that comes back or gets its key is seen after a minute, or a little more.
func is(t *testing.T, o v1alpha1.Object, condition, is, reason string) string {
	t.Helper()
	last := ""
	for began := time.Now(); time.Since(began) < 100*time.Second; time.Sleep(100 * time.Millisecond) {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
			t.Fatal(err)
		}
		for _, c := range o.Head().Conditions {
			if c.Type != condition {
				continue
			}
			last = fmt.Sprintf("%s: %s %s %s %s", o.GetName(), c.Type, c.Status, c.Reason, c.Message)
			if strings.Contains(last, "sk-lf-") {
				t.Fatal("shows a key")
			}
			if c.Status == is && c.Reason == reason && c.ObservedGeneration == o.GetGeneration() {
				t.Log(last)
				return c.Message
			}
		}
	}
	for _, c := range o.Head().Conditions { // the cause can be in a step before
		t.Logf("%s: %s %s %s", c.Type, c.Status, c.Reason, c.Message)
	}
	t.Fatalf("not %s %s %s: %s", condition, is, reason, last)
	return ""
}

func secretOf(t *testing.T, org string) *corev1.Secret {
	t.Helper()
	s := &corev1.Secret{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: org, Name: "traces"}, s); apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		t.Fatal(err)
	}
	return s
}

// keyOf waits until the Org's Secret has the key, and gives the Secret. After the Platform's key changes, the condition of the Org's last
// run can still show for a moment, while the controller has already taken the old Secret away.
func keyOf(t *testing.T, org string, want key) *corev1.Secret {
	t.Helper()
	for began := time.Now(); time.Since(began) < 100*time.Second; time.Sleep(100 * time.Millisecond) {
		if s := secretOf(t, org); s != nil && headerIn(s) == want.header() {
			return s
		}
	}
	t.Fatalf("%s has no Secret with the key", org)
	return nil
}

// --- the test ---

// The controller's loops, with a real Langfuse: an Org's key can send a trace and can't read it. Wrong keys are refused, and a Langfuse
// that stops and comes back is noticed.
//
// Rule: docs/CONTROLLER.md#the-key-for-traces
func TestWithARealLangfuse(t *testing.T) {
	// The API takes http only for a Service in the cluster, so https is in front. In a cluster, the program trusts the system's authorities. Here
	// this certificate takes their place, and the driver stays as New makes it.
	to, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	front := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(to))
	defer front.Close()
	trusted := x509.NewCertPool()
	trusted.AddCert(front.Certificate())
	gateway := gatewayFront(t)
	trusted.AddCert(gateway.Certificate())
	x509.SetFallbackRoots(trusted)

	putCredential(t, "any", "stand-in.example.net", key{"x", "x"})
	tracing := func(credential string) *v1alpha1.TraceStore {
		return &v1alpha1.TraceStore{Driver: "langfuse", URL: front.URL, Credential: &v1alpha1.Secret{Name: credential}}
	}
	platform := &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.PlatformSpec{
		Use: v1alpha1.PlatformUse{Identity: "login", Models: "gateway"},
		Providers: map[string]v1alpha1.Provider{
			"login":   {Driver: "keycloak", URL: "https://stand-in.example.net", Credential: &v1alpha1.Secret{Name: "any"}},
			"gateway": {Driver: "agentgateway", URL: "https://stand-in.example.net"},
		}}}
	create(t, cluster.Git, platform)
	acme := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "acme"}, Spec: v1alpha1.OrgSpec{Roles: []string{"a"}, Traces: tracing("application")}}
	create(t, cluster.Git, acme)

	// What a person does: Langfuse with the Org's uid in the project's id, and a key made in its pages.
	project := langfuse.ProjectID(drivers.Org{Name: acme.Name, UID: acme.UID})
	langfuseDoes(t, "up", project)
	started(t)
	person := admin(t)
	application, all := newKey(t, person, project, "APPLICATION"), newKey(t, person, project, "")
	host := "127.0.0.1"
	putCredential(t, "application", host, application)
	putCredential(t, "all", host, all)
	putCredential(t, "viewer", host, newKey(t, person, project, "VIEWER"))
	putCredential(t, "wrong", host, key{application.public, "sk-lf-00000000-0000-4000-8000-000000000000"})
	putCredential(t, "elsewhere", "langfuse.example.net", application)
	putCredential(t, "another", host, newKey(t, person, newProject(t, person, project), "APPLICATION"))

	cluster.Start(t, drivers.Set{"keycloak": standIn{}, "agentgateway": standIn{}, "substrate": standIn{}, "langfuse": langfuse.New()}, loops.Platform, loops.Org)
	is(t, platform, "Reachable", "True", "Reachable")
	is(t, acme, "TracesReady", "True", "TracesReady")
	is(t, acme, "Ready", "True", "Ready")
	if acme.Status.Scopes["traces"] != project {
		t.Errorf("its status: %v", acme.Status.Scopes)
	}

	t.Run("the Org's Secret sends a trace, and can't read it", func(t *testing.T) {
		s := secretOf(t, acme.Name)
		if s == nil || s.Annotations[drivers.HostsAnnotation] != host || len(s.Data) != 1 {
			t.Fatal("it has no Secret, or a wrong one")
		}
		header, trace, now := headerIn(s), random(16), time.Now()
		span := map[string]any{"traceId": trace, "spanId": random(8), "name": "try", "kind": 1, "startTimeUnixNano": fmt.Sprint(now.Add(-time.Second).UnixNano()), "endTimeUnixNano": fmt.Sprint(now.UnixNano())}
		body, _ := json.Marshal(map[string]any{"resourceSpans": []any{map[string]any{"scopeSpans": []any{map[string]any{"spans": []any{span}}}}}})
		if status, _ := send(t, http.DefaultClient, http.MethodPost, "/api/public/otel/v1/traces", asJSON("Authorization", header, "x-langfuse-ingestion-version", "4"), body); status != http.StatusOK {
			t.Fatalf("Langfuse doesn't take the trace: %d", status)
		}
		read := "/api/public/v2/observations?traceId=" + trace + "&fromStartTime=" + url.QueryEscape(now.Add(-time.Hour).UTC().Format(time.RFC3339))
		for began := time.Now(); ; time.Sleep(time.Second) {
			if status, text := send(t, http.DefaultClient, http.MethodGet, read, http.Header{"Authorization": {all.header()}}, nil); status == http.StatusOK && strings.Contains(string(text), trace) {
				t.Logf("a key with all rights reads it after %s", time.Since(began).Round(time.Second))
				break
			}
			if time.Since(began) > time.Minute {
				t.Fatal("the trace never came")
			}
		}
		if status, text := send(t, http.DefaultClient, http.MethodGet, read, http.Header{"Authorization": {header}}, nil); status != http.StatusForbidden || strings.Contains(string(text), trace) {
			t.Errorf("the Org's key reads it: %d", status)
		}
	})

	// The controller isn't in this one: the gateway is on this computer, with http, which the API refuses.
	t.Run("a key that can read, behind a gateway", func(t *testing.T) {
		open := false
		proxy := httputil.NewSingleHostReverseProxy(to)
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if call := r.Method + " " + r.URL.Path; !open && call != "POST /api/public/otel/v1/traces" && call != "GET /api/public/projects" {
				http.NotFound(w, r)
				return
			}
			proxy.ServeHTTP(w, r)
		}))
		defer gateway.Close()
		p := drivers.Provider{Name: "tracing", URL: gateway.URL,
			Credential: drivers.NewCredential(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "all", Annotations: map[string]string{drivers.HostsAnnotation: host}},
				Data: map[string][]byte{"public-key": []byte(all.public), "secret-key": []byte(all.secret)}})}
		org := drivers.Org{Name: acme.Name, UID: acme.UID}
		if got, err := langfuse.New().KeepProject(t.Context(), p, org); err != nil || !got.WriteOnly || !got.ByAddress {
			t.Errorf("closed: %v", err)
		}
		open = true
		_, err := langfuse.New().KeepProject(t.Context(), p, org)
		if e, ok := errors.AsType[*drivers.Error](err); !ok || e.Reason != "KeyCanRead" {
			t.Errorf("open: %v", err)
		} else if n := strings.Count(e.Message, " /api/public/") - 2; n != 8 { // it ends with the two calls to let through
			// A try that Langfuse itself refuses would prove nothing of a gateway.
			t.Errorf("Langfuse answers %d of the 8 tries: %v", n, err)
		}
		t.Log(err)
	})

	use := func(credential string) {
		t.Helper()
		change(t, acme, func(o *v1alpha1.Org) { o.Spec.Traces = tracing(credential) })
	}
	for _, c := range []struct{ credential, reason string }{
		{"all", "KeyCanRead"},
		{"viewer", "KeyCanRead"},
		{"another", "NotOurs"},
	} {
		t.Run("the key "+c.credential, func(t *testing.T) {
			// From a good key each time, so that nothing of the case before is taken for this one's.
			use(c.credential)
			m := is(t, acme, "TracesReady", "False", c.reason)
			if c.reason == "NotOurs" && !strings.Contains(m, project) {
				t.Error("it doesn't say which id the project must have")
			}
			if secretOf(t, acme.Name) != nil {
				t.Error("the Org has a key that no agent may use")
			}
			use("application")
			is(t, acme, "TracesReady", "True", "TracesReady")
		})
	}
	for _, c := range []struct{ credential, reason string }{
		{"wrong", "Refused"},
		{"elsewhere", "HostNotAllowed"},
	} {
		t.Run("the key "+c.credential, func(t *testing.T) {
			use(c.credential)
			is(t, acme, "TracesReady", "False", c.reason)
		})
	}

	t.Run("the right key again", func(t *testing.T) {
		use("application")
		is(t, acme, "TracesReady", "True", "TracesReady")
		keyOf(t, acme.Name, application)
	})

	// Langfuse makes the project of its settings at each start, if it isn't there. So it can have one for each Org.
	t.Run("another Org in the same Langfuse", func(t *testing.T) {
		globex := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "globex"}, Spec: v1alpha1.OrgSpec{Roles: []string{"a"}, Traces: tracing("globex")}}
		create(t, cluster.Git, globex)
		second := langfuse.ProjectID(drivers.Org{Name: globex.Name, UID: globex.UID})
		langfuseDoes(t, "up", second)
		started(t)
		putCredential(t, "globex", host, newKey(t, admin(t), second, "APPLICATION"))
		is(t, globex, "TracesReady", "True", "TracesReady")
		is(t, acme, "TracesReady", "True", "TracesReady")
		mine, theirs := secretOf(t, acme.Name), secretOf(t, globex.Name)
		if globex.Status.Scopes["traces"] != second || acme.Status.Scopes["traces"] != project || mine == nil || theirs == nil || headerIn(mine) == headerIn(theirs) {
			t.Error("the two Orgs don't have a project and a key each")
		}
		// Each with the other's key.
		keys := func(ofAcme, ofGlobex string) {
			change(t, acme, func(o *v1alpha1.Org) { o.Spec.Traces = tracing(ofAcme) })
			change(t, globex, func(o *v1alpha1.Org) { o.Spec.Traces = tracing(ofGlobex) })
		}
		keys("globex", "application")
		is(t, globex, "TracesReady", "False", "NotOurs")
		is(t, acme, "TracesReady", "False", "NotOurs")
		if secretOf(t, acme.Name) != nil || secretOf(t, globex.Name) != nil {
			t.Error("an Org has the other's key")
		}
		keys("application", "globex")
		is(t, globex, "Ready", "True", "Ready")
		is(t, acme, "Ready", "True", "Ready")
	})

	t.Run("Langfuse stops, and comes back", func(t *testing.T) {
		langfuseDoes(t, "stop", project)
		change(t, acme, func(o *v1alpha1.Org) { o.Spec.DisplayName = "Look again now, and not in 10 minutes" })
		is(t, acme, "TracesReady", "False", "NoAnswer")
		if secretOf(t, acme.Name) == nil || acme.Status.Scopes["traces"] != project {
			t.Error("the key or the project's name is gone")
		}
		langfuseDoes(t, "start", project)
		is(t, acme, "TracesReady", "True", "TracesReady")
	})

	t.Run("an Org without a trace store", func(t *testing.T) {
		change(t, acme, func(o *v1alpha1.Org) { o.Spec.Traces = nil })
		is(t, acme, "TracesReady", "True", "TracesReady")
		if secretOf(t, acme.Name) != nil || acme.Status.Scopes["traces"] != "" {
			t.Error("the key or the project's name is still there")
		}
	})

	t.Run("the script's key, behind agentgateway", func(t *testing.T) {
		if os.Getenv("LANGFUSE_WHERE") != "cluster" {
			t.Skip("only with run.sh --cluster")
		}
		withTheScript(t, front.URL, strings.Replace(gateway.URL, "127.0.0.1", "localhost", 1))
	})
}

// gatewayFront is https in front of the gateway, which control.sh puts on PORT+1. Its certificate is for localhost.
func gatewayFront(t *testing.T) *httptest.Server {
	t.Helper()
	port, err := strconv.Atoi(os.Getenv("PORT"))
	if err != nil {
		t.Fatal(err)
	}
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	about := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign}
	made, err := x509.CreateCertificate(rand.Reader, about, about, private.Public(), private)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", port+1)}))
	s.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{made}, PrivateKey: private}}}
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

// withTheScript is all that new-key.sh is for: Langfuse makes a new Org's project and key from its Secret, the controller proves the gateway,
// and the Org gets the key. Nobody makes a key by hand.
func withTheScript(t *testing.T, inside, outside string) {
	org := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "initech"}, Spec: v1alpha1.OrgSpec{Roles: []string{"a"}}}
	create(t, cluster.Git, org)
	create(t, cluster.Admin, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "langfuse-initech"}})
	first := newKeyByScript(t, org.Name, outside, "langfuse-init", "traces-initech")
	langfuseDoes(t, "route", "closed")
	use := func(credential string) {
		change(t, org, func(o *v1alpha1.Org) {
			o.Spec.Traces = &v1alpha1.TraceStore{Driver: "langfuse", URL: outside, Credential: &v1alpha1.Secret{Name: credential}}
		})
	}
	use("traces-initech")
	is(t, org, "TracesReady", "True", "TracesReady")
	header := headerIn(keyOf(t, org.Name, first))
	if id := langfuse.ProjectID(drivers.Org{Name: org.Name, UID: org.UID}); org.Status.Scopes["traces"] != id {
		t.Errorf("its project is %q", org.Status.Scopes["traces"])
	}

	// What an agent does, at the gateway: it sends a trace, and tries to read it. The key itself could read it.
	trusting := &http.Client{Timeout: 20 * time.Second}
	at := func(address, method, path string, body []byte) (int, string) {
		t.Helper()
		r, err := http.NewRequest(method, address+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header = asJSON("Authorization", header, "x-langfuse-ingestion-version", "4")
		a, err := trusting.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Body.Close()
		text, _ := io.ReadAll(a.Body)
		return a.StatusCode, string(text)
	}
	trace, now := random(16), time.Now()
	body, _ := json.Marshal(map[string]any{"resourceSpans": []any{map[string]any{"scopeSpans": []any{map[string]any{"spans": []any{map[string]any{"traceId": trace, "spanId": random(8), "name": "try",
		"kind": 1, "startTimeUnixNano": fmt.Sprint(now.Add(-time.Second).UnixNano()), "endTimeUnixNano": fmt.Sprint(now.UnixNano())}}}}}}})
	if status, _ := at(outside, http.MethodPost, "/api/public/otel/v1/traces", body); status != http.StatusOK {
		t.Fatalf("the gateway doesn't take the trace: %d", status)
	}
	read := "/api/public/v2/observations?limit=100&fromStartTime=" + url.QueryEscape(now.Add(-time.Hour).UTC().Format(time.RFC3339))
	for began := time.Now(); ; time.Sleep(time.Second) {
		if status, text := at(inside, http.MethodGet, read, nil); status == http.StatusOK && strings.Contains(text, trace) {
			var all struct{ Data []any }
			if err := json.Unmarshal([]byte(text), &all); err != nil || len(all.Data) != 1 {
				t.Errorf("the project has %d observations, and only one was sent", len(all.Data))
			}
			break
		}
		if time.Since(began) > time.Minute {
			t.Fatal("the trace never came")
		}
	}
	if status, text := at(outside, http.MethodGet, read, nil); status != http.StatusNotFound || strings.Contains(text, trace) {
		t.Errorf("the gateway lets a read through: %d", status)
	}

	// Nobody tells the controller of a change at the gateway.
	for _, c := range []struct{ route, reason string }{{"open", "KeyCanRead"}, {"none", "Refused"}} {
		langfuseDoes(t, "route", c.route)
		began := time.Now()
		is(t, org, "TracesReady", "False", c.reason)
		t.Logf("route %s: found after %s", c.route, time.Since(began).Round(time.Second))
		if secretOf(t, org.Name) != nil {
			t.Error("the Org still has the key")
		}
		langfuseDoes(t, "route", "closed")
		is(t, org, "TracesReady", "True", "TracesReady")
		keyOf(t, org.Name, first)
	}

	// Another key. The one before goes on until a person deletes it.
	second := newKeyByScript(t, org.Name, outside, "langfuse-init-2", "traces-initech-2")
	if first == second {
		t.Fatal("it's the same key")
	}
	use("traces-initech-2")
	keyOf(t, org.Name, second)
	is(t, org, "TracesReady", "True", "TracesReady")
	if status, _ := at(inside, http.MethodGet, "/api/public/projects", nil); status != http.StatusOK {
		t.Errorf("the key before gets %d", status)
	}
}

// newKeyByScript runs new-key.sh on the API server here, gives Langfuse its Secret, and starts it again.
func newKeyByScript(t *testing.T, org, outside, init, name string) key {
	t.Helper()
	dir, c := t.TempDir(), cluster.AdminConfig
	config, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "Config", "current-context": "here",
		"clusters": []any{map[string]any{"name": "here", "cluster": map[string]any{"server": "https://" + strings.TrimPrefix(c.Host, "https://"), "certificate-authority-data": c.CAData}}},
		"users":    []any{map[string]any{"name": "here", "user": map[string]any{"client-certificate-data": c.CertData, "client-key-data": c.KeyData}}},
		"contexts": []any{map[string]any{"name": "here", "context": map[string]any{"cluster": "here", "user": "here"}}}})
	if err := os.WriteFile(filepath.Join(dir, "config"), config, 0o600); err != nil {
		t.Fatal(err)
	}
	script := exec.Command(filepath.Join(testcluster.Root(), "src/controller/drivers/traces/langfuse/new-key.sh"), "--org", org, "--namespace", "langfuse-"+org,
		"--url", outside, "--init-secret", init, "--secret", name)
	// Never the kubeconfig of run.sh: that's another cluster.
	script.Env = []string{"PATH=" + os.Getenv("KUBEBUILDER_ASSETS") + ":" + os.Getenv("PATH"), "HOME=" + dir, "KUBECONFIG=" + filepath.Join(dir, "config")}
	if out, err := script.CombinedOutput(); err != nil || strings.Contains(string(out), "sk-lf-") {
		t.Fatalf("new-key.sh: %v", err)
	}
	made := &corev1.Secret{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: "langfuse-" + org, Name: init}, made); err != nil {
		t.Fatal(err)
	}
	var lines strings.Builder
	for k, v := range made.Data {
		fmt.Fprintf(&lines, "%s=%s\n", k, v)
	}
	give := exec.Command(control, "key", init)
	give.Stdin = strings.NewReader(lines.String())
	if out, err := give.CombinedOutput(); err != nil {
		t.Fatalf("control.sh key: %v %s", err, out)
	}
	started(t)
	return key{string(made.Data["LANGFUSE_INIT_PROJECT_PUBLIC_KEY"]), string(made.Data["LANGFUSE_INIT_PROJECT_SECRET_KEY"])}
}

// headerIn is the header Authorization in an Org's Secret for traces. Its key there has the store's host too.
func headerIn(s *corev1.Secret) string {
	for key, value := range s.Data {
		if strings.HasPrefix(key, "Authorization.") {
			return string(value)
		}
	}
	return ""
}
