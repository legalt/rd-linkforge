package rest

import (
	"bytes"
	"context"
	"log/slog"
	"time"

	"github.com/legalt/rd-linkforge/internal/auth"
	"github.com/legalt/rd-linkforge/internal/click"
)

// Accounts registers users and issues access tokens for valid credentials.
type Accounts interface {
	Register(context.Context, auth.Credentials) (auth.User, error)
	Login(context.Context, auth.Credentials) (auth.Token, error)
}

// Option configures the REST server before it starts.
type Option func(*Server)

// WithVerifier checks the bearer token on protected routes.
func WithVerifier(v auth.Verifier) Option {
	return func(s *Server) {
		if v != nil {
			s.verifier = v
		}
	}
}

// WithAccounts enables the registration and login routes.
func WithAccounts(v Accounts) Option {
	return func(s *Server) {
		if v != nil {
			s.accounts = v
		}
	}
}

// WithReadiness sets the dependency check for /readyz.
func WithReadiness(v func(context.Context) error) Option {
	return func(s *Server) {
		if v != nil {
			s.ready = v
		}
	}
}

// WithIngester receives clicks on successful redirects.
func WithIngester(v click.Ingester) Option {
	return func(s *Server) {
		if v != nil {
			s.ingester = v
		}
	}
}

// WithAggregator supplies click statistics.
func WithAggregator(v click.Aggregator) Option {
	return func(s *Server) {
		if v != nil {
			s.aggregator = v
		}
	}
}

// WithPublisher supplies live click events to authenticated WebSocket clients.
func WithPublisher(v click.Publisher) Option {
	return func(s *Server) {
		if v != nil {
			s.publisher = v
		}
	}
}

// WithIPHashKey sets the HMAC key for client addresses.
func WithIPHashKey(v []byte) Option {
	return func(s *Server) {
		if v != nil {
			s.ipKey = bytes.Clone(v)
		}
	}
}

// WithClock sets the clock for redirects and statistics.
func WithClock(v func() time.Time) Option {
	return func(s *Server) {
		if v != nil {
			s.now = v
		}
	}
}

// WithLogger receives internal errors.
func WithLogger(v *slog.Logger) Option {
	return func(s *Server) {
		if v != nil {
			s.logger = v
		}
	}
}
