package substrate

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/testcluster"
	"loopstrata.org/controller/testlog"
)

// installed puts the two objects there, as Substrate's installer does, and a driver that has the controller's own rights.
// Nothing runs a Deployment here, so roll plays that part.
func installed(t *testing.T, text string) *Driver {
	t.Helper()
	labels := map[string]string{"app": provider}
	for _, o := range []client.Object{
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: list, Namespace: system}, Data: map[string]string{listFile: text}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: provider, Namespace: system}, Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: map[string]string{"someone": "else"}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: provider, Image: "x"}}}}}},
	} {
		if err := cluster.Admin.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cluster.Admin.Delete(context.Background(), o) }) // the test's own context has ended by then
	}
	roll(t)
	d := New(cluster.Controller)
	d.share, d.settle = 0, 0
	return d
}

func get[T client.Object](t *testing.T, o T, name string) T {
	t.Helper()
	if err := cluster.Admin.Get(t.Context(), client.ObjectKey{Namespace: system, Name: name}, o); err != nil {
		t.Fatal(err)
	}
	return o
}

func roll(t *testing.T) {
	t.Helper()
	d := get(t, &appsv1.Deployment{}, provider)
	d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}
	if err := cluster.Admin.Status().Update(t.Context(), d); err != nil {
		t.Fatal(err)
	}
}

func restarts(t *testing.T) int64 { return get(t, &appsv1.Deployment{}, provider).Generation - 1 }

func text(t *testing.T) string { return get(t, &corev1.ConfigMap{}, list).Data[listFile] }

func let(t *testing.T, d *Driver, space, namespace string) error {
	t.Helper()
	return d.LetRead(t.Context(), drivers.Provider{}, space, namespace)
}

const acmes = `policies:
- allowedNamespaces:
  - acme
  atespace: acme-3f9c21ab
  secretSelector:
    matchLabels:
      loopstrata.org/credential: "true"
`

// The driver adds an Org to the list of those whose sandboxes may use Secrets. Then it restarts the credential provider once. It says
// done only when the new pod runs.
func TestTheListAndTheRestart(t *testing.T) {
	d := installed(t, "# a comment\npolicies: []\n")
	is(t, let(t, d, "acme-3f9c21ab", "acme"), "NoAnswer", true)
	if text(t) != acmes {
		t.Fatal(text(t))
	}
	is(t, let(t, d, "acme-3f9c21ab", "acme"), "NoAnswer", true) // the new pod isn't there yet
	if restarts(t) != 1 {
		t.Fatal("restarted", restarts(t))
	}
	roll(t)
	for range 3 {
		if err := let(t, d, "acme-3f9c21ab", "acme"); err != nil {
			t.Fatal(err)
		}
	}
	if restarts(t) != 1 {
		t.Error("it restarts without a change")
	}
	if a := get(t, &appsv1.Deployment{}, provider).Spec.Template.Annotations; a["someone"] != "else" {
		t.Error("another's annotation is gone", a)
	}
}

// A change waits for others, also if another controller goes on with it.
func TestChangesShareARestart(t *testing.T) {
	d := installed(t, "policies: []\n")
	d.share = 3 * time.Second
	is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true)
	began := time.Now()
	next := New(cluster.Controller)
	next.share, next.settle = d.share, 0
	for i, name := range []string{"two", "three"} {
		is(t, let(t, next, fmt.Sprintf("%s-%08d", name, i), name), "NoAnswer", true)
		is(t, let(t, next, "one-11111111", "one"), "NoAnswer", true)
	}
	if restarts(t) != 0 {
		t.Fatal("it didn't wait")
	}
	for restarts(t) == 0 {
		if time.Since(began) > 10*time.Second {
			t.Fatal("it never restarts")
		}
		time.Sleep(100 * time.Millisecond)
		is(t, let(t, next, "one-11111111", "one"), "NoAnswer", true)
	}
	if took := time.Since(began); took < 2*time.Second {
		t.Error("restarted after", took)
	}
	roll(t)
	for i, name := range []string{"two", "three"} {
		if err := let(t, next, fmt.Sprintf("%s-%08d", name, i), name); err != nil {
			t.Error(err)
		}
	}
	if restarts(t) != 1 {
		t.Error("restarts:", restarts(t))
	}
}

