package link

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
)

type assigningStore struct {
	*hw2Store
	mu sync.Mutex
}

func (s *assigningStore) Create(ctx context.Context, l Link) (Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.ID != 0 {
		return Link{}, fmt.Errorf("expected unassigned ID, got %d", l.ID)
	}
	l.ID = uint64(len(s.byID) + 1)
	return s.hw2Store.Create(ctx, l)
}

type nextCode func() (string, error)

func (f nextCode) Next() (string, error) { return f() }

func TestGeneratedCode(t *testing.T) {
	failure := errors.New("reader failed")
	for _, tc := range []struct {
		name, alias string
		codes       []string
		wantCode    string
		wantErr     error
		creates     int
	}{
		{"generated", "", []string{"first"}, "first", nil, 1},
		{"retry", "", []string{"taken", "fresh"}, "fresh", nil, 2},
		{"exhausted", "", []string{"taken", "taken", "taken"}, "", ErrAliasTaken, 3},
		{"custom", "custom", nil, "custom", nil, 1},
		{"alias taken", "taken", nil, "", ErrAliasTaken, 1},
		{"generator error", "", []string{""}, "", failure, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &assigningStore{hw2Store: newHW2Store()}
			store.byID[1] = Link{ID: 1, Code: "taken"}
			calls := 0
			gen := nextCode(func() (string, error) {
				if calls >= len(tc.codes) {
					t.Fatal("unexpected generator call")
				}
				code := tc.codes[calls]
				calls++
				if code == "" {
					return "", failure
				}
				return code, nil
			})
			s := NewService(store, WithCodeGenerator(gen))
			got, err := s.Shorten(t.Context(), ShortenRequest{Target: "https://go.dev", OwnerID: "u", Alias: tc.alias})
			if !errors.Is(err, tc.wantErr) || got.Code != tc.wantCode || (err == nil && got.ID != 2) {
				t.Fatalf("Shorten = %+v, %v", got, err)
			}
			var aliasErr *AliasError
			if errors.As(err, &aliasErr) != (tc.alias == "taken") || (tc.wantErr != nil && err == tc.wantErr) {
				t.Errorf("unexpected error type: %T", err)
			}
			if store.creates != tc.creates || calls != len(tc.codes) {
				t.Errorf("Create calls = %d, Next calls = %d", store.creates, calls)
			}
		})
	}
}

func TestConcurrentShorten(t *testing.T) {
	store := &assigningStore{hw2Store: newHW2Store()}
	var seq atomic.Uint64
	s := NewService(store, WithCodeGenerator(nextCode(func() (string, error) {
		return fmt.Sprint(seq.Add(1)), nil
	})))
	var wg sync.WaitGroup
	for range 64 {
		wg.Go(func() {
			if _, err := s.Shorten(t.Context(), ShortenRequest{Target: "https://go.dev", OwnerID: "u"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(store.byID) != 64 {
		t.Fatalf("stored %d links, want 64", len(store.byID))
	}
}
