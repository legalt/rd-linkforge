package observability

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// requestBuckets are in seconds. They are dense below 10 ms so that the
// redirect p99 target of 5 ms falls between two bucket bounds.
var requestBuckets = []float64{
	0.0001, 0.00025, 0.0005, 0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5,
}

// Prometheus records Metrics in its own registry, together with Go runtime and
// process metrics. It is safe for concurrent use.
type Prometheus struct {
	registry  *prometheus.Registry
	requests  *prometheus.CounterVec
	durations *prometheus.HistogramVec
	cacheHit  prometheus.Counter
	cacheMiss prometheus.Counter
	dropped   prometheus.Counter
	depth     prometheus.Gauge
}

var _ Metrics = (*Prometheus)(nil)

// NewPrometheus registers the service metrics in a new registry.
func NewPrometheus() *Prometheus {
	cache := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "linkforge_cache_lookups_total",
		Help: "Redirect cache lookups by result.",
	}, []string{"result"})
	p := &Prometheus{
		registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "linkforge_http_requests_total",
			Help: "HTTP requests by route pattern and status code.",
		}, []string{"route", "code"}),
		durations: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "linkforge_http_request_duration_seconds",
			Help:    "HTTP request latency by route pattern.",
			Buckets: requestBuckets,
		}, []string{"route"}),
		cacheHit:  cache.WithLabelValues("hit"),
		cacheMiss: cache.WithLabelValues("miss"),
		dropped: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "linkforge_clicks_dropped_total",
			Help: "Clicks dropped because the queue was full or the store failed.",
		}),
		depth: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "linkforge_click_queue_depth",
			Help: "Clicks waiting in the ingestion queue.",
		}),
	}
	p.registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		p.requests, p.durations, cache, p.dropped, p.depth,
	)
	return p
}

// Handler serves the registry in the Prometheus text exposition format.
func (p *Prometheus) Handler() http.Handler {
	return promhttp.HandlerFor(p.registry, promhttp.HandlerOpts{Registry: p.registry})
}

func (p *Prometheus) ObserveRequest(route string, status int, d time.Duration) {
	p.requests.WithLabelValues(route, strconv.Itoa(status)).Inc()
	p.durations.WithLabelValues(route).Observe(d.Seconds())
}

func (p *Prometheus) ObserveCacheLookup(hit bool) {
	if hit {
		p.cacheHit.Inc()
		return
	}
	p.cacheMiss.Inc()
}

func (p *Prometheus) ObserveClickDropped() { p.dropped.Inc() }

func (p *Prometheus) SetQueueDepth(n int) { p.depth.Set(float64(n)) }
