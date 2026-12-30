// Package testcluster is a real API server for tests, with our CRDs, the admission policies, and the controller under its own service account
// and rights. So a right that's missing, or too wide, shows in a test. It has no other part of Kubernetes: nothing deletes what's in a
// namespace that's deleted, so each test uses names of its own.
//
// A package that uses it has one for all its tests:
//
//	var cluster *testcluster.Cluster
//
//	func TestMain(m *testing.M) { testcluster.Main(m, &cluster) }
package testcluster

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	appsv1 "k8s.io/api/apps/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
)

// Namespace is the controller's, as the admission policies have it.
const Namespace = "loopstrata-system"

// GatewayNamespace is the namespace of agentgateway's Gateway, as policies/controller-agentgateway.yaml has it.
const GatewayNamespace = "loopstrata-gateways"

// SmallNamespace is the namespace of agentgateway's small gateways, as policies/controller-openapi.yaml has it.
const SmallNamespace = "loopstrata-gateways-openapi"

// Cluster is the API server, and who may do what there.
type Cluster struct {
	// Admin may do all that the admission policies allow, such as put a Secret in place.
	Admin client.Client
	// Git is Argo CD: only it creates, changes and deletes our kinds.
	Git client.Client
	// Controller is the controller's service account, with the rights in policies/controller-rights.yaml and no others.
	Controller client.Client
	// Status writes any status in the controller's name, with the rights of a cluster admin. It's for a test that needs a status
	// and doesn't run the loop that writes it.
	Status client.Client
	// Config is how the controller reaches the API server.
	Config *rest.Config
	// AdminConfig is how Admin reaches it, for a test that runs a program such as kubectl.
	AdminConfig *rest.Config
	// Reader is the address of the reader that Start gives the controller. Empty for none. A test that sets it sets it back.
	Reader string
	// Proxies answers for agent-proxy's replicas. Without it, they're asked as the program does it, and there are none.
	Proxies engine.Proxies
	// Broker is the identity broker's address. Empty for the usual one. A test that sets it sets it back.
	Broker string
	// Metrics is where the controller answers /metrics. Empty for nowhere.
	Metrics string
}

// Settings is what a controller gets here.
func (c *Cluster) Settings() engine.Settings {
	return engine.Settings{Namespace: Namespace, HealthAddress: "0", Reader: c.Reader, Broker: cmp.Or(c.Broker, "https://broker.example.net"), AgentProxy: "agents.example.net", MetricsAddress: c.Metrics,
		LongestRequest: time.Second, Proxies: c.Proxies}
}

// Main runs a package's tests with a Cluster. Without KUBEBUILDER_ASSETS they're skipped, but not in CI.
func Main(m *testing.M, into **Cluster) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		fmt.Println("KUBEBUILDER_ASSETS isn't set, so nothing is tested on an API server")
		if os.Getenv("CI") != "" {
			os.Exit(1)
		}
		os.Exit(0)
	}
	ctrl.SetLogger(logr.Discard()) // without one, controller-runtime prints a page about it
	env := &envtest.Environment{CRDDirectoryPaths: []string{filepath.Join(Root(), "crds")}, ErrorIfCRDPathMissing: true}
	code := 1
	if admin, err := env.Start(); err != nil {
		fmt.Println("the API server doesn't start:", err)
	} else if *into, err = prepare(admin); err != nil {
		fmt.Println("the API server can't be prepared:", err)
	} else {
		code = m.Run()
	}
	if err := env.Stop(); err != nil {
		fmt.Println("the API server doesn't stop:", err)
		code = 1
	}
	os.Exit(code)
}

// Root is the repository's folder.
func Root() string {
	_, here, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(here), "..", "..", "..")
}

// Requests is how many requests a second the controller may make in tests, and twice as many at once. A package changes it before Main. 5 is
// client-go's own default. Loops that look every 100 ms would mostly wait for that.
var Requests float32 = 5

