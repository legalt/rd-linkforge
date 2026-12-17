package rest

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/legalt/rd-linkforge/internal/click"
)

type requestMetricsSpy struct {
	mu   sync.Mutex
	seen []string
}

func (m *requestMetricsSpy) ObserveRequest(route string, status int, d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d < 0 {
		route += " (negative duration)"
	}
	m.seen = append(m.seen, fmt.Sprintf("%s %d", route, status))
}

// waitFor polls because the server reports a request after its handler returns.
func (m *requestMetricsSpy) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		found := slices.Contains(m.seen, want)
		m.mu.Unlock()
		if found {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t.Errorf("no request observed as %q; observed %q", want, m.seen)
}

func TestRequestMetricsUseRoutePatterns(t *testing.T) {
	spy := &requestMetricsSpy{}
	exposition := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("linkforge_up 1\n"))
	})
	e := newEnv(t, WithMetrics(spy), WithMetricsHandler(exposition), WithPublisher(click.NewLivePublisher()))

	e.create("u1", `{"target":"https://example.com"}`)
	e.do("GET", "/000001", "", "")
	e.do("GET", "/missing", "", "")
	e.do("HEAD", "/000001", "", "")
	e.do("GET", "/api/v1/links", "", "")
	if r := e.do("GET", "/metrics", "", ""); r.status != http.StatusOK || r.body != "linkforge_up 1\n" {
		t.Errorf("GET /metrics = %d %q", r.status, r.body)
	}

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(e.api.URL, "http")+"/ws/live?token=tok-u1", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()

	for _, want := range []string{
		"POST /api/v1/links 201",
		"GET /{code} 302",
		"GET /{code} 404", // the raw code never becomes a label value
		"unmatched 404",
		"GET /api/v1/links 401",
		"GET /metrics 200",
		"GET /ws/live 101",
	} {
		spy.waitFor(t, want)
	}
}

func TestMetricsRouteNeedsAHandler(t *testing.T) {
	e := newEnv(t, WithMetrics(&requestMetricsSpy{}))
	// "metrics" is a reserved alias, so without a handler the redirect route finds no link.
	e.do("GET", "/metrics", "", "").wantError(t, http.StatusNotFound, "not_found")
}

func TestStatusRecorderDefaultsToOK(t *testing.T) {
	rec := &statusRecorder{ResponseWriter: newDiscardWriter()}
	if rec.code() != http.StatusOK {
		t.Errorf("code before any write = %d, want 200", rec.code())
	}
	rec.WriteHeader(http.StatusTeapot)
	rec.WriteHeader(http.StatusOK)
	if rec.code() != http.StatusTeapot {
		t.Errorf("code = %d, want the first status written", rec.code())
	}
	if rec.Unwrap() == nil {
		t.Error("Unwrap returned nil")
	}
}

type discardWriter struct{ header http.Header }

func newDiscardWriter() *discardWriter { return &discardWriter{header: make(http.Header)} }

func (w *discardWriter) Header() http.Header         { return w.header }
func (w *discardWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *discardWriter) WriteHeader(int)             {}
