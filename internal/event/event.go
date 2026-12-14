// Package event provides a small, typed publish/subscribe bus.
//
// A publisher never blocks on a subscriber and a panicking subscriber cannot
// take down the publisher. Subscriptions are either keyed by event name or
// filtered by the event's concrete type.
package event

import "sync"

// Event is anything that can name itself. The name is the routing key for
// name-based subscriptions.
type Event interface {
	Name() string
}

type subscription struct {
	fn func(Event)
}

// Bus is a concurrent event bus. It is safe for concurrent use.
type Bus struct {
	mu sync.RWMutex

	next uint64
	// named holds subscriptions keyed by event name.
	named map[string]map[uint64]*subscription
	// typed holds subscriptions that filter events by their concrete type.
	typed map[uint64]*subscription
	// subs holds channel subscriptions created by SubscribeTopics.
	subs map[uint64]*topicSub

	// dmu guards dropped, the per-topic drop counters.
	dmu     sync.Mutex
	dropped map[Topic]*dropCounter
}

// New returns an empty bus.
func New() *Bus {
	return &Bus{
		named:   make(map[string]map[uint64]*subscription),
		typed:   make(map[uint64]*subscription),
		subs:    make(map[uint64]*topicSub),
		dropped: make(map[Topic]*dropCounter),
	}
}

// Subscribe registers fn for events named name and returns a cancel function.
// Cancel is idempotent. A nil fn is ignored.
func (b *Bus) Subscribe(name string, fn func(Event)) (cancel func()) {
	if fn == nil {
		return func() {}
	}

	b.mu.Lock()
	id := b.next
	b.next++
	if b.named[name] == nil {
		b.named[name] = make(map[uint64]*subscription)
	}
	b.named[name][id] = &subscription{fn: fn}
	b.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.named[name], id)
			if len(b.named[name]) == 0 {
				delete(b.named, name)
			}
			b.mu.Unlock()
		})
	}
}

// Publish delivers e to every matching subscriber. Delivery is best effort:
// a panicking subscriber is recovered and the remaining subscribers still run.
func (b *Bus) Publish(e Event) {
	if e == nil {
		return
	}

	b.mu.RLock()
	named := make([]func(Event), 0, len(b.named[e.Name()]))
	for _, s := range b.named[e.Name()] {
		named = append(named, s.fn)
	}
	typed := make([]func(Event), 0, len(b.typed))
	for _, s := range b.typed {
		typed = append(typed, s.fn)
	}
	b.mu.RUnlock()

	for _, fn := range named {
		invoke(fn, e)
	}
	for _, fn := range typed {
		invoke(fn, e)
	}
}

// Subscribe registers a typed subscriber. fn is called only for events whose
// concrete type is T.
func Subscribe[T Event](b *Bus, fn func(T)) (cancel func()) {
	if fn == nil {
		return func() {}
	}

	b.mu.Lock()
	id := b.next
	b.next++
	b.typed[id] = &subscription{fn: func(e Event) {
		if v, ok := e.(T); ok {
			fn(v)
		}
	}}
	b.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.typed, id)
			b.mu.Unlock()
		})
	}
}

// Publish is the typed form of (*Bus).Publish.
func Publish[T Event](b *Bus, e T) {
	b.Publish(e)
}

func invoke(fn func(Event), e Event) {
	defer func() { _ = recover() }()
	fn(e)
}
