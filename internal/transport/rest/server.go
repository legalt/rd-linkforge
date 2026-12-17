// Package rest serves the HTTP API and public redirects.
package rest

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/legalt/rd-linkforge/internal/auth"
	"github.com/legalt/rd-linkforge/internal/click"
	"github.com/legalt/rd-linkforge/internal/link"
	"github.com/legalt/rd-linkforge/internal/transport"
)

var ErrStarted = errors.New("rest: server was already started")

// Server is safe for concurrent use when all its dependencies are.
type Server struct {
	links      link.Shortener
	verifier   auth.Verifier
	accounts   Accounts
	ingester   click.Ingester
	aggregator click.Aggregator
	publisher  click.Publisher
	metrics    Metrics
	ready      func(context.Context) error
	now        func() time.Time
	ipKey      []byte
	logger     *slog.Logger
	http       *http.Server

	metricsHandler http.Handler

	mu        sync.Mutex
	addr      string
	started   bool
	serveDone chan struct{}
}

var _ transport.Server = (*Server)(nil)

// NewServer builds the routes without opening a listener.
func NewServer(addr string, links link.Shortener, opts ...Option) *Server {
	s := &Server{
		addr: addr, links: links, now: time.Now,
		ingester: click.NoopIngester{}, aggregator: click.NoopAggregator{}, publisher: click.NoopPublisher{},
		logger: slog.New(slog.DiscardHandler),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	if s.ipKey == nil {
		s.ipKey = []byte(rand.Text())
	}
	s.http = &http.Server{
		Handler: s.routes(), ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout: 60 * time.Second,
		ErrorLog:    slog.NewLogLogger(s.logger.Handler(), slog.LevelError),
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
			s.logger.Error("serve HTTP", "error", err)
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

// Shutdown drains requests, closing any remaining connections at the deadline.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	s.started = true
	done := s.serveDone
	s.mu.Unlock()
	err := s.http.Shutdown(ctx)
	// If Shutdown raced with Serve starting, wait for Serve to close its listener.
	if done != nil {
		<-done
	}
	if err != nil && ctx.Err() != nil {
		_ = s.http.Close()
		return ctx.Err()
	}
	return err
}
