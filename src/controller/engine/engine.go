// Package engine is what every loop runs in: it starts them, wakes them, tries again, and reads and writes for them. It knows no kind's rules
// and no product. docs/CONTROLLER.md#the-shape has the design.
package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"loopstrata.org/controller/api/v1alpha1"
	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/proxies"
	"loopstrata.org/controller/reader"
)

// Settings is what's set at installation. docs/CONTROLLER.md#settings has those of all steps.
type Settings struct {
	Namespace     string // the controller's own: its Lease, and the Secrets of the Platform's providers
	HealthAddress string // where it answers /healthz and /readyz. "0" for nowhere
	Reader        string // the reader's address, such as http://reader.loopstrata-system.svc:8080. Empty for none

	Broker         string        // the identity broker's address, https. A sandbox sends all its calls to models and tools there
	AgentProxy     string        // the host at which people reach agent-proxy, for `status.endpoint`
	LongestRequest time.Duration // how long agent-proxy lets a request take: what serves no more stays that long
	MetricsAddress string        // where it answers /metrics, over TLS. Empty for nowhere
	Proxies        Proxies       // asks agent-proxy's replicas. Only a test sets it
}

// Proxies asks each replica of agent-proxy where it sends requests. If one doesn't answer, it's an error.
type Proxies interface {
	Ask(context.Context) ([]proxies.State, error)
}

// MostRequest is what Substrate's router lets a request take.
const MostRequest = 5 * time.Minute

// wrong says which setting can't be used.
func (s Settings) wrong() error {
	u, err := url.Parse(s.Broker)
	switch {
	case err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return errors.New("--identity-broker must be the identity broker's address, with https")
	case s.AgentProxy == "" || strings.ContainsAny(s.AgentProxy, "/@?# "):
		return errors.New("--agent-proxy must be the host at which people reach agent-proxy, with no scheme and no path")
	case s.LongestRequest <= 0 || s.LongestRequest > MostRequest:
		return fmt.Errorf("--longest-request must be more than 0 and at most %s", MostRequest)
	}
	return nil
}

// Lease is the name of the Lease in the controller's namespace. Who holds it is the leader.
const Lease = "controller"

const (
	// longestRun ends a run that a provider holds up. The Deployment's terminationGracePeriodSeconds must be longer: a pod that's killed
	// doesn't give up its Lease, and the other replica waits until that expires.
	longestRun = time.Minute

	// A run that failed is tried again after 1 s, and then twice as long each time, up to 5 min.
	firstRetry, lastRetry = time.Second, 5 * time.Minute

	// atOnce is the runs of one loop at the same time. If this many wait for a provider that hangs, all others wait too. So a loop doesn't call
	// a provider that's known to give no answer.
	atOnce = 4
)

// Scheme is the types that the controller reads and writes.
func Scheme() *runtime.Scheme {
	s := runtime.NewScheme()
	if err := errors.Join(clientgoscheme.AddToScheme(s), v1alpha1.AddToScheme(s)); err != nil {
		panic(err) // a bug, seen at the first start
	}
	return s
}

