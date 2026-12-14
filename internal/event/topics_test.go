package event

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// receive returns the next envelope from ch or fails the test after a timeout.
func receive(t *testing.T, ch <-chan Envelope) Envelope {
	t.Helper()
	select {
	case env, ok := <-ch:
		if !ok {
			t.Fatal("channel closed, want envelope")
		}
		return env
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for envelope")
	}
	return Envelope{}
}

// drain reads everything currently buffered in ch without blocking.
func drain(ch <-chan Envelope) []Envelope {
	var out []Envelope
	for {
		select {
		case env, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, env)
		default:
			return out
		}
	}
}

func TestTopicConstantsAreStable(t *testing.T) {
	want := map[Topic]string{
		TopicDeviceConnected:    "device.connected",
		TopicDeviceDisconnected: "device.disconnected",
		TopicDevicePaired:       "device.paired",
		TopicDeviceUnpaired:     "device.unpaired",
		TopicLinkClosed:         "link.closed",
		TopicTaskState:          "task.state",
		TopicStreamClosed:       "stream.closed",
		TopicSettingsChanged:    "settings.changed",
		TopicComputeAdvertised:  "compute.advertised",
		TopicApprovalRequested:  "approval.requested",
		TopicApprovalDecided:    "approval.decided",
	}
	for topic, name := range want {
		if string(topic) != name {
			t.Errorf("topic = %q, want %q", topic, name)
		}
	}
}

func TestSubscribeTopicsDeliversEnvelope(t *testing.T) {
	b := New()
	ch, cancel := b.SubscribeTopics(TopicDeviceConnected)
	defer cancel()

	before := time.Now()
	b.PublishTopic(TopicDeviceConnected, "payload")
	after := time.Now()

	env := receive(t, ch)
	if env.Topic != TopicDeviceConnected {
		t.Errorf("Topic = %q, want %q", env.Topic, TopicDeviceConnected)
	}
	if env.Payload != "payload" {
		t.Errorf("Payload = %v, want payload", env.Payload)
	}
	if env.At.Before(before) || env.At.After(after) {
		t.Errorf("At = %v, want within [%v, %v]", env.At, before, after)
	}
}

func TestSubscribeTopicsFiltersOtherTopics(t *testing.T) {
	b := New()
	ch, cancel := b.SubscribeTopics(TopicDeviceConnected)
	defer cancel()

	b.PublishTopic(TopicDeviceDisconnected, nil)

	if got := drain(ch); len(got) != 0 {
		t.Fatalf("got %d envelopes, want 0", len(got))
	}
}

func TestSubscribeTopicsMultipleTopics(t *testing.T) {
	b := New()
	ch, cancel := b.SubscribeTopics(TopicDevicePaired, TopicDeviceUnpaired)
	defer cancel()

	b.PublishTopic(TopicDevicePaired, 1)
	b.PublishTopic(TopicSettingsChanged, 2)
	b.PublishTopic(TopicDeviceUnpaired, 3)

	got := drain(ch)
	if len(got) != 2 {
		t.Fatalf("got %d envelopes, want 2: %v", len(got), got)
	}
	if got[0].Payload != 1 || got[1].Payload != 3 {
		t.Fatalf("payloads = %v, want [1 3]", []any{got[0].Payload, got[1].Payload})
	}
}

func TestSubscribeTopicsWithoutTopicsReceivesAll(t *testing.T) {
	b := New()
	ch, cancel := b.SubscribeTopics()
	defer cancel()

	b.PublishTopic(TopicTaskState, "a")
	b.PublishTopic(TopicLinkClosed, "b")

	got := drain(ch)
	if len(got) != 2 || got[0].Topic != TopicTaskState || got[1].Topic != TopicLinkClosed {
		t.Fatalf("got %v, want task.state then link.closed", got)
	}
}

func TestPublishTopicWithoutSubscribers(t *testing.T) {
	b := New()
	b.PublishTopic(TopicStreamClosed, "nobody")
	if got := b.Dropped(TopicStreamClosed); got != 0 {
		t.Fatalf("Dropped = %d, want 0", got)
	}
}

func TestPublishTopicNeverBlocksAndDropsOldest(t *testing.T) {
	b := New()
	ch, cancel := b.SubscribeTopics(TopicTaskState)
	defer cancel()

	const extra = 50
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < subBuffer+extra; i++ {
			b.PublishTopic(TopicTaskState, i)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("PublishTopic blocked on a subscriber that never reads")
	}

	if got := b.Dropped(TopicTaskState); got != extra {
		t.Fatalf("Dropped = %d, want %d", got, extra)
	}

	got := drain(ch)
	if len(got) != subBuffer {
		t.Fatalf("buffered %d envelopes, want %d", len(got), subBuffer)
	}
	if got[0].Payload != extra {
		t.Errorf("oldest kept payload = %v, want %d (oldest must be dropped)", got[0].Payload, extra)
	}
	if got[len(got)-1].Payload != subBuffer+extra-1 {
		t.Errorf("newest payload = %v, want %d", got[len(got)-1].Payload, subBuffer+extra-1)
	}
}

