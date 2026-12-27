package engine

import (
	"context"
	"crypto/tls"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-logr/logr"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/client-go/rest"
	certutil "k8s.io/client-go/util/cert"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/status"
)

// Who may read the metrics, which name Orgs and Agents. docs/CONTROLLER.md#who-may-read-the-metrics has the reasons.
const (
	// MetricsAudience is what a reader's token is for. One for the API server isn't taken: whoever answers here instead could use it there.
	MetricsAudience = "loopstrata-controller"
	// MetricsRight is the address that a reader needs the right to `get`. The API server has nothing there. The usual /metrics would give the
	// right to read the API server's own metrics too.
	MetricsRight = "/loopstrata/metrics"
)

const (
	reviewFor = 5 * time.Second // both questions about a reader
	maxToken  = 16 << 10
)

// tlsServer is one that works on each replica, and not only on the leader. manager.Server doesn't do: it leaves out the TLS.
type tlsServer struct{ *http.Server }

func (tlsServer) NeedLeaderElection() bool { return false }

func (s tlsServer) Start(ctx context.Context) error {
	ended := make(chan error, 1)
	go func() { ended <- s.ListenAndServeTLS("", "") }() // the certificate is in TLSConfig
	select {
	case err := <-ended:
		return err
	case <-ctx.Done():
	}
	atMost, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if s.Shutdown(atMost) != nil {
		s.Close()
	}
	return nil
}

// metricsServer answers /metrics over TLS. It signs its own certificate, as Kubernetes' own parts do.
func metricsServer(mgr ctrl.Manager, to *rest.Config, address string, own prometheus.Gatherer) (manager.Runnable, error) {
	to = rest.CopyConfig(to)
	to.QPS, to.Burst, to.RateLimiter = 5, 10, nil // its own limit: whoever asks here too often doesn't slow the loops down
	reviews, err := client.New(to, client.Options{Scheme: scheme})
	if err != nil {
		return nil, err
	}
	cert, key, err := certutil.GenerateSelfSignedCertKeyWithFixtures("controller", nil, nil, "")
	if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return nil, err
	}
	log := mgr.GetLogger().WithName("metrics")
	all := promhttp.HandlerFor(prometheus.Gatherers{ctrlmetrics.Registry, own}, promhttp.HandlerOpts{ErrorHandling: promhttp.ContinueOnError, MaxRequestsInFlight: 4})
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", readers(reviews, log, all))
	return tlsServer{&http.Server{Addr: address, Handler: mux,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}},
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10,
		ErrorLog: slog.NewLogLogger(logr.ToSlogHandler(log), slog.LevelDebug)}}, nil
}

