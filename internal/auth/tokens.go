package auth

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Tokens issues and verifies HS256 access tokens. Its configuration is immutable.
type Tokens struct {
	key []byte
	ttl time.Duration
	now func() time.Time
}

var _ Issuer = (*Tokens)(nil)
var _ Verifier = (*Tokens)(nil)

// TokenOption configures the token service.
type TokenOption func(*tokenOptions)

type tokenOptions struct {
	now func() time.Time
}

// WithTokenClock uses now for both issuing and verifying tokens.
func WithTokenClock(now func() time.Time) TokenOption {
	return func(t *tokenOptions) {
		if now != nil {
			t.now = now
		}
	}
}

// NewTokens requires at least 32 bytes of key material and a positive lifetime.
func NewTokens(secret []byte, ttl time.Duration, opts ...TokenOption) (*Tokens, error) {
	if len(secret) < 32 || ttl <= 0 {
		return nil, fmt.Errorf("%w: need a 32-byte key and positive lifetime", ErrInvalidTokenConfig)
	}
	config := tokenOptions{now: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(&config)
		}
	}
	return &Tokens{key: bytes.Clone(secret), ttl: ttl, now: config.now}, nil
}

// Issue signs only the subject, issue time and expiration time.
func (t *Tokens) Issue(ctx context.Context, u User) (Token, error) {
	if err := ctx.Err(); err != nil {
		return Token{}, err
	}
	if u.ID == "" {
		return Token{}, fmt.Errorf("%w: missing user ID", ErrInvalidToken)
	}
	now := t.now()
	claims := jwt.RegisteredClaims{
		Subject:   u.ID,
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(t.ttl)),
	}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(t.key)
	if err != nil {
		return Token{}, fmt.Errorf("sign token: %w", err)
	}
	return Token{Value: raw, ExpiresAt: claims.ExpiresAt.Time}, nil
}

// Verify rejects tokens with a missing subject or expiration.
func (t *Tokens) Verify(ctx context.Context, raw string) (Claims, error) {
	if err := ctx.Err(); err != nil {
		return Claims{}, err
	}
	var c jwt.RegisteredClaims
	_, err := jwt.ParseWithClaims(raw, &c, func(*jwt.Token) (any, error) { return t.key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired(), jwt.WithTimeFunc(t.now))
	if err != nil || c.Subject == "" {
		return Claims{}, fmt.Errorf("verify token: %w", ErrInvalidToken)
	}
	return Claims{UserID: c.Subject, ExpiresAt: c.ExpiresAt.UTC()}, nil
}
