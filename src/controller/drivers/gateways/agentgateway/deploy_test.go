package agentgateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/testlog"
)

// changedOnce is a client that changes the object once, as agentgateway's controller does when it writes a status, just before the first
// delete. In the run with the real agentgateway, a policy's status changed after its route was removed, and the delete that followed failed.
func changedOnce(t *testing.T, change func(*corev1.Secret)) (client.Client, *corev1.Secret) {
	t.Helper()
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "agw.models.m1", Namespace: "loopstrata-gateways", UID: "secret-uid",
		Labels: map[string]string{ownerLabel: "model-uid", gatewayLabel: "agw", partLabel: "models"}}}
	done := false
	kube := fake.NewClientBuilder().WithObjects(s).WithInterceptorFuncs(interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.DeleteOption) error {
			if !done {
				done = true
				there := &corev1.Secret{}
				if err := c.Get(ctx, client.ObjectKeyFromObject(o), there); err != nil {
					t.Fatal(err)
				}
				change(there)
				if err := c.Update(ctx, there); err != nil {
					t.Fatal(err)
				}
			}
			return c.Delete(ctx, o, opts...)
		},
	}).Build()
	read := &corev1.Secret{}
	if err := kube.Get(t.Context(), types.NamespacedName{Namespace: s.Namespace, Name: s.Name}, read); err != nil {
		t.Fatal(err)
	}
	return kube, read
}

// The driver removes its own object also if somebody wrote to it after the driver read it.
func TestItRemovesItsObjectAfterAnotherWrite(t *testing.T) {
	kube, read := changedOnce(t, func(s *corev1.Secret) { s.Annotations = map[string]string{"written-by": "agentgateway"} })
	if err := newDriver(kube, nil).remove(t.Context(), read, "to remove it"); err != nil {
		t.Fatal(err)
	}
	if err := kube.Get(t.Context(), client.ObjectKeyFromObject(read), &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Errorf("it's still there: %v", err)
	}
}

// If an object became another provider's after the driver read it, the driver doesn't remove it.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestItKeepsAnObjectThatIsNoLongerItsAfterAnotherWrite(t *testing.T) {
	kube, read := changedOnce(t, func(s *corev1.Secret) { s.Labels[gatewayLabel] = "another" })
	if err := newDriver(kube, nil).remove(t.Context(), read, "to remove it"); err != nil {
		t.Fatal(err)
	}
	if err := kube.Get(t.Context(), client.ObjectKeyFromObject(read), &corev1.Secret{}); err != nil {
		t.Errorf("another provider's object was removed: %v", err)
	}
}

// writes is a client of the driver's kinds that records each write, and fails those that fail says.
func writes(t *testing.T, fail func(verb string, o client.Object) error) (client.Client, *[]string) {
	t.Helper()
	var log []string
	var mu sync.Mutex // Deploy writes some at the same time
	record := func(verb string, o client.Object) error {
		mu.Lock()
		defer mu.Unlock()
		kind := o.GetObjectKind().GroupVersionKind().Kind
		if _, ok := o.(*corev1.Secret); ok {
			kind = "Secret"
		}
		if fail != nil {
			if err := fail(verb, o); err != nil {
				return err
			}
		}
		log = append(log, verb+" "+kind+"/"+o.GetName())
		return nil
	}
	kube := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.CreateOption) error {
			if err := record("create", o); err != nil {
				return err
			}
			return c.Create(ctx, o, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.UpdateOption) error {
			if err := record("update", o); err != nil {
				return err
			}
			return c.Update(ctx, o, opts...)
		},
		Delete: func(ctx context.Context, c client.WithWatch, o client.Object, opts ...client.DeleteOption) error {
			if err := record("delete", o); err != nil {
				return err
			}
			return c.Delete(ctx, o, opts...)
		},
	}).Build()
	return kube, &log
}

// probeHash is the hash that the route of an Org's that answers with it gives, as written in the namespace.
func probeHash(t *testing.T, kube client.Client, org string) string {
	return probeHashOf(t, kube, "tools", org)
}

