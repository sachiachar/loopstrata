// Package metrics counts what the identity broker does, for the people who run it. docs/IDENTITY-BROKER.md#metrics has the list. No label holds
// anything of a user, a token, a sandbox's name or a call's content, and an Org or an agent is a label only after a good proof: otherwise anybody
// could make metrics without end.
package metrics

import (
	"math"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// The answers of calls that the broker didn't refuse. The others have the name of the refusal.
const (
	Passed   = "Passed"   // the gateway's whole answer, also if that's an error
	BrokeOff = "BrokeOff" // the gateway's answer began, and didn't end well
)

// Metrics is safe for use by several goroutines. A nil one counts nothing.
type Metrics struct {
	registry  *prometheus.Registry
	calls     *prometheus.CounterVec
	refusals  *prometheus.CounterVec
	took      *prometheus.HistogramVec
	added     *prometheus.HistogramVec
	underWay  *prometheus.GaugeVec
	exchanges *prometheus.CounterVec
	exchanged prometheus.Histogram
}

// Now is what's read when somebody asks for the metrics.
type Now struct {
	Age   func() time.Duration // of the view. math.MaxInt64 if there never was one
	Keys  func() bool          // there are keys of Substrate's issuer that count
	Limit int                  // of calls under way, in this replica
}

// New takes what's read later.
func New(n Now) *Metrics {
	m := &Metrics{registry: prometheus.NewRegistry(),
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "loopstrata_broker_calls_total",
			Help: "Calls that ended. status is the first digit of the answer's, such as 2xx. org and agent are empty without a good proof."}, []string{"org", "agent", "gateway", "answer", "status"}),
		refusals: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "loopstrata_broker_refusals_total",
			Help: "Calls that the broker refused, by the reason that's in its log. The agent never learns it."}, []string{"org", "answer", "why"}),
		took: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "loopstrata_broker_call_duration_seconds",
			Help: "How long calls took, from their headers to the end of the answer.", Buckets: []float64{.01, .05, .1, .5, 1, 2.5, 5, 10, 30, 60, 120, 300}}, []string{"gateway"}),
		added: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "loopstrata_broker_added_seconds",
			Help:    "The time from a call's headers until the broker sends it to the gateway. It has the time in which the agent sends the body.",
			Buckets: []float64{.0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 5, 10, 30}}, []string{"gateway"}),
		underWay: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "loopstrata_broker_calls_under_way",
			Help: "Calls that have a place in this replica."}, []string{"org"}),
		exchanges: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "loopstrata_broker_exchanges_total",
			Help: "Tokens that the broker asked an identity provider for. Those that it still had aren't here."}, []string{"org", "answer"}),
		exchanged: prometheus.NewHistogram(prometheus.HistogramOpts{Name: "loopstrata_broker_exchange_duration_seconds",
			Help: "How long the exchanges took.", Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10}}),
	}
	limit := prometheus.NewGauge(prometheus.GaugeOpts{Name: "loopstrata_broker_calls_under_way_limit", Help: "The most calls under way in this replica. With several Orgs, each gets half at most."})
	limit.Set(float64(n.Limit))
	m.registry.MustRegister(m.calls, m.refusals, m.took, m.added, m.underWay, m.exchanges, m.exchanged, limit,
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "loopstrata_broker_view_age_seconds",
			Help: "The time since the last complete look at the cluster began. After 30 s, every call is refused. +Inf if there was none."}, func() float64 {
			if d := n.Age(); d != math.MaxInt64 {
				return d.Seconds()
			}
			return math.Inf(1)
		}),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "loopstrata_broker_proof_keys_ready",
			Help: "1 if there are keys of Substrate's issuer. With 0, every call is refused."}, func() float64 {
			if n.Keys() {
				return 1
			}
			return 0
		}),
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	return m
}

// Handler answers with all metrics, in the text format of Prometheus.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{MaxRequestsInFlight: 4})
}

// Call is one that ended.
type Call struct {
	Org, Agent string // empty without a good proof
	Gateway    string // models or tools. Empty for another path
	Answer     string // the refusal's. Empty if the gateway answered
	Why        string // for a refusal
	Status     int    // 0 if the gateway's answer broke off
	Took       time.Duration
	Added      time.Duration // zero if it never came as far as the gateway
}

func (m *Metrics) Ended(c Call) {
	if m == nil {
		return
	}
	status := ""
	if c.Status >= 100 && c.Status < 600 {
		status = string(rune('0'+c.Status/100)) + "xx"
	}
	switch {
	case c.Answer != "":
		m.refusals.WithLabelValues(c.Org, c.Answer, c.Why).Inc()
	case c.Status == 0:
		c.Answer = BrokeOff
	default:
		c.Answer = Passed
	}
	m.calls.WithLabelValues(c.Org, c.Agent, c.Gateway, c.Answer, status).Inc()
	m.took.WithLabelValues(c.Gateway).Observe(c.Took.Seconds())
	if c.Added > 0 {
		m.added.WithLabelValues(c.Gateway).Observe(c.Added.Seconds())
	}
}

// Begins counts a call as under way, until ends is called.
func (m *Metrics) Begins(org string) (ends func()) {
	if m == nil {
		return func() {}
	}
	g := m.underWay.WithLabelValues(org)
	g.Inc()
	return g.Dec
}

// Exchanged counts an exchange. answer is empty if it gave a token.
func (m *Metrics) Exchanged(org, answer string, took time.Duration) {
	if m == nil {
		return
	}
	if answer == "" {
		answer = "Exchanged"
	}
	m.exchanges.WithLabelValues(org, answer).Inc()
	m.exchanged.Observe(took.Seconds())
}