func prepare(admin *rest.Config) (*Cluster, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	scheme := engine.Scheme()
	c := &Cluster{AdminConfig: admin}
	var err error
	if c.Admin, err = client.New(admin, client.Options{Scheme: scheme}); err != nil {
		return nil, err
	}

	// Argo CD may do everything here, so what it can't do is refused by a policy.
	argo := rbacv1.Subject{Kind: "ServiceAccount", Name: "argocd-application-controller", Namespace: "argocd"}
	if err := c.Admin.Create(ctx, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: "test-argocd"}, Subjects: []rbacv1.Subject{argo},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "cluster-admin"}}); err != nil {
		return nil, err
	}
	asArgo := rest.CopyConfig(admin)
	asArgo.Impersonate.UserName = "system:serviceaccount:argocd:argocd-application-controller"
	if c.Git, err = client.New(asArgo, client.Options{Scheme: scheme}); err != nil {
		return nil, err
	}
	// The admission policy lets only the controller's name write a status. The group gives the rights that the controller doesn't have.
	asController := rest.CopyConfig(admin)
	asController.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:" + Namespace + ":controller", Groups: []string{"system:masters", "system:authenticated"}}
	if c.Status, err = client.New(asController, client.Options{Scheme: scheme}); err != nil {
		return nil, err
	}

	// Substrate makes its namespace, and controller-substrate.yaml gives rights in it. The same for agentgateway's, and controller-agentgateway.yaml.
	for _, n := range []string{"ate-system", GatewayNamespace} {
		if err := c.Admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: n}}); err != nil {
			return nil, err
		}
	}
	files, err := filepath.Glob(filepath.Join(Root(), "policies", "*.yaml"))
	if err != nil || len(files) == 0 {
		return nil, fmt.Errorf("no policies: %w", err)
	}
	// The controller's rights have its namespace, which platform-admin.yaml needs too.
	for _, file := range append([]string{filepath.Join(Root(), "policies", "controller-rights.yaml")}, files...) {
		docs, err := Read(file)
		if err != nil {
			return nil, err
		}
		for _, d := range docs {
			if err := c.Admin.Create(ctx, d); err != nil && !apierrors.IsAlreadyExists(err) {
				return nil, fmt.Errorf("%s: %w", file, err)
			}
		}
	}
	// A real token of the real account, and not somebody else in its name.
	account := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "controller", Namespace: Namespace}}
	token := &authenticationv1.TokenRequest{}
	if err := c.Admin.SubResource("token").Create(ctx, account, token); err != nil {
		return nil, err
	}
	c.Config = &rest.Config{Host: admin.Host, BearerToken: token.Status.Token, TLSClientConfig: rest.TLSClientConfig{CAData: admin.CAData}, QPS: Requests, Burst: int(2 * Requests)}
	if c.Controller, err = client.New(c.Config, client.Options{Scheme: scheme}); err != nil {
		return nil, err
	}
	return c, c.waitForPolicies(ctx)
}

