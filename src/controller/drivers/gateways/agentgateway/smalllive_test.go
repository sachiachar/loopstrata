package agentgateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
)

// smallPod is a pod of a small gateway, that's ready.
func smallPod(pod, small, ip string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: pod, Namespace: smallNamespace, Labels: map[string]string{smallLabel: small, gatewayLabel: "gateway", partLabel: "tools", ownerLabel: "any"}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, PodIP: ip, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
}

// leads is a copy of the first gateway that has a configuration, and has a way to some small gateways: what each answers, by its name. It answers
// for any other as agentgateway does while it doesn't reach one.
func leads(has http.HandlerFunc, to map[string]http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, small := strings.CutPrefix(r.URL.Path, smallPath(""))
		switch answer := to[name]; {
		case !small:
			has(w, r)
		case answer != nil:
			answer(w, r)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}
}

func says(text string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(text)) }
}

// answers makes the driver reach these addresses. Any other never answers, as behind a NetworkPolicy. It gives each address that was asked.
func (c *smallCluster) answers(t *testing.T, by map[string]http.HandlerFunc) (asked func() []string) {
	servers, log := map[string]string{}, make(chan string, 2000)
	for address, h := range by {
		s := httptest.NewServer(h)
		t.Cleanup(s.Close)
		servers[address] = s.Listener.Addr().String()
	}
	was := c.waits
	c.Driver = newDriver(c.kube, func(ctx context.Context, network, address string) (net.Conn, error) {
		log <- address
		if to, there := servers[address]; there {
			return (&net.Dialer{}).DialContext(ctx, network, to)
		}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	c.waits = was
	return func() (out []string) {
		for len(log) > 0 {
			out = append(out, <-log)
		}
		return out
	}
}

func (c *smallCluster) create(t *testing.T, objects ...client.Object) {
	t.Helper()
	for _, o := range objects {
		if err := c.kube.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
}

// An OpenAPI Tool is live only if each copy of the first gateway reaches the Tool's own small gateway. It must say its exact name. In
// every other case, the Tool is named as not live, and the other Org's stays live.
func TestASmallGatewayMustSayItsName(t *testing.T) {
	both := []string{"uid-of-acme", "uid-of-globex"}
	r, old := renderSmall(t, openapiOrgs(nil)), renderSmall(t, openapiOrgs(anotherText))
	acme, globex, earlier := smallNameOf(t, r, "acme"), smallNameOf(t, r, "globex"), smallNameOf(t, old, "acme")
	// by is two copies of the first gateway. Both reach globex's, and each gets this from acme's.
	by := func(a, b http.HandlerFunc) map[string]http.HandlerFunc {
		out := map[string]http.HandlerFunc{}
		for at, answer := range map[string]http.HandlerFunc{"10.0.0.1:80": a, "10.0.0.2:80": b} {
			out[at] = leads(serves(r.Hash, both...), map[string]http.HandlerFunc{globex: says(globex), acme: answer})
		}
		return out
	}
	acmes := by(says(acme), says(acme))
	silent := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	remove := func(apiVersion, kind, namespace, name string) func(*testing.T, *smallCluster) {
		return func(t *testing.T, c *smallCluster) {
			o := object(apiVersion, kind)
			o.SetNamespace(namespace)
			o.SetName(name)
			if err := c.kube.Delete(t.Context(), o); err != nil {
				t.Fatal(err)
			}
		}
	}
	pod := func(change func(*corev1.Pod)) *corev1.Pod {
		p := smallPod("acme-1", acme, "10.0.1.1")
		if change != nil {
			change(p)
		}
		return p
	}
	keys := func(reason string) func(*testing.T, *smallCluster) {
		return func(_ *testing.T, c *smallCluster) {
			c.kube.keys = func(owner string) string {
				if owner == "uid-of-acme" {
					return reason
				}
				return "Valid"
			}
		}
	}
	const noKeys = "hasn't taken all of its rules"
	const noPod, noAnswer, noWay = "has no pod that runs", "a copy of the first gateway gets no answer", "no way to its own gateway"
	for name, c := range map[string]struct {
		pods   []client.Object
		by     map[string]http.HandlerFunc
		before func(*testing.T, *smallCluster)
		why    string // empty: it's live
	}{
		"it says its name":           {[]client.Object{pod(nil)}, acmes, nil, ""},
		"it never answers":           {[]client.Object{pod(nil)}, by(silent, silent), nil, noAnswer},
		"it says another's name":     {[]client.Object{pod(nil)}, by(says(globex), says(globex)), nil, noAnswer},
		"it says more than its name": {[]client.Object{pod(nil)}, by(says(acme+"x"), says(acme+"x")), nil, noAnswer},
		"no copy has a way yet":      {[]client.Object{pod(nil)}, by(nil, nil), nil, noAnswer},
		// Issue 224: the pod runs, and one copy's node or its DNS doesn't know the new Service yet.
		"one copy has no way yet":       {[]client.Object{pod(nil)}, by(says(acme), nil), nil, noAnswer},
		"one copy never gets one":       {[]client.Object{pod(nil)}, by(silent, says(acme)), nil, noAnswer},
		"it fails":                      {[]client.Object{pod(nil)}, by(says(acme), func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500); _, _ = w.Write([]byte(acme)) }), nil, noAnswer},
		"it has no pod":                 {nil, acmes, nil, noPod},
		"only the one before runs":      {[]client.Object{smallPod("acme-0", earlier, "10.0.1.1")}, acmes, nil, noPod},
		"another provider's pod has it": {[]client.Object{pod(func(p *corev1.Pod) { p.Labels[gatewayLabel] = "another" })}, acmes, nil, noPod},
		"its pod isn't ready":           {[]client.Object{pod(func(p *corev1.Pod) { p.Status.Conditions[0].Status = corev1.ConditionFalse })}, acmes, nil, noPod},
		"its pod is starting":           {[]client.Object{pod(func(p *corev1.Pod) { p.Status = corev1.PodStatus{Phase: corev1.PodPending} })}, acmes, nil, noPod},
		"its pod ends": {[]client.Object{pod(func(p *corev1.Pod) { p.Finalizers = []string{"loopstrata.org/test"} })}, acmes, func(t *testing.T, c *smallCluster) {
			remove("v1", "Pod", smallNamespace, "acme-1")(t, c)
		}, noPod},
		"its policy has no keys yet": {[]client.Object{pod(nil)}, acmes, keys("PartiallyValid"), noKeys},
		"nobody saw its policy yet":  {[]client.Object{pod(nil)}, acmes, keys(""), noKeys},
		"it has no Service":          {[]client.Object{pod(nil)}, acmes, remove("v1", "Service", smallNamespace, acme), noWay},
		"it has no backend":          {[]client.Object{pod(nil)}, acmes, remove(agw, "AgentgatewayBackend", "loopstrata-gateways", "gateway.tools.acme.all"), noWay},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k := newSmallCluster(t)
			k.deploy(t, r)
			k.create(t, copyAt("gateway-a", "10.0.0.1", corev1.PodRunning), copyAt("gateway-b", "10.0.0.2", corev1.PodRunning), smallPod("globex-1", globex, "10.0.1.2"))
			k.create(t, c.pods...)
			if c.before != nil {
				c.before(t, k)
			}
			k.answers(t, c.by)
			live, err := k.Live(t.Context(), gatewayWithSmall, r)
			if err != nil || live.Has != "all" {
				t.Fatalf("%+v, %v", live, err)
			}
			if c.why == "" {
				if len(live.Left) > 0 {
					t.Errorf("%+v", live.Left)
				}
				return
			}
			if len(live.Left) != 1 || live.Left[0].What != "Tool acme/orders" || live.Left[0].Reason != "NotLive" || !strings.Contains(live.Left[0].Message, c.why) {
				t.Errorf("%+v", live.Left)
			}
		})
	}
}

