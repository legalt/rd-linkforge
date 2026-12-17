// Package admin serves operator endpoints on a listener of their own, so that
// profiles are never exposed on the public port.
package admin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"sync"
	"time"

	"github.com/legalt/rd-linkforge/internal/transport"
)

var ErrStarted = errors.New("admin: server was already started")

// Server serves the net/http/pprof profiles under /debug/pprof/.
type Server struct {
	http *http.Server

	mu        sync.Mutex
	addr      string
	started   bool
	serveDone chan struct{}
	logger    *slog.Logger
}

var _ transport.Server = (*Server)(nil)

// Option configures the admin server before it starts.
type Option func(*Server)

// WithLogger receives serving errors.
func WithLogger(l *slog.Logger) Option {
	return func(s *Server) {
		if l != nil {
			s.logger = l
		}
	}
}

// NewServer builds the routes without opening a listener.
func NewServer(addr string, opts ...Option) *Server {
	s := &Server{addr: addr, logger: slog.New(slog.DiscardHandler)}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	mux := http.NewServeMux()
	// Index also serves the named profiles: heap, goroutine, allocs, block, mutex, threadcreate.
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	s.http = &http.Server{
		// No WriteTimeout: a CPU profile or trace streams for as many seconds as it was asked for.
		Handler: mux, ReadHeaderTimeout: 5 * time.Second,
		ErrorLog: slog.NewLogLogger(s.logger.Handler(), slog.LevelError),
	}
	return s
}

// Handler returns the routes without requiring a network listener.
func (s *Server) Handler() http.Handler { return s.http.Handler }

// Start binds the configured address and serves requests in the background.
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return ErrStarted
	}
	s.started = true
	var config net.ListenConfig
	ln, err := config.Listen(ctx, "tcp", s.addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.addr, err)
	}
	s.addr = ln.Addr().String()
	s.serveDone = make(chan struct{})
	go func() {
		defer close(s.serveDone)
		if err := s.http.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Error("serve admin", "error", err)
		}
	}()
	return nil
}

// Addr returns the configured address, or the bound address after Start.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// Shutdown waits for profiles in progress, closing the remaining connections at the deadline.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.started = true
	done := s.serveDone
	s.mu.Unlock()
	err := s.http.Shutdown(ctx)
	if done != nil {
		<-done
	}
	if err != nil && ctx.Err() != nil {
		_ = s.http.Close()
		return ctx.Err()
	}
	return err
}
