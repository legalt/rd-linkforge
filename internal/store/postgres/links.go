package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/legalt/rd-linkforge/internal/link"
)

// LinkStore persists links and is safe for concurrent use.
type LinkStore struct{ pool *pgxpool.Pool }

var _ link.Store = (*LinkStore)(nil)

func NewLinkStore(pool *pgxpool.Pool) *LinkStore { return &LinkStore{pool: pool} }

const linkColumns = "id, code, target_url, owner_id, expires_at, created_at"

func scanLink(row pgx.Row) (link.Link, error) {
	var l link.Link
	var expiry *time.Time
	if err := row.Scan(&l.ID, &l.Code, &l.Target, &l.OwnerID, &expiry, &l.CreatedAt); err != nil {
		return link.Link{}, err
	}
	if expiry != nil {
		l.ExpiresAt = expiry.UTC()
	}
	l.CreatedAt = l.CreatedAt.UTC()
	return l, nil
}

func nullableTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (s *LinkStore) Create(ctx context.Context, l link.Link) (link.Link, error) {
	const query = `INSERT INTO links (code, target_url, owner_id, expires_at, created_at)
		VALUES ($1, $2, $3, $4, COALESCE($5, now())) RETURNING ` + linkColumns
	created, err := scanLink(s.pool.QueryRow(ctx, query, l.Code, l.Target, l.OwnerID, nullableTime(l.ExpiresAt), nullableTime(l.CreatedAt)))
	if err != nil {
		if uniqueViolation(err, "links_code_key") {
			err = link.ErrAliasTaken
		}
		return link.Link{}, fmt.Errorf("create link: %w", err)
	}
	return created, nil
}

func (s *LinkStore) ByCode(ctx context.Context, code string) (link.Link, error) {
	l, err := scanLink(s.pool.QueryRow(ctx, "SELECT "+linkColumns+" FROM links WHERE code = $1", code))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = link.ErrNotFound
		}
		return link.Link{}, fmt.Errorf("find link by code: %w", err)
	}
	return l, nil
}

func (s *LinkStore) ListByOwner(ctx context.Context, ownerID string, page link.Page) ([]link.Link, error) {
	page = page.Normalize()
	after, err := page.AfterID()
	if err != nil {
		return nil, err
	}
	const query = "SELECT " + linkColumns + " FROM links WHERE owner_id = $1 AND id > $2 ORDER BY id LIMIT $3"
	rows, err := s.pool.Query(ctx, query, ownerID, int64(min(after, math.MaxInt64)), page.Limit)
	if err != nil {
		return nil, fmt.Errorf("list links: %w", err)
	}
	links, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (link.Link, error) { return scanLink(row) })
	if err != nil {
		return nil, fmt.Errorf("read link list: %w", err)
	}
	return links, nil
}

func (s *LinkStore) Delete(ctx context.Context, id uint64) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM links WHERE id = $1 AND id > 0", int64(id))
	if err != nil {
		return fmt.Errorf("delete link: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("delete link: %w", link.ErrNotFound)
	}
	return nil
}