func probeHashOf(t *testing.T, kube client.Client, part, org string) string {
	t.Helper()
	o := object(agw, "AgentgatewayPolicy")
	if err := kube.Get(t.Context(), types.NamespacedName{Namespace: "loopstrata-gateways", Name: "gateway." + part + "." + org}, o); err != nil {
		t.Fatal(err)
	}
	body, _, _ := unstructured.NestedString(o.Object, "spec", "traffic", "directResponse", "body")
	return body
}

// If one write fails, no route that answers with the hash changes: Live can't say `all` while a copy may still have the old rules.
func TestAFailedWriteLeavesTheHashAsItWas(t *testing.T) {
	failing := false
	kube, _ := writes(t, func(verb string, o client.Object) error {
		if failing && verb == "update" && o.GetName() == "gateway.tools.acme.all" && o.GetObjectKind().GroupVersionKind().Kind == "AgentgatewayPolicy" {
			return apierrors.NewConflict(schema.GroupResource{}, o.GetName(), nil)
		}
		return nil
	})
	d := newDriver(kube, nil)
	before := render(t, orgs("tools"))
	if err := d.Deploy(t.Context(), gateway, before); err != nil {
		t.Fatal(err)
	}
	in := orgs("tools")
	in.Orgs[0].Agents[0].Operations = []string{"orders.get_order_status"}
	after := render(t, in)
	failing = true
	if err := d.Deploy(t.Context(), gateway, after); err == nil {
		t.Fatal("no error")
	}
	for _, org := range []string{"acme", "globex"} {
		if h := probeHash(t, kube, org); h != before.Hash {
			t.Errorf("%s's route answers %s, and not the hash before", org, h)
		}
	}
	failing = false
	if err := d.Deploy(t.Context(), gateway, after); err != nil {
		t.Fatal(err)
	}
	if h := probeHash(t, kube, "acme"); h != after.Hash {
		t.Errorf("after a deploy that succeeded, the route answers %s", h)
	}
}

// A route that's taken away is removed before any route that answers with the hash changes.
func TestTheHashChangesAfterEveryRemoval(t *testing.T) {
	kube, log := writes(t, nil)
	d := newDriver(kube, nil)
	if err := d.Deploy(t.Context(), gateway, render(t, orgs("models"))); err != nil {
		t.Fatal(err)
	}
	in := orgs("models")
	in.Orgs[0].Agents[0].Models = nil // acme's route to the model goes
	*log = nil
	if err := d.Deploy(t.Context(), gateway, render(t, in)); err != nil {
		t.Fatal(err)
	}
	removed, probe := slices.Index(*log, "delete HTTPRoute/gateway.models.acme.qwen3-14b-awq"), slices.Index(*log, "update AgentgatewayPolicy/gateway.models.acme")
	if removed < 0 || probe < 0 || removed > probe || !strings.HasPrefix((*log)[len(*log)-1], "update AgentgatewayPolicy/gateway.models.") {
		t.Errorf("the writes were %v", *log)
	}
}

// A model's key goes before its backend. If it can't go, the backend stays, and the next deploy finds the key by it.
func TestAKeyThatCantBeRemovedIsRemovedAtTheNextDeploy(t *testing.T) {
	failed := false
	kube, _ := writes(t, func(verb string, o client.Object) error {
		if _, ok := o.(*corev1.Secret); ok && verb == "delete" && !failed {
			failed = true
			return apierrors.NewTimeoutError("made up", 1)
		}
		return nil
	})
	d := newDriver(kube, nil)
	if err := d.Deploy(t.Context(), gateway, render(t, orgs("models"))); err != nil {
		t.Fatal(err)
	}
	in := orgs("models")
	for i := range in.Orgs {
		for j := range in.Orgs[i].Agents {
			in.Orgs[i].Agents[j].Models = nil
		}
	}
	none := render(t, in)
	if err := d.Deploy(t.Context(), gateway, none); err == nil {
		t.Fatal("no error")
	}
	key := types.NamespacedName{Namespace: "loopstrata-gateways", Name: "gateway.models.qwen3-14b-awq"}
	if err := kube.Get(t.Context(), key, object(agw, "AgentgatewayBackend")); err != nil {
		t.Errorf("the backend went before its key: %v", err)
	}
	if err := d.Deploy(t.Context(), gateway, none); err != nil {
		t.Fatal(err)
	}
	if err := kube.Get(t.Context(), key, &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Errorf("the key is still there: %v", err)
	}
	if err := kube.Get(t.Context(), key, object(agw, "AgentgatewayBackend")); !apierrors.IsNotFound(err) {
		t.Errorf("the backend is still there: %v", err)
	}
}