// New makes the controller, with these drivers and loops. It works once it's started, and has the Lease.
func New(ctx context.Context, to *rest.Config, s Settings, set drivers.Set, loops []Loop) (ctrl.Manager, error) {
	if err := s.wrong(); err != nil {
		return nil, err
	}
	mgr, err := ctrl.NewManager(to, ctrl.Options{
		Scheme: Scheme(),
		Cache: cache.Options{
			// Without this, to read one Secret would start a copy in memory of every Secret in the cluster.
			ReaderFailOnMissingInformer: true,
			DefaultTransform:            cache.TransformStripManagedFields(),
		},
		Controller: config.Controller{
			EnableWarmup:            new(true), // the replica that waits has its copy ready
			ReconciliationTimeout:   longestRun,
			MaxConcurrentReconciles: atOnce,
			SkipNameValidation:      new(true), // it's for metrics, and refuses a second controller in one test program
		},
		LeaderElection:          true,
		LeaderElectionID:        Lease,
		LeaderElectionNamespace: s.Namespace,
		// On a stop, the Lease is given up at once, but only when no loop works any more: the next leader must not work beside this one.
		LeaderElectionReleaseOnCancel: true,
		GracefulShutdownTimeout:       new(time.Duration(-1)), // no limit: longestRun is one
		HealthProbeBindAddress:        s.HealthAddress,
		Metrics:                       metricsserver.Options{BindAddress: "0"}, // off: metricsServer has them, for those who may read them
	})
	if err != nil {
		return nil, err
	}

	// The checks need every kind, so each is watched, also one without a loop.
	for _, k := range v1alpha1.Kinds {
		if _, err := mgr.GetCache().GetInformer(ctx, k.Object, cache.BlockUntilSynced(false)); err != nil {
			return nil, fmt.Errorf("can't watch %T: are the CRDs installed? %w", k.Object, err)
		}
	}
	kit := &Kit{Reader: mgr.GetCache(), Live: mgr.GetAPIReader(), Writer: mgr.GetClient(), status: mgr.GetClient().Status(), Drivers: set, Namespace: s.Namespace, Settings: s,
		Documents: reader.NewClient(s.Reader), calls: make(chan event.GenericEvent, 1)}
	if s.Proxies == nil {
		kit.Settings.Proxies = proxies.New(mgr.GetAPIReader())
	}
	if s.MetricsAddress != "" {
		own := prometheus.NewRegistry()
		own.MustRegister(found{kit, mgr.Elected()})
		server, err := metricsServer(mgr, to, s.MetricsAddress, own)
		if err == nil {
			err = mgr.Add(server)
		}
		if err != nil {
			return nil, fmt.Errorf("the metrics: %w", err)
		}
	}
	for _, loop := range loops {
		if err := loop(mgr, kit); err != nil {
			return nil, err
		}
	}

	// Ready doesn't mean leader: the replica that waits is ready to take over.
	ready := func(r *http.Request) error {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if !mgr.GetCache().WaitForCacheSync(ctx) {
			return errors.New("hasn't read every resource yet")
		}
		return nil
	}
	return mgr, errors.Join(mgr.AddHealthzCheck("ping", healthz.Ping), mgr.AddReadyzCheck("resources", ready))
}

// news is what wakes a loop: a resource that's made, deleted or has another spec. A status is no news, since each write of one would wake loops
// again, and they call products. The uid counts because a resource can be deleted and made again while the watch is away. That looks like
// a change, and both can have generation 1.
var news = builder.WithPredicates(predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
	return e.ObjectOld.GetUID() != e.ObjectNew.GetUID() || e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration()
}})

// Status is one of For's `wokenBy`: resources that also wake the loop when a part of their status changed that it reads. `Reads` gives that part.
type Status struct {
	client.Object
	Reads func(client.Object) any
}

func (s Status) news() builder.WatchesOption {
	return builder.WithPredicates(predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
		return e.ObjectOld.GetUID() != e.ObjectNew.GetUID() || e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() ||
			!equality.Semantic.DeepEqual(s.Reads(e.ObjectOld), s.Reads(e.ObjectNew))
	}})
}

// Called is one of For's `wokenBy`: another loop wakes this one with Kit.Call. It's for what no watch shows, such as our own ConfigMaps. One loop
// at most can have it.
var Called client.Object = called{}

type called struct{ client.Object }

// Loop is the work for one kind. For makes it, and New takes it.
type Loop func(ctrl.Manager, *Kit) error

// For makes the loop of a kind. A file in loops/ has one line that does it:
//
//	var Org = engine.For("org", org, &v1alpha1.Platform{})
//
// The name is for the log and the metrics. Each loop has one of its own, also if two are for the same kind.
//
// `run` compares what one resource wants with what's there, and takes the next step. It gets a copy that it may change. It says after how long
// to look again, for what nobody tells us of. An error means: try again soon, and then later and later. The log shows that error, so it's one of
// Kubernetes' or an *Error of a driver.
//
// What wakes it: a change of the resource's spec, one of the spec of any resource of the kinds in `wokenBy`, and the time that it asked for.
// The Platform's status counts as well, since it says which providers answer. A loop that doesn't need that gives a Status that reads nothing of it.
// For another status that a loop reads, there's Status, and for what another loop wrote elsewhere, Called.
//
// A resource that's being deleted isn't run, so nothing new is made for it. Nothing is cleaned up either: what was made for it stays, with its
// owner's mark. ForWithCleanUp is for a kind that cleans up.
func For[T v1alpha1.Object](name string, run func(context.Context, *Kit, T) (again time.Duration, err error), wokenBy ...client.Object) Loop {
	return ForWithCleanUp(name, run, nil, wokenBy...)
}