// Until each copy of the first gateway has the configuration, one can still send a Tool's calls to its earlier small gateway. So no Tool is named, and
// no small gateway is asked.
func TestNoToolIsNamedBeforeEachCopyHasTheConfiguration(t *testing.T) {
	both := []string{"uid-of-acme", "uid-of-globex"}
	r, old := renderSmall(t, openapiOrgs(nil)), renderSmall(t, openapiOrgs(anotherText))
	c := newSmallCluster(t)
	c.deploy(t, r)
	c.create(t, copyAt("gateway-a", "10.0.0.1", corev1.PodRunning), copyAt("gateway-b", "10.0.0.2", corev1.PodRunning), smallPod("acme-1", smallNameOf(t, r, "acme"), "10.0.1.1"))
	var small atomic.Int32
	counts := func(has http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, smallPath("")) {
				small.Add(1)
			}
			has(w, r)
		}
	}
	c.answers(t, map[string]http.HandlerFunc{"10.0.0.1:80": counts(serves(r.Hash, both...)), "10.0.0.2:80": counts(serves(old.Hash, both...))})
	live, err := c.Live(t.Context(), gatewayWithSmall, r)
	if err != nil || live.Has != "some" || len(live.Left) > 0 {
		t.Errorf("%+v, %v", live, err)
	}
	if n := small.Load(); n > 0 {
		t.Errorf("it asked %d times", n)
	}
}