// readers lets in who has a token for MetricsAudience, and the right to get MetricsRight. The API server decides both, each time. Without its
// answer, nobody gets in.
func readers(reviews client.Client, log logr.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), reviewFor)
		defer cancel()
		fails := func(err error) {
			log.Error(err, "the API server doesn't say who may read the metrics, so nobody may")
			http.Error(w, "NotReady", http.StatusServiceUnavailable)
		}
		headers := r.Header.Values("Authorization")
		scheme, token := "", ""
		if len(headers) == 1 {
			scheme, token, _ = strings.Cut(headers[0], " ")
		}
		who := &authenticationv1.TokenReview{Spec: authenticationv1.TokenReviewSpec{Token: token, Audiences: []string{MetricsAudience}}}
		if strings.EqualFold(scheme, "Bearer") && token != "" && len(token) <= maxToken {
			if err := reviews.Create(ctx, who); err != nil {
				fails(err)
				return
			}
		}
		// An API server that knows no audiences names none.
		if !who.Status.Authenticated || !slices.Contains(who.Status.Audiences, MetricsAudience) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		u := who.Status.User
		may := &authorizationv1.SubjectAccessReview{Spec: authorizationv1.SubjectAccessReviewSpec{User: u.Username, UID: u.UID, Groups: u.Groups, Extra: map[string]authorizationv1.ExtraValue{},
			NonResourceAttributes: &authorizationv1.NonResourceAttributes{Path: MetricsRight, Verb: "get"}}}
		for k, v := range u.Extra {
			may.Spec.Extra[k] = authorizationv1.ExtraValue(v)
		}
		if err := reviews.Create(ctx, may); err != nil {
			fails(err)
			return
		}
		if !may.Status.Allowed {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// late knows for each loop when it must have run well again, for each resource.
type late struct {
	mu  sync.Mutex
	due map[string]map[reconcile.Request]time.Time
}

func (l *late) loop(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.due == nil {
		l.due = map[string]map[reconcile.Request]time.Time{}
	}
	l.due[name] = map[reconcile.Request]time.Time{}
}

// begins is for each run. If the run doesn't end well, the resource is late from here on, or from before.
func (l *late) begins(loop string, r reconcile.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if was, there := l.due[loop][r]; !there || time.Now().Before(was) {
		l.due[loop][r] = time.Now()
	}
}

func (l *late) well(loop string, r reconcile.Request, again time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.due[loop][r] = time.Now().Add(again)
}

func (l *late) gone(loop string, r reconcile.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.due[loop], r)
}

// all is how late each loop is, for the resource for which it's latest.
func (l *late) all(now time.Time) map[string]time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := map[string]time.Duration{}
	for loop, resources := range l.due {
		out[loop] = 0
		for _, due := range resources {
			out[loop] = max(out[loop], now.Sub(due))
		}
	}
	return out
}

var (
	loopLate = prometheus.NewDesc("loopstrata_controller_loop_late_seconds",
		"How long ago each loop should have run well again, for the resource for which it's latest.", []string{"loop"}, nil)
	notTrue = prometheus.NewDesc("loopstrata_controller_condition_not_true",
		"1 for each condition that isn't True. One that is True isn't here.", []string{"kind", "org", "name", "condition", "status", "reason"}, nil)
	notStopped = prometheus.NewDesc("loopstrata_controller_hold_not_stopped_seconds",
		"The age of each Hold that isn't Stopped.", []string{"org", "name"}, nil)
)

// found is our own metrics. They're read when somebody asks, and only the leader has them: otherwise each would be there twice.
type found struct {
	kit     *Kit
	elected <-chan struct{}
}

func (f found) Describe(to chan<- *prometheus.Desc) { to <- loopLate; to <- notTrue; to <- notStopped }

func (f found) Collect(to chan<- prometheus.Metric) {
	select {
	case <-f.elected:
	default:
		return
	}
	now := time.Now()
	for loop, by := range f.kit.late.all(now) {
		to <- prometheus.MustNewConstMetric(loopLate, prometheus.GaugeValue, by.Seconds(), loop)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, kind := range v1alpha1.Kinds {
		resources, err := f.kit.list(ctx, kind)
		if err != nil {
			to <- prometheus.NewInvalidMetric(notTrue, err)
			continue
		}
		for _, o := range resources {
			name, err := kindOf(o)
			if err != nil {
				to <- prometheus.NewInvalidMetric(notTrue, err)
				break
			}
			org := o.GetNamespace()
			if name == "Org" {
				org = o.GetName()
			}
			stopped := false
			for _, c := range o.Head().Conditions {
				if c.Status != status.True {
					to <- prometheus.MustNewConstMetric(notTrue, prometheus.GaugeValue, 1, name, org, o.GetName(), c.Type, c.Status, c.Reason)
				}
				stopped = stopped || c.Type == "Stopped" && c.Status == status.True
			}
			if name == "Hold" && !stopped {
				to <- prometheus.MustNewConstMetric(notStopped, prometheus.GaugeValue, now.Sub(o.GetCreationTimestamp().Time).Seconds(), org, o.GetName())
			}
		}
	}
}