func TestPublishTopicNeverBlocksWithSlowConsumer(t *testing.T) {
	b := New()
	ch, cancel := b.SubscribeTopics(TopicApprovalRequested)
	defer cancel()

	// Consume a few envelopes slowly; the publisher must not wait for the reader.
	var received int
	var mu sync.Mutex
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ch:
				mu.Lock()
				received++
				mu.Unlock()
				time.Sleep(time.Millisecond)
			case <-stop:
				return
			}
		}
	}()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 4*subBuffer; i++ {
			b.PublishTopic(TopicApprovalRequested, i)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("PublishTopic blocked on slow consumer")
	}
	close(stop)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if received >= 4*subBuffer {
		t.Fatalf("received %d, expected drops with a slow consumer", received)
	}
	if b.Dropped(TopicApprovalRequested) == 0 {
		t.Fatal("Dropped = 0, want > 0 after overflow")
	}
}

func TestDroppedIsPerTopic(t *testing.T) {
	b := New()
	slow, cancelSlow := b.SubscribeTopics(TopicDeviceConnected)
	defer cancelSlow()
	fast, cancelFast := b.SubscribeTopics(TopicLinkClosed)
	defer cancelFast()

	for i := 0; i < subBuffer+7; i++ {
		b.PublishTopic(TopicDeviceConnected, i)
		b.PublishTopic(TopicLinkClosed, i)
		// Consume the fast subscriber so it never overflows.
		drain(fast)
	}

	if got := b.Dropped(TopicDeviceConnected); got != 7 {
		t.Fatalf("Dropped(device.connected) = %d, want 7", got)
	}
	if got := b.Dropped(TopicLinkClosed); got != 0 {
		t.Fatalf("Dropped(link.closed) = %d, want 0", got)
	}
	_ = drain(slow)
}

func TestDroppedUnknownTopicIsZero(t *testing.T) {
	b := New()
	if got := b.Dropped(""); got != 0 {
		t.Fatalf("Dropped(\"\") = %d, want 0", got)
	}
	if got := b.Dropped(TopicComputeAdvertised); got != 0 {
		t.Fatalf("Dropped(compute.advertised) = %d, want 0", got)
	}
}

func TestCancelClosesChannel(t *testing.T) {
	b := New()
	ch, cancel := b.SubscribeTopics(TopicSettingsChanged)

	b.PublishTopic(TopicSettingsChanged, 1)
	b.PublishTopic(TopicSettingsChanged, 2)
	cancel()

	// Buffered envelopes stay readable, then the channel is closed.
	if got := drain(ch); len(got) != 2 {
		t.Fatalf("drained %d envelopes, want 2", len(got))
	}
	if _, ok := <-ch; ok {
		t.Fatal("channel still open after cancel")
	}

	// Publishing after cancel must not panic or block.
	b.PublishTopic(TopicSettingsChanged, 3)
}

func TestCancelIsIdempotent(t *testing.T) {
	b := New()
	_, cancel := b.SubscribeTopics(TopicStreamClosed)
	cancel()
	cancel()
}

func TestCancelClosesOnlyItsOwnChannel(t *testing.T) {
	b := New()
	ch1, cancel1 := b.SubscribeTopics(TopicTaskState)
	ch2, cancel2 := b.SubscribeTopics(TopicTaskState)
	defer cancel2()

	cancel1()
	if _, ok := <-ch1; ok {
		t.Fatal("cancelled channel still open")
	}
	b.PublishTopic(TopicTaskState, "x")
	if env := receive(t, ch2); env.Payload != "x" {
		t.Fatalf("Payload = %v, want x", env.Payload)
	}
}

func TestConcurrentPublishSubscribeCancel(t *testing.T) {
	b := New()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				ch, cancel := b.SubscribeTopics(TopicTaskState)
				b.PublishTopic(TopicTaskState, fmt.Sprintf("%d-%d", i, j))
				// Drain a little so both the empty and the full paths run.
				select {
				case <-ch:
				default:
				}
				cancel()
			}
		}(i)
	}
	wg.Wait()

	if got := b.Dropped(TopicTaskState); got > 0 {
		t.Logf("Dropped = %d (allowed, subscribers did not always read)", got)
	}
}