// A Model deleted and made again under its name has a new uid. Its objects of the earlier uid are removed, and the next deploy writes them
// again. An object of that name without the driver's labels is another's, and stays.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
func TestAModelMadeAgainGetsItsObjects(t *testing.T) {
	kube, _ := writes(t, nil)
	d := newDriver(kube, nil)
	if err := d.Deploy(t.Context(), gateway, render(t, orgs("models"))); err != nil {
		t.Fatal(err)
	}
	in := orgs("models")
	in.Models[0].UID = "model-uid-made-again"
	again := render(t, in)
	if err := d.Deploy(t.Context(), gateway, again); err == nil {
		t.Fatal("no error")
	}
	if err := d.Deploy(t.Context(), gateway, again); err != nil {
		t.Fatal(err)
	}
	key := types.NamespacedName{Namespace: "loopstrata-gateways", Name: "gateway.models.qwen3-14b-awq"}
	for _, o := range []client.Object{&corev1.Secret{}, object(agw, "AgentgatewayBackend")} {
		if err := kube.Get(t.Context(), key, o); err != nil || o.GetLabels()[ownerLabel] != "model-uid-made-again" {
			t.Errorf("%T: %v %v", o, o.GetLabels(), err)
		}
	}
	if h := probeHashOf(t, kube, "models", "acme"); h != again.Hash {
		t.Errorf("the hash is %s", h)
	}

	// Without the driver's labels: NotOurs, and it stays.
	theirs := object(agw, "AgentgatewayBackend")
	if err := kube.Get(t.Context(), key, theirs); err != nil {
		t.Fatal(err)
	}
	theirs.SetLabels(map[string]string{"made-by": "somebody"})
	if err := kube.Update(t.Context(), theirs); err != nil {
		t.Fatal(err)
	}
	var e *drivers.Error
	if err := d.Deploy(t.Context(), gateway, again); !errors.As(err, &e) || e.Reason != "NotOurs" {
		t.Errorf("%v", err)
	}
	if err := kube.Get(t.Context(), key, theirs); err != nil || theirs.GetLabels()["made-by"] != "somebody" {
		t.Errorf("another's object was changed or removed: %v", err)
	}
}

// A right that's taken away goes also when nothing can be written: the removals come before every write.
//
// Rule: SECURITY.md#what-counts
func TestARightThatIsTakenAwayGoesBeforeAnyWrite(t *testing.T) {
	failing := false
	var early []string
	kube, log := writes(t, func(verb string, o client.Object) error {
		if failing && verb != "delete" {
			early = append(early, verb+" "+o.GetName())
			return apierrors.NewTimeoutError("made up", 1)
		}
		if failing && len(early) > 0 {
			t.Errorf("%s was removed after a write: %v", o.GetName(), early)
		}
		return nil
	})
	d := newDriver(kube, nil)
	before := render(t, orgs("tools"))
	if err := d.Deploy(t.Context(), gateway, before); err != nil {
		t.Fatal(err)
	}
	in := orgs("tools")
	in.Orgs[0].Tools = nil
	*log, failing = nil, true
	if err := d.Deploy(t.Context(), gateway, render(t, in)); err == nil {
		t.Fatal("no error")
	}
	inOrder(t, *log, "delete HTTPRoute/gateway.tools.acme.all", "delete AgentgatewayPolicy/gateway.tools.acme.all", "delete AgentgatewayBackend/gateway.tools.acme.all")
	if len(early) == 0 || probeHash(t, kube, "acme") != before.Hash {
		t.Errorf("the writes that failed are %v, and the hash is %s", early, probeHash(t, kube, "acme"))
	}
}