// A change just before the restart is due moves it a little: a pod could start with the list as it was.
func TestALateChangeSettles(t *testing.T) {
	d := installed(t, "policies: []\n")
	d.share, d.settle = time.Second, 0
	is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true)
	first := get(t, &corev1.ConfigMap{}, list).Annotations[due]
	d.settle = 3 * time.Second
	is(t, let(t, d, "two-22222222", "two"), "NoAnswer", true)
	at, err := time.Parse(time.RFC3339Nano, get(t, &corev1.ConfigMap{}, list).Annotations[due])
	if err != nil || time.Until(at) < 2*time.Second {
		t.Errorf("due at %s, first at %s, %v", at, first, err)
	}
	time.Sleep(1500 * time.Millisecond)
	is(t, let(t, d, "two-22222222", "two"), "NoAnswer", true)
	if restarts(t) != 0 {
		t.Error("it didn't settle")
	}
}

// Six Orgs at once all get into the list, and none is lost.
func TestSeveralAtOnce(t *testing.T) {
	d := installed(t, "policies: []\n")
	var all sync.WaitGroup
	for i := range 6 {
		all.Go(func() {
			for range 500 {
				if err := d.LetRead(t.Context(), drivers.Provider{}, fmt.Sprintf("org%d-00000000", i), fmt.Sprintf("org%d", i)); err == nil {
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Errorf("org%d never gets there", i)
		})
	}
	stop := make(chan struct{})
	var kubelet sync.WaitGroup
	kubelet.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
				there := &appsv1.Deployment{}
				if cluster.Admin.Get(t.Context(), client.ObjectKey{Namespace: system, Name: provider}, there) == nil {
					there.Status = appsv1.DeploymentStatus{ObservedGeneration: there.Generation, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}
					_ = cluster.Admin.Status().Update(t.Context(), there)
				}
			}
		}
	})
	all.Wait()
	close(stop)
	kubelet.Wait()
	var now grants
	if err := yaml.Unmarshal([]byte(text(t)), &now); err != nil || len(now.Policies) != 6 {
		t.Fatal(err, text(t))
	}
}

// Nothing is changed if another space may already read the Org's namespace, or if the driver can't read the list. An entry of the Org's
// own that allows too much is made narrow.
//
// Rule: docs/CONTROLLER.md#the-owner-mark
// Rule: SECURITY.md#what-counts
func TestOthersEntries(t *testing.T) {
	theirs := "- atespace: team-a\n  allowedNamespaces: [theirs]\n"
	for name, c := range map[string]struct{ before, reason string }{
		"another space may read the namespace":   {"policies:\n- atespace: acme-77aa11bb\n  allowedNamespaces: [acme]\n", "NotOurs"},
		"another may, among others":              {"policies:\n- atespace: team-a\n  allowedNamespaces: [x, acme]\n  secretSelector: {matchLabels: {a: b}}\n", "NotOurs"},
		"a field that the provider doesn't know": {"policies:\n- atespace: team-a\n  allowedNamespaces: [x]\n  expires: never\n", "Refused"},
		"no atespace":                            {"policies:\n- allowedNamespaces: [x]\n", "Refused"},
		"a label that can't be":                  {"policies:\n- atespace: team-a\n  allowedNamespaces: [x]\n  secretSelector: {matchLabels: {'bad key!': b}}\n", "Refused"},
		"a label's value that can't be":          {"policies:\n- atespace: team-a\n  allowedNamespaces: [x]\n  secretSelector: {matchLabels: {a: 'b!'}}\n", "Refused"},
		"not YAML":                               {"{", "Refused"},
	} {
		t.Run(name, func(t *testing.T) {
			d := installed(t, c.before)
			is(t, let(t, d, "acme-3f9c21ab", "acme"), c.reason, false)
			if text(t) != c.before || restarts(t) != 0 {
				t.Error("something was changed")
			}
		})
	}
	// Entries for our space that allow more than they should, such as every Secret or another namespace.
	t.Run("our own is too wide", func(t *testing.T) {
		d := installed(t, "policies:\n"+theirs+"- atespace: acme-3f9c21ab\n  allowedNamespaces: [acme]\n- atespace: acme-3f9c21ab\n  allowedNamespaces: [other]\n")
		is(t, let(t, d, "acme-3f9c21ab", "acme"), "NoAnswer", true)
		var now grants
		if err := yaml.UnmarshalStrict([]byte(text(t)), &now); err != nil || len(now.Policies) != 2 || now.Policies[0].Atespace != "team-a" || now.Policies[0].SecretSelector != nil {
			t.Fatal(err, text(t))
		}
		if !strings.Contains(text(t), "loopstrata.org/credential") || strings.Contains(text(t), "other") {
			t.Error(text(t))
		}
	})
}