// If the driver can't see the pods, the Services or the backends, it doesn't know which Tools are live. Then it says so, and guesses nothing.
func TestWithoutTheListsItCantTell(t *testing.T) {
	both := []string{"uid-of-acme", "uid-of-globex"}
	r := renderSmall(t, openapiOrgs(nil))
	for _, kind := range []string{"PodList", "ServiceList", "AgentgatewayBackendList", "AgentgatewayPolicyList"} {
		c := newSmallCluster(t)
		c.deploy(t, r)
		c.create(t, copyAt("gateway-a", "10.0.0.1", corev1.PodRunning))
		c.answers(t, map[string]http.HandlerFunc{"10.0.0.1:80": serves(r.Hash, both...)})
		c.Driver.kube = &blind{Client: c.kube, kind: kind}
		if live, err := c.Live(t.Context(), gatewayWithSmall, r); err == nil {
			t.Errorf("%s: %+v", kind, live)
		}
	}
}

// blind is a client that can't list one kind. For pods, that's only in the namespace of the small gateways.
type blind struct {
	client.Client
	kind string
}

func (b *blind) List(ctx context.Context, l client.ObjectList, opts ...client.ListOption) error {
	kind := l.GetObjectKind().GroupVersionKind().Kind
	if _, pods := l.(*corev1.PodList); pods {
		kind = "PodList"
	}
	o := client.ListOptions{}
	o.ApplyOptions(opts)
	if kind == b.kind && (kind != "PodList" || o.Namespace == smallNamespace) {
		return errors.New("made up")
	}
	return b.Client.List(ctx, l, opts...)
}

// The loop gives Live 20 s in all. Forty that never answer take the time of one.
func TestManySilentOnesAnswerInTime(t *testing.T) {
	t.Parallel()
	in := openapiOrgs(nil)
	tools := &in.Orgs[0].Tools
	for i := range 40 {
		more := (*tools)[0]
		more.Name, more.UID = fmt.Sprintf("more-%02d", i), types.UID(fmt.Sprintf("uid-of-more-%02d", i))
		*tools = append(*tools, more)
		in.Orgs[0].Agents[0].Operations = append(in.Orgs[0].Agents[0].Operations, more.Name+".get_order")
		in.Orgs[0].Roles[more.Name+".get_order"] = []string{"customer"}
	}
	r := renderSmall(t, in)
	c := newSmallCluster(t)
	c.deploy(t, r)
	c.create(t, copyAt("gateway-a", "10.0.0.1", corev1.PodRunning))
	to := map[string]http.HandlerFunc{}
	n := 0
	for _, o := range objectsOf(t, r) {
		if o.GetKind() != "Deployment" {
			continue
		}
		n++
		ip := fmt.Sprintf("10.0.1.%d", n)
		c.create(t, smallPod(fmt.Sprintf("pod-%d", n), o.GetName(), ip))
		if to[o.GetName()] = says(o.GetName()); strings.Contains(o.GetAnnotations()[toolAnnotation], "/more-") {
			to[o.GetName()] = func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
		}
	}
	c.answers(t, map[string]http.HandlerFunc{"10.0.0.1:80": leads(serves(r.Hash, "uid-of-acme", "uid-of-globex"), to)})
	began := time.Now()
	live, err := c.Live(t.Context(), gatewayWithSmall, r)
	if took := time.Since(began); err != nil || live.Has != "all" || n != 42 || took > 2*longestCall {
		t.Fatalf("%d small gateways, after %s: %+v, %v", n, took, live, err)
	}
	if len(live.Left) != 40 || slices.ContainsFunc(live.Left, func(l drivers.Left) bool { return !strings.HasPrefix(l.What, "Tool acme/more-") }) {
		t.Errorf("%d are left: %+v", len(live.Left), live.Left)
	}
}

// A small gateway that somebody deleted comes back with the same configuration, and nothing else is written.
func TestTheSameDeployBringsASmallGatewayBack(t *testing.T) {
	r := renderSmall(t, openapiOrgs(nil))
	n := smallNameOf(t, r, "acme")
	for _, k := range smallKinds {
		c := newSmallCluster(t)
		c.deploy(t, r)
		o := object(k.apiVersion, k.kind)
		o.SetNamespace(smallNamespace)
		o.SetName(n)
		if err := c.kube.Delete(t.Context(), o); err != nil {
			t.Fatal(err)
		}
		c.deploy(t, r)
		if want := []string{"create " + k.kind + "/" + n}; !slices.Equal(*c.log, want) {
			t.Errorf("it wrote %v, and not %v", *c.log, want)
		}
	}
}
