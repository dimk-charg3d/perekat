package event

import (
	"sync"
	"sync/atomic"
	"testing"
)

type ping struct{}

func (ping) Name() string { return "ping" }

type pong struct{}

func (pong) Name() string { return "pong" }

func TestPublishDeliversByName(t *testing.T) {
	b := New()
	var got []string
	b.Subscribe("ping", func(e Event) { got = append(got, e.Name()) })

	b.Publish(ping{})
	b.Publish(pong{})

	if len(got) != 1 || got[0] != "ping" {
		t.Fatalf("got %v, want [ping]", got)
	}
}

func TestTypedSubscription(t *testing.T) {
	b := New()
	var got []string
	Subscribe(b, func(e pong) { got = append(got, e.Name()) })

	b.Publish(ping{})
	b.Publish(pong{})

	if len(got) != 1 || got[0] != "pong" {
		t.Fatalf("got %v, want [pong]", got)
	}
}

func TestUnsubscribe(t *testing.T) {
	b := New()
	calls := 0
	cancel := b.Subscribe("ping", func(Event) { calls++ })

	b.Publish(ping{})
	cancel()
	cancel()
	b.Publish(ping{})

	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestTypedUnsubscribe(t *testing.T) {
	b := New()
	calls := 0
	cancel := Subscribe(b, func(pong) { calls++ })

	b.Publish(pong{})
	cancel()
	b.Publish(pong{})

	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestPublishWithoutSubscribers(t *testing.T) {
	b := New()
	b.Publish(ping{})
}

func TestPanickingSubscriberDoesNotBreakPublish(t *testing.T) {
	b := New()
	calls := 0
	b.Subscribe("ping", func(Event) { panic("boom") })
	b.Subscribe("ping", func(Event) { calls++ })

	b.Publish(ping{})

	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestPanickingTypedSubscriberDoesNotBreakPublish(t *testing.T) {
	b := New()
	calls := 0
	Subscribe(b, func(ping) { panic("boom") })
	Subscribe(b, func(ping) { calls++ })

	b.Publish(ping{})

	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestConcurrentPublishAndSubscribe(t *testing.T) {
	b := New()
	var calls atomic.Int64

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				cancel := b.Subscribe("ping", func(Event) { calls.Add(1) })
				b.Publish(ping{})
				cancel()
			}
		}()
	}
	wg.Wait()
}
