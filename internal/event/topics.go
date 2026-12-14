package event

import (
	"sync"
	"sync/atomic"
	"time"
)

// Topic names an event channel. Topics are stable strings so that modules, the
// UI, audit and metrics can subscribe without importing each other.
//
// Note on naming: the design spec calls the channel API Subscribe/Publish, but
// Go has no overloading and the callback API already owns those method names.
// The channel API is therefore exposed as SubscribeTopics/PublishTopic; the
// callback API is unchanged.
type Topic string

// Stable topics. Events describe a fact, never a command: commands travel over
// the Host/IPC, events are consumed by the UI, audit and metrics.
const (
	TopicDeviceConnected    Topic = "device.connected"
	TopicDeviceDisconnected Topic = "device.disconnected"
	TopicDevicePaired       Topic = "device.paired"
	TopicDeviceUnpaired     Topic = "device.unpaired"
	TopicLinkClosed         Topic = "link.closed"
	TopicTaskState          Topic = "task.state"
	TopicStreamClosed       Topic = "stream.closed"
	TopicSettingsChanged    Topic = "settings.changed"
	TopicComputeAdvertised  Topic = "compute.advertised"
	TopicApprovalRequested  Topic = "approval.requested"
	TopicApprovalDecided    Topic = "approval.decided"
)

// Envelope is one published event: its topic, the publish time and the payload.
type Envelope struct {
	Topic   Topic
	At      time.Time
	Payload any
}

// subBuffer is the buffer size of every channel subscription.
const subBuffer = 256

// dropCounter counts envelopes dropped for one topic.
type dropCounter struct{ n atomic.Uint64 }

// topicSub is a channel subscription.
type topicSub struct {
	ch chan Envelope

	// topics is the filter. It is immutable after creation; nil means every
	// topic.
	topics map[Topic]struct{}

	// mu serialises delivery and closing so that a publisher never sends on a
	// closed channel.
	mu     sync.Mutex
	closed bool
}

func (s *topicSub) wants(t Topic) bool {
	if s.topics == nil {
		return true
	}
	_, ok := s.topics[t]
	return ok
}

// deliver enqueues env without ever blocking the publisher. When the buffer is
// full the oldest envelope is dropped and counted.
func (s *topicSub) deliver(env Envelope, dropped *dropCounter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}

	select {
	case s.ch <- env:
		return
	default:
	}

	// Buffer is full: drop the oldest envelope to keep the newest one. The
	// receive frees a slot, so the following send cannot block: this goroutine
	// is the only sender (guarded by mu) and a consumer can only drain more.
	select {
	case <-s.ch:
		dropped.n.Add(1)
	default:
	}
	s.ch <- env
}

// close closes the channel once; later calls are no-ops.
func (s *topicSub) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.ch)
}

// SubscribeTopics returns a buffered channel of envelopes for the given topics
// and a cancel function. With no topics it receives every topic.
//
// Each subscription buffers subBuffer envelopes. A subscriber that falls
// behind loses the oldest envelopes; the count is reported by Dropped. Cancel
// is idempotent and closes the channel; envelopes already buffered stay
// readable afterwards.
func (b *Bus) SubscribeTopics(topics ...Topic) (<-chan Envelope, func()) {
	s := &topicSub{ch: make(chan Envelope, subBuffer)}
	if len(topics) > 0 {
		s.topics = make(map[Topic]struct{}, len(topics))
		for _, t := range topics {
			s.topics[t] = struct{}{}
		}
	}

	b.mu.Lock()
	id := b.next
	b.next++
	b.subs[id] = s
	b.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, id)
			b.mu.Unlock()
			s.close()
		})
	}
	return s.ch, cancel
}

// PublishTopic publishes payload on topic. It never blocks: every subscriber
// has its own buffer, and overflow drops that subscriber's oldest envelope.
func (b *Bus) PublishTopic(t Topic, payload any) {
	env := Envelope{Topic: t, At: time.Now(), Payload: payload}

	b.mu.RLock()
	subs := make([]*topicSub, 0, len(b.subs))
	for _, s := range b.subs {
		if s.wants(t) {
			subs = append(subs, s)
		}
	}
	b.mu.RUnlock()

	if len(subs) == 0 {
		return
	}

	dropped := b.counter(t)
	for _, s := range subs {
		s.deliver(env, dropped)
	}
}

// counter returns the drop counter for t, creating it if needed.
func (b *Bus) counter(t Topic) *dropCounter {
	b.dmu.Lock()
	defer b.dmu.Unlock()
	c := b.dropped[t]
	if c == nil {
		c = &dropCounter{}
		b.dropped[t] = c
	}
	return c
}

// Dropped reports how many envelopes published on t were dropped because a
// subscriber's buffer was full. It returns 0 for a topic that was never
// published or never suffered drops.
func (b *Bus) Dropped(t Topic) uint64 {
	b.dmu.Lock()
	defer b.dmu.Unlock()
	if c := b.dropped[t]; c != nil {
		return c.n.Load()
	}
	return 0
}
