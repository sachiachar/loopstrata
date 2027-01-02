package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/go-logr/logr"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/catalogue"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/testcluster"
)

var cluster *testcluster.Cluster

func TestMain(m *testing.M) { testcluster.Main(m, &cluster) }

// replica is the real program, in a process of its own.
type replica struct {
	*exec.Cmd
	health string
	ended  chan error
	mu     sync.Mutex
	log    bytes.Buffer
}

func (r *replica) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.log.Write(b)
}

func (r *replica) logged() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.log.String()
}

func start(t *testing.T, program, kubeconfig string) *replica {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &replica{health: l.Addr().String(), ended: make(chan error, 1)}
	l.Close()
	r.Cmd = exec.Command(program, "--kubeconfig", kubeconfig, "--health-address", r.health, "--metrics-address", "127.0.0.1:0", "--identity-broker", "https://broker.example.net", "--agent-proxy", "agents.example.net")
	r.Stdout, r.Stderr = r, r
	if err := r.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { r.ended <- r.Wait() }()
	t.Cleanup(func() {
		_ = r.Process.Kill()
		if t.Failed() {
			t.Log(r.logged())
		}
	})
	testcluster.Eventually(t, func() error {
		for _, path := range []string{"/healthz", "/readyz"} {
			answer, err := http.Get("http://" + r.health + path)
			if err != nil {
				return err
			}
			body, _ := io.ReadAll(answer.Body)
			answer.Body.Close()
			if answer.StatusCode != http.StatusOK {
				return fmt.Errorf("%s: %s %s", path, answer.Status, body)
			}
		}
		return nil
	})
	return r
}

func leader(t *testing.T) string {
	t.Helper()
	l := &coordinationv1.Lease{}
	if err := cluster.Admin.Get(t.Context(), types.NamespacedName{Namespace: testcluster.Namespace, Name: engine.Lease}, l); err != nil || l.Spec.HolderIdentity == nil {
		return ""
	}
	return *l.Spec.HolderIdentity
}

// said is a resource's conditions, as far as they go.
func said(t *testing.T, o v1alpha1.Object) string {
	t.Helper()
	if err := cluster.Admin.Get(t.Context(), client.ObjectKeyFromObject(o), o); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range o.Head().Conditions {
		out = append(out, c.Type+" "+c.Status+" "+c.Reason)
	}
	return strings.Join(out, ", ")
}

// The console tells people which hosts a Secret must name, and goes by the descriptions. So these and the drivers must agree.
//
// Rule: docs/CONTROLLER.md#where-a-secret-may-be-sent
func TestTheProgramHasItsDrivers(t *testing.T) {
	has := compiledIn(nil)
	for _, name := range []string{"agentgateway", "anthropic", "openai-compatible", "substrate"} {
		if has[name] == nil {
			t.Fatalf("no driver %s", name)
		}
	}
	for name, driver := range has {
		described, ok := catalogue.Drivers().Drivers[name]
		if got := driver.Hosts(drivers.Provider{}); !ok || !slices.Equal(got, described.Hosts) {
			t.Errorf("%s: the driver has the hosts %q, and its description %q", name, got, described.Hosts)
		}
	}
	if got := has["anthropic"].Hosts(drivers.Provider{}); !slices.Equal(got, []string{"api.anthropic.com"}) {
		t.Errorf("anthropic is at %q", got)
	}
}

// wrong says whether a line of a controller's log is a fault. A controller that's told to stop gives up its lead and cancels its open requests.
// The libraries can log both as errors, depending on what stops first. Those lines are none. A request that takes too long has another error.
func wrong(line string) bool {
	var said struct{ Msg, Err string }
	if json.Unmarshal([]byte(line), &said) == nil && (said.Err == "context canceled" ||
		said.Msg == "error received after stop sequence was engaged" && said.Err == "leader election lost") {
		return false
	}
	return strings.Contains(line, `"level":"ERROR"`) || strings.Contains(line, "forbidden")
}

// The test of the whole program reads its log. Only lines that a normal stop writes are passed over, and each other error counts.
func TestWhatIsWrongInALog(t *testing.T) {
	for line, want := range map[string]bool{
		`{"time":"2026-12-25T06:37:33Z","level":"ERROR","msg":"error received after stop sequence was engaged","err":"leader election lost"}`: false,
		`{"level":"ERROR","msg":"Unexpected error when reading response body","controller":"org","err":"context canceled"}`:                   false,
		`{"level":"ERROR","msg":"Unexpected error when reading response body","controller":"org","err":"context deadline exceeded"}`:          true,
		`{"level":"INFO","msg":"starting server","name":"health probe"}`:                                                                      false,
		`{"level":"ERROR","msg":"error received after stop sequence was engaged","err":"failed to wait for caches"}`:                          true,
		`{"level":"ERROR","msg":"the controller stops","error":"leader election lost"}`:                                                       true,
		`{"level":"INFO","msg":"Server rejected event","err":"events is forbidden"}`:                                                          true,
		`E1225 06:37:33.000000 1 event.go:359] "Server rejected event" err="events is forbidden: leader election lost"`:                       true,
	} {
		if got := wrong(line); got != want {
			t.Errorf("%v for %s", got, line)
		}
	}
}

