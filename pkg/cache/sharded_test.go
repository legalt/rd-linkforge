package cache

import (
	"errors"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func TestNewShardedRejectsInvalidCapacity(t *testing.T) {
	for _, capacity := range []int{0, -1} {
		if c, err := NewSharded[string, int](capacity); !errors.Is(err, ErrInvalidCapacity) || c != nil {
			t.Errorf("NewSharded(%d) = %v, %v; want ErrInvalidCapacity", capacity, c, err)
		}
	}
}

func TestShardCount(t *testing.T) {
	defaultShards := ceilPow2(shardsPerProc * runtime.GOMAXPROCS(0))
	for _, tc := range []struct {
		name     string
		capacity int
		opts     []Option
		want     int
	}{
		{"default", 1 << 20, nil, defaultShards},
		{"power of two kept", 1000, []Option{WithShards(16)}, 16},
		{"rounded up", 1000, []Option{WithShards(5)}, 8},
		{"invalid ignored", 1 << 20, []Option{WithShards(0), WithShards(-3), nil}, defaultShards},
		{"one shard", 1000, []Option{WithShards(1)}, 1},
		{"never above capacity", 5, []Option{WithShards(64)}, 4},
		{"capacity one", 1, []Option{WithShards(64)}, 1},
	} {
		c, err := NewSharded[string, int](tc.capacity, tc.opts...)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if c.Shards() != tc.want {
			t.Errorf("%s: Shards = %d, want %d", tc.name, c.Shards(), tc.want)
		}
	}
}

func TestShardCapacitiesAddUpToCapacity(t *testing.T) {
	for _, capacity := range []int{1, 7, 8, 100, 1001} {
		c, err := NewSharded[int, int](capacity, WithShards(8))
		if err != nil {
			t.Fatal(err)
		}
		total, smallest, largest := 0, capacity, 0
		for _, s := range c.shards {
			total += s.capacity
			smallest, largest = min(smallest, s.capacity), max(largest, s.capacity)
		}
		if total != capacity || largest-smallest > 1 {
			t.Errorf("capacity %d: shard capacities add up to %d, range %d..%d", capacity, total, smallest, largest)
		}
		for i := range capacity * 10 {
			c.Put(i, i)
		}
		if c.Len() != capacity {
			t.Errorf("capacity %d: Len after overfilling = %d", capacity, c.Len())
		}
	}
}

func TestShardedGetPutDelete(t *testing.T) {
	c, err := NewSharded[string, int](1000, WithShards(16))
	if err != nil {
		t.Fatal(err)
	}
	for i := range 500 {
		c.Put(strconv.Itoa(i), i)
	}
	for i := range 500 {
		if v, ok := c.Get(strconv.Itoa(i)); !ok || v != i {
			t.Fatalf("Get(%d) = %d, %v", i, v, ok)
		}
	}
	c.Put("7", 70)
	c.Delete("8")
	c.Delete("missing")
	if v, _ := c.Get("7"); v != 70 {
		t.Errorf("updated value = %d, want 70", v)
	}
	if _, ok := c.Get("8"); ok {
		t.Error("deleted key is still present")
	}
	if c.Len() != 499 {
		t.Errorf("Len = %d, want 499", c.Len())
	}
}

func TestKeysSpreadEvenlyAcrossShards(t *testing.T) {
	const shards, keys = 16, 100_000
	c, err := NewSharded[string, int](keys, WithShards(shards))
	if err != nil {
		t.Fatal(err)
	}
	// Aliases that share a prefix must still spread: a first-letter scheme would put all in one shard.
	counts := make([]int, shards)
	for i := range keys {
		key := "my-link-" + strconv.Itoa(i)
		index := shardIndex(c, key)
		if again := shardIndex(c, key); again != index {
			t.Fatalf("key %q moved from shard %d to %d", key, index, again)
		}
		counts[index]++
	}
	mean := keys / shards
	for i, n := range counts {
		if n < mean*9/10 || n > mean*11/10 {
			t.Errorf("shard %d holds %d keys, mean %d: more than 10%% off", i, n, mean)
		}
	}
}

func shardIndex(c *Sharded[string, int], key string) int {
	for i, s := range c.shards {
		if s == c.shard(key) {
			return i
		}
	}
	return -1
}

func TestShardsUseRandomSeeds(t *testing.T) {
	a, _ := NewSharded[string, int](1<<10, WithShards(64))
	b, _ := NewSharded[string, int](1<<10, WithShards(64))
	same := 0
	for i := range 64 {
		key := strconv.Itoa(i)
		if shardIndex(a, key) == shardIndex(b, key) {
			same++
		}
	}
	// With independent seeds about 1 key in 64 lands on the same index by chance.
	if same > 16 {
		t.Errorf("%d of 64 keys share a shard index in two caches; the seed looks fixed", same)
	}
}

func TestShardedTTL(t *testing.T) {
	clock := &fakeClock{now: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)}
	c, err := NewSharded[string, int](100, WithShards(4), WithTTL(time.Minute), WithClock(clock.Now))
	if err != nil {
		t.Fatal(err)
	}
	c.Put("a", 1)
	clock.now = clock.now.Add(59 * time.Second)
	if _, ok := c.Get("a"); !ok {
		t.Fatal("entry expired before its TTL")
	}
	clock.now = clock.now.Add(time.Second)
	if _, ok := c.Get("a"); ok {
		t.Error("entry outlived its TTL")
	}
}

func TestShardedIsSafeForConcurrentUse(t *testing.T) {
	c, err := NewSharded[int, int](50, WithShards(8))
	if err != nil {
		t.Fatal(err)
	}
	hw5Hammer(t, c, 8, 3000)
	if c.Len() > 50 {
		t.Errorf("Len = %d, capacity is 50", c.Len())
	}
}

// The parallel benchmarks read preloaded keys from every CPU, as concurrent redirects do.
func benchmarkParallelGet(b *testing.B, c Cache[string, int]) {
	const keys = 1024
	names := make([]string, keys)
	for i := range names {
		names[i] = "code-" + strconv.Itoa(i)
		c.Put(names[i], i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			c.Get(names[i%keys])
			i++
		}
	})
}

func BenchmarkLRUGetParallel(b *testing.B) {
	c, err := NewLRU[string, int](4096)
	if err != nil {
		b.Fatal(err)
	}
	benchmarkParallelGet(b, c)
}

func BenchmarkShardedGetParallel(b *testing.B) {
	c, err := NewSharded[string, int](4096)
	if err != nil {
		b.Fatal(err)
	}
	benchmarkParallelGet(b, c)
}

func BenchmarkShardedGetHit(b *testing.B) {
	c, err := NewSharded[string, int](128)
	if err != nil {
		b.Fatal(err)
	}
	c.Put("a", 1)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		c.Get("a")
	}
}
