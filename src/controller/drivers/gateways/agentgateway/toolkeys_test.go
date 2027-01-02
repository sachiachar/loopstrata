package agentgateway

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

const bothHosts = "search.example.com,gateway.example-gateways.svc.cluster.local"

func keySecret(hosts, value string) drivers.Credential {
	return drivers.NewCredential(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "search-key", Annotations: map[string]string{drivers.HostsAnnotation: hosts}},
		Data: map[string][]byte{"token": []byte(value)}})
}

// withSearch is acme with a second Tool: a server outside, which gets a key.
func withSearch(change func(t *drivers.Tool, k *drivers.ToolKey)) drivers.Accepted {
	in := orgs("tools")
	more(&in, 0, 0, "search", "find")
	t := &in.Orgs[0].Tools[1]
	t.URL, t.ActsAs, t.Credential = "https://search.example.com/mcp", "agent", true
	k := drivers.ToolKey{Tool: t.UID, Header: "Authorization", Prefix: "Bearer ", Key: "token", Credential: keySecret(bothHosts, secretValue), Version: "uid/1"}
	if change != nil {
		change(t, &k)
	}
	in.ToolKeys = []drivers.ToolKey{k}
	return in
}

func policiesOf(t *testing.T, backend *unstructured.Unstructured, tool string) map[string]any {
	t.Helper()
	p, _, _ := unstructured.NestedMap(serverOf(t, backend, tool), "static", "policies")
	return p
}

// The key and the user's token never mix. A backend outside gets its key, and nothing holds a token for it to fall back on.
//
// Rule: SECURITY.md#what-counts
func TestABackendOutsideGetsItsKeyAndNoToken(t *testing.T) {
	r := render(t, withSearch(nil))
	b := find(objectsOf(t, r), "AgentgatewayBackend", acmes)
	if len(r.Left) > 0 || len(r.Keys) != 1 || b == nil {
		t.Fatalf("left out %+v, and %d keys", r.Left, len(r.Keys))
	}
	if whole, there, _ := unstructured.NestedMap(b.Object, "spec", "policies", "auth"); there {
		t.Errorf("each target can fall back on %v", whole)
	}
	name := r.Keys[0].Secret
	want := fmt.Sprintf("map[auth:map[location:map[header:map[name:Authorization prefix:Bearer ]] secretRef:map[key:Authorization name:%s]] tls:map[]]", name)
	if got := fmt.Sprint(policiesOf(t, b, "search")); got != want {
		t.Errorf("search gets %s\nnot %s", got, want)
	}
	if got := fmt.Sprint(policiesOf(t, b, "orders")); got != "map[auth:map[passthrough:map[]]]" {
		t.Errorf("orders gets %s", got)
	}
	static := serverOf(t, b, "search")["static"].(map[string]any)
	if static["host"] != "search.example.com" || fmt.Sprint(static["port"]) != "443" || static["path"] != "/mcp" {
		t.Errorf("search is at %v", static)
	}
	if strings.Contains(string(r.Config)+r.Hash+fmt.Sprintf("%+v", r), secretValue) {
		t.Error("the configuration shows the key")
	}
	// The backend that stands for the key is on no route.
	for _, o := range objectsOf(t, r) {
		if o.GetKind() == "HTTPRoute" && slices.Contains(backendsOf(o), name) {
			t.Errorf("%s leads to the key's backend", o.GetName())
		}
	}
}

// A Tool's key can go in another header than `Authorization`, without a prefix.
func TestAnotherHeaderAndNoPrefix(t *testing.T) {
	r := render(t, withSearch(func(_ *drivers.Tool, k *drivers.ToolKey) { k.Header, k.Prefix = "x-api-key", "" }))
	auth := policiesOf(t, find(objectsOf(t, r), "AgentgatewayBackend", acmes), "search")["auth"].(map[string]any)
	if fmt.Sprint(auth["location"]) != "map[header:map[name:x-api-key]]" {
		t.Errorf("the key goes in %v", auth["location"])
	}
}

