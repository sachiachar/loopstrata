// agent-proxy, the only way in to an agent. docs/AGENT-PROXY.md has the design. It checks who asks, gives the agent's card,
// and sends a message to a sandbox, with an id instead of the user's token. An Org with an audit gets NotReady: there's no audit service yet.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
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

	"loopstrata.org/proxy/message"
	"loopstrata.org/proxy/metrics"
	"loopstrata.org/proxy/sandboxes"
	"loopstrata.org/proxy/serve"
	"loopstrata.org/proxy/state"
	"loopstrata.org/proxy/tokens"
	"loopstrata.org/proxy/view"
	"loopstrata.org/requestid"
)

// drain is how long it goes on after SIGTERM while it isn't ready: until no load balancer sends it new connections.
const drain = 15 * time.Second

type settings struct {
	kubeconfig, namespace, account   string
	controllerAddress, healthAddress string
	sandboxes                        sandboxes.Settings
	userAddress, edge                string
	hostCertificate, hostKey         string
	issuerAuthorities                string
	brokerKey, signingKey            string
	contextKey                       string
	tokenLife                        time.Duration
	serve                            serve.Settings
}

// private is for --edge-authority: the network lets only the edge in.
const private = "private"

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	klog.SetSlogLogger(log) // what the Kubernetes client logs

	var s settings
	flag.StringVar(&s.kubeconfig, "kubeconfig", "", "a file, to run outside a cluster. In a pod, its service account counts")
	flag.StringVar(&s.namespace, "controller-namespace", "loopstrata-system", "the controller's namespace. The records signin-<org> and policy-<org> are there")
	flag.StringVar(&s.account, "controller-account", "controller", "the controller's service account there. Only this one may use the controller's port")
	flag.StringVar(&s.controllerAddress, "controller-address", ":8444", "where the controller asks for /state")
	flag.StringVar(&s.healthAddress, "health-address", ":9090", "where /healthz, /readyz and /metrics are")
	flag.StringVar(&s.sandboxes.Router, "router", "atenet-router.ate-system.svc:8444", "the address for tunnels of Substrate's router. The host is the name in its certificate")
	flag.StringVar(&s.sandboxes.Certificate, "certificate", "/run/substrate/credential-bundle.pem", "this pod's certificate and key, for the router and for the controller")
	flag.StringVar(&s.sandboxes.Authorities, "router-authorities", "/run/substrate/trust-bundle.pem", "those that sign the router's certificate")
	flag.IntVar(&s.sandboxes.PerSandbox, "per-sandbox", 50, "the most requests under way at one sandbox, from this replica")
	flag.StringVar(&s.serve.Host, "host", "", "required: the users' name for the proxy, such as agents.example.net")
	flag.StringVar(&s.userAddress, "user-address", ":8443", "where users' requests come in, through the edge")
	flag.StringVar(&s.hostCertificate, "host-certificate", "", "required: a file with the host's certificate")
	flag.StringVar(&s.hostKey, "host-key", "", "required: a file with that certificate's key")
	flag.StringVar(&s.edge, "edge-authority", "", "required: a file with those that sign the edge's client certificate, and nobody else's. Or \"private\", if the network lets only the edge in")
	flag.StringVar(&s.issuerAuthorities, "issuer-authorities", "", "a file with more certificate authorities for identity providers")
	flag.StringVar(&s.brokerKey, "broker-key", "", "required: a file with the identity broker's public key, X25519 in PEM")
	flag.StringVar(&s.signingKey, "signing-key", "", "required: a file with this proxy's own private key, Ed25519 in PEM. The broker has the public one")
	flag.StringVar(&s.contextKey, "context-key", "", "required: a file with 32 random bytes in hexadecimal, the same for all replicas. With another key, each agent loses its users' conversations")
	flag.DurationVar(&s.tokenLife, "token-life", time.Hour, "the longest life of a user's token")
	flag.DurationVar(&s.serve.Longest, "longest-request", serve.MaxLongest, "the longest request. The controller has the same one")
	flag.IntVar(&s.serve.PerUser, "per-user", 10, "the most requests under way, for each user and agent")
	flag.IntVar(&s.serve.PerMinute, "per-user-minute", 60, "the most requests in a minute, for each user and agent")
	flag.IntVar(&s.serve.PerReplica, "per-replica", 200, "the most requests under way in this replica. Each can need 5 MiB of memory")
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
	if err := s.serve.Good(); err != nil {
		return err
	}
	if s.tokenLife <= 0 {
		return errors.New("--token-life is more than 0")
	}
	forUsers, err := usersTLS(s)
	if err != nil {
		return err
	}
	ids := &sealer{broker: s.brokerKey, own: s.signingKey, log: log}
	if _, err := ids.get(); err != nil {
		return fmt.Errorf("--broker-key and --signing-key: %w", err)
	}
	key, err := os.ReadFile(s.contextKey)
	if err != nil {
		return fmt.Errorf("--context-key: %w", err)
	}
	contexts, err := message.NewContexts(key)
	if err != nil {
		return fmt.Errorf("--context-key: %w", err)
	}
	var authorities []byte
	if s.issuerAuthorities != "" {
		if authorities, err = os.ReadFile(s.issuerAuthorities); err != nil {
			return err
		}
	}
	checker, err := tokens.New(tokens.Settings{MaxLife: s.tokenLife, Authorities: authorities}, log)
	if err != nil {
		return err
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
	all.Go(func() { checker.Run(ctx, cluster.SignIns) })

	var stopping atomic.Bool
	failed := make(chan error, 3)
	listen := func(address string, server *http.Server, t *tls.Config) error {
		l, err := net.Listen("tcp", address)
		if err != nil {
			return err
		}
		if t != nil {
			l = tls.NewListener(l, t)
		}
		server.IdleTimeout, server.MaxHeaderBytes, server.ErrorLog = time.Minute, 32<<10, slog.NewLogLogger(log.Handler(), slog.LevelWarn)
		all.Go(func() {
			if err := server.Serve(l); !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		})
		context.AfterFunc(ctx, func() { server.Close() })
		return nil
	}
	short := func(h http.Handler) *http.Server {
		return &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second}
	}
	mine := &tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: (&certificate{file: s.sandboxes.Certificate, key: s.sandboxes.Certificate}).get}
	if err := listen(s.controllerAddress, short(state.Handler(replica, caller, agents.State, log)), mine); err != nil {
		return err
	}
	counts := metrics.New(metrics.Now{Age: cluster.Age, Unread: checker.Unread, Limit: s.serve.PerReplica})
	if err := listen(s.healthAddress, short(health(func() bool { return !stopping.Load() && !cluster.Old() && checker.Started() }, counts.Handler())), nil); err != nil {
		return err
	}
	// The handler sets the times for the message and the reply. HTTP/2 isn't offered.
	users := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: &serve.Server{Settings: s.serve, Look: cluster.Look, Check: checker.Check, Send: agents.Send,
		ID: ids.seal, Context: contexts.For,
		Log: log, Decisions: os.Stdout, Metrics: counts}}
	if err := listen(s.userAddress, users, forUsers); err != nil {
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
	}
	// No new connection. Those with a request go on until it's answered.
	wait, enough := context.WithTimeout(context.Background(), s.serve.Longest+5*time.Second)
	defer enough()
	if err := users.Shutdown(wait); err != nil {
		return fmt.Errorf("requests were still under way: %w", err)
	}
	return nil
}

