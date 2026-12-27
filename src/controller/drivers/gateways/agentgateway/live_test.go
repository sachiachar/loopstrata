package agentgateway

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"loopstrata.org/controller/drivers"
)

// copyAt is a pod of the gateway at an address, with the image of agentgateway 1.8.1.
func copyAt(name, ip string, phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "loopstrata-gateways", Labels: map[string]string{copyLabel: "gateway"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "agentgateway", Image: "cr.agentgateway.dev/agentgateway:v1.8.1"}}},
		Status:     corev1.PodStatus{Phase: phase, PodIP: ip},
	}
}

// copies is a gateway whose copies answer as `answer` says, by their address. Only the addresses of the pods are reached.
func copies(t *testing.T, answer map[string]http.HandlerFunc, pods ...client.Object) *Driver {
	t.Helper()
	servers := map[string]string{}
	for ip, h := range answer {
		s := httptest.NewServer(h)
		t.Cleanup(s.Close)
		servers[net.JoinHostPort(ip, "80")] = s.Listener.Addr().String()
	}
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		to, ok := servers[address]
		if !ok {
			t.Errorf("dials %s", address)
			return nil, &net.OpError{Op: "dial", Err: net.UnknownNetworkError("no such copy")}
		}
		return (&net.Dialer{}).DialContext(ctx, network, to)
	}
	return newDriver(fake.NewClientBuilder().WithObjects(pods...).Build(), dial)
}

// serves answers at each Org's route with a hash, and 404 elsewhere, as agentgateway does without a route. The routes have the Orgs' uids.
func serves(hash string, orgs ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		for _, o := range orgs {
			if r.URL.Path == "/.loopstrata/tools/"+o || r.URL.Path == "/.loopstrata/models/"+o {
				_, _ = w.Write([]byte(hash))
				return
			}
		}
		http.NotFound(w, r)
	}
}

func TestEveryCopyMustSayItHasTheConfiguration(t *testing.T) {
	want := render(t, orgs("tools"))
	in := orgs("tools")
	in.Orgs[0].Agents[0].Operations = nil
	old := render(t, in)
	both := []string{"uid-of-acme", "uid-of-globex"}
	for name, c := range map[string]struct {
		answer  map[string]http.HandlerFunc
		has     string
		hashes  []string
		problem string
	}{
		"both have it":        {map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, both...), "10.0.0.2": serves(want.Hash, both...)}, "all", []string{want.Hash, want.Hash}, ""},
		"one has the old one": {map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, both...), "10.0.0.2": serves(old.Hash, both...)}, "some", []string{want.Hash, old.Hash}, ""},
		"one lacks an Org's route": {map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, both...), "10.0.0.2": serves(want.Hash, "uid-of-acme")}, "some",
			[]string{want.Hash, ""}, "a route that tells the configuration didn't answer with one"},
		"one has part of it": {map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, both...), "10.0.0.2": func(w http.ResponseWriter, r *http.Request) {
			h := map[string]string{"/.loopstrata/tools/uid-of-acme": want.Hash, "/.loopstrata/tools/uid-of-globex": old.Hash}[r.URL.Path]
			_, _ = w.Write([]byte(h))
		}}, "some", []string{want.Hash, ""}, "different configurations"},
		"one answers with something else": {map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, both...), "10.0.0.2": serves(want.Hash+" and more", both...)}, "some",
			[]string{want.Hash, ""}, "didn't answer with one"},
		"one sends elsewhere": {map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, both...), "10.0.0.2": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://10.0.0.1/.loopstrata/tools/uid-of-acme", http.StatusFound)
		}}, "some", []string{want.Hash, ""}, "didn't answer with one"},
		"one fails": {map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, both...), "10.0.0.2": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(want.Hash))
		}}, "some", []string{want.Hash, ""}, "didn't answer with one"},
	} {
		d := copies(t, c.answer, append(taken(t, want, nil), copyAt("gateway-b", "10.0.0.2", corev1.PodRunning), copyAt("gateway-a", "10.0.0.1", corev1.PodRunning),
			copyAt("gateway-c", "", corev1.PodPending), copyAt("gateway-d", "10.0.0.4", corev1.PodSucceeded))...)
		live, err := d.Live(t.Context(), gateway, want)
		if err != nil {
			t.Fatal(name, err)
		}
		if live.Has != c.has || len(live.Copies) != 2 || len(live.Left) > 0 {
			t.Errorf("%s: %+v", name, live)
			continue
		}
		for i, copy := range live.Copies {
			if copy.Name != []string{"gateway-a", "gateway-b"}[i] || copy.Hash != c.hashes[i] || copy.Version != "v1.8.1" {
				t.Errorf("%s: %+v", name, copy)
			}
		}
		if p := live.Copies[1].Problem; !strings.Contains(p, c.problem) || strings.Contains(p, "acme") || strings.Contains(p, "globex") {
			t.Errorf("%s: the problem is %q", name, p)
		}
	}
}

