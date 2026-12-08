package link

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/legalt/rd-linkforge/internal/base62"
)

const (
	generatedCodeWidth = 6
	maxCreateAttempts  = 3
)

// Service implements Shortener. The ID counter lives on the pointer, so a
// value receiver would hand out the same ID forever. Shorten and Delete are not
// safe for concurrent use. Resolve calls may run concurrently with each other
// when no Shorten or Delete is running and the cache supports concurrent use.
type Service struct {
	store  Store
	cache  Cache
	now    func() time.Time
	nextID uint64
}

var _ Shortener = (*Service)(nil)

type Option func(*Service)

// Cache is the lookup cache Resolve consults before the store.
type Cache interface {
	Get(code string) (Link, bool)
	Put(code string, l Link)
	Delete(code string)
}

// WithCache makes Resolve look in c first and fill it after a store hit.
func WithCache(c Cache) Option {
	return func(s *Service) {
		s.cache = c
	}
}

func WithClock(now func() time.Time) Option {
	return func(s *Service) {
		s.now = now
	}
}

// WithFirstID sets the ID handed out first. Values below 1 are ignored.
func WithFirstID(id uint64) Option {
	return func(s *Service) {
		if id >= 1 {
			s.nextID = id
		}
	}
}

func NewService(store Store, opts ...Option) *Service {
	s := &Service{
		store:  store,
		now:    time.Now,
		nextID: 1,
	}
	for _, opt := range opts {
		opt(s)
	}

	return s
}

func (s *Service) Shorten(ctx context.Context, req ShortenRequest) (Link, error) {
	if err := ctx.Err(); err != nil {
		return Link{}, err
	}

	if req.OwnerID == "" {
		return Link{}, ErrEmptyOwner
	}

	if _, err := New(s.nextID, req.Target); err != nil {
		return Link{}, err
	}

	now := s.now()
	if !req.ExpiresAt.IsZero() && !req.ExpiresAt.After(now) {
		return Link{}, ErrInvalidExpiry
	}

	if req.Alias != "" {
		if err := checkAlias(req.Alias); err != nil {
			return Link{}, err
		}
	}

	attempts := 1
	if req.Alias == "" {
		attempts = maxCreateAttempts
	}

	for range attempts {
		code := req.Alias
		if code == "" {
			code = base62.EncodeWidth(s.nextID, generatedCodeWidth)
		}

		created, err := s.store.Create(ctx, Link{
			ID:        s.nextID,
			Code:      code,
			Target:    req.Target,
			OwnerID:   req.OwnerID,
			CreatedAt: now.UTC(),
			ExpiresAt: req.ExpiresAt,
		})
		if err == nil {
			s.nextID++
			return created, nil
		}
		if !errors.Is(err, ErrAliasTaken) {
			return Link{}, fmt.Errorf("create link: %w", err)
		}
		if req.Alias != "" {
			return Link{}, &AliasError{Alias: req.Alias, Err: ErrAliasTaken}
		}

		s.nextID++
	}

	return Link{}, fmt.Errorf("create link: %w", ErrAliasTaken)
}

func (s *Service) Resolve(ctx context.Context, code string) (Link, error) {
	if err := ctx.Err(); err != nil {
		return Link{}, err
	}

	l, ok := Link{}, false
	if s.cache != nil {
		l, ok = s.cache.Get(code)
	}
	if !ok {
		var err error
		l, err = s.store.ByCode(ctx, code)
		if err != nil {
			return Link{}, fmt.Errorf("resolve link %q: %w", code, err)
		}
		if s.cache != nil {
			s.cache.Put(code, l)
		}
	}

	if !l.ExpiresAt.IsZero() && !s.now().Before(l.ExpiresAt) {
		return Link{}, ErrExpired
	}

	return l, nil
}

func (s *Service) List(ctx context.Context, ownerID string, page Page) ([]Link, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if ownerID == "" {
		return nil, ErrEmptyOwner
	}

	links, err := s.store.ListByOwner(ctx, ownerID, page.Normalize())
	if err != nil {
		return nil, fmt.Errorf("list links: %w", err)
	}

	return links, nil
}

func (s *Service) Delete(ctx context.Context, ownerID, code string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if ownerID == "" {
		return ErrEmptyOwner
	}

	l, err := s.store.ByCode(ctx, code)
	if err != nil {
		return fmt.Errorf("delete link %q: %w", code, err)
	}

	if l.OwnerID != ownerID {
		return ErrForbidden
	}

	if err := s.store.Delete(ctx, l.ID); err != nil {
		return fmt.Errorf("delete link: %w", err)
	}
	if s.cache != nil {
		s.cache.Delete(code)
	}

	return nil
}