// One route that can't be removed doesn't keep the others there. But no policy goes then: a route must never be there without its own.
func TestARouteThatCantBeRemovedKeepsItsPolicy(t *testing.T) {
	failing := false
	kube, _ := writes(t, func(verb string, o client.Object) error {
		if failing && verb == "delete" && o.GetName() == "gateway.tools.acme.all" && o.GetObjectKind().GroupVersionKind().Kind == "HTTPRoute" {
			return apierrors.NewTimeoutError("made up", 1)
		}
		return nil
	})
	d := newDriver(kube, nil)
	if err := d.Deploy(t.Context(), gateway, render(t, orgs("tools"))); err != nil {
		t.Fatal(err)
	}
	in := orgs("tools")
	in.Orgs[0].Tools, in.Orgs[1].Tools = nil, nil
	none := render(t, in)
	there := func(kind, name string) bool {
		o := object(map[string]string{"HTTPRoute": gwAPI, "AgentgatewayPolicy": agw}[kind], kind)
		return kube.Get(t.Context(), types.NamespacedName{Namespace: "loopstrata-gateways", Name: name}, o) == nil
	}
	failing = true
	if err := d.Deploy(t.Context(), gateway, none); err == nil {
		t.Fatal("no error")
	}
	if there("HTTPRoute", "gateway.tools.globex.all") {
		t.Error("the other route is still there")
	}
	if !there("HTTPRoute", "gateway.tools.acme.all") || !there("AgentgatewayPolicy", "gateway.tools.acme.all") {
		t.Error("the route that can't be removed lost its policy")
	}
	failing = false
	if err := d.Deploy(t.Context(), gateway, none); err != nil {
		t.Fatal(err)
	}
	if there("HTTPRoute", "gateway.tools.acme.all") || there("AgentgatewayPolicy", "gateway.tools.acme.all") {
		t.Error("the next deploy doesn't finish the work")
	}
}

// All policies of an Org get its new hash. The one that takes a right away is among the first, wherever its name is in the order.
func TestAPolicyThatTakesARightAwayIsWrittenFirst(t *testing.T) {
	many := func() drivers.Accepted {
		in := orgs("models")
		in.Orgs = in.Orgs[:1]
		first, names := in.Models[0], []string(nil)
		in.Models = nil
		for i := range 100 {
			m := first
			m.Name, m.UID = fmt.Sprintf("model-%03d", i), types.UID(fmt.Sprintf("uid-%03d", i))
			in.Models, names = append(in.Models, m), append(names, m.Name)
		}
		in.Orgs[0].Agents = []drivers.Rights{{Name: "a", UID: "uid-a", Client: "agent-a", Models: names}, {Name: "b", UID: "uid-b", Client: "agent-b", Models: names}}
		return in
	}
	kube, log := writes(t, nil)
	d := newDriver(kube, nil)
	if err := d.Deploy(t.Context(), gateway, render(t, many())); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*drivers.Rules){
		"a grant that's gone": func(o *drivers.Rules) { o.Agents[1].Models = o.Agents[1].Models[:99] },
		// Only an agent with one Model has the limit, so one policy changes its rules.
		"a limit": func(o *drivers.Rules) {
			o.Agents = append(o.Agents, drivers.Rights{Name: "c", UID: "uid-c", Client: "agent-c", Models: o.Agents[0].Models[99:], Limits: drivers.Limits{TokensPerDay: 5}})
		},
	} {
		in := many()
		change(&in.Orgs[0])
		*log = nil
		r, err := d.Render(counting, in)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.Deploy(t.Context(), counting, r); err != nil {
			t.Fatal(err)
		}
		if at := slices.Index(*log, "update AgentgatewayPolicy/gateway.models.acme.model-099"); at < 0 || at >= atOnce || len(*log) != 101 {
			t.Errorf("%s: it's write %d of %d", name, at, len(*log))
		}
	}
}

