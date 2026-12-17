package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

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
	r.Cmd = exec.Command(program, "--kubeconfig", kubeconfig, "--health-address", r.health)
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

// Two replicas, as in the Deployment: both are ready, one leads, and the other takes over when that one is stopped.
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
	if err := two.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := <-two.ended; err != nil {
		t.Errorf("the second ended with %v", err)
	}
	// A right that's missing shows here, such as the one to write the election's Events.
	for _, r := range []*replica{one, two} {
		for line := range strings.Lines(r.logged()) {
			if strings.Contains(line, `"level":"ERROR"`) || strings.Contains(line, "forbidden") {
				t.Errorf("logged an error: %s", line)
			}
		}
	}
}