// waitForPolicies waits until each policy refuses something: the API server takes a moment to start with one. Nothing here is really created,
// except a Model.
func (c *Cluster) waitForPolicies(ctx context.Context) error {
	named := func(name string, labels map[string]string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: "default", Labels: labels}
	}
	model := &v1alpha1.Model{ObjectMeta: metav1.ObjectMeta{Name: "policies-work"}, Spec: v1alpha1.ModelSpec{Provider: "x"}}
	if err := c.Git.Create(ctx, model); err != nil {
		return err
	}
	// A part of a small gateway, which only one policy refuses.
	small := metav1.ObjectMeta{Name: "forged", Namespace: SmallNamespace, Labels: map[string]string{"loopstrata.org/small-gateway": "forged", engine.OwnerLabel: "x"}}
	deployment := func(meta metav1.ObjectMeta) *appsv1.Deployment {
		labels := map[string]string{"app": "forged"}
		return &appsv1.Deployment{ObjectMeta: meta, Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: labels}, Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: labels}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "x", Image: "x"}}}}}}
	}
	immutable := true
	for policy, try := range map[string]func() error{
		"restarts": func() error { return c.Status.Create(ctx, deployment(named("forged", nil)), client.DryRunAll) },
		"small-gateways": func() error {
			return c.Status.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "forged", Namespace: SmallNamespace}, Immutable: &immutable}, client.DryRunAll)
		},
		"small-gateway-pods": func() error { return c.Status.Create(ctx, deployment(small), client.DryRunAll) },
		"small-gateway-network": func() error {
			return c.Status.Create(ctx, &networkingv1.NetworkPolicy{ObjectMeta: small}, client.DryRunAll)
		},
		"small-gateway-services": func() error {
			return c.Status.Create(ctx, &corev1.Service{ObjectMeta: small, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}}}, client.DryRunAll)
		},
		"small-gateway-files": func() error { return c.Status.Create(ctx, &corev1.ConfigMap{ObjectMeta: small}, client.DryRunAll) },
		"small-gateway-secrets": func() error {
			return c.Admin.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "forged", Namespace: SmallNamespace}}, client.DryRunAll)
		},
		"git": func() error { return c.Admin.Update(ctx, model.DeepCopyObject().(client.Object), client.DryRunAll) },
		"status": func() error {
			return c.Admin.Status().Update(ctx, model.DeepCopyObject().(client.Object), client.DryRunAll)
		},
		"holds": func() error {
			return c.Admin.Create(ctx, &v1alpha1.Hold{ObjectMeta: named("forged", nil), Spec: v1alpha1.HoldSpec{Agent: "x", Reason: "x", By: "x"}}, client.DryRunAll)
		},
		"namespaces": func() error {
			n := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "forged", Labels: map[string]string{engine.OrgLabel: "forged"}}}
			return c.Admin.Create(ctx, n, client.DryRunAll)
		},
		"secrets": func() error {
			return c.Admin.Create(ctx, &corev1.Secret{ObjectMeta: named("forged", map[string]string{engine.OwnerLabel: "x"})}, client.DryRunAll)
		},
		"rolebindings": func() error {
			return c.Controller.Create(ctx, &rbacv1.RoleBinding{ObjectMeta: named("forged", nil), RoleRef: OrgRole}, client.DryRunAll)
		},
	} {
		var last error
		if err := wait.PollUntilContextCancel(ctx, 100*time.Millisecond, true, func(context.Context) (bool, error) {
			last = try()
			return last != nil && strings.Contains(last.Error(), policy+".loopstrata.org"), nil
		}); err != nil {
			return fmt.Errorf("the policy %s doesn't refuse: %v", policy, last)
		}
	}
	return nil
}

// OrgRole is what the controller may do in an Org's namespace.
var OrgRole = rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "loopstrata-org"}

// Read is the resources in a YAML file, such as one of the examples.
func Read(file string) ([]*unstructured.Unstructured, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []*unstructured.Unstructured
	for d := yaml.NewYAMLOrJSONDecoder(f, 4096); ; {
		u := &unstructured.Unstructured{}
		if err := d.Decode(&u.Object); err == io.EOF {
			return out, nil
		} else if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if len(u.Object) > 0 {
			out = append(out, u)
		}
	}
}

// Start starts the controller as the program does, with these drivers and loops, until the test ends. It has the Lease when this returns.
func (c *Cluster) Start(t testing.TB, set drivers.Set, loops ...engine.Loop) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	mgr, err := engine.New(ctx, c.Config, c.Settings(), set, loops)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-ended; err != nil {
			t.Errorf("the controller stopped with an error: %v", err)
		}
	})
	select {
	case <-mgr.Elected():
	case err := <-ended:
		ended <- err
		t.Fatal("the controller doesn't start")
	case <-time.After(time.Minute):
		t.Fatal("the controller doesn't get the Lease")
	}
}

// Eventually waits until `ok` says that it's so, and fails with what it said last. It's for what a loop does.
func Eventually(t testing.TB, ok func() error) {
	t.Helper()
	Within(t, 20*time.Second, ok)
}

// Within is Eventually with another limit. It's for what a loop sees only at its next look, when that can take longer than Eventually waits.
func Within(t testing.TB, limit time.Duration, ok func() error) {
	t.Helper()
	var last error
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if last = ok(); last == nil {
			return
		}
	}
	t.Fatal(last)
}
