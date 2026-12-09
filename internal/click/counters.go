package click

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/legalt/rd-linkforge/pkg/topk"
)

type hourlyCounts map[string]map[time.Time]int64

// Counters serves reads and writes through a single owner goroutine.
type Counters struct {
	requests chan func(hourlyCounts)
	stop     chan struct{}
	done     chan struct{}
	once     sync.Once
}

var (
	ErrInvalidGranularity = errors.New("click: invalid granularity")
	ErrInvalidN           = errors.New("click: n must be positive")
	ErrClosed             = errors.New("click: counters are closed")
)

// NewCounters starts the owner goroutine.
func NewCounters() *Counters {
	c := &Counters{
		requests: make(chan func(hourlyCounts)),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	go c.run()
	return c
}

func (c *Counters) run() {
	defer close(c.done)
	counts := make(hourlyCounts)
	for {
		select {
		case <-c.stop:
			return
		case request := <-c.requests:
			request(counts)
		}
	}
}

// Add counts the clicks of a batch. It returns when the owner goroutine has taken the batch.
// A click with an empty Code is ignored. After Close it does nothing and never blocks.
func (c *Counters) Add(batch []Click) {
	select {
	case <-c.stop:
		return
	default:
	}

	// The owner may still be counting when the caller reuses the slice.
	batch = slices.Clone(batch)
	select {
	case <-c.stop:
		return
	case c.requests <- func(counts hourlyCounts) {
		for _, click := range batch {
			if click.Code == "" {
				continue
			}
			if counts[click.Code] == nil {
				counts[click.Code] = make(map[time.Time]int64)
			}
			counts[click.Code][click.At.UTC().Truncate(time.Hour)]++
		}
	}:
	}
}

func (c *Counters) Series(ctx context.Context, code string, w Window, g Granularity) ([]Bucket, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if g != GranularityHour && g != GranularityDay {
		return nil, ErrInvalidGranularity
	}
	return readCounts(ctx, c, func(counts hourlyCounts) []Bucket {
		selected := make(map[time.Time]int64)
		for start, count := range counts[code] {
			if w.contains(start) {
				if g == GranularityDay {
					start = start.Truncate(24 * time.Hour)
				}
				selected[start] += count
			}
		}
		buckets := make([]Bucket, 0, len(selected))
		for start, count := range selected {
			buckets = append(buckets, Bucket{Start: start, Clicks: count})
		}
		slices.SortFunc(buckets, func(a, b Bucket) int { return a.Start.Compare(b.Start) })
		return buckets
	})
}

func (c *Counters) Top(ctx context.Context, w Window, n int) ([]Total, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if n < 1 {
		return nil, ErrInvalidN
	}
	return readCounts(ctx, c, func(counts hourlyCounts) []Total {
		if len(counts) == 0 {
			return nil
		}
		best, _ := topk.New(min(n, len(counts))) // Both limits are positive.
		for code, hours := range counts {
			var total int64
			for start, count := range hours {
				if w.contains(start) {
					total += count
				}
			}
			if total > 0 {
				best.Add(code, total)
			}
		}
		items := best.Result()
		totals := make([]Total, len(items))
		for i, item := range items {
			totals[i] = Total{Code: item.Key, Clicks: item.Count}
		}
		return totals
	})
}

func (w Window) contains(start time.Time) bool {
	return !start.Before(w.From) && start.Before(w.To)
}

func readCounts[T any](ctx context.Context, c *Counters, read func(hourlyCounts) []T) ([]T, error) {
	reply := make(chan []T, 1)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.stop:
		return nil, ErrClosed
	case c.requests <- func(counts hourlyCounts) { reply <- read(counts) }:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-c.stop:
		return nil, ErrClosed
	case result := <-reply:
		return result, nil
	}
}

// Close stops the owner goroutine. It may be called more than once, and at the same time as the other methods.
func (c *Counters) Close() {
	c.once.Do(func() { close(c.stop) })
	<-c.done
}

var _ Aggregator = (*Counters)(nil)
var _ BatchSink = (*Counters)(nil)
