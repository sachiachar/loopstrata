// The controller. It elects a leader among its replicas, and watches our kinds. It has the loops in loops.All, and the drivers in compiledIn.
package main

import (
	"flag"
	"io"
	"log/slog"
	"os"

	"github.com/go-logr/logr"
	"k8s.io/klog/v2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"loopstrata.org/controller/drivers"
	"loopstrata.org/controller/drivers/gateways/agentgateway"
	"loopstrata.org/controller/drivers/identity/keycloak"
	"loopstrata.org/controller/drivers/modelservices"
	"loopstrata.org/controller/drivers/sandboxes/substrate"
	"loopstrata.org/controller/drivers/traces/langfuse"
	"loopstrata.org/controller/engine"
	"loopstrata.org/controller/loops"
)

// compiledIn is the drivers that this program has. A stand-in for a product never gets in here: without its driver, a provider isn't DriversFound.
func compiledIn(kube client.Client) drivers.Set {
	return drivers.Set{
		"agentgateway":      agentgateway.New(kube),
		"anthropic":         modelservices.Anthropic(),
		"keycloak":          keycloak.New(),
		"langfuse":          langfuse.New(),
		"openai-compatible": modelservices.OpenAICompatible(),
		"substrate":         substrate.New(kube),
	}
}

func main() {
	var s engine.Settings
	flag.StringVar(&s.Namespace, "namespace", "loopstrata-system", "the controller's own namespace. The admission policies expect this one")
	flag.StringVar(&s.HealthAddress, "health-address", ":8081", "where /healthz and /readyz are")
	flag.StringVar(&s.MetricsAddress, "metrics-address", ":9090", "where /metrics is, over TLS, for those with a token and the right to read them. Empty for nowhere")
	flag.StringVar(&s.Reader, "reader", "http://reader.loopstrata-system.svc.cluster.local:8080", "the reader's address. The controller never opens an address that an Org's team wrote")
	flag.StringVar(&s.Broker, "identity-broker", "", "the identity broker's address, with https. Required")
	flag.StringVar(&s.AgentProxy, "agent-proxy", "", "the host at which people reach agent-proxy. Required")
	flag.DurationVar(&s.LongestRequest, "longest-request", engine.MostRequest, "how long agent-proxy lets a request take, 5m at most")
	debug := flag.Bool("debug", false, "also log each call to a product, each step of a driver and each run of a loop, with the time it took")
	flag.Parse()

	log := logger(os.Stderr, *debug)
	ctrl.SetLogger(logr.FromSlogHandler(log.Handler()))
	klog.SetSlogLogger(log) // what the Kubernetes client logs

	// When this returns, the Lease may be another's. So nothing comes after it.
	if err := run(s); err != nil {
		log.Error("the controller stops", "error", err)
		os.Exit(1)
	}
}

// logger writes each line as JSON. With debug, it shows one level more, which is the drivers' calls. It never shows the levels after that one:
// there, the Kubernetes client writes whole objects, Secrets too.
func logger(to io.Writer, debug bool) *slog.Logger {
	level := slog.LevelInfo
	if debug {
		level-- // logr's V(1)
	}
	return slog.New(slog.NewJSONHandler(to, &slog.HandlerOptions{Level: level}))
}

func run(s engine.Settings) error {
	ctx := ctrl.SetupSignalHandler()
	to, err := ctrl.GetConfig() // in a pod, its service account. Elsewhere, the flag --kubeconfig
	if err != nil {
		return err
	}
	kube, err := client.New(to, client.Options{Scheme: engine.Scheme()}) // without a copy in memory
	if err != nil {
		return err
	}
	mgr, err := engine.New(ctx, to, s, compiledIn(kube), loops.All)
	if err != nil {
		return err
	}
	return mgr.Start(ctx)
}
