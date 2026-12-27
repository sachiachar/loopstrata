// identity-broker adds the user's token to an agent's calls, outside its sandbox. docs/IDENTITY-BROKER.md has the design. It checks which sandbox
// calls, opens the request's id, exchanges the user's token, and sends the call to the Org's gateway. An Org with an audit gets NotRecorded: there's
// no audit service yet.
package main

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/klog/v2"

	"loopstrata.org/broker/exchange"
	"loopstrata.org/broker/metrics"
	"loopstrata.org/broker/proof"
	"loopstrata.org/broker/serve"
	"loopstrata.org/broker/view"
	"loopstrata.org/controller/routes"
	"loopstrata.org/requestid"
)

// drain is how long it goes on after SIGTERM while it isn't ready: until no new connection comes.
const drain = 15 * time.Second

type settings struct {
	kubeconfig, namespace      string
	address, health            string
	certificate, key           string
	issuer, issuerAuthorities  string
	audience                   string
	authorities                string
	brokerKeys, proxyKeys      list
	longest                    time.Duration
	exchange                   exchange.Settings
	serve                      serve.Settings
	memoryInMiB, bodySizeInMiB int64
}

// list is a flag that can be given twice, while a key is replaced.
type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(s string) error { *l = append(*l, s); return nil }

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	klog.SetSlogLogger(log) // what the Kubernetes client logs

	var s settings
	flag.StringVar(&s.kubeconfig, "kubeconfig", "", "a file, to run outside a cluster. In a pod, its service account counts")
	flag.StringVar(&s.namespace, "namespace", routes.Namespace, "the broker's own namespace, with routes-<org> and the agents' credentials")
	flag.StringVar(&s.address, "address", ":8443", "where agents' calls come in, through Substrate's egress gateway")
	flag.StringVar(&s.health, "health-address", ":9090", "where /healthz, /readyz and /metrics are")
	flag.StringVar(&s.certificate, "certificate", "", "required: a file with the certificate for the broker's name. Substrate trusts only public authorities unless it's told otherwise")
	flag.StringVar(&s.key, "certificate-key", "", "required: a file with that certificate's key")
	flag.StringVar(&s.issuer, "proof-issuer", "https://idp.ate-system.svc", "Substrate's issuer of the tokens that prove a sandbox")
	flag.StringVar(&s.issuerAuthorities, "proof-authorities", "/run/substrate/trust-bundle.pem", "those that sign that issuer's certificate, and nobody else's")
	flag.StringVar(&s.audience, "proof-audience", "loopstrata-broker", "the audience that the sandboxes' egress policy asks for")
	flag.StringVar(&s.authorities, "authorities", "", "a file with more certificate authorities, for the identity providers and the gateways")
	flag.Var(&s.brokerKeys, "broker-key", "required: a file with the broker's private key, X25519 in PEM. Give it twice while a key is replaced")
	flag.Var(&s.proxyKeys, "proxy-key", "required: a file with agent-proxy's public key, Ed25519 in PEM. Give it twice while a key is replaced")
	flag.DurationVar(&s.longest, "longest-request", 5*time.Minute, "the longest request. agent-proxy has the same one")
	flag.DurationVar(&s.exchange.Keep, "keep-token", 5*time.Minute, "the longest that an exchanged token is kept")
	flag.IntVar(&s.exchange.PerMinute, "exchanges-per-minute", 600, "the most token exchanges in a minute, for each Org")
	flag.IntVar(&s.serve.PerSandbox, "per-sandbox", 50, "the most calls under way, for each sandbox")
	flag.IntVar(&s.serve.PerReplica, "per-replica", 2000, "the most calls under way in this replica")
	flag.Int64Var(&s.bodySizeInMiB, "body-size", 4, "the largest body of a call, in MiB")
	flag.Int64Var(&s.memoryInMiB, "body-memory", 512, "the memory for the bodies of all calls under way, in MiB. With several Orgs, each gets half at most")
	flag.Parse()

	stop, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	if err := run(stop, s, log, os.Stdout); err != nil {
		log.Error("the identity broker stops", "error", err)
		os.Exit(1)
	}
}

