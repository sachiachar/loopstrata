// Package metrics counts what agent-proxy does, for the people who run it. docs/AGENT-PROXY.md#logs-and-metrics has the list. No label holds
// anything of a user, a token or a message, and an Org or an Agent is a label only when the proxy knows that it exists: otherwise anybody could
// make metrics without end.
package metrics

import (
	"math"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Answered is the answer of a request that got its reply or its card. The others have the name of the refusal.
const Answered = "Answered"

// Metrics is safe for use by several goroutines. A nil one counts nothing.
type Metrics struct {
	registry *prometheus.Registry
	requests *prometheus.CounterVec
	took     *prometheus.HistogramVec
	added    prometheus.Histogram
	underWay *prometheus.GaugeVec
}

// Now is what's read when somebody asks for the metrics.
type Now struct {
	Age    func() time.Duration // of the view. math.MaxInt64 if there never was one
	Unread func() int           // the issuers whose keys can't be read
	Limit  int                  // of requests under way, in this replica
}

// New takes what's read later.
func New(n Now) *Metrics {
	m := &Metrics{registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "loopstrata_proxy_requests_total",
			Help: "Requests that ended. org is empty for an Org that doesn't exist, and agent without a good token."}, []string{"org", "agent", "answer"}),
		took: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "loopstrata_proxy_request_duration_seconds",
			Help:    "How long requests took, from their headers to the end of the answer. operation is empty for an address that has nothing.",
			Buckets: []float64{.01, .05, .1, .5, 1, 2.5, 5, 10, 30, 60, 120, 300}}, []string{"operation"}),
		added: prometheus.NewHistogram(prometheus.HistogramOpts{Name: "loopstrata_proxy_added_seconds",
			Help:    "The time from a message's headers until the proxy seals its id for a sandbox. It has the time in which the client sends the message.",
			Buckets: []float64{.001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 5, 30}}),
		underWay: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "loopstrata_proxy_requests_under_way",
			Help: "Requests that have a place in this replica."}, []string{"org"}),
	}
	limit := prometheus.NewGauge(prometheus.GaugeOpts{Name: "loopstrata_proxy_requests_under_way_limit", Help: "The most requests under way in this replica. With several Orgs, each gets half at most."})
	limit.Set(float64(n.Limit))
	m.registry.MustRegister(m.requests, m.took, m.added, m.underWay, limit,
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "loopstrata_proxy_view_age_seconds",
			Help: "The time since the last complete look at the cluster began. After 30 s, every request is refused. +Inf if there was none."}, func() float64 { return seconds(n.Age()) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "loopstrata_proxy_issuers_unread",
			Help: "Issuers whose keys couldn't be read the last time. The log has their addresses."}, func() float64 { return float64(n.Unread()) }),
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

func seconds(d time.Duration) float64 {
	if d == math.MaxInt64 {
		return math.Inf(1)
	}
	return d.Seconds()
}

// Handler answers with all metrics, in the text format of Prometheus.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{MaxRequestsInFlight: 4})
}

// Ended counts a request. added is zero if it never came as far as a sandbox.
func (m *Metrics) Ended(org, agent, operation, answer string, took, added time.Duration) {
	if m == nil {
		return
	}
	if answer == "" {
		answer = Answered
	}
	m.requests.WithLabelValues(org, agent, answer).Inc()
	m.took.WithLabelValues(operation).Observe(took.Seconds())
	if added > 0 {
		m.added.Observe(added.Seconds())
	}
}

// Begins counts a request as under way, until ends is called.
func (m *Metrics) Begins(org string) (ends func()) {
	if m == nil {
		return func() {}
	}
	g := m.underWay.WithLabelValues(org)
	g.Inc()
	return g.Dec
}
