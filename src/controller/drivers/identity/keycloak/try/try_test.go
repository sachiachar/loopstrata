//go:debug x509usefallbackroots=1

// Package try runs the controller with the driver against a real Keycloak. tests/keycloak/run.sh starts one and sets it up. Without it, the
// test is skipped.
//
// The API server is real too, with the controller's own rights. Only the gateways and the sandboxes are stand-ins.
package try

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"cel.dev/cel-go/cel"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/identity/keycloak"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/testcluster"
)

var (
	cluster *testcluster.Cluster

	address, container = os.Getenv("KEYCLOAK_URL"), os.Getenv("KEYCLOAK_CONTAINER")
	password, secret   = os.Getenv("KEYCLOAK_ADMIN_PASSWORD"), os.Getenv("KEYCLOAK_CLIENT_SECRET")
)

const (
	controller = "loopstrata-controller"
	mark       = "loopstrata.org/owner"
)

func TestMain(m *testing.M) {
	if address == "" {
		fmt.Println("KEYCLOAK_URL isn't set, so nothing is tested with a real Keycloak: run tests/keycloak/run.sh")
		os.Exit(0)
	}
	testcluster.Main(m, &cluster)
}

// --- the stand-ins ---

type gateway struct{}

func (gateway) Hosts(drivers.Provider) []string               { return nil }
func (gateway) Check(context.Context, drivers.Provider) error { return nil }

// What isn't written here isn't called.
type sandboxes struct{ drivers.Sandboxes }

func (sandboxes) Hosts(drivers.Provider) []string               { return nil }
func (sandboxes) Check(context.Context, drivers.Provider) error { return nil }
func (sandboxes) KeepSpace(_ context.Context, _ drivers.Provider, o drivers.Org) (string, error) {
	return o.Marked(), nil
}
func (sandboxes) LetRead(context.Context, drivers.Provider, string, string) error { return nil }

// --- Keycloak's own admin, who sees everything ---

func send(t *testing.T, r *http.Request, into any) int {
	t.Helper()
	a, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Body.Close()
	text, _ := io.ReadAll(a.Body)
	if into != nil && a.StatusCode == http.StatusOK {
		if err := json.Unmarshal(text, into); err != nil {
			t.Fatal(err)
		}
	}
	return a.StatusCode
}

func root(t *testing.T, method, path string, body, into any) int {
	t.Helper()
	var got struct {
		Token string `json:"access_token"`
	}
	form := url.Values{"grant_type": {"password"}, "client_id": {"admin-cli"}, "username": {"root"}, "password": {password}}
	r, _ := http.NewRequest(http.MethodPost, address+"/realms/master/protocol/openid-connect/token", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if status := send(t, r, &got); status != http.StatusOK {
		t.Fatalf("the admin can't sign in: %d", status)
	}
	text, _ := json.Marshal(body)
	r, _ = http.NewRequest(method, address+"/admin"+path, bytes.NewReader(text))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+got.Token)
	return send(t, r, into)
}

func must(t *testing.T, status, want int) {
	t.Helper()
	if status != want {
		t.Fatalf("Keycloak's status is %d, and not %d", status, want)
	}
}

// realm is all of a realm that the admin sees, and its roles.
func realm(t *testing.T, name string) (all map[string]any, roles []string) {
	t.Helper()
	must(t, root(t, http.MethodGet, "/realms/"+name, nil, &all), http.StatusOK)
	var found []struct{ Name string }
	must(t, root(t, http.MethodGet, "/realms/"+name+"/roles", nil, &found), http.StatusOK)
	for _, r := range found {
		roles = append(roles, r.Name)
	}
	slices.Sort(roles)
	return all, roles
}

func markOf(all map[string]any) any { return all["attributes"].(map[string]any)[mark] }

func withBuiltIn(realm string, roles ...string) []string {
	return slices.Sorted(slices.Values(append(roles, "offline_access", "uma_authorization", "default-roles-"+realm)))
}

func wants(t *testing.T, name string, o *v1alpha1.Org, roles ...string) map[string]any {
	t.Helper()
	all, got := realm(t, name)
	if markOf(all) != string(o.UID) || !slices.Equal(got, withBuiltIn(name, roles...)) {
		t.Errorf("realm %s: mark %v, roles %v", name, markOf(all), got)
	}
	return all
}

