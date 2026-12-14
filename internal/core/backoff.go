package core

import (
	"math/rand/v2"
	"time"
)

const (
	// dialBackoffBase is the first delay after a failed outgoing dial.
	dialBackoffBase = 500 * time.Millisecond
	// dialBackoffMax caps the delay, so a device that stays unreachable is
	// still retried regularly.
	dialBackoffMax = 30 * time.Second
)

// backoff spaces retries of one outgoing dial. A zero value is ready at once.
type backoff struct {
	delay time.Duration
	next  time.Time
}

// ready reports whether a dial may be attempted at now.
func (b *backoff) ready(now time.Time) bool {
	return b == nil || !now.Before(b.next)
}

// fail grows the delay and schedules the next attempt. r is a random number in
// [0,1) used for the jitter; it is a parameter so tests stay deterministic.
func (b *backoff) fail(now time.Time, r float64) {
	if b.delay == 0 {
		b.delay = dialBackoffBase
	} else {
		b.delay = min(b.delay*2, dialBackoffMax)
	}
	b.next = now.Add(jitter(b.delay, r))
}

// ok forgets the failures after a successful dial.
func (b *backoff) ok() {
	b.delay = 0
	b.next = time.Time{}
}

// jitter spreads a delay over [d/2, d): many devices that failed together must
// not retry together.
func jitter(d time.Duration, r float64) time.Duration {
	half := d / 2
	return half + time.Duration(float64(half)*r)
}

// backoffFor returns the retry state of one key, creating it if needed. The
// caller holds c.mu.
func (c *Core) backoffFor(m map[string]*backoff, id string) *backoff {
	b := m[id]
	if b == nil {
		b = &backoff{}
		m[id] = b
	}
	return b
}

// noteDial records the outcome of a dial. The caller holds c.mu.
func (c *Core) noteDial(m map[string]*backoff, id string, err error) {
	b := c.backoffFor(m, id)
	if err != nil {
		b.fail(time.Now(), rand.Float64())
		return
	}
	b.ok()
}
