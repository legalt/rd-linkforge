package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/legalt/rd-linkforge/internal/auth"
)

// UserStore persists accounts and is safe for concurrent use.
type UserStore struct{ pool *pgxpool.Pool }

var _ auth.UserStore = (*UserStore)(nil)

func NewUserStore(pool *pgxpool.Pool) *UserStore { return &UserStore{pool: pool} }

func (s *UserStore) Create(ctx context.Context, u auth.User) (auth.User, error) {
	const query = `INSERT INTO users (email, password_hash) VALUES ($1, $2) RETURNING id::text, created_at`
	err := s.pool.QueryRow(ctx, query, u.Email, u.PasswordHash).Scan(&u.ID, &u.CreatedAt)
	if err != nil {
		if uniqueViolation(err, "users_email_key") {
			err = auth.ErrEmailTaken
		}
		return auth.User{}, fmt.Errorf("create user: %w", err)
	}
	u.CreatedAt = u.CreatedAt.UTC()
	return u, nil
}

func (s *UserStore) ByEmail(ctx context.Context, email string) (auth.User, error) {
	const query = `SELECT id::text, email, password_hash, created_at FROM users WHERE lower(email) = lower($1)`
	var u auth.User
	err := s.pool.QueryRow(ctx, query, email).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = auth.ErrUserNotFound
		}
		return auth.User{}, fmt.Errorf("find user by email: %w", err)
	}
	u.CreatedAt = u.CreatedAt.UTC()
	return u, nil
}
