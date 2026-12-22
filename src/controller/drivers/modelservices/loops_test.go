package modelservices

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/loops"
	"loopstrata.org/controller/testcluster"
)

var cluster *testcluster.Cluster

func TestMain(m *testing.M) { testcluster.Main(m, &cluster) }

// The real loops and the two drivers, with the controller's own rights. Only the services are stand-ins.
func TestAModelIsAvailableWhileItsServiceAnswers(t *testing.T) {
	var status, signedIn atomic.Int64
	status.Store(http.StatusUnauthorized) // as a real one says without a key
	service := func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization")+r.Header.Get("X-Api-Key") != "" {
			signedIn.Add(1)
		}
		w.WriteHeader(int(status.Load()))
		_, _ = fmt.Fprint(w, secret)
	}
	set := drivers.Set{"anthropic": begin(t, "https://anthropic.example.com", service), "openai-compatible": begin(t, "", service)}

	put := func(by client.Client, o client.Object) {
		t.Helper()
		if err := by.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	for name, hosts := range map[string]string{"claude": "anthropic.example.com,gateway.example.net", "in-house": "models.example.com,gateway.example.net",
		"unnamed": "gateway.example.net"} {
		put(cluster.Admin, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: testcluster.Namespace,
			Annotations: map[string]string{drivers.HostsAnnotation: hosts}}, StringData: map[string]string{"api-key": secret}})
	}
	platform := &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.PlatformSpec{
		Use: v1alpha1.PlatformUse{Identity: "login", Models: "gateway"},
		Providers: map[string]v1alpha1.Provider{
			"login":    {Driver: "keycloak", URL: "https://login.example.net", Credential: &v1alpha1.Secret{Name: "login"}},
			"gateway":  {Driver: "akamai-ai-api-manager", URL: "https://gateway.example.net", Credential: &v1alpha1.Secret{Name: "gateway"}, Config: map[string]any{"project": "p"}},
			"claude":   {Driver: "anthropic", Credential: &v1alpha1.Secret{Name: "claude"}},
			"unnamed":  {Driver: "anthropic", Credential: &v1alpha1.Secret{Name: "unnamed"}},
			"in-house": {Driver: "openai-compatible", URL: "https://models.example.com/v1", Credential: &v1alpha1.Secret{Name: "in-house"}},
		}}}
	put(cluster.Git, platform)
	models := map[string]*v1alpha1.Model{}
	for _, name := range []string{"claude", "in-house", "unnamed"} {
		models[name] = &v1alpha1.Model{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.ModelSpec{Provider: name}}
		put(cluster.Git, models[name])
	}
	cluster.Start(t, set, loops.Platform, loops.Model)

	becomes := func(name, is, reason string) (message string) {
		t.Helper()
		m := models[name]
		testcluster.Eventually(t, func() error {
			if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(m), m); err != nil {
				return err
			}
			for _, c := range m.Status.Conditions {
				if c.Type == "Available" && c.Status == is && c.Reason == reason {
					message = c.Message
					return nil
				}
			}
			return fmt.Errorf("%s isn't Available %s %s: %+v", name, is, reason, m.Status.Conditions)
		})
		return message
	}
	says := func(name, what string) {
		t.Helper()
		if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(platform), platform); err != nil {
			t.Fatal(err)
		}
		if got := platform.Status.Providers[name].Message; !strings.Contains(got, what) {
			t.Errorf("%s says %q, and not %q", name, got, what)
		}
		if all, err := json.Marshal([]any{platform.Status, models["claude"].Status, models["in-house"].Status}); err != nil || strings.Contains(string(all), secret) {
			t.Errorf("a status has the credential, or what the service said: %s, %v", all, err)
		}
	}
	// The loop looks at a change at once, and else in a minute.
	look := func(path string) {
		t.Helper()
		if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
			if err := cluster.Git.Get(t.Context(), client.ObjectKeyFromObject(platform), platform); err != nil {
				return err
			}
			p := platform.Spec.Providers["in-house"]
			p.URL = "https://models.example.com" + path
			platform.Spec.Providers["in-house"] = p
			return cluster.Git.Update(t.Context(), platform)
		}); err != nil {
			t.Fatal(err)
		}
	}

	becomes("claude", "True", "Available")
	becomes("in-house", "True", "Available")
	// Anthropic's address is in the code, and its Secret must name the host all the same.
	if message := becomes("unnamed", "False", "HostNotAllowed"); !strings.Contains(message, "anthropic.example.com") {
		t.Error(message)
	}

	status.Store(http.StatusServiceUnavailable)
	look("/v2")
	becomes("claude", "False", "NoAnswer")
	becomes("in-house", "False", "NoAnswer")
	says("claude", "anthropic.example.com answers with an error of its own, 503")
	says("in-house", "models.example.com answers with an error of its own, 503")

	status.Store(http.StatusNotFound)
	look("/v3")
	becomes("claude", "True", "Available")
	becomes("in-house", "True", "Available")
	if signedIn.Load() > 0 {
		t.Error("the controller signed in to a service")
	}
}
