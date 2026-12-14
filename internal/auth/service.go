package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// Service registers and authenticates accounts. Its store and issuer may be
// shared across requests if they are safe for concurrent use.
type Service struct {
	users     UserStore
	issuer    Issuer
	cost      int
	dummyHash []byte
}

// ServiceOption configures the account service.
type ServiceOption func(*Service)

// WithBcryptCost sets the cost of new hashes; unsupported costs are ignored.
func WithBcryptCost(cost int) ServiceOption {
	return func(s *Service) {
		if cost >= bcrypt.MinCost && cost <= bcrypt.MaxCost {
			s.cost = cost
		}
	}
}

// NewService uses bcrypt cost 12 unless configured otherwise.
func NewService(users UserStore, issuer Issuer, opts ...ServiceOption) *Service {
	s := &Service{users: users, issuer: issuer, cost: 12}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	// A valid salt and checksum force bcrypt to do the same work for a missing user.
	s.dummyHash = []byte(fmt.Sprintf("$2a$%02d$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy", s.cost))
	return s
}

// Register persists a new account and never returns its password hash.
func (s *Service) Register(ctx context.Context, c Credentials) (User, error) {
	if err := ctx.Err(); err != nil {
		return User{}, err
	}
	email := strings.TrimSpace(c.Email)
	address, err := mail.ParseAddress(email)
	if err != nil || len(email) > 254 || address.Address != email {
		return User{}, ErrInvalidEmail
	}
	if len(c.Password) < 8 || len(c.Password) > 72 {
		return User{}, ErrInvalidPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(c.Password), s.cost)
	if err != nil {
		return User{}, fmt.Errorf("hash password: %w", err)
	}
	user, err := s.users.Create(ctx, User{Email: email, PasswordHash: string(hash)})
	if err != nil {
		return User{}, fmt.Errorf("create user: %w", err)
	}
	user.PasswordHash = ""
	return user, nil
}

// Login issues a token without distinguishing unknown accounts from bad passwords.
func (s *Service) Login(ctx context.Context, c Credentials) (Token, error) {
	if err := ctx.Err(); err != nil {
		return Token{}, err
	}
	user, err := s.users.ByEmail(ctx, strings.TrimSpace(c.Email))
	switch {
	case errors.Is(err, ErrUserNotFound):
		_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(c.Password))
		return Token{}, ErrInvalidCredentials
	case err != nil:
		return Token{}, fmt.Errorf("find user: %w", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(c.Password)); err != nil || len(c.Password) > 72 {
		return Token{}, ErrInvalidCredentials
	}
	user.PasswordHash = ""
	return s.issuer.Issue(ctx, user)
}