// Without the provider's list in the cluster, the driver refuses and says so.
func TestNotInstalled(t *testing.T) {
	is(t, let(t, New(cluster.Controller), "acme-3f9c21ab", "acme"), "Refused", false)
}

// The provider can read every Secret of the cluster. So the controller, with its own rights, can't turn it into another program.
//
// Rule: docs/CONTROLLER.md#what-the-admission-policies-refuse
func TestTheControllerOnlyRestarts(t *testing.T) {
	installed(t, "policies: []\n")
	try := func(change func(*appsv1.Deployment)) error {
		d := get(t, &appsv1.Deployment{}, provider)
		before := d.DeepCopy()
		change(d)
		return cluster.Controller.Patch(t.Context(), d, client.MergeFrom(before), client.DryRunAll)
	}
	testcluster.Eventually(t, func() error { // the API server takes a moment to start with a policy
		if try(func(d *appsv1.Deployment) { d.Spec.Paused = true }) == nil {
			return errors.New("the policy doesn't refuse")
		}
		return nil
	})
	if err := try(func(d *appsv1.Deployment) { d.Spec.Template.Annotations[read] = "x" }); err != nil {
		t.Error("the annotation that restarts it:", err)
	}
	for name, change := range map[string]func(*appsv1.Deployment){
		"another image":   func(d *appsv1.Deployment) { d.Spec.Template.Spec.Containers[0].Image = "evil" },
		"another command": func(d *appsv1.Deployment) { d.Spec.Template.Spec.Containers[0].Args = []string{"x"} },
		"one more container": func(d *appsv1.Deployment) {
			d.Spec.Template.Spec.Containers = append(d.Spec.Template.Spec.Containers, corev1.Container{Name: "e", Image: "e"})
		},
		"another account":         func(d *appsv1.Deployment) { d.Spec.Template.Spec.ServiceAccountName = "x" },
		"no replicas":             func(d *appsv1.Deployment) { d.Spec.Replicas = new(int32(0)) },
		"paused":                  func(d *appsv1.Deployment) { d.Spec.Paused = true },
		"a finalizer of its pods": func(d *appsv1.Deployment) { d.Spec.Template.Finalizers = []string{"example.net/stay"} },
		"a name of its pods":      func(d *appsv1.Deployment) { d.Spec.Template.GenerateName = "x" },
		"a label of its pods":     func(d *appsv1.Deployment) { d.Spec.Template.Labels["x"] = "y" },
		"another annotation":      func(d *appsv1.Deployment) { d.Spec.Template.Annotations["x"] = "y" },
		"another's annotation":    func(d *appsv1.Deployment) { d.Spec.Template.Annotations["someone"] = "new" },
		"one less":                func(d *appsv1.Deployment) { delete(d.Spec.Template.Annotations, "someone") },
		"a label":                 func(d *appsv1.Deployment) { d.Labels = map[string]string{"x": "y"} },
		"an owner": func(d *appsv1.Deployment) {
			d.OwnerReferences = []metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: "x", UID: "x"}}
		},
	} {
		if err := try(change); err == nil || !strings.Contains(err.Error(), "restarts.loopstrata.org") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// No right at all.
	other := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "ate-api-server", Namespace: system}}
	if err := cluster.Controller.Patch(t.Context(), other, client.RawPatch("application/merge-patch+json", []byte(`{"spec":{"paused":true}}`))); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Error("another Deployment:", err)
	}
	if err := cluster.Controller.Get(t.Context(), client.ObjectKey{Namespace: system, Name: "ate-api-authentication"}, &corev1.ConfigMap{}); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Error("another ConfigMap:", err)
	}
	if err := cluster.Controller.Delete(t.Context(), get(t, &appsv1.Deployment{}, provider)); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Error("a delete:", err)
	}
}

