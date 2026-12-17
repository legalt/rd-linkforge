package click

import (
	"context"
	"sync"
)

const liveBufferSize = 32

type subscription struct {
	owner  string
	events chan Click
}

// LivePublisher fans clicks out to the owning user's active subscribers.
// Slow subscribers drop events rather than blocking redirects.
type LivePublisher struct {
	mu            sync.Mutex
	nextID        uint64
	subscriptions map[uint64]subscription
}

var _ Publisher = (*LivePublisher)(nil)

func NewLivePublisher() *LivePublisher {
	return &LivePublisher{subscriptions: make(map[uint64]subscription)}
}

func (p *LivePublisher) Publish(c Click) {
	if c.OwnerID == "" {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	for _, sub := range p.subscriptions {
		if sub.owner != c.OwnerID {
			continue
		}
		select {
		case sub.events <- c:
		default:
		}
	}
}

func (p *LivePublisher) Subscribe(ctx context.Context, ownerID string) (<-chan Click, func()) {
	watchCtx, stopWatch := context.WithCancel(ctx)
	p.mu.Lock()
	id := p.nextID
	p.nextID++
	events := make(chan Click, liveBufferSize)
	p.subscriptions[id] = subscription{owner: ownerID, events: events}
	p.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			stopWatch()
			p.mu.Lock()
			delete(p.subscriptions, id)
			close(events)
			p.mu.Unlock()
		})
	}
	go func() {
		<-watchCtx.Done()
		cancel()
	}()
	return events, cancel
}
