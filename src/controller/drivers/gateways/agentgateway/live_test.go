package agentgateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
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

// A configuration is live only if each copy says its exact hash, at each Org's route. One copy with an old hash, a part of it or an
// error is enough for `some`. The problem names no Org.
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

// counted is a connection that says when it's closed.
type counted struct {
	net.Conn
	closed func()
}

func (c counted) Close() error { c.closed(); return c.Conn.Close() }

// Issue 156: with ten copies and 100 Orgs, Live asks each copy at each Org's route, and is done before the loop looks again.
func TestTenCopiesAndAHundredOrgs(t *testing.T) {
	in := drivers.Accepted{Part: "tools"}
	var uids []string
	for i := range 100 {
		o := orgs("tools").Orgs[0]
		o.Org = drivers.Org{Name: fmt.Sprintf("org-%d", i), UID: types.UID(fmt.Sprintf("uid-%d", i))}
		o.Token = token(o.Org.Name, "tool-gateway")
		in.Orgs, uids = append(in.Orgs, o), append(uids, string(o.Org.UID))
	}
	want := render(t, in)
	var questions atomic.Int64
	answer, pods := map[string]http.HandlerFunc{}, taken(t, want, nil)
	for i := range 10 {
		ip := fmt.Sprintf("10.0.0.%d", i+1)
		answer[ip] = func(w http.ResponseWriter, r *http.Request) {
			questions.Add(1)
			time.Sleep(5 * time.Millisecond)
			serves(want.Hash, uids...)(w, r)
		}
		pods = append(pods, copyAt(fmt.Sprintf("gateway-%d", i), ip, corev1.PodRunning))
	}
	d := copies(t, answer, pods...)
	var mu sync.Mutex
	opened, open := map[string]int{}, 0
	transport := d.probe.Transport.(*http.Transport)
	dial := transport.DialContext
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		c, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		opened[address]++
		open++
		return counted{c, sync.OnceFunc(func() { mu.Lock(); defer mu.Unlock(); open-- })}, nil
	}
	began := time.Now()
	live, err := d.Live(t.Context(), gateway, want)
	took := time.Since(began)
	if err != nil || live.Has != "all" || len(live.Copies) != 10 {
		t.Fatalf("%+v, %v", live, err)
	}
	// One after the other, the answers alone take 5 s.
	if n := questions.Load(); n != 1000 || took > 4*time.Second {
		t.Errorf("%d questions in %s", n, took)
	}
	mu.Lock()
	defer mu.Unlock()
	for address, n := range opened {
		if n != 1 {
			t.Errorf("%d connections to %s", n, address)
		}
	}
	if len(opened) != 10 || open != 0 {
		t.Errorf("connections to %d copies, and %d are still open", len(opened), open)
	}
}

// With 40 copies, 16 are asked at the same time, and every one is asked.
func TestLiveAsksSixteenCopiesAtOnce(t *testing.T) {
	want := render(t, orgs("tools"))
	var now, most atomic.Int64
	answer := map[string]http.HandlerFunc{}
	var pods []client.Object
	for i := range 40 {
		ip := fmt.Sprintf("10.0.0.%d", i+1)
		answer[ip] = func(w http.ResponseWriter, r *http.Request) {
			n := now.Add(1)
			defer now.Add(-1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			time.Sleep(50 * time.Millisecond)
			http.NotFound(w, r)
		}
		pods = append(pods, copyAt(fmt.Sprintf("gateway-%02d", i), ip, corev1.PodRunning))
	}
	live, err := copies(t, answer, pods...).Live(t.Context(), gateway, want)
	if err != nil || live.Has != "some" || len(live.Copies) != 40 || live.Copies[39].Name != "gateway-39" {
		t.Errorf("%+v, %v", live, err)
	}
	if n := most.Load(); n != copiesAtOnce {
		t.Errorf("%d copies at once", n)
	}
}

// A copy that doesn't answer counts as one without the configuration.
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

// A copy that's told to stop finishes its open calls for up to 5 minutes. It holds nothing up once its port is closed, and only then.
func TestACopyThatEndsMustAnswerUntilItsPortIsClosed(t *testing.T) {
	want := render(t, orgs("tools"))
	in := orgs("tools")
	in.Orgs[0].Agents[0].Operations = nil
	old := render(t, in)
	both := []string{"uid-of-acme", "uid-of-globex"}
	refused := &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	for name, c := range map[string]struct {
		ends   bool
		answer http.HandlerFunc
		err    error
		has    string
		copies int
	}{
		"it ends, and its port is closed":        {true, nil, refused, "all", 1},
		"it ends, and has the old configuration": {true, serves(old.Hash, both...), nil, "some", 2},
		"it ends, and has the new one":           {true, serves(want.Hash, both...), nil, "all", 2},
		"it ends, and is cut off":                {true, nil, context.DeadlineExceeded, "some", 2},
		"its port is closed, and it doesn't end": {false, nil, refused, "some", 2},
	} {
		there, second := copyAt("gateway-a", "10.0.0.1", corev1.PodRunning), copyAt("gateway-b", "10.0.0.2", corev1.PodRunning)
		if c.ends {
			second.DeletionTimestamp, second.Finalizers = new(metav1.Now()), []string{"made-up.example.net/stays"} // the API server's stand-in needs one
		}
		answer := map[string]http.HandlerFunc{"10.0.0.1": serves(want.Hash, both...)}
		if c.answer != nil {
			answer["10.0.0.2"] = c.answer
		}
		d := copies(t, answer, append(taken(t, want, nil), there, second)...)
		if c.err != nil {
			t0 := d.probe.Transport.(*http.Transport)
			dial := t0.DialContext
			t0.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				if address == "10.0.0.2:80" {
					return nil, c.err
				}
				return dial(ctx, network, address)
			}
		}
		if live, err := d.Live(t.Context(), gateway, want); err != nil || live.Has != c.has || len(live.Copies) != c.copies {
			t.Errorf("%s: %+v %v", name, live, err)
		}
	}
}

