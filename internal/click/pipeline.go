package click

import (
	"context"
	"runtime"
	"sync"
	"time"
)

// Metrics
type Metrics interface {
	ObserveClickDropped()
	SetQueueDepth(n int)
}

type StubMetrics struct{}

func (StubMetrics) ObserveClickDropped() {}
func (StubMetrics) SetQueueDepth(int)    {}

var _ Metrics = (*StubMetrics)(nil)

// Sink
type BatchSink interface {
	Add(batch []Click)
}

type StubBatchSink struct{}

func (StubBatchSink) Add(batch []Click) {}

var _ BatchSink = (*StubBatchSink)(nil)

type pipelineConfig struct {
	queueSize     int
	workers       int
	batchSize     int
	flushInterval time.Duration
}

// Pipeline is an Ingester whose workers store queued clicks in batches.
// It is safe for concurrent use. Its zero value drops all clicks.
type Pipeline struct {
	cfg pipelineConfig

	store   Store
	metrics Metrics
	sink    BatchSink

	mu     sync.RWMutex
	queue  chan Click
	closed bool
	done   chan struct{} // Created by Start; closed after all workers exit.
	cancel context.CancelFunc
}

type PipelineOption func(*Pipeline)

func getDefaultPipeline() *Pipeline {
	return &Pipeline{
		cfg: pipelineConfig{
			queueSize:     10000,
			workers:       runtime.GOMAXPROCS(0),
			batchSize:     500,
			flushInterval: time.Second,
		},
		metrics: StubMetrics{},
		sink:    StubBatchSink{},
	}
}

func WithQueueSize(n int) PipelineOption {
	return func(p *Pipeline) {
		if n < 1 {
			return
		}

		p.cfg.queueSize = n
	}
}

func WithWorkers(n int) PipelineOption {
	return func(p *Pipeline) {
		if n < 1 {
			return
		}

		p.cfg.workers = n
	}
}

func WithBatchSize(n int) PipelineOption {
	return func(p *Pipeline) {
		if n < 1 {
			return
		}

		p.cfg.batchSize = n
	}
}

func WithFlushInterval(d time.Duration) PipelineOption {
	return func(p *Pipeline) {
		if d <= 0 {
			return
		}

		p.cfg.flushInterval = d
	}
}

func WithMetrics(m Metrics) PipelineOption {
	return func(p *Pipeline) {
		if m == nil {
			return
		}

		p.metrics = m
	}
}

func WithSink(s BatchSink) PipelineOption {
	return func(p *Pipeline) {
		if s == nil {
			return
		}

		p.sink = s
	}
}

// NewPipeline creates a buffered click queue with the supplied options.
// A value that is below 1 (or not positive, for the interval), and a nil Metrics, are ignored: the default stays.
func NewPipeline(store Store, opts ...PipelineOption) *Pipeline {
	p := getDefaultPipeline()
	p.store = store

	for _, opt := range opts {
		opt(p)
	}

	p.queue = make(chan Click, p.cfg.queueSize)

	return p
}

func (p *Pipeline) Start() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.queue == nil || p.closed || p.done != nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	p.done = make(chan struct{})
	var wg sync.WaitGroup
	for range p.cfg.workers {
		wg.Go(func() { p.runWorker(ctx) })
	}
	go func() {
		wg.Wait()
		cancel()
		close(p.done)
	}()
}

func (p *Pipeline) runWorker(ctx context.Context) {
	ticker := time.NewTicker(p.cfg.flushInterval)
	defer ticker.Stop()

	var batch []Click
	for {
		select {
		case c, ok := <-p.queue:
			if !ok {
				p.flush(ctx, batch)
				return
			}
			batch = append(batch, c)
			if len(batch) < p.cfg.batchSize {
				continue
			}
		case <-ticker.C:
		}
		p.flush(ctx, batch)
		batch = nil
		// Submit reports growth; this reports the drain, so the gauge falls when traffic stops.
		p.metrics.SetQueueDepth(len(p.queue))
	}
}

func (p *Pipeline) flush(ctx context.Context, batch []Click) {
	if len(batch) == 0 {
		return
	}
	if err := p.store.Append(ctx, batch); err != nil {
		for range batch {
			p.metrics.ObserveClickDropped()
		}
		return
	}
	p.sink.Add(batch)
}

func (p *Pipeline) Submit(c Click) bool {
	// Only a zero-value Pipeline lacks metrics; it has no queue either.
	if p.metrics == nil {
		return false
	}
	p.mu.RLock()
	if !p.closed {
		select {
		case p.queue <- c:
			depth := len(p.queue)
			p.mu.RUnlock()
			p.metrics.SetQueueDepth(depth)
			return true
		default:
		}
	}
	p.mu.RUnlock()
	p.metrics.ObserveClickDropped()
	return false
}

func (p *Pipeline) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	if !p.closed && p.queue != nil {
		p.closed = true
		close(p.queue)
		if p.done == nil {
			p.queue = nil
		}
	}
	done := p.done
	p.mu.Unlock()

	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		// A repeated shutdown can arrive after all workers have already exited.
		select {
		case <-done:
			return nil
		default:
		}
		p.cancel()
		return ctx.Err()
	}
}

var _ Ingester = (*Pipeline)(nil)