// A new key of a Model is written, though nothing else of the configuration changes but the hash.
func TestANewKeyIsDeployed(t *testing.T) {
	kube, log := writes(t, nil)
	d := newDriver(kube, nil)
	if err := d.Deploy(t.Context(), gateway, render(t, orgs("models"))); err != nil {
		t.Fatal(err)
	}
	in := orgs("models")
	in.Models[0].Service.Version = "42"
	in.Models[0].Service.Credential = drivers.NewCredential(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "in-house",
		Annotations: map[string]string{drivers.HostsAnnotation: "models.internal.example.net,gateway.example-gateways.svc.cluster.local"}},
		Data: map[string][]byte{"api-key": []byte("another-made-up-key")}})
	*log = nil
	if err := d.Deploy(t.Context(), gateway, render(t, in)); err != nil {
		t.Fatal(err)
	}
	inOrder(t, *log, "update Secret/gateway.models.qwen3-14b-awq", "update AgentgatewayPolicy/gateway.models.acme.qwen3-14b-awq", "update AgentgatewayPolicy/gateway.models.acme")
}

// Somebody else can write an object between the list and the driver's write. agentgateway's controller does, for a status: then it's written all
// the same. If it isn't the driver's any more, it stays.
func TestAnObjectThatChangedSinceTheList(t *testing.T) {
	for name, c := range map[string]struct {
		change func(o *unstructured.Unstructured)
		reason string
	}{
		"a status":        {func(o *unstructured.Unstructured) { o.Object["status"] = map[string]any{"accepted": true} }, ""},
		"another's label": {func(o *unstructured.Unstructured) { o.SetLabels(map[string]string{"made-by": "somebody"}) }, "NotOurs"},
	} {
		t.Run(name, func(t *testing.T) {
			kube, _ := writes(t, nil)
			if err := newDriver(kube, nil).Deploy(t.Context(), gateway, render(t, orgs("tools"))); err != nil {
				t.Fatal(err)
			}
			in := orgs("tools")
			in.Orgs[0].Agents = in.Orgs[0].Agents[:1]
			after := render(t, in)
			key := types.NamespacedName{Namespace: "loopstrata-gateways", Name: "gateway.tools.acme.all"}
			changed := false
			between := interceptor.NewClient(kube.(client.WithWatch), interceptor.Funcs{
				Update: func(ctx context.Context, w client.WithWatch, o client.Object, opts ...client.UpdateOption) error {
					if o.GetName() == key.Name && o.GetObjectKind().GroupVersionKind().Kind == "AgentgatewayPolicy" && !changed {
						changed = true
						there := object(agw, "AgentgatewayPolicy")
						if err := w.Get(ctx, key, there); err != nil {
							return err
						}
						c.change(there)
						if err := w.Update(ctx, there); err != nil {
							return err
						}
					}
					return w.Update(ctx, o, opts...)
				}})
			err := newDriver(between, nil).Deploy(t.Context(), gateway, after)
			e, _ := errors.AsType[*drivers.Error](err)
			if !changed || (c.reason == "") != (err == nil) || (e != nil && e.Reason != c.reason) {
				t.Fatalf("changed: %v. The deploy says %v", changed, err)
			}
			there := object(agw, "AgentgatewayPolicy")
			if err := kube.Get(t.Context(), key, there); err != nil {
				t.Fatal(err)
			}
			if c.reason == "NotOurs" && there.GetLabels()["made-by"] != "somebody" {
				t.Errorf("another's object has the labels %v", there.GetLabels())
			}
			if want := find(objectsOf(t, after), "AgentgatewayPolicy", key.Name); (c.reason == "") != slices.Equal(expressions(want), expressions(there)) {
				t.Errorf("its rules are %v", expressions(there))
			}
		})
	}
}

// A crash in one of the calls reaches the caller, and doesn't end the program.
func TestACrashReachesTheCaller(t *testing.T) {
	defer func() {
		if v := recover(); v == nil || !strings.Contains(fmt.Sprint(v), "made up") {
			t.Errorf("it says %v", v)
		}
	}()
	each([]int{1, 2, 3}, func(i int) error {
		if i == 2 {
			panic("made up")
		}
		return nil
	})
}

