package cache

import (
	"hash/maphash"
	"math/bits"
	"runtime"
)

// shardsPerProc spreads concurrent callers so that two rarely want the same shard lock.
const shardsPerProc = 4

// Sharded is a bounded cache split into independently locked LRU shards. An LRU
// read moves its entry to the front, so even Get takes an exclusive lock; shards
// let concurrent lookups of different keys proceed in parallel.
//
// A key always maps to the same shard: a seeded hash of the key, masked to a
// power-of-two shard count. The seed is random for every cache, so keys that
// users choose, such as aliases, cannot be crafted to crowd one shard.
//
// Recency and capacity are kept per shard, so eviction approximates a global LRU.
// It is safe for concurrent use.
type Sharded[K comparable, V any] struct {
	seed   maphash.Seed
	mask   uint64
	shards []*LRU[K, V]
}

var _ Cache[string, int] = (*Sharded[string, int])(nil)

// WithShards sets the shard count of a Sharded cache, rounded up to a power of
// two. Values below 1 are ignored. LRU ignores this option.
func WithShards(n int) Option {
	return func(o *options) {
		if n >= 1 {
			o.shards = n
		}
	}
}

// NewSharded creates a cache that keeps at most capacity entries in total. By
// default it has the power of two at or above 4 × GOMAXPROCS shards, and never
// more shards than capacity. TTL and clock options apply to every shard.
func NewSharded[K comparable, V any](capacity int, opts ...Option) (*Sharded[K, V], error) {
	if capacity <= 0 {
		return nil, ErrInvalidCapacity
	}
	o := options{shards: shardsPerProc * runtime.GOMAXPROCS(0)}
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	n := ceilPow2(o.shards)
	for n > capacity {
		n /= 2
	}

	c := &Sharded[K, V]{seed: maphash.MakeSeed(), mask: uint64(n - 1), shards: make([]*LRU[K, V], n)}
	for i := range c.shards {
		// Spread the remainder so that the shard capacities add up to capacity exactly.
		size := capacity / n
		if i < capacity%n {
			size++
		}
		shard, err := NewLRU[K, V](size, opts...)
		if err != nil {
			return nil, err
		}
		c.shards[i] = shard
	}
	return c, nil
}

func (c *Sharded[K, V]) shard(key K) *LRU[K, V] {
	return c.shards[maphash.Comparable(c.seed, key)&c.mask]
}

func (c *Sharded[K, V]) Get(key K) (V, bool) { return c.shard(key).Get(key) }

func (c *Sharded[K, V]) Put(key K, value V) { c.shard(key).Put(key, value) }

func (c *Sharded[K, V]) Delete(key K) { c.shard(key).Delete(key) }

// Len sums the shards one at a time, so under concurrent writes it is approximate.
func (c *Sharded[K, V]) Len() int {
	total := 0
	for _, s := range c.shards {
		total += s.Len()
	}
	return total
}

// Shards returns the number of shards.
func (c *Sharded[K, V]) Shards() int { return len(c.shards) }

func ceilPow2(n int) int {
	if n <= 1 {
		return 1
	}
	return 1 << bits.Len(uint(n-1))
}