// limitedClient is one like the controller's, but for the role or the scope.
func limitedClient(t *testing.T, name string, role, scope bool) {
	t.Helper()
	must(t, root(t, http.MethodPost, "/realms/master/clients", map[string]any{"clientId": name, "secret": secret, "publicClient": false, "serviceAccountsEnabled": true}, nil), http.StatusCreated)
	var found []struct{ ID, Name string }
	must(t, root(t, http.MethodGet, "/realms/master/clients?clientId="+name, nil, &found), http.StatusOK)
	of := "/realms/master/clients/" + found[0].ID
	if role {
		var account struct{ ID string }
		var create map[string]any
		must(t, root(t, http.MethodGet, of+"/service-account-user", nil, &account), http.StatusOK)
		must(t, root(t, http.MethodGet, "/realms/master/roles/create-realm", nil, &create), http.StatusOK)
		must(t, root(t, http.MethodPost, "/realms/master/users/"+account.ID+"/role-mappings/realm", []any{create}, nil), http.StatusNoContent)
	}
	if scope {
		must(t, root(t, http.MethodGet, "/realms/master/client-scopes", nil, &found), http.StatusOK)
		for _, s := range found {
			if s.Name == "kc-admin-api" {
				must(t, root(t, http.MethodPut, of+"/default-client-scopes/"+s.ID, nil, nil), http.StatusNoContent)
			}
		}
	}
}

// rights gives the controller's client all rights over a realm, as it has over those that it made.
func rights(t *testing.T, realm string) {
	t.Helper()
	var clients []struct{ ID string }
	var account struct{ ID string }
	var all []map[string]any
	must(t, root(t, http.MethodGet, "/realms/master/clients?clientId="+controller, nil, &clients), http.StatusOK)
	must(t, root(t, http.MethodGet, "/realms/master/clients/"+clients[0].ID+"/service-account-user", nil, &account), http.StatusOK)
	must(t, root(t, http.MethodGet, "/realms/master/clients?clientId="+realm+"-realm", nil, &clients), http.StatusOK)
	must(t, root(t, http.MethodGet, "/realms/master/clients/"+clients[0].ID+"/roles", nil, &all), http.StatusOK)
	must(t, root(t, http.MethodPost, "/realms/master/users/"+account.ID+"/role-mappings/clients/"+clients[0].ID, all, nil), http.StatusNoContent)
}

func docker(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("docker", append(args, container)...).CombinedOutput(); err != nil {
		t.Fatalf("docker %v: %v %s", args, err, out)
	}
}

// --- the cluster ---

func credential(name, hosts, id, secret string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testcluster.Namespace, Annotations: map[string]string{drivers.HostsAnnotation: hosts}},
		Data: map[string][]byte{"client-id": []byte(id), "client-secret": []byte(secret), "deploy-key": []byte("x")}}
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

func lookAgain(t *testing.T, o *v1alpha1.Org) {
	t.Helper()
	change(t, o, func(o *v1alpha1.Org) { o.Spec.DisplayName = "at " + time.Now().String() })
}

// is waits until a condition is so for the newest spec, and prints it. A provider that comes back is seen after a minute at most.
func is(t *testing.T, o v1alpha1.Object, condition, is, reason string) {
	t.Helper()
	last, began := "", time.Now()
	for ; time.Since(began) < 100*time.Second; time.Sleep(100 * time.Millisecond) {
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
			t.Fatal(err)
		}
		for _, c := range o.Head().Conditions {
			if c.Type != condition {
				continue
			}
			last = fmt.Sprintf("%s: %s %s %s %s", o.GetName(), c.Type, c.Status, c.Reason, c.Message)
			if strings.Contains(last, secret) {
				t.Fatal("shows the credential")
			}
			if c.Status == is && c.Reason == reason && c.ObservedGeneration == o.GetGeneration() {
				t.Logf("after %.1f s, %s", time.Since(began).Seconds(), last)
				return
			}
		}
	}
	t.Fatalf("it says %q, and not %s %s %s", last, condition, is, reason)
}

// --- tokens ---