// A Service in the Org's own namespace can have a key too, also over http.
func TestAServiceInsideCanHaveAKey(t *testing.T) {
	r := render(t, withSearch(func(tool *drivers.Tool, k *drivers.ToolKey) {
		tool.URL, k.Credential = "http://search.acme.svc:8080/mcp", keySecret("search.acme.svc,gateway.example-gateways.svc.cluster.local", secretValue)
	}))
	if len(r.Left) > 0 || len(r.Keys) != 1 {
		t.Errorf("left out %+v", r.Left)
	}
}

// If a Tool's key can't be used safely, that Tool is left out with the reason, and no other is.
func TestAToolWhoseKeyCantBeUsedIsLeftOut(t *testing.T) {
	for name, c := range map[string]struct {
		change func(t *drivers.Tool, k *drivers.ToolKey)
		reason string
	}{
		"it acts as the user":                     {func(t *drivers.Tool, _ *drivers.ToolKey) { t.ActsAs = "user" }, "NotSupported"},
		"it's outside and has no key":             {func(t *drivers.Tool, _ *drivers.ToolKey) { t.Credential = false }, "NotSupported"},
		"it's outside, for the user, without key": {func(t *drivers.Tool, _ *drivers.ToolKey) { t.Credential, t.ActsAs = false, "user" }, "HostNotAllowed"},
		"an openapi backend":                      {func(t *drivers.Tool, _ *drivers.ToolKey) { t.Backend = "openapi" }, "NotSupported"},
		"no Secret, or no right to read it":       {func(_ *drivers.Tool, k *drivers.ToolKey) { k.Version, k.Credential = "", drivers.Credential{} }, "CredentialMissing"},
		"another Tool's key":                      {func(_ *drivers.Tool, k *drivers.ToolKey) { k.Tool = "another" }, "CredentialMissing"},
		"the Secret has no such key":              {func(_ *drivers.Tool, k *drivers.ToolKey) { k.Key = "other" }, "CredentialMissing"},
		"the Secret names no host":                {func(_ *drivers.Tool, k *drivers.ToolKey) { k.Credential = keySecret("", secretValue) }, "HostNotAllowed"},
		"the Secret doesn't name the backend": {func(_ *drivers.Tool, k *drivers.ToolKey) {
			k.Credential = keySecret("gateway.example-gateways.svc.cluster.local", secretValue)
		}, "HostNotAllowed"},
		"the Secret doesn't name the gateway": {func(_ *drivers.Tool, k *drivers.ToolKey) { k.Credential = keySecret("search.example.com", secretValue) }, "HostNotAllowed"},
		"another host than the Secret's":      {func(t *drivers.Tool, _ *drivers.ToolKey) { t.URL = "https://search.example.com.evil.example/mcp" }, "HostNotAllowed"},
		"http to a host outside":              {func(t *drivers.Tool, _ *drivers.ToolKey) { t.URL = "http://search.example.com/mcp" }, "HostNotAllowed"},
		"another Org's Service":               {func(t *drivers.Tool, _ *drivers.ToolKey) { t.URL = "https://search.globex.svc/mcp" }, "HostNotAllowed"},
		"an IP address":                       {func(t *drivers.Tool, _ *drivers.ToolKey) { t.URL = "https://10.0.0.1/mcp" }, "HostNotAllowed"},
		"a query":                             {func(t *drivers.Tool, _ *drivers.ToolKey) { t.URL = "https://search.example.com/mcp?tools=x" }, "HostNotAllowed"},
	} {
		r := render(t, withSearch(c.change))
		b := find(objectsOf(t, r), "AgentgatewayBackend", acmes)
		if len(r.Left) != 1 || r.Left[0].What != "Tool acme/search" || r.Left[0].Reason != c.reason {
			t.Errorf("%s: left out %+v", name, r.Left)
		}
		if serverOf(t, b, "search") != nil || strings.Contains(strings.Join(expressions(b), "\n"), `"search"`) || serverOf(t, b, "orders") == nil || len(r.Keys) > 0 {
			t.Errorf("%s: the servers are %v, with %d keys", name, serversOf(b), len(r.Keys))
		}
		if strings.Contains(fmt.Sprint(r.Left)+string(r.Config), secretValue) {
			t.Errorf("%s: shows the key", name)
		}
	}
}