// run goes on until something fails, or until drain is over after stop, and then until the last call has ended.
func run(stop context.Context, s settings, log *slog.Logger, decisions io.Writer) error {
	if flag.NArg() > 0 || s.namespace == "" {
		return errors.New("a setting is wrong: every one is a flag, and the namespace has a name")
	}
	s.serve.Body, s.serve.Memory = s.bodySizeInMiB<<20, s.memoryInMiB<<20
	if err := s.serve.Good(); err != nil {
		return err
	}
	cert := &certificate{file: s.certificate, key: s.key, log: log}
	if _, err := cert.get(nil); err != nil {
		return fmt.Errorf("--certificate and --certificate-key: %w", err)
	}
	ids := &opener{own: s.brokerKeys, proxies: s.proxyKeys, longest: s.longest, log: log}
	if _, err := ids.get(); err != nil {
		return fmt.Errorf("--broker-key and --proxy-key: %w", err)
	}
	pem, err := os.ReadFile(s.issuerAuthorities)
	if err != nil {
		return fmt.Errorf("--proof-authorities: %w", err)
	}
	substrates := x509.NewCertPool()
	if !substrates.AppendCertsFromPEM(pem) {
		return errors.New("--proof-authorities: there's no certificate in the file")
	}
	others, err := x509.SystemCertPool()
	if err != nil {
		return err
	}
	if s.authorities != "" {
		if pem, err = os.ReadFile(s.authorities); err != nil {
			return fmt.Errorf("--authorities: %w", err)
		}
		if !others.AppendCertsFromPEM(pem) {
			return errors.New("--authorities: there's no certificate in the file")
		}
	}
	proofs, err := proof.New(s.issuer, s.audience, clientOf(substrates), log)
	if err != nil {
		return err
	}
	var cluster *view.View // before anybody asks for its age
	counts := metrics.New(metrics.Now{Age: func() time.Duration { return cluster.Age() }, Keys: proofs.Ready, Limit: s.serve.PerReplica})
	tokens, err := exchange.New(s.exchange, clientOf(others), log, counts.Exchanged)
	if err != nil {
		return err
	}
	config, err := clusterConfig(s.kubeconfig)
	if err != nil {
		return err
	}
	if cluster, err = view.New(config, s.namespace, tokens.Drop, log); err != nil {
		return err
	}

	ctx, end := context.WithCancel(context.Background())
	var all sync.WaitGroup
	defer all.Wait()
	defer end()
	all.Go(func() { cluster.Run(ctx) })
	all.Go(func() { proofs.Run(ctx) })

	var stopping atomic.Bool
	failed := make(chan error, 2)
	listen := func(address string, server *http.Server, t *tls.Config) error {
		l, err := net.Listen("tcp", address)
		if err != nil {
			return err
		}
		if t != nil {
			l = tls.NewListener(l, t)
		}
		server.ReadHeaderTimeout, server.IdleTimeout, server.MaxHeaderBytes = 10*time.Second, time.Minute, 32<<10
		server.ErrorLog = slog.NewLogLogger(log.Handler(), slog.LevelWarn)
		all.Go(func() {
			if err := server.Serve(l); !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		})
		context.AfterFunc(ctx, func() { server.Close() })
		return nil
	}
	ready := func() bool { return !stopping.Load() && !cluster.Old() && proofs.Ready() }
	if err := listen(s.health, &http.Server{Handler: health(ready, counts.Handler()), WriteTimeout: 30 * time.Second}, nil); err != nil {
		return err
	}
	// The handler sets the times for the body and the answer. HTTP/2 isn't offered.
	agents := &http.Server{Handler: &serve.Server{Settings: s.serve, Look: cluster.Look, Proof: proofs.Check, User: tokens.User, Token: tokens.Get, Gateways: transport(others),
		Open: func(text string, by requestid.Caller, now time.Time) (*requestid.ID, error) {
			o, err := ids.get()
			if err != nil {
				return nil, err
			}
			return o.Open(text, by, now)
		}, Log: log, Decisions: decisions, Metrics: counts}}
	if err := listen(s.address, agents, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: cert.get}); err != nil {
		return err
	}
	log.Info("the identity broker starts")

	select {
	case err := <-failed:
		return err
	case <-stop.Done():
	}
	stopping.Store(true)
	log.Info("the identity broker was told to stop", "after", drain.String())
	select {
	case err := <-failed:
		return err
	case <-time.After(drain):
	}
	// No new connection. Each call under way goes on until it's answered, or until its id expires.
	wait, enough := context.WithTimeout(context.Background(), s.longest+10*time.Second)
	defer enough()
	if err := agents.Shutdown(wait); err != nil {
		return fmt.Errorf("calls were still under way: %w", err)
	}
	return nil
}

// transport connects to a gateway, or to an issuer. It uses no proxy: a variable in the environment would lead tokens elsewhere. It has no limit for
// the answer, since a tool may be silent for as long as the request lasts.
func transport(trusted *x509.CertPool) *http.Transport {
	return &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 2 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
		TLSClientConfig:     &tls.Config{RootCAs: trusted, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 2 * time.Second,
		DisableCompression:  true, // the answer passes as it is
		IdleConnTimeout:     time.Minute,
		MaxIdleConnsPerHost: 4096, // the default keeps 2, and would open a connection for nearly every call
	}
}

func clientOf(trusted *x509.CertPool) *http.Client {
	return &http.Client{Transport: transport(trusted), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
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

func (a *again[T]) get(log *slog.Logger, what string, read func() (*T, error)) (*T, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.last != nil && time.Since(a.read) < time.Minute {
		return a.last, nil
	}
	a.read = time.Now()
	now, err := read()
	if err == nil {
		a.last = now
	} else if a.last == nil {
		return nil, err
	} else {
		log.Error("a file can't be read again, so what it had before stays", "what", what, "error", err)
	}
	return a.last, nil
}

// opener opens the requests' ids, with keys that are read again. The flags name the files, so a file that's removed is a mistake, and not a key that stops.
type opener struct {
	own, proxies list
	longest      time.Duration
	log          *slog.Logger
	again[requestid.Opener]
}

func (o *opener) get() (*requestid.Opener, error) {
	return o.again.get(o.log, "the keys for the requests' ids", func() (*requestid.Opener, error) {
		var own []*ecdh.PrivateKey
		var proxies []ed25519.PublicKey
		for _, file := range o.own {
			b, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			k, err := requestid.BrokerPrivate(b)
			if err != nil {
				return nil, err
			}
			own = append(own, k)
		}
		for _, file := range o.proxies {
			b, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			k, err := requestid.ProxyPublic(b)
			if err != nil {
				return nil, err
			}
			proxies = append(proxies, k)
		}
		return requestid.NewOpener(own, proxies, o.longest)
	})
}

type certificate struct {
	file, key string
	log       *slog.Logger
	again[tls.Certificate]
}

func (c *certificate) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return c.again.get(c.log, "the certificate", func() (*tls.Certificate, error) {
		pair, err := tls.LoadX509KeyPair(c.file, c.key)
		return &pair, err
	})
}
