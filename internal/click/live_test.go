package click

import (
	"context"
	"testing"
)

func TestLivePublisherRoutesByOwner(t *testing.T) {
	publisher := NewLivePublisher()
	ctx, cancelContext := context.WithCancel(context.Background())
	defer cancelContext()
	ownerA, unsubscribeA := publisher.Subscribe(ctx, "owner-a")
	defer unsubscribeA()
	ownerB, unsubscribeB := publisher.Subscribe(ctx, "owner-b")
	defer unsubscribeB()

	want := Click{Code: "docs", OwnerID: "owner-a"}
	publisher.Publish(want)
	if got := <-ownerA; got != want {
		t.Fatalf("owner A event = %+v, want %+v", got, want)
	}
	select {
	case got := <-ownerB:
		t.Fatalf("owner B received another owner's event: %+v", got)
	default:
	}

	publisher.Publish(Click{Code: "unowned"})
	select {
	case got := <-ownerA:
		t.Fatalf("received event without an owner: %+v", got)
	default:
	}
}

func TestLivePublisherCancelAndSlowSubscriber(t *testing.T) {
	publisher := NewLivePublisher()
	events, unsubscribe := publisher.Subscribe(context.Background(), "owner")
	for i := 0; i < liveBufferSize+5; i++ {
		publisher.Publish(Click{Code: "code", OwnerID: "owner"})
	}
	for i := 0; i < liveBufferSize; i++ {
		<-events
	}
	unsubscribe()
	if _, open := <-events; open {
		t.Fatal("subscription channel remains open after cancellation")
	}
}
