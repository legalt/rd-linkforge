// Package tcp serves line-oriented link lookups over persistent TCP connections.
package tcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/legalt/rd-linkforge/internal/link"
	"github.com/legalt/rd-linkforge/internal/transport"
)

const (
	maxLineBytes = 4096
	keepAlive    = 30 * time.Second
)

var ErrStarted = errors.New("tcp: server was already started")

type Resolver interface {
	Resolve(context.Context, string) (link.Link, error)
}

type Option func(*Server)

// WithIdleTimeout replaces the default 60-second read timeout with a positive duration.
func WithIdleTimeout(d time.Duration) Option {
	return func(s *Server) {
		if d > 0 {
			s.idle = d
		}
	}
}

func WithLogger(l *slog.Logger) Option {
	return func(s *Server) {
		if l != nil {
			s.logger = l
		}
	}
}

type Server struct {
	resolver Resolver
	logger   *slog.Logger
	idle     time.Duration

	mu              sync.Mutex
	addr            string
	started, closed bool
	listener        net.Listener
	conns           map[net.Conn]struct{}
	cancel          context.CancelFunc
	workers         sync.WaitGroup
	done            chan struct{}
}

var _ transport.Server = (*Server)(nil)

func NewServer(addr string, r Resolver, opts ...Option) *Server {
	s := &Server{
		addr: addr, resolver: r, idle: time.Minute, logger: slog.New(slog.DiscardHandler),
		conns: make(map[net.Conn]struct{}), done: make(chan struct{}),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Start binds synchronously, then accepts clients in the background.
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.closed {
		return ErrStarted
	}
	s.started = true
	cfg := net.ListenConfig{KeepAlive: keepAlive}
	ln, err := cfg.Listen(ctx, "tcp", s.addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", s.addr, err)
	}
	ctx, s.cancel = context.WithCancel(ctx)
	s.listener, s.addr = ln, ln.Addr().String()
	s.workers.Go(func() { s.accept(ctx, ln) })
	return nil
}

// Addr returns the bound address, or the configured address before Start.
func (s *Server) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

func (s *Server) accept(ctx context.Context, ln net.Listener) {
	for {
		conn, err := ln.Accept()
		s.mu.Lock()
		if err != nil {
			closed := s.closed
			s.mu.Unlock()
			if !closed {
				s.logger.Error("accept connection", "error", err)
			}
			return
		}
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		s.workers.Go(func() { s.serve(ctx, conn) })
	}
}

func (s *Server) prepareRead(conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && conn.SetReadDeadline(time.Now().Add(s.idle)) == nil
}

// An EOF or deadline partway through a line does not complete a command.
func splitLine(data []byte, _ bool) (int, []byte, error) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i], nil
	}
	return 0, nil, nil
}

func (s *Server) serve(ctx context.Context, conn net.Conn) {
	defer func() {
		_ = conn.Close()
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
	}()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, maxLineBytes), maxLineBytes)
	sc.Split(splitLine)
	for s.prepareRead(conn) && sc.Scan() {
		response := s.command(ctx, strings.Fields(sc.Text()))
		if response == "" {
			return
		}
		if _, err := io.WriteString(conn, response+"\n"); err != nil {
			return
		}
	}
	if errors.Is(sc.Err(), bufio.ErrTooLong) {
		_, _ = io.WriteString(conn, "ERR line_too_long\n")
	}
}

func (s *Server) command(ctx context.Context, fields []string) string {
	switch {
	case len(fields) == 1 && fields[0] == "PING":
		return "PONG"
	case len(fields) == 1 && fields[0] == "QUIT":
		return ""
	case len(fields) == 2 && fields[0] == "RESOLVE":
		l, err := s.resolver.Resolve(ctx, fields[1])
		switch {
		case errors.Is(err, link.ErrNotFound), errors.Is(err, link.ErrExpired):
			return "ERR not_found"
		case err != nil:
			s.logger.ErrorContext(ctx, "resolve link", "error", err)
			return "ERR internal"
		case strings.ContainsAny(l.Target, "\r\n"):
			s.logger.ErrorContext(ctx, "target contains a line break")
			return "ERR internal"
		default:
			return "OK " + l.Target
		}
	default:
		return "ERR bad_request"
	}
}

// Shutdown drains active commands unless ctx expires first.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		if s.listener == nil {
			close(s.done)
		} else {
			_ = s.listener.Close()
			for conn := range s.conns {
				_ = conn.SetReadDeadline(time.Now())
			}
			go func() {
				s.workers.Wait()
				s.cancel()
				close(s.done)
			}()
		}
	}
	s.mu.Unlock()

	select {
	case <-s.done:
		return nil
	default:
	}
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		for conn := range s.conns {
			_ = conn.Close()
		}
		s.cancel()
		s.mu.Unlock()
		return ctx.Err()
	}
}