func secretsOf(t *testing.T, kube client.Client) map[string]string {
	t.Helper()
	all := &corev1.SecretList{}
	if err := kube.List(t.Context(), all); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, s := range all.Items {
		out[s.Name] = string(s.Data[keyInSecret]) + " to " + s.Annotations[hostsAnnotation]
	}
	return out
}

func backendNow(t *testing.T, kube client.Client, name string) *unstructured.Unstructured {
	t.Helper()
	b := object(agw, "AgentgatewayBackend")
	if err := kube.Get(t.Context(), types.NamespacedName{Namespace: "loopstrata-gateways", Name: name}, b); apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		t.Fatal(err)
	}
	return b
}

// A new key, or a new host, never mixes with the one before: at each moment, the backend names a Secret that's there, for the host that it names.
func TestAKeyAndItsHostChangeTogether(t *testing.T) {
	for name, change := range map[string]func(t *drivers.Tool, k *drivers.ToolKey){
		"a new key": func(_ *drivers.Tool, k *drivers.ToolKey) {
			k.Version, k.Credential = "uid/2", keySecret(bothHosts, "new-made-up")
		},
		"a new host": func(t *drivers.Tool, k *drivers.ToolKey) {
			t.URL = "https://other.example.com/mcp"
			k.Version, k.Credential = "uid/2", keySecret("other.example.com,gateway.example-gateways.svc.cluster.local", "new-made-up")
		},
	} {
		t.Run(name, func(t *testing.T) {
			var kube client.Client
			looked := 0
			kube, _ = writes(t, func(string, client.Object) error {
				if kube == nil {
					return nil
				}
				if b := backendNow(t, kube, acmes); b != nil {
					looked++
					s := serversOf(b)["search"].(map[string]any)
					if at, there := secretsOf(t, kube)[keyAt(s)]; !there || !strings.HasSuffix(at, " to "+s["host"].(string)) {
						t.Errorf("the backend sends %q to %v", at, s["host"])
					}
				}
				return nil
			})
			d := newDriver(kube, nil)
			before, after := render(t, withSearch(nil)), render(t, withSearch(change))
			if before.Hash == after.Hash || before.Keys[0].Secret == after.Keys[0].Secret {
				t.Fatal("the new key isn't in the hash, or has the name of the old one")
			}
			for _, r := range []drivers.Rendered{before, after} {
				if err := d.Deploy(t.Context(), gateway, r); err != nil {
					t.Fatal(err)
				}
			}
			secrets := secretsOf(t, kube)
			if v := secrets[after.Keys[0].Secret]; looked < 3 || len(secrets) != 1 || !strings.HasPrefix(v, "new-made-up to ") {
				t.Errorf("looked %d times, and the Secrets are %v", looked, secrets)
			}
			if backendNow(t, kube, before.Keys[0].Secret) != nil || backendNow(t, kube, after.Keys[0].Secret) == nil {
				t.Error("the backends that stand for the keys aren't as the Secrets")
			}
		})
	}
}