// The log is the record of what the controller did here: a line for each write, and none if there was nothing to do.
//
// Rule: docs/CONTROLLER.md#the-log-of-changes
func TestEachChangeIsInTheLog(t *testing.T) {
	c := newSmallCluster(t)
	ctx, lines := testlog.Into(t.Context())
	d := newDriver(c.kube, nil)
	d.waits = c.waits
	for _, step := range []struct {
		what string
		r    drivers.Rendered
		some bool
	}{
		{"models", render(t, orgs("models")), true},
		{"models again", render(t, orgs("models")), false},
		{"no models", render(t, drivers.Accepted{Part: "models"}), true},
		{"tools", renderSmall(t, openapiOrgs(nil)), true},
		{"tools again", renderSmall(t, openapiOrgs(nil)), false},
		{"no tools", renderSmall(t, drivers.Accepted{Part: "tools"}), true},
	} {
		*c.log = nil
		before := len(lines())
		if err := d.Deploy(ctx, gatewayWithSmall, step.r); err != nil {
			t.Fatal(step.what, err)
		}
		got := lines()[before:]
		if len(got) != len(*c.log) || len(got) > 0 != step.some {
			t.Errorf("%s: wrote %v, and the log has\n%s", step.what, *c.log, strings.Join(got, "\n"))
		}
		for _, w := range *c.log {
			_, object, _ := strings.Cut(w, "/")
			if !strings.Contains(strings.Join(got, "\n"), object) {
				t.Errorf("%s: %s isn't in the log", step.what, w)
			}
		}
	}
	if text := strings.Join(lines(), "\n"); strings.Contains(text, "made-up-key") {
		t.Error("a key is in the log")
	}
	*c.log = nil
	c.fail = func(string, client.Object) error { return apierrors.NewConflict(schema.GroupResource{}, "x", nil) }
	before := len(lines())
	if err := d.Deploy(ctx, gateway, render(t, orgs("models"))); err == nil || len(lines()) != before {
		t.Errorf("a conflict changes nothing, and gave %v and %v", err, lines()[before:])
	}
}

// The API server answers 422 both for a resource that isn't valid and for one that an admission policy refuses. So the message names both, and
// repeats nothing of the answer: that can hold the object's content.
func TestARefusalNamesAnAdmissionPolicyToo(t *testing.T) {
	answer := apierrors.NewInvalid(schema.GroupKind{Kind: "Secret"}, "a-model", field.ErrorList{field.Invalid(field.NewPath("data"), "from the object", "refused")})
	err := asked(answer, "to write the Secret a-model")
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"to write the Secret a-model", "this version of agentgateway", "an admission policy"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message doesn't name %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "from the object") {
		t.Errorf("the message repeats the object's content: %v", err)
	}
}

// With --debug, each call to the API server and to a copy has a line. None has a key, or the value of one.
//
// Rule: docs/CONTROLLER.md#to-find-a-fault-in-a-driver
func TestEachCallIsInTheDebugLog(t *testing.T) {
	c := newSmallCluster(t)
	ctx, lines := testlog.Debug(t.Context())
	d := newDriver(c.kube, nil)
	d.waits = c.waits
	if err := d.Deploy(ctx, gatewayWithSmall, renderSmall(t, openapiOrgs(nil))); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(lines(), "\n")
	for _, want := range []string{"called a provider", `"call":"list `, `"call":"create Deployment `, `"answer":"OK"`, "changed a provider"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %s in\n%s", want, text)
		}
	}
	if strings.Contains(text, "made-up-key") || strings.Contains(text, secretValue) {
		t.Error("a key is in the log")
	}
	ctx, lines = testlog.Debug(t.Context())
	nobody := newDriver(nil, func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("hunter2") })
	nobody.ask(ctx, "10.0.0.1:1", []string{"/a"})
	if text := strings.Join(lines(), "\n"); len(lines()) != 1 || !strings.Contains(text, "ask the copy at 10.0.0.1:1") || strings.Contains(text, "hunter2") {
		t.Error(text)
	}
}
