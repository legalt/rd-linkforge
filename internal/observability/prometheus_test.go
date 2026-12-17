package observability

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPrometheusExposesServiceMetrics(t *testing.T) {
	m := NewPrometheus()
	m.ObserveRequest("GET /{code}", http.StatusFound, 3*time.Millisecond)
	m.ObserveRequest("GET /{code}", http.StatusFound, 20*time.Millisecond)
	m.ObserveRequest("GET /{code}", http.StatusNotFound, time.Millisecond)
	m.ObserveCacheLookup(true)
	m.ObserveCacheLookup(true)
	m.ObserveCacheLookup(false)
	m.ObserveClickDropped()
	m.SetQueueDepth(7)

	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body, _ := io.ReadAll(rec.Body)
	for _, want := range []string{
		`linkforge_http_requests_total{code="302",route="GET /{code}"} 2`,
		`linkforge_http_requests_total{code="404",route="GET /{code}"} 1`,
		`linkforge_http_request_duration_seconds_bucket{route="GET /{code}",le="0.0025"} 1`,
		`linkforge_http_request_duration_seconds_bucket{route="GET /{code}",le="0.005"} 2`,
		`linkforge_http_request_duration_seconds_count{route="GET /{code}"} 3`,
		`linkforge_cache_lookups_total{result="hit"} 2`,
		`linkforge_cache_lookups_total{result="miss"} 1`,
		`linkforge_clicks_dropped_total 1`,
		`linkforge_click_queue_depth 7`,
		`go_goroutines `,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("exposition lacks %q", want)
		}
	}
}

func TestNoopMetricsRecordNothing(t *testing.T) {
	var m Metrics = NoopMetrics{}
	m.ObserveRequest("GET /healthz", http.StatusOK, time.Millisecond)
	m.ObserveCacheLookup(true)
	m.ObserveClickDropped()
	m.SetQueueDepth(1)
}
