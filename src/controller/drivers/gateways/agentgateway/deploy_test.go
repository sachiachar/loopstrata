package agentgateway

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"loopstrata.org/controller/drivers"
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

func TestItRemovesItsObjectAfterAnotherWrite(t *testing.T) {
	kube, read := changedOnce(t, func(s *corev1.Secret) { s.Annotations = map[string]string{"written-by": "agentgateway"} })
	if err := newDriver(kube, nil).remove(t.Context(), read, "to remove it"); err != nil {
		t.Fatal(err)
	}
	if err := kube.Get(t.Context(), client.ObjectKeyFromObject(read), &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Errorf("it's still there: %v", err)
	}
}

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
	record := func(verb string, o client.Object) error {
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
		if failing && verb == "update" && o.GetName() == "gateway.tools.acme.orders" && o.GetObjectKind().GroupVersionKind().Kind == "AgentgatewayPolicy" {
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
