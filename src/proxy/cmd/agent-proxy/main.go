// agent-proxy, the only way in to an agent. docs/AGENT-PROXY.md has the design. So far, it knows the cluster, asks the sandboxes if they answer,
// and tells the controller what it does. It has no port for users yet, so no request reaches an agent.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/klog/v2"

	"loopstrata.org/proxy/sandboxes"
	"loopstrata.org/proxy/state"
	"loopstrata.org/proxy/view"
)

// drain is how long it goes on after SIGTERM while it isn't ready: until no load balancer sends it new connections.
const drain = 15 * time.Second

type settings struct {
	kubeconfig, namespace, account   string
	controllerAddress, healthAddress string
	sandboxes                        sandboxes.Settings
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	klog.SetSlogLogger(log) // what the Kubernetes client logs

	var s settings
	flag.StringVar(&s.kubeconfig, "kubeconfig", "", "a file, to run outside a cluster. In a pod, its service account counts")
	flag.StringVar(&s.namespace, "controller-namespace", "loopstrata-system", "the controller's namespace. The records signin-<org> and policy-<org> are there")
	flag.StringVar(&s.account, "controller-account", "controller", "the controller's service account there. Only this one may use the controller's port")
	flag.StringVar(&s.controllerAddress, "controller-address", ":8444", "where the controller asks for /state")
	flag.StringVar(&s.healthAddress, "health-address", ":9090", "where /healthz and /readyz are")
	flag.StringVar(&s.sandboxes.Router, "router", "atenet-router.ate-system.svc:8444", "the address for tunnels of Substrate's router. The host is the name in its certificate")
	flag.StringVar(&s.sandboxes.Certificate, "certificate", "/run/substrate/credential-bundle.pem", "this pod's certificate and key, for the router and for the controller")
	flag.StringVar(&s.sandboxes.Authorities, "router-authorities", "/run/substrate/trust-bundle.pem", "those that sign the router's certificate")
	flag.IntVar(&s.sandboxes.PerSandbox, "per-sandbox", 50, "the most requests under way at one sandbox, from this replica")
	flag.Parse()

	stop, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	if err := run(stop, s, log); err != nil {
		log.Error("agent-proxy stops", "error", err)
		os.Exit(1)
	}
}

// run goes on until something fails, or until drain is over after stop. Until the end it watches Holds, and answers the controller.
func run(stop context.Context, s settings, log *slog.Logger) error {
	if flag.NArg() > 0 || s.sandboxes.PerSandbox < 1 || s.namespace == "" || s.account == "" {
		return errors.New("a setting is wrong: every one is a flag, --per-sandbox is at least 1, and the controller's namespace and account have names")
	}
	config, err := clusterConfig(s.kubeconfig)
	if err != nil {
		return err
	}
	replica, err := os.Hostname() // the pod's name
	if err != nil {
		return err
	}
	cluster, err := view.New(config, s.namespace, log)
	if err != nil {
		return err
	}
	agents, err := sandboxes.New(s.sandboxes, cluster, log)
	if err != nil {
		return err
	}
	caller, err := state.NewCaller(config, s.namespace, s.account, log)
	if err != nil {
		return err
	}

	ctx, end := context.WithCancel(context.Background())
	var all sync.WaitGroup
	defer all.Wait()
	defer end()
	all.Go(func() { cluster.Run(ctx) })
	all.Go(func() { agents.Run(ctx) })
	all.Go(func() { caller.Run(ctx) })

	var stopping atomic.Bool
	failed := make(chan error, 2)
	serve := func(address string, h http.Handler, t *tls.Config) error {
		l, err := net.Listen("tcp", address)
		if err != nil {
			return err
		}
		if t != nil {
			l = tls.NewListener(l, t)
		}
		server := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second,
			IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10, ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn)}
		all.Go(func() {
			if err := server.Serve(l); !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		})
		context.AfterFunc(ctx, func() { server.Close() })
		return nil
	}
	mine := &tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: (&certificate{file: s.sandboxes.Certificate}).get}
	if err := serve(s.controllerAddress, state.Handler(replica, caller, agents.State, log), mine); err != nil {
		return err
	}
	if err := serve(s.healthAddress, health(func() bool { return !stopping.Load() && !cluster.Old() }), nil); err != nil {
		return err
	}
	log.Info("agent-proxy starts", "replica", replica)

	select {
	case err := <-failed:
		return err
	case <-stop.Done():
	}
	stopping.Store(true)
	log.Info("agent-proxy was told to stop", "after", drain.String())
	select {
	case err := <-failed:
		return err
	case <-time.After(drain):
		return nil
	}
}

func clusterConfig(file string) (*rest.Config, error) {
	if file == "" {
		return rest.InClusterConfig()
	}
	return clientcmd.BuildConfigFromFlags("", file)
}

// health answers without a token. A network policy says who may ask.
func health(ready func() bool) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready() {
			http.Error(w, "NotReady", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	return mux
}

// certificate reads the file again after a minute. If it can't be read then, the one before stays.
type certificate struct {
	file string

	mu   sync.Mutex
	pair *tls.Certificate
	read time.Time
}

func (c *certificate) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pair != nil && time.Since(c.read) < time.Minute {
		return c.pair, nil
	}
	c.read = time.Now()
	pair, err := tls.LoadX509KeyPair(c.file, c.file)
	if err == nil {
		c.pair = &pair
	} else if c.pair == nil {
		return nil, err
	}
	return c.pair, nil
}
