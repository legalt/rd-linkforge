package rest

import (
	"bufio"
	"net"
	"net/http"
	"time"
)

// unmatchedRoute labels requests rejected before routing, so that raw paths never become label values.
const unmatchedRoute = "unmatched"

// instrument reports each request under the pattern the mux matched for it.
func (s *Server) instrument(next http.Handler) http.Handler {
	if s.metrics == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		// ServeMux stores the matched pattern in the request it was given.
		route := r.Pattern
		if route == "" {
			route = unmatchedRoute
		}
		s.metrics.ObserveRequest(route, rec.code(), time.Since(start))
	})
}

// statusRecorder keeps the response status. It passes Hijack through for WebSocket upgrades,
// and Unwrap lets http.ResponseController reach the other optional interfaces.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(p)
}

func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(r.ResponseWriter).Hijack()
	if err == nil {
		r.status = http.StatusSwitchingProtocols
	}
	return conn, rw, err
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *statusRecorder) code() int {
	if r.status == 0 {
		return http.StatusOK
	}
	return r.status
}