// usersTLS says how users reach the proxy: through the edge only.
func usersTLS(s settings) (*tls.Config, error) {
	c := &certificate{file: s.hostCertificate, key: s.hostKey}
	if _, err := c.get(nil); err != nil {
		return nil, fmt.Errorf("--host-certificate and --host-key: %w", err)
	}
	// Without tickets, each connection shows its certificate again.
	t := &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: c.get, SessionTicketsDisabled: true}
	if s.edge == private {
		return t, nil
	}
	a := &authority{file: s.edge}
	if _, err := a.get(); err != nil {
		return nil, fmt.Errorf("--edge-authority: %w", err)
	}
	t.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		pool, err := a.get()
		if err != nil {
			return nil, err
		}
		with := t.Clone()
		with.GetConfigForClient, with.ClientAuth, with.ClientCAs = nil, tls.RequireAndVerifyClientCert, pool
		return with, nil
	}
	return t, nil
}

func clusterConfig(file string) (*rest.Config, error) {
	if file == "" {
		return rest.InClusterConfig()
	}
	return clientcmd.BuildConfigFromFlags("", file)
}

// health answers without a token. A network policy says who may ask.
func health(ready func() bool, metrics http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", metrics)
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

// again reads a file after a minute. If it can't be read then, what was read before stays.
type again[T any] struct {
	mu   sync.Mutex
	last *T
	read time.Time
}

func (a *again[T]) get(read func() (*T, error)) (*T, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.last != nil && time.Since(a.read) < time.Minute {
		return a.last, nil
	}
	a.read = time.Now()
	if now, err := read(); err == nil {
		a.last = now
	} else if a.last == nil {
		return nil, err
	}
	return a.last, nil
}

// sealer makes the requests' ids, with keys that are read again.
type sealer struct {
	broker, own string
	log         *slog.Logger
	again[requestid.Sealer]
}

func (s *sealer) seal(a serve.Asks) (string, error) {
	with, err := s.get()
	if err != nil {
		return "", err
	}
	return with.Seal(requestid.ID{Sandbox: a.Sandbox, Token: a.Token, Trace: a.Trace, Issued: time.Now().Unix(), Expires: a.Expires.Unix(), Org: a.Org, Agent: a.Agent, Policy: a.Policy})
}

func (s *sealer) get() (*requestid.Sealer, error) {
	return s.again.get(func() (*requestid.Sealer, error) {
		now, err := s.fromFiles()
		if err != nil {
			s.log.Error("a key for the requests' ids can't be read. If there are earlier ones, they stay", "error", err)
			return nil, err
		}
		if s.last == nil || s.last.Keys() != now.Keys() {
			k := now.Keys()
			s.log.Info("the keys for the requests' ids", "broker", k.Broker, "proxy", k.Proxy)
		}
		return now, nil
	})
}

func (s *sealer) fromFiles() (*requestid.Sealer, error) {
	b, err := os.ReadFile(s.broker)
	if err != nil {
		return nil, err
	}
	broker, err := requestid.BrokerPublic(b)
	if err != nil {
		return nil, err
	}
	if b, err = os.ReadFile(s.own); err != nil {
		return nil, err
	}
	own, err := requestid.ProxyPrivate(b)
	if err != nil {
		return nil, err
	}
	return requestid.NewSealer(broker, own)
}

type certificate struct {
	file, key string
	again[tls.Certificate]
}

func (c *certificate) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return c.again.get(func() (*tls.Certificate, error) {
		pair, err := tls.LoadX509KeyPair(c.file, c.key)
		return &pair, err
	})
}

// authority is those that sign a client's certificate.
type authority struct {
	file string
	again[x509.CertPool]
}

func (a *authority) get() (*x509.CertPool, error) {
	return a.again.get(func() (*x509.CertPool, error) {
		b, err := os.ReadFile(a.file)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(b) {
			return nil, errors.New("there's no certificate in the file")
		}
		return pool, nil
	})
}