// change writes the list as a person does, with kubectl.
func change(t *testing.T, do func(*corev1.ConfigMap)) {
	t.Helper()
	l := get(t, &corev1.ConfigMap{}, list)
	do(l)
	if err := cluster.Admin.Update(t.Context(), l); err != nil {
		t.Fatal(err)
	}
}

// ready brings these Orgs to the point where their Secrets can be read.
func ready(t *testing.T, d *Driver, names ...string) {
	t.Helper()
	for range 10 {
		var last error
		for _, n := range names {
			last = cmp.Or(last, let(t, d, n+"-11111111", n))
		}
		if last == nil {
			return
		}
		roll(t)
	}
	t.Fatal("not ready")
}

// Somebody takes an entry away, the provider restarts by itself, and the driver writes the same text again. Nothing but a restart helps then.
func TestAnothersChange(t *testing.T) {
	for name, to := range map[string]string{
		"it's gone":    "policies: []\n",
		"it's wider":   "policies:\n- atespace: one-11111111\n  allowedNamespaces: [one, two]\n",
		"one more":     "policies:\n- atespace: one-11111111\n  allowedNamespaces: [one]\n  secretSelector: {matchLabels: {loopstrata.org/credential: 'true'}}\n- atespace: team-a\n  allowedNamespaces: [theirs]\n",
		"no more text": "",
	} {
		t.Run(name, func(t *testing.T) {
			d := installed(t, "policies: []\n")
			ready(t, d, "one")
			had := restarts(t)
			change(t, func(l *corev1.ConfigMap) { l.Data[listFile] = to })
			roll(t) // the provider has read that now
			is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true)
			ready(t, d, "one")
			if restarts(t) != had+1 {
				t.Error("restarts:", restarts(t)-had)
			}
		})
	}
}

// A new Org, and the minute that its restart waits, change nothing for one that's there.
func TestANewOrgLeavesTheOthersReady(t *testing.T) {
	d := installed(t, "policies: []\n")
	ready(t, d, "one")
	d.share = time.Minute
	err := let(t, d, "two-11111111", "two")
	is(t, err, "NoAnswer", true)
	if e, _ := errors.AsType[*drivers.Error](err); e.After < 50*time.Second || e.After > time.Minute {
		t.Error("look again after", e.After)
	}
	if err := let(t, d, "one-11111111", "one"); err != nil {
		t.Error(err)
	}
	if restarts(t) != 1 {
		t.Error("restarts:", restarts(t))
	}
	// But not if the provider is gone.
	there := get(t, &appsv1.Deployment{}, provider)
	there.Status.AvailableReplicas, there.Status.ReadyReplicas = 0, 0
	if err := cluster.Admin.Status().Update(t.Context(), there); err != nil {
		t.Fatal(err)
	}
	is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true)
}

