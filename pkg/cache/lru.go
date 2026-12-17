package cache

import (
	"container/list"
	"errors"
	"sync"
	"time"
)

var ErrInvalidCapacity = errors.New("cache: capacity must be positive")

type entry[K comparable, V any] struct {
	key       K
	value     V
	expiresAt time.Time
}

type options struct {
	ttl    time.Duration
	now    func() time.Time
	shards int // Sharded only
}

// Option configures an LRU at construction.
type Option func(*options)

// WithTTL expires entries after their last Put. Nonpositive durations are ignored.
func WithTTL(ttl time.Duration) Option {
	return func(o *options) {
		if ttl > 0 {
			o.ttl = ttl
		}
	}
}

// WithClock supplies the time source used for expiry. A nil clock is ignored.
func WithClock(now func() time.Time) Option {
	return func(o *options) {
		if now != nil {
			o.now = now
		}
	}
}

// LRU is a fixed-capacity least-recently-used cache. It is safe for concurrent use.
// Expiry is lazy: Len and Keys include expired entries until Get finds them.
type LRU[K comparable, V any] struct {
	options
	mu       sync.Mutex
	capacity int
	entries  map[K]*list.Element
	order    *list.List
}

var _ Cache[string, int] = (*LRU[string, int])(nil)

// NewLRU creates a cache that keeps at most capacity entries.
func NewLRU[K comparable, V any](capacity int, opts ...Option) (*LRU[K, V], error) {
	if capacity <= 0 {
		return nil, ErrInvalidCapacity
	}

	o := options{now: time.Now}
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	return &LRU[K, V]{
		options:  o,
		capacity: capacity,
		entries:  make(map[K]*list.Element, capacity),
		order:    list.New(),
	}, nil
}

func (c *LRU[K, V]) Get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	e, ok := c.entries[key]
	if !ok {
		var zero V
		return zero, false
	}

	item := e.Value.(entry[K, V])
	if c.ttl > 0 && !c.now().Before(item.expiresAt) {
		delete(c.entries, key)
		c.order.Remove(e)
		var zero V
		return zero, false
	}
	c.order.MoveToFront(e)
	return item.value, true
}

func (c *LRU[K, V]) Put(key K, value V) {
	c.mu.Lock()
	defer c.mu.Unlock()

	item := entry[K, V]{key: key, value: value}
	if c.ttl > 0 {
		item.expiresAt = c.now().Add(c.ttl)
	}
	if e, ok := c.entries[key]; ok {
		e.Value = item
		c.order.MoveToFront(e)
		return
	}

	if c.order.Len() == c.capacity {
		oldest := c.order.Back()
		delete(c.entries, oldest.Value.(entry[K, V]).key)
		c.order.Remove(oldest)
	}

	c.entries[key] = c.order.PushFront(item)
}

func (c *LRU[K, V]) Delete(key K) {
	c.mu.Lock()
	defer c.mu.Unlock()

	e, ok := c.entries[key]
	if !ok {
		return
	}

	delete(c.entries, key)
	c.order.Remove(e)
}

func (c *LRU[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.order.Len()
}

// Keys returns keys from most recently used to least recently used.
func (c *LRU[K, V]) Keys() []K {
	c.mu.Lock()
	defer c.mu.Unlock()

	keys := make([]K, 0, c.order.Len())
	for e := c.order.Front(); e != nil; e = e.Next() {
		keys = append(keys, e.Value.(entry[K, V]).key)
	}
	return keys
}