// If the only copy ends, nobody has said that the configuration is live.
func TestOnlyACopyThatEndsIsNotAll(t *testing.T) {
	want := render(t, orgs("tools"))
	pod := copyAt("gateway-a", "10.0.0.1", corev1.PodRunning)
	pod.DeletionTimestamp, pod.Finalizers = new(metav1.Now()), []string{"made-up.example.net/stays"}
	d := copies(t, nil, append(taken(t, want, nil), pod)...)
	d.probe.Transport.(*http.Transport).DialContext = func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	}
	if live, err := d.Live(t.Context(), gateway, want); err != nil || live.Has != "some" || len(live.Copies) != 0 {
		t.Errorf("%+v %v", live, err)
	}
}

// With no copy at all, the configuration isn't live.
func TestNoCopyIsNotAll(t *testing.T) {
	live, err := copies(t, nil).Live(t.Context(), gateway, render(t, orgs("tools")))
	if err != nil || live.Has != "some" || len(live.Copies) != 0 {
		t.Errorf("%+v, %v", live, err)
	}
}

// Without an Org, or with none that the driver can serve, one route tells the configuration. A copy that still has an Org's routes lacks it.
func TestWithoutAnOrgEachCopySaysItToo(t *testing.T) {
	for _, part := range []string{"models", "tools"} {
		empty := render(t, drivers.Accepted{Part: part})
		in := orgs(part)
		for i := range in.Orgs {
			in.Orgs[i].Needs = []string{"approvals"}
		}
		if out := render(t, in); out.Hash != empty.Hash || len(out.Left) != len(in.Orgs) {
			t.Errorf("%s: with each Org left out, it's another configuration: %+v", part, out)
		}
		has := func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/.loopstrata/"+part {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(empty.Hash))
		}
		for name, c := range map[string]struct {
			second http.HandlerFunc
			has    string
		}{
			"both have it":              {has, "all"},
			"one still has Orgs' rules": {serves(render(t, orgs(part)).Hash, "uid-of-acme", "uid-of-globex"), "some"},
		} {
			d := copies(t, map[string]http.HandlerFunc{"10.0.0.1": has, "10.0.0.2": c.second}, append(taken(t, empty, nil),
				copyAt("gateway-a", "10.0.0.1", corev1.PodRunning), copyAt("gateway-b", "10.0.0.2", corev1.PodRunning))...)
			if live, err := d.Live(t.Context(), gateway, empty); err != nil || live.Has != c.has || len(live.Copies) != 2 || live.Copies[0].Version != "v1.8.1" {
				t.Errorf("%s, %s: %+v, %v", part, name, live, err)
			}
		}
		// It's there only while no Org is: a copy could otherwise keep it, and pass for one that has lost the last Org's rights.
		for _, o := range objectsOf(t, render(t, orgs(part))) {
			if o.GetLabels()[ownerLabel] == noOrg {
				t.Errorf("%s: with Orgs, the configuration has %s too", part, o.GetName())
			}
		}
	}
}

// A configuration with no route that tells its hash isn't this driver's: nobody could say that it's live.
func TestAConfigurationWithoutAHashRouteIsRefused(t *testing.T) {
	_, err := copies(t, nil).Live(t.Context(), gateway, drivers.Rendered{Part: "tools", Config: []byte("[]"), Hash: "1-0123456789abcdef"})
	if e, ok := errors.AsType[*drivers.Error](err); !ok || e.Reason != "NotSupported" {
		t.Error(err)
	}
}

// A copy's version comes from its image: the tag, or else the digest, or else `unknown`.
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