// signIn checks real tokens as agent-proxy must, with nothing but the record that the controller wrote.
func signIn(t *testing.T, acme *v1alpha1.Org) {
	cm := &corev1.ConfigMap{}
	if err := cluster.Admin.Get(t.Context(), client.ObjectKey{Namespace: testcluster.Namespace, Name: "signin-acme"}, cm); err != nil {
		t.Fatal(err)
	}
	var how struct {
		OrgUID string
		drivers.SignIn
	}
	if err := json.Unmarshal([]byte(cm.Data["record"]), &how); err != nil || how.OrgUID != string(acme.UID) {
		t.Fatalf("%v, %s", err, cm.Data["record"])
	}
	get := func(address string, into any) {
		t.Helper()
		r, _ := http.NewRequest(http.MethodGet, address, nil)
		must(t, send(t, r, into), http.StatusOK)
	}
	var says struct {
		Issuer string
		Keys   string `json:"jwks_uri"`
	}
	get(how.Issuer+"/.well-known/openid-configuration", &says)
	if says.Issuer != how.Issuer || says.Keys != how.Keys {
		t.Errorf("Keycloak says %+v, and the record %+v", says, how)
	}
	var keys struct {
		Keys []struct{ Kid, Alg, N, E string }
	}
	get(how.Keys, &keys)

	// A front end's client, a person, and a person whose name looks like a client's account.
	must(t, root(t, http.MethodPost, "/realms/acme/clients", map[string]any{"clientId": "try", "secret": secret, "publicClient": false,
		"serviceAccountsEnabled": true, "directAccessGrantsEnabled": true}, nil), http.StatusCreated)
	var role map[string]any
	must(t, root(t, http.MethodGet, "/realms/acme/roles/customer", nil, &role), http.StatusOK)
	person := func(name string) {
		must(t, root(t, http.MethodPost, "/realms/acme/users", map[string]any{"username": name, "enabled": true, "firstName": "A", "lastName": "B", "email": name + "@example.net",
			"credentials": []any{map[string]any{"type": "password", "value": password}}}, nil), http.StatusCreated)
		var found []struct{ ID string }
		must(t, root(t, http.MethodGet, "/realms/acme/users?exact=true&username="+name, nil, &found), http.StatusOK)
		must(t, root(t, http.MethodPost, "/realms/acme/users/"+found[0].ID+"/role-mappings/realm", []any{role}, nil), http.StatusNoContent)
	}
	person("ada")
	person("service-account-ben")

	env, err := cel.NewEnv(cel.Variable("claims", cel.MapType(cel.StringType, cel.DynType)))
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		form   url.Values
		person bool
	}{
		"a person": {url.Values{"grant_type": {"password"}, "username": {"ada"}, "password": {password}}, true},
		"a person with the name of a client's account": {url.Values{"grant_type": {"password"}, "username": {"service-account-ben"}, "password": {password}}, false},
		"a client for itself":                          {url.Values{"grant_type": {"client_credentials"}}, false},
	} {
		c.form.Set("client_id", "try")
		c.form.Set("client_secret", secret)
		var got struct {
			Token string `json:"access_token"`
		}
		r, _ := http.NewRequest(http.MethodPost, how.Issuer+"/protocol/openid-connect/token", strings.NewReader(c.form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		must(t, send(t, r, &got), http.StatusOK)
		parts := strings.Split(got.Token, ".")
		var head struct{ Alg, Kid string }
		var claims map[string]any
		decode := func(part string) []byte {
			b, err := base64.RawURLEncoding.DecodeString(part)
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		if err := errors.Join(json.Unmarshal(decode(parts[0]), &head), json.Unmarshal(decode(parts[1]), &claims)); err != nil {
			t.Fatal(err)
		}
		signed := false
		sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
		for _, k := range keys.Keys {
			if k.Kid == head.Kid && k.Alg == head.Alg {
				key := &rsa.PublicKey{N: new(big.Int).SetBytes(decode(k.N)), E: int(new(big.Int).SetBytes(decode(k.E)).Int64())}
				signed = rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], decode(parts[2])) == nil
			}
		}
		if !signed || !slices.Contains(how.Algorithms, head.Alg) || claims["iss"] != how.Issuer {
			t.Errorf("%s: signed %v, with %s, by %v", name, signed, head.Alg, claims["iss"])
		}
		gives := func(expression string) any {
			ast, issues := env.Compile(expression)
			if issues.Err() != nil {
				t.Fatal(issues.Err())
			}
			program, err := env.Program(ast)
			if err != nil {
				t.Fatal(err)
			}
			out, _, err := program.Eval(map[string]any{"claims": claims})
			if err != nil {
				t.Fatalf("%s: %s: %v", name, expression, err)
			}
			return out.Value()
		}
		if gives(how.Org.From) != how.Org.Is || gives(how.User) == "" || gives(how.Person) != c.person {
			t.Errorf("%s: Org %v, user %v, a person %v", name, gives(how.Org.From), gives(how.User), gives(how.Person))
		}
		if c.person && gives("'customer' in "+how.Roles) != true {
			t.Errorf("%s: roles %v", name, gives(how.Roles))
		}
		t.Logf("%s: a person %v. The token has %d bytes, and lives for %v s", name, gives(how.Person), len(got.Token), claims["exp"].(float64)-claims["iat"].(float64))
	}
}