// The restart is done only when the new pod is there, answers, and is the only one.
func TestWhenItsRestarted(t *testing.T) {
	d := installed(t, "policies: []\n")
	is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true)
	for name, s := range map[string]appsv1.DeploymentStatus{
		"not seen yet":               {ObservedGeneration: 1, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1},
		"only the old pod":           {ObservedGeneration: 2, Replicas: 1, UpdatedReplicas: 0, AvailableReplicas: 1},
		"the old pod is still there": {ObservedGeneration: 2, Replicas: 2, UpdatedReplicas: 1, AvailableReplicas: 2},
		"the new one doesn't answer": {ObservedGeneration: 2, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 0},
	} {
		there := get(t, &appsv1.Deployment{}, provider)
		there.Status = s
		there.Status.ReadyReplicas = s.AvailableReplicas
		if err := cluster.Admin.Status().Update(t.Context(), there); err != nil {
			t.Fatal(name, err)
		}
		t.Run(name, func(t *testing.T) { is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true) })
	}
	roll(t)
	if err := let(t, d, "one-11111111", "one"); err != nil {
		t.Error(err)
	}
	none := get(t, &appsv1.Deployment{}, provider)
	none.Spec.Replicas = new(int32(0))
	if err := cluster.Admin.Update(t.Context(), none); err != nil {
		t.Fatal(err)
	}
	none.Status = appsv1.DeploymentStatus{ObservedGeneration: none.Generation}
	if err := cluster.Admin.Status().Update(t.Context(), none); err != nil {
		t.Fatal(err)
	}
	is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true)
}

// A time that makes no sense must neither restart at once nor wait for ever.
func TestTheTimeOfTheRestart(t *testing.T) {
	in := func(after time.Duration) string { return time.Now().Add(after).UTC().Format(time.RFC3339Nano) }
	for name, c := range map[string]struct {
		due      string
		from, to time.Duration // what it's then
	}{
		"missing":                {"", 50 * time.Second, 61 * time.Second},
		"no time":                {"tomorrow", 50 * time.Second, 61 * time.Second},
		"a year ahead":           {in(365 * 24 * time.Hour), 50 * time.Second, 61 * time.Second},
		"another clock is ahead": {in(80 * time.Second), 70 * time.Second, 81 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			d := installed(t, "policies: []\n")
			d.share, d.settle = time.Minute, 10*time.Second
			is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true)
			change(t, func(l *corev1.ConfigMap) { l.Annotations[due] = c.due })
			is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true)
			at, err := time.Parse(time.RFC3339Nano, get(t, &corev1.ConfigMap{}, list).Annotations[due])
			if left := time.Until(at); err != nil || left < c.from || left > c.to || restarts(t) != 0 {
				t.Errorf("%s left, %d restarts, %v", left, restarts(t), err)
			}
		})
	}
	t.Run("long past, and then a change", func(t *testing.T) {
		d := installed(t, "policies: []\n")
		ready(t, d, "one")
		d.share, d.settle = time.Minute, 10*time.Second
		change(t, func(l *corev1.ConfigMap) { l.Annotations[due] = in(-time.Hour) })
		is(t, let(t, d, "two-11111111", "two"), "NoAnswer", true)
		if at, _ := time.Parse(time.RFC3339Nano, get(t, &corev1.ConfigMap{}, list).Annotations[due]); time.Until(at) < 50*time.Second {
			t.Error("it waits only", time.Until(at))
		}
	})
}

// between is a client that lets somebody else write just before the driver does.
type between struct {
	client.Client
	first func()
}

func (b between) Update(ctx context.Context, o client.Object, opts ...client.UpdateOption) error {
	b.first()
	return b.Client.Update(ctx, o, opts...)
}

func (b between) Patch(ctx context.Context, o client.Object, p client.Patch, opts ...client.PatchOption) error {
	b.first()
	return b.Client.Patch(ctx, o, p, opts...)
}