func TestACopyThatDoesntAnswerDoesntHaveIt(t *testing.T) {
	want := render(t, orgs("tools"))
	silent := httptest.NewServer(nil)
	silent.Close() // nothing listens there now
	d := newDriver(fake.NewClientBuilder().WithObjects(copyAt("gateway-a", "10.0.0.1", corev1.PodRunning)).Build(),
		func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, silent.Listener.Addr().String())
		})
	live, err := d.Live(t.Context(), gateway, want)
	if err != nil || live.Has != "some" || live.Copies[0].Hash != "" {
		t.Errorf("%+v, %v", live, err)
	}
}

// A pod whose node lost the API server is in the phase Unknown. It can still serve agents, so it must answer too.
func TestACopyInThePhaseUnknownMustAnswer(t *testing.T) {
	want := render(t, orgs("tools"))
	both := []string{"uid-of-acme", "uid-of-globex"}
	d := copies(t, map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, both...), "10.0.0.2": func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}}, copyAt("gateway-a", "10.0.0.1", corev1.PodRunning), copyAt("gateway-b", "10.0.0.2", corev1.PodUnknown))
	live, err := d.Live(t.Context(), gateway, want)
	if err != nil || live.Has != "some" || len(live.Copies) != 2 || live.Copies[1].Hash != "" {
		t.Errorf("%+v, %v", live, err)
	}
}

func TestNoCopyIsNotAll(t *testing.T) {
	live, err := copies(t, nil).Live(t.Context(), gateway, render(t, orgs("tools")))
	if err != nil || live.Has != "some" || len(live.Copies) != 0 {
		t.Errorf("%+v, %v", live, err)
	}
}

// Without an Org, no copy has a route that tells its configuration. Then the driver can't say, and says so.
func TestWithoutAnOrgItCantTell(t *testing.T) {
	empty := render(t, drivers.Accepted{Part: "tools"})
	live, err := copies(t, nil, copyAt("gateway-a", "10.0.0.1", corev1.PodRunning)).Live(t.Context(), gateway, empty)
	if err != nil || live.Has != "unknown" || live.Wait != stale || len(live.Copies) != 1 || live.Copies[0].Version != "v1.8.1" {
		t.Errorf("%+v, %v", live, err)
	}
}

func TestTheVersionOfACopy(t *testing.T) {
	for image, want := range map[string]string{
		"cr.agentgateway.dev/agentgateway:v1.8.1": "v1.8.1", "registry.example.net:5000/agentgateway": "unknown",
		"cr.agentgateway.dev/agentgateway@sha256:00ff": "sha256:00ff", "": "unknown",
	} {
		p := copyAt("a", "", corev1.PodRunning)
		p.Spec.Containers[0].Image = image
		if got := version(*p); got != want {
			t.Errorf("%s: %s", image, got)
		}
	}
}