// When a Tool with a key goes, its copied Secret goes too, and the Org's other Tool stays.
//
// Rule: docs/CONTROLLER.md#deleting-and-cleaning-up
func TestAKeyGoesWithItsTool(t *testing.T) {
	kube, log := writes(t, nil)
	d := newDriver(kube, nil)
	for _, in := range []drivers.Accepted{withSearch(nil), orgs("tools")} {
		*log = nil
		if err := d.Deploy(t.Context(), gateway, render(t, in)); err != nil {
			t.Fatal(err)
		}
	}
	if s := secretsOf(t, kube); len(s) > 0 {
		t.Errorf("still there: %d Secrets", len(s))
	}
	if s := serversOf(backendNow(t, kube, acmes)); len(s) != 1 || s["orders"] == nil {
		t.Errorf("the servers are %v", s)
	}
	// Nothing more to write.
	*log = nil
	if err := d.Deploy(t.Context(), gateway, render(t, orgs("tools"))); err != nil || len(*log) > 0 {
		t.Errorf("%v, and wrote %v", err, *log)
	}
}

// A deploy that stops after the new backend, and before the old key goes, leaves it to the next one.
func TestAnOldKeyIsFoundAgain(t *testing.T) {
	stop := false
	kube, _ := writes(t, func(verb string, o client.Object) error {
		if _, secret := o.(*corev1.Secret); secret && stop && verb == "delete" {
			return errors.New("made up")
		}
		return nil
	})
	d := newDriver(kube, nil)
	if err := d.Deploy(t.Context(), gateway, render(t, withSearch(nil))); err != nil {
		t.Fatal(err)
	}
	stop = true
	after := render(t, orgs("tools"))
	if err := d.Deploy(t.Context(), gateway, after); err == nil || len(secretsOf(t, kube)) != 1 || probeHash(t, kube, "acme") == after.Hash {
		t.Fatalf("%v, with %d Secrets", err, len(secretsOf(t, kube)))
	}
	stop = false
	if err := d.Deploy(t.Context(), gateway, after); err != nil || len(secretsOf(t, kube)) > 0 {
		t.Errorf("%v, with %d Secrets", err, len(secretsOf(t, kube)))
	}
}

// A key that can't be written takes its own Tool out, and no other. The deploy says that it failed, so the loop tries again.
func TestAKeyThatCantBeWritten(t *testing.T) {
	kube, _ := writes(t, func(verb string, o client.Object) error {
		if _, secret := o.(*corev1.Secret); secret {
			return errors.New("made up")
		}
		return nil
	})
	r := render(t, withSearch(nil))
	if err := newDriver(kube, nil).Deploy(t.Context(), gateway, r); err == nil || strings.Contains(err.Error(), secretValue) {
		t.Errorf("it says %v", err)
	}
	b := backendNow(t, kube, acmes)
	if b == nil || len(serversOf(b)) != 1 || serversOf(b)["orders"] == nil || strings.Contains(strings.Join(expressions(b), "\n"), `"search"`) {
		t.Errorf("acme's backend is %v", b)
	}
	// With no other Tool, the Org has no route.
	only := withSearch(nil)
	only.Orgs[0].Tools = only.Orgs[0].Tools[1:]
	if err := newDriver(kube, nil).Deploy(t.Context(), gateway, render(t, only)); err == nil || backendNow(t, kube, acmes) != nil {
		t.Errorf("%v, and the backend is still there", err)
	}
}

// A Secret of somebody else's isn't used and isn't changed.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestASecretOfAnothersStays(t *testing.T) {
	kube, _ := writes(t, nil)
	r := render(t, withSearch(nil))
	if err := kube.Create(t.Context(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "loopstrata-gateways", Name: r.Keys[0].Secret}, Data: map[string][]byte{keyInSecret: []byte("theirs")}}); err != nil {
		t.Fatal(err)
	}
	err := newDriver(kube, nil).Deploy(t.Context(), gateway, r)
	if e, ok := errors.AsType[*drivers.Error](err); !ok || e.Reason != "NotOurs" || secretsOf(t, kube)[r.Keys[0].Secret] != "theirs to " {
		t.Errorf("%v, and the Secrets are %v", err, secretsOf(t, kube))
	}
}
