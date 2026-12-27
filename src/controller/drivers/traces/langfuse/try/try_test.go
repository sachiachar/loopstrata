//go:debug x509usefallbackroots=1

// Package try runs the controller with the driver against a real Langfuse. tests/langfuse/run.sh sets it up. Without it, the test is skipped.
//
// The API server is real too, with the controller's own rights. Only the identity provider, the gateways and the sandboxes are stand-ins.
package try

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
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
	drivers.Sandboxes
}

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

// is waits until a condition is so for the newest spec, and prints it. A provider that comes back is seen after a minute at most.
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
	x509.SetFallbackRoots(trusted)

	putCredential(t, "any", "stand-in.example.net", key{"x", "x"})
	tracing := func(credential string) v1alpha1.Provider {
		return v1alpha1.Provider{Driver: "langfuse", URL: front.URL, Credential: &v1alpha1.Secret{Name: credential}}
	}
	platform := &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.PlatformSpec{
		Use: v1alpha1.PlatformUse{Identity: "login", Models: "gateway"},
		Providers: map[string]v1alpha1.Provider{
			"login":   {Driver: "keycloak", URL: "https://stand-in.example.net", Credential: &v1alpha1.Secret{Name: "any"}},
			"gateway": {Driver: "agentgateway", URL: "https://stand-in.example.net"},
			"tracing": tracing("application"),
		}}}
	create(t, cluster.Git, platform)
	acme := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "acme"}, Spec: v1alpha1.OrgSpec{Roles: []string{"a"}, Use: &v1alpha1.OrgUse{Traces: "tracing"}}}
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

	use := func(credential string) {
		t.Helper()
		change(t, platform, func(p *v1alpha1.Platform) { p.Spec.Providers["tracing"] = tracing(credential) })
	}
	for _, c := range []struct{ credential, reason string }{
		{"all", "KeyCanRead"},
		{"viewer", "KeyCanRead"},
		{"another", "NotOurs"},
	} {
		t.Run("the key "+c.credential, func(t *testing.T) {
			// From a good key each time, so that nothing of the case before is taken for this one's.
			use(c.credential)
			is(t, platform, "Reachable", "True", "Reachable")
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
	for _, c := range []struct{ credential, condition, reason string }{
		{"wrong", "Reachable", "Refused"},
		{"elsewhere", "ConfigValid", "HostNotAllowed"},
	} {
		t.Run("the key "+c.credential, func(t *testing.T) {
			use(c.credential)
			is(t, platform, c.condition, "False", c.reason)
		})
	}

	t.Run("the right key again", func(t *testing.T) {
		use("application")
		is(t, acme, "TracesReady", "True", "TracesReady")
		keyOf(t, acme.Name, application)
	})

	// Langfuse makes the project of its settings at each start, if it isn't there. So it can have one for each Org.
	t.Run("another Org in the same Langfuse", func(t *testing.T) {
		globex := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "globex"}, Spec: v1alpha1.OrgSpec{Roles: []string{"a"}, Use: &v1alpha1.OrgUse{Traces: "tracing-globex"}}}
		create(t, cluster.Git, globex)
		second := langfuse.ProjectID(drivers.Org{Name: globex.Name, UID: globex.UID})
		langfuseDoes(t, "up", second)
		started(t)
		putCredential(t, "globex", host, newKey(t, admin(t), second, "APPLICATION"))
		change(t, platform, func(p *v1alpha1.Platform) { p.Spec.Providers["tracing-globex"] = tracing("globex") })
		is(t, globex, "TracesReady", "True", "TracesReady")
		is(t, acme, "TracesReady", "True", "TracesReady")
		mine, theirs := secretOf(t, acme.Name), secretOf(t, globex.Name)
		if globex.Status.Scopes["traces"] != second || acme.Status.Scopes["traces"] != project || mine == nil || theirs == nil || headerIn(mine) == headerIn(theirs) {
			t.Error("the two Orgs don't have a project and a key each")
		}
		// Each with the other's key.
		change(t, platform, func(p *v1alpha1.Platform) {
			p.Spec.Providers["tracing"], p.Spec.Providers["tracing-globex"] = tracing("globex"), tracing("application")
		})
		is(t, globex, "TracesReady", "False", "NotOurs")
		is(t, acme, "TracesReady", "False", "NotOurs")
		if secretOf(t, acme.Name) != nil || secretOf(t, globex.Name) != nil {
			t.Error("an Org has the other's key")
		}
		change(t, platform, func(p *v1alpha1.Platform) {
			p.Spec.Providers["tracing"], p.Spec.Providers["tracing-globex"] = tracing("application"), tracing("globex")
		})
		is(t, globex, "Ready", "True", "Ready")
		is(t, acme, "Ready", "True", "Ready")
	})

	t.Run("Langfuse stops, and comes back", func(t *testing.T) {
		langfuseDoes(t, "stop", project)
		is(t, platform, "Reachable", "False", "NoAnswer")
		is(t, acme, "TracesReady", "False", "NoAnswer")
		if secretOf(t, acme.Name) == nil || acme.Status.Scopes["traces"] != project {
			t.Error("the key or the project's name is gone")
		}
		langfuseDoes(t, "start", project)
		is(t, acme, "TracesReady", "True", "TracesReady")
	})

	t.Run("an Org without a trace store", func(t *testing.T) {
		change(t, acme, func(o *v1alpha1.Org) { o.Spec.Use = nil })
		is(t, acme, "TracesReady", "True", "TracesReady")
		if secretOf(t, acme.Name) != nil || acme.Status.Scopes["traces"] != "" {
			t.Error("the key or the project's name is still there")
		}
	})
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