// Of two replicas, both are ready and one leads. When that one is stopped, the other takes over and goes on with the work. The program
// says so if it has no driver for a provider.
//
// Rule: docs/CONTROLLER.md#when-two-replicas-can-overlap
func TestTheSecondReplicaTakesOver(t *testing.T) {
	dir := t.TempDir()
	program, kubeconfig := filepath.Join(dir, "controller"), filepath.Join(dir, "kubeconfig")
	if out, err := exec.Command("go", "build", "-o", program, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	c := clientcmdapi.NewConfig()
	c.Clusters["test"] = &clientcmdapi.Cluster{Server: cluster.Config.Host, CertificateAuthorityData: cluster.Config.CAData}
	c.AuthInfos["controller"] = &clientcmdapi.AuthInfo{Token: cluster.Config.BearerToken}
	c.Contexts["test"], c.CurrentContext = &clientcmdapi.Context{Cluster: "test", AuthInfo: "controller"}, "test"
	if err := clientcmd.WriteToFile(*c, kubeconfig); err != nil {
		t.Fatal(err)
	}

	one := start(t, program, kubeconfig)
	testcluster.Eventually(t, func() error {
		if leader(t) == "" {
			return errors.New("nobody has the Lease")
		}
		return nil
	})
	first := leader(t)
	two := start(t, program, kubeconfig) // ready without the Lease
	testcluster.Eventually(t, func() error {
		if !strings.Contains(two.logged(), "Attempting to acquire leader lease") {
			return errors.New("the second doesn't try to get the Lease")
		}
		return nil
	})
	time.Sleep(3 * time.Second) // it tries every 2 s or so
	if leader(t) != first {
		t.Fatal("the second took the Lease from the first")
	}

	platform := &v1alpha1.Platform{ObjectMeta: metav1.ObjectMeta{Name: "default"}, Spec: v1alpha1.PlatformSpec{
		Use: v1alpha1.PlatformUse{Identity: "login", Models: "gateway"},
		Providers: map[string]v1alpha1.Provider{
			"login":   {Driver: "keycloak", URL: "https://auth.example.net", Credential: &v1alpha1.Secret{Name: "login"}},
			"gateway": {Driver: "akamai-ai-api-manager", URL: "https://gw.example.net", Credential: &v1alpha1.Secret{Name: "gateway"}, Config: map[string]any{"project": "p"}},
		}}}
	before := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "before"}, Spec: v1alpha1.OrgSpec{Roles: []string{"customer"}}}
	after := &v1alpha1.Org{ObjectMeta: metav1.ObjectMeta{Name: "after"}, Spec: before.Spec}
	says := func(o v1alpha1.Object, want string) {
		t.Helper()
		testcluster.Eventually(t, func() error {
			if now := said(t, o); !strings.HasPrefix(now, want) {
				return fmt.Errorf("%s says %q, and not %q", o.GetName(), now, want)
			}
			return nil
		})
	}
	for _, o := range []client.Object{platform, before} {
		if err := cluster.Git.Create(t.Context(), o); err != nil {
			t.Fatal(err)
		}
	}
	says(platform, "DriversFound False DriverNotFound, ConfigValid Unknown Waiting")
	says(before, "NamespaceReady True NamespaceReady, IdentityReady False TokensNotAccepted")

	stopped := time.Now()
	if err := one.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-one.ended:
		if err != nil {
			t.Errorf("the first ended with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the first doesn't end")
	}
	testcluster.Eventually(t, func() error {
		if now := leader(t); now == "" || now == first {
			return fmt.Errorf("the Lease is still %q's", now)
		}
		return nil
	})
	// If the first hadn't given it up, the second would have waited until it expired: 15 s.
	if took := time.Since(stopped); took > 10*time.Second {
		t.Errorf("the second took over after %s", took)
	} else {
		t.Logf("the second took over after %s", took)
	}
	if err := cluster.Git.Create(t.Context(), after); err != nil {
		t.Fatal(err)
	}
	says(after, "NamespaceReady True NamespaceReady, IdentityReady False TokensNotAccepted")
	if err := two.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := <-two.ended; err != nil {
		t.Errorf("the second ended with %v", err)
	}
	// Each line of a run says for which resource and which generation of it. A driver's lines come from the same logger.
	if !slices.ContainsFunc(strings.Split(one.logged(), "\n"), func(line string) bool {
		var l struct {
			Msg, ControllerKind, Name string
			Generation                int64
		}
		return json.Unmarshal([]byte(line), &l) == nil && l.Msg == "wrote the status" && l.ControllerKind == "Org" && l.Name == before.Name && l.Generation == 1
	}) {
		t.Error("no line says that the Org's status was written, with its generation")
	}
	// A right that's missing shows here, such as the one to write the election's Events.
	for _, r := range []*replica{one, two} {
		for line := range strings.Lines(r.logged()) {
			if wrong(line) {
				t.Errorf("logged an error: %s", line)
			}
		}
	}
}

// --debug shows the drivers' calls, and no level after that: there, the Kubernetes client writes whole objects, Secrets too.
//
// Rule: docs/CONTROLLER.md#to-find-a-fault-in-a-driver
// Rule: SECURITY.md#what-counts
func TestDebugShowsOneLevelMore(t *testing.T) {
	for debug, want := range map[bool]int{false: 1, true: 2} {
		var out bytes.Buffer
		log := logr.FromSlogHandler(logger(&out, debug).Handler())
		for level := range 11 {
			log.V(level).Info("a line")
		}
		if n := strings.Count(out.String(), "a line"); n != want {
			t.Errorf("debug %v: %d levels, and not %d", debug, n, want)
		}
	}
}