// --- the test ---

// This runs the controller's loops with a real Keycloak. Each Org gets its own realm and roles, and each Agent its own client. Realms
// and clients of somebody else stay as they are.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestWithARealKeycloak(t *testing.T) {
	err := keycloak.New().Check(t.Context(), drivers.Provider{URL: address, Credential: drivers.NewCredential(credential("x", "127.0.0.1", controller, secret))})
	if e, ok := errors.AsType[*drivers.Error](err); !ok || e.Reason != "Refused" || !strings.Contains(e.Message, "certificate") {
		t.Fatalf("a certificate that nobody trusts: %v", err)
	}
	// In a cluster, the program trusts the system's authorities. Here this one takes their place, and the driver stays as New makes it.
	pem, err := os.ReadFile(os.Getenv("KEYCLOAK_CERTIFICATE"))
	if err != nil {
		t.Fatal(err)
	}
	trusted := x509.NewCertPool()
	trusted.AppendCertsFromPEM(pem)
	x509.SetFallbackRoots(trusted)

	create(t, cluster.Admin, credential("gateway", "gateway.example.net", "x", "x"))
	create(t, cluster.Admin, credential("wrong", "127.0.0.1", controller, "not-it"))
	create(t, cluster.Admin, credential("no-host", "auth.example.net", controller, secret))
	create(t, cluster.Admin, credential("right", "127.0.0.1", controller, secret))
	akamai := v1alpha1.Provider{Driver: "akamai-ai-api-manager", URL: "https://gateway.example.net", Credential: &v1alpha1.Secret{Name: "gateway"}, Config: map[string]any{"project": "p"}}
	platform := &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.PlatformSpec{
		Use: v1alpha1.PlatformUse{Identity: "login", Models: "shared"},
		Providers: map[string]v1alpha1.Provider{
			"login":  {Driver: "keycloak", URL: address, Credential: &v1alpha1.Secret{Name: "wrong"}},
			"shared": akamai, "of-acme": akamai, "of-birch": akamai, "of-cedar": akamai,
		}}}
	create(t, cluster.Git, platform)
	signInWith := func(name string) func(*v1alpha1.Platform) {
		return func(p *v1alpha1.Platform) {
			login := p.Spec.Providers["login"]
			login.Credential = &v1alpha1.Secret{Name: name}
			p.Spec.Providers["login"] = login
		}
	}
	org := func(name, models string, roles ...string) *v1alpha1.Org {
		o := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.OrgSpec{Roles: roles, Use: &v1alpha1.OrgUse{Models: models}}}
		create(t, cluster.Git, o)
		return o
	}
	cluster.Start(t, drivers.Set{"keycloak": keycloak.New(), "akamai-ai-api-manager": gateway{}, "substrate": sandboxes{}}, loops.All...)
	step := func(name string, do func(*testing.T)) {
		if !t.Run(name, do) {
			t.FailNow()
		}
	}
	var acme *v1alpha1.Org

	step("a wrong secret, and a host that its Secret doesn't name", func(t *testing.T) {
		is(t, platform, "Reachable", "False", "Refused")
		acme = org("acme", "of-acme", "customer", "team/support")
		is(t, acme, "IdentityReady", "False", "NoAnswer")
		change(t, platform, signInWith("no-host"))
		is(t, platform, "ConfigValid", "False", "HostNotAllowed")
		must(t, root(t, http.MethodGet, "/realms/acme", nil, nil), http.StatusNotFound)
	})

	step("an Org gets its realm", func(t *testing.T) {
		change(t, platform, signInWith("right"))
		is(t, platform, "Reachable", "True", "Reachable")
		is(t, acme, "IdentityReady", "True", "IdentityReady")
		is(t, acme, "Ready", "True", "Ready")
		all := wants(t, "acme", acme, "customer", "team/support")
		if acme.Status.Scopes["identity"] != "acme" || all["registrationAllowed"] != false || all["bruteForceProtected"] != true || all["sslRequired"] != "external" || all["enabled"] != true {
			t.Errorf("%v, %v", acme.Status.Scopes, all)
		}
	})

	step("its roles change", func(t *testing.T) {
		must(t, root(t, http.MethodPost, "/realms/acme/roles", map[string]any{"name": "by/hand"}, nil), http.StatusCreated)
		must(t, root(t, http.MethodPut, "/realms/acme", map[string]any{"bruteForceProtected": false}, nil), http.StatusNoContent)
		change(t, acme, func(o *v1alpha1.Org) { o.Spec.Roles = []string{"customer", "auditor"} })
		is(t, acme, "IdentityReady", "True", "IdentityReady")
		if all := wants(t, "acme", acme, "customer", "auditor"); all["bruteForceProtected"] != false {
			t.Error("the controller changed a setting that the realm's admin had changed")
		}
	})

	step("the record says how to check a token of the Org's users", func(t *testing.T) { signIn(t, acme) })

	step("a realm that the server's admin made", func(t *testing.T) {
		must(t, root(t, http.MethodPost, "/realms", map[string]any{"realm": "birch", "enabled": true, "roles": map[string]any{"realm": []any{map[string]any{"name": "theirs"}}}}, nil), http.StatusCreated)
		before, roles := realm(t, "birch")
		birch := org("birch", "of-birch", "customer")
		is(t, birch, "IdentityReady", "False", "NotOurs")
		after, now := realm(t, "birch")
		if !reflect.DeepEqual(before, after) || !slices.Equal(roles, now) || birch.Status.Scopes["identity"] != "" {
			t.Errorf("changed it: %v, %v", after, now)
		}
	})

	step("a person gives that realm to the Org", func(t *testing.T) {
		birch := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "birch"}}
		lookAgain(t, birch)
		must(t, root(t, http.MethodPut, "/realms/birch", map[string]any{"attributes": map[string]string{mark: string(birch.UID)}}, nil), http.StatusNoContent)
		lookAgain(t, birch)
		is(t, birch, "IdentityReady", "False", "NotOurs") // the mark alone isn't enough: the controller can't see it
		rights(t, "birch")
		lookAgain(t, birch)
		is(t, birch, "IdentityReady", "True", "IdentityReady")
		wants(t, "birch", birch, "customer")
	})

	step("a realm that the controller made, with another mark", func(t *testing.T) {
		set := func(to string) {
			must(t, root(t, http.MethodPut, "/realms/acme", map[string]any{"attributes": map[string]string{mark: to}}, nil), http.StatusNoContent)
		}
		set("another-uid")
		change(t, acme, func(o *v1alpha1.Org) { o.Spec.Roles = []string{"customer"} })
		is(t, acme, "IdentityReady", "False", "NotOurs")
		if all, roles := realm(t, "acme"); markOf(all) != "another-uid" || !slices.Equal(roles, withBuiltIn("acme", "customer", "auditor")) {
			t.Errorf("changed it: %v, %v", markOf(all), roles)
		}
		set(string(acme.UID))
		lookAgain(t, acme)
		is(t, acme, "IdentityReady", "True", "IdentityReady")
		wants(t, "acme", acme, "customer")
	})

	step("an Org behind a shared gateway", func(t *testing.T) {
		shares := org("shares", "", "customer")
		is(t, shares, "IdentityReady", "False", "TokensNotAccepted")
		must(t, root(t, http.MethodGet, "/realms/shares", nil, nil), http.StatusNotFound)
	})

	step("Keycloak stops, and comes back", func(t *testing.T) {
		docker(t, "stop")
		is(t, platform, "Reachable", "False", "NoAnswer")
		lookAgain(t, acme)
		is(t, acme, "IdentityReady", "False", "NoAnswer")
		if acme.Status.Scopes["identity"] != "acme" {
			t.Errorf("forgot the realm: %v", acme.Status.Scopes)
		}
		cedar := org("cedar", "of-cedar", "customer")
		is(t, cedar, "IdentityReady", "False", "NoAnswer")
		docker(t, "start")
		is(t, acme, "IdentityReady", "True", "IdentityReady")
		is(t, cedar, "IdentityReady", "True", "IdentityReady")
		wants(t, "acme", acme, "customer")
		wants(t, "cedar", cedar, "customer")
	})

	// From here on, the driver alone.
	d, ctx := keycloak.New(), t.Context()
	with := func(id string) drivers.Provider {
		return drivers.Provider{Name: "login", URL: address, Credential: drivers.NewCredential(credential("x", "127.0.0.1", id, secret))}
	}
	refused := func(t *testing.T, err error, says string) {
		t.Helper()
		if e, ok := errors.AsType[*drivers.Error](err); !ok || e.Reason != "Refused" || !strings.Contains(e.Message, says) {
			t.Errorf("%v, and not Refused with %q", err, says)
		}
		t.Log(err)
	}

	step("agents' clients", func(t *testing.T) {
		cedar := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "cedar"}}
		is(t, cedar, "IdentityReady", "True", "IdentityReady")
		agents(t, with(controller), drivers.Org{Name: "acme", UID: acme.UID}, drivers.Org{Name: "cedar", UID: cedar.UID})
	})

	step("a client without the scope or the role", func(t *testing.T) {
		limitedClient(t, "no-scope", true, false)
		refused(t, d.Check(ctx, with("no-scope")), "kc-admin-api")
		limitedClient(t, "no-role", false, true)
		refused(t, d.Check(ctx, with("no-role")), "create-realm")
		_, err := d.KeepOrg(ctx, with("no-role"), drivers.Org{Name: "dogwood", UID: "1"}, []string{"a"})
		refused(t, err, "create-realm")
	})

	step("a role with an id that leads to another realm", func(t *testing.T) {
		cedar := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "cedar"}} // the controller has all rights over its realm
		is(t, cedar, "IdentityReady", "True", "IdentityReady")
		must(t, root(t, http.MethodPost, "/realms", map[string]any{"realm": "hazel", "enabled": true, "attributes": map[string]string{mark: "3"},
			"roles": map[string]any{"realm": []any{map[string]any{"id": "../../cedar", "name": "evil"}}}}, nil), http.StatusCreated)
		rights(t, "hazel")
		_, err := d.KeepOrg(ctx, with(controller), drivers.Org{Name: "hazel", UID: "3"}, []string{"a"})
		refused(t, err, "could lead to another address")
		wants(t, "cedar", cedar, "customer")
		must(t, root(t, http.MethodDelete, "/realms/hazel/roles/evil", nil, nil), http.StatusNoContent)
		if _, err := d.KeepOrg(ctx, with(controller), drivers.Org{Name: "hazel", UID: "3"}, []string{"a"}); err != nil {
			t.Errorf("once a person has removed it: %v", err)
		}
	})

	step("a default role with the name of an Org's role", func(t *testing.T) {
		o := drivers.Org{Name: "iris", UID: "4"}
		if _, err := d.KeepOrg(ctx, with(controller), o, []string{"a"}); err != nil {
			t.Fatal(err)
		}
		must(t, root(t, http.MethodPut, "/realms/iris/roles/default-roles-iris", map[string]any{"name": "auditor"}, nil), http.StatusNoContent)
		_, err := d.KeepOrg(ctx, with(controller), o, []string{"a", "auditor"})
		refused(t, err, "a role auditor of its own")
	})

	step("two controllers at once", func(t *testing.T) {
		for i := range 25 { // Keycloak doesn't answer each such race in the same way
			o := drivers.Org{Name: fmt.Sprintf("elm-%d", i), UID: "1"}
			for _, roles := range [][]string{{"a", "b"}, {"b", "c", "d"}} { // a new realm, and then other roles
				var both sync.WaitGroup
				for range 2 {
					both.Go(func() {
						for range 10 {
							_, err := d.KeepOrg(ctx, with(controller), o, roles)
							if err == nil {
								return
							}
							if e, ok := errors.AsType[*drivers.Error](err); !ok || !e.Again {
								t.Errorf("%s, %v: %v", o.Name, roles, err)
								return
							}
						}
						t.Error("not done after 10 tries")
					})
				}
				both.Wait()
				if all, got := realm(t, o.Name); markOf(all) != "1" || !slices.Equal(got, withBuiltIn(o.Name, roles...)) {
					t.Errorf("%v, %v", markOf(all), got)
				}
			}
		}
	})

	step("more than 100 roles", func(t *testing.T) {
		var many []string
		for i := range 130 {
			many = append(many, fmt.Sprintf("role-%03d", i))
		}
		for _, roles := range [][]string{many, many[:120]} {
			if _, err := d.KeepOrg(ctx, with(controller), drivers.Org{Name: "fir", UID: "2"}, roles); err != nil {
				t.Fatal(err)
			}
			if _, got := realm(t, "fir"); !slices.Equal(got, withBuiltIn("fir", roles...)) {
				t.Errorf("%d roles, and not %d and Keycloak's 3", len(got), len(roles))
			}
		}
	})
}