// Somebody can change the list or the provider between the driver's look and its write. Their change stays, and the driver tries again.
func TestSomebodyWritesMeanwhile(t *testing.T) {
	d := installed(t, "policies: []\n")
	const theirs = "policies:\n- allowedNamespaces: [x]\n  atespace: team-a\n"
	d.kube = between{cluster.Controller, func() { change(t, func(l *corev1.ConfigMap) { l.Data[listFile] = theirs }) }}
	is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true)
	if text(t) != theirs {
		t.Fatal("the other's change is gone:", text(t))
	}
	d.kube, d.share, d.settle = cluster.Controller, time.Second, 0
	is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true) // the list is written, and the restart waits
	time.Sleep(time.Second)
	d.kube = between{cluster.Controller, func() {
		there := get(t, &appsv1.Deployment{}, provider)
		there.Spec.Template.Annotations["someone"] = "new"
		if err := cluster.Admin.Update(t.Context(), there); err != nil {
			t.Fatal(err)
		}
	}}
	is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true)
	if a := get(t, &appsv1.Deployment{}, provider).Spec.Template.Annotations; a["someone"] != "new" || a[read] != "" {
		t.Error("it wrote over the other's change:", a)
	}
}

// A ConfigMap without the list is refused, and not filled.
func TestAnEmptyConfigMap(t *testing.T) {
	d := installed(t, "policies: []\n")
	change(t, func(l *corev1.ConfigMap) { l.Data = nil })
	is(t, let(t, d, "one-11111111", "one"), "Refused", false)
}

// A moment passes between another's change and the restart. What was known before doesn't count any more.
func TestAnothersChangeSettles(t *testing.T) {
	d := installed(t, "policies: []\n")
	ready(t, d, "one")
	change(t, func(l *corev1.ConfigMap) { l.Data[listFile] += "# by hand\n" })
	d.settle = time.Minute
	is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true)
	if restarts(t) != 1 {
		t.Error("it didn't settle")
	}
}

// The driver refuses a list, a person corrects it, and it's as it was. But the provider may have started in between.
func TestACorrectedList(t *testing.T) {
	d := installed(t, "policies: []\n")
	ready(t, d, "one")
	good := text(t)
	change(t, func(l *corev1.ConfigMap) { l.Data[listFile] += "- atespace: team-a\n  allowedNamespaces: [one]\n" })
	bad := text(t)
	is(t, let(t, d, "one-11111111", "one"), "NotOurs", false)
	if text(t) != bad || restarts(t) != 1 {
		t.Fatal("the list was changed, or the provider restarted")
	}
	change(t, func(l *corev1.ConfigMap) { l.Data[listFile] = good })
	is(t, let(t, d, "one-11111111", "one"), "NoAnswer", true)
	ready(t, d, "one")
	if restarts(t) != 2 {
		t.Error("restarts:", restarts(t))
	}
}

// A backup from before an Org was added is put back, with our marks.
func TestAnOldCopyIsPutBack(t *testing.T) {
	d := installed(t, "policies: []\n")
	ready(t, d, "one")
	old := get(t, &corev1.ConfigMap{}, list)
	ready(t, d, "two")
	had := restarts(t)
	change(t, func(l *corev1.ConfigMap) { l.Data, l.Annotations = old.Data, old.Annotations })
	is(t, let(t, d, "two-11111111", "two"), "NoAnswer", true)
	ready(t, d, "one", "two")
	if restarts(t) != had+1 {
		t.Error("restarts:", restarts(t)-had)
	}
}

// The change of the list and the restart each have one line in the log. A run with nothing to do has none.
//
// Rule: docs/CONTROLLER.md#the-log-of-changes
func TestTheListsChangesAreInTheLog(t *testing.T) {
	d := installed(t, "policies: []\n")
	ctx, lines := testlog.Into(t.Context())
	again := func() { _ = d.LetRead(ctx, nobody, "acme-3f9c21ab", "acme") }
	testcluster.Eventually(t, func() error {
		if again(); restarts(t) != 1 {
			return errors.New("not restarted")
		}
		return nil
	})
	roll(t)
	again()
	if text := strings.Join(lines(), "\n"); len(lines()) != 2 || !strings.Contains(text, "change the ConfigMap "+list) || !strings.Contains(text, "restart the Deployment "+provider) {
		t.Errorf("the log has\n%s", text)
	}
}