// ForWithCleanUp is For, and cleanUp undoes what the loop made once the resource is being deleted. At most one loop of a kind has it. Each resource
// gets a Finalizer before its first run, so none goes before cleanUp is done. docs/CONTROLLER.md#deleting-and-cleaning-up.
func ForWithCleanUp[T v1alpha1.Object](name string, run func(context.Context, *Kit, T) (again time.Duration, err error), cleanUp CleanUp[T], wokenBy ...client.Object) Loop {
	return func(mgr ctrl.Manager, k *Kit) error {
		i := slices.IndexFunc(v1alpha1.Kinds, func(k v1alpha1.Kind) bool { _, ok := k.Object.(T); return ok })
		kind := v1alpha1.Kinds[i]
		k.late.loop(name)
		b := ctrl.NewControllerManagedBy(mgr).
			Named(name).
			For(kind.Object, news).
			WithOptions(controller.Options{RateLimiter: withChance{workqueue.NewTypedItemExponentialFailureRateLimiter[reconcile.Request](firstRetry, lastRetry)}})
		for _, other := range wokenBy {
			all := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []reconcile.Request { return k.every(ctx, kind) })
			switch o := other.(type) {
			case called:
				b = b.WatchesRawSource(source.Channel(k.calls, all))
			case Status:
				b = b.Watches(o.Object, all, o.news())
			case *v1alpha1.Platform:
				b = b.Watches(o, all)
			default:
				b = b.Watches(o, all, news)
			}
		}
		return b.Complete(reconcile.Func(func(ctx context.Context, r reconcile.Request) (reconcile.Result, error) {
			found := kind.Object.DeepCopyObject().(T)
			if err := k.Get(ctx, r.NamespacedName, found); err != nil {
				if apierrors.IsNotFound(err) {
					k.late.gone(name, r)
					return reconcile.Result{}, nil
				}
				return reconcile.Result{}, err
			}
			step := run
			if !found.GetDeletionTimestamp().IsZero() {
				if cleanUp == nil || !controllerutil.ContainsFinalizer(found, Finalizer) {
					k.late.gone(name, r)
					return reconcile.Result{}, nil
				}
				step = cleanUp.step
			} else if cleanUp != nil {
				step = func(ctx context.Context, k *Kit, o T) (time.Duration, error) {
					if err := k.finalizer(ctx, o, controllerutil.AddFinalizer); err != nil {
						return 0, client.IgnoreNotFound(err)
					}
					return run(ctx, k, o)
				}
			}
			k.late.begins(name, r)
			ctx = ctrl.LoggerInto(ctx, ctrl.LoggerFrom(ctx).WithValues("generation", found.GetGeneration())) // for each line of this run, also a driver's
			began := time.Now()
			again, err := step(ctx, k, found)
			if apierrors.IsConflict(err) {
				// The copy in memory is a moment behind, often because of the loop's own last write. It's no fault, so it isn't logged as one.
				ctrl.LoggerFrom(ctx).Info("something changed meanwhile, so the loop reads again")
				return reconcile.Result{RequeueAfter: later(firstRetry)}, nil
			}
			if err != nil && errors.Is(ctx.Err(), context.Canceled) {
				// The controller stops, and that ended the run. It's no fault: the next leader runs every loop again. A run that takes too long
				// ends with DeadlineExceeded instead, and is one.
				ctrl.LoggerFrom(ctx).Info("the controller stops, so the run ended")
				return reconcile.Result{}, nil
			}
			if err != nil {
				return reconcile.Result{}, err
			}
			again = later(again)
			k.late.well(name, r, again)
			ctrl.LoggerFrom(ctx).V(1).Info("the run ended well", "took", time.Since(began).String(), "again", again.String())
			return reconcile.Result{RequeueAfter: again}, nil
		}))
	}
}

// every is all the resources of a kind, to run the loop for each.
func (k *Kit) every(ctx context.Context, kind v1alpha1.Kind) []reconcile.Request {
	found, err := k.list(ctx, kind)
	if err != nil {
		ctrl.LoggerFrom(ctx).Error(err, "can't wake a loop. It runs again by itself later")
	}
	var out []reconcile.Request
	for _, o := range found {
		out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: o.GetNamespace(), Name: o.GetName()}})
	}
	return out
}

// later adds some chance to a time, a tenth at most, so that all that began together don't go on together.
func later(d time.Duration) time.Duration { return d + rand.N(cmp.Or(d/10, 1)) }

// withChance does so for what is tried again.
type withChance struct {
	workqueue.TypedRateLimiter[reconcile.Request]
}

func (w withChance) When(r reconcile.Request) time.Duration {
	return min(later(w.TypedRateLimiter.When(r)), lastRetry)
}
