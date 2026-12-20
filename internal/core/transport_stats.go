package core

import (
	"math"
	"sync"
	"time"
)

// Transport telemetry: what the file stream actually costs between two peers.
//
// The numbers are measured locally around each fs.v1 request and answer, so
// nothing is added to the wire and protocol.Version stays as it is. A peer is
// identified by its device id. The estimate feeds the chunk size the server
// uses when a client asks for the default one, and is available to the daemon
// for a diagnostics view.
const (
	// MinTransferChunk is the smallest chunk the tuner will pick.
	MinTransferChunk = 16 << 10
	// MaxTransferChunk is the largest chunk the tuner will pick. It stays
	// under the stream header limit after base64 expansion.
	MaxTransferChunk = 2 << 20
	// targetRequestDuration is how long one chunk request should take: a
	// chunk that arrives much faster underuses the link, one that takes
	// much longer adds latency to every cancel and every listing behind it.
	targetRequestDuration = 100 * time.Millisecond
	// ewmaAlpha weighs a new sample against the running estimate.
	ewmaAlpha = 0.2
	// minSamples is how many requests a peer needs before its estimate is
	// trusted over the default chunk.
	minSamples = 4
	// defaultTunedChunk is what an unmeasured peer gets: the chunk size the
	// file protocol has always used.
	defaultTunedChunk = 512 << 10
	// pruneAfter drops a peer that has been quiet for this long.
	pruneAfter = time.Hour
	// pruneEvery bounds how often the map is swept.
	pruneEvery = 256
)

// peerStats is the running estimate for one peer.
type peerStats struct {
	requests int64
	bytes    int64
	rtt      float64 // EWMA of the request duration, in nanoseconds
	rate     float64 // EWMA of the throughput, in bytes per second
	last     time.Time
}

// TransportStats keeps throughput and round-trip estimates per peer. It is
// safe for concurrent use.
type TransportStats struct {
	mu      sync.Mutex
	peers   map[string]*peerStats
	seen    int
	now     func() time.Time
	alpha   float64
	pruneAt time.Duration
}

// NewTransportStats returns an empty set of estimates.
func NewTransportStats() *TransportStats {
	return &TransportStats{
		peers:   make(map[string]*peerStats),
		now:     time.Now,
		alpha:   ewmaAlpha,
		pruneAt: pruneAfter,
	}
}

// TransportSample is a snapshot of one peer's estimates.
type TransportSample struct {
	Peer           string
	Requests       int64
	Bytes          int64
	RTT            time.Duration
	Throughput     float64 // bytes per second
	SuggestedChunk int
	Last           time.Time
}

// peerTransportStats is the set fed by the fs.v1 loop of this process.
var peerTransportStats = NewTransportStats()

// TransportSnapshot reports what the file stream has measured for a peer.
func TransportSnapshot(peer string) (TransportSample, bool) {
	return peerTransportStats.Snapshot(peer)
}

// Observe records one completed request of bytes payload that took rtt.
// Empty peers (operations on this device) are ignored.
func (t *TransportStats) Observe(peer string, bytes int, rtt time.Duration) {
	if peer == "" {
		return
	}
	if rtt < 0 {
		rtt = 0
	}
	sample := float64(rtt)
	rate := 0.0
	if rtt > 0 {
		rate = float64(bytes) / rtt.Seconds()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.peers[peer]
	if st == nil {
		st = &peerStats{}
		t.peers[peer] = st
	}
	if st.requests == 0 {
		st.rtt, st.rate = sample, rate
	} else {
		st.rtt += t.alpha * (sample - st.rtt)
		if rate > 0 {
			st.rate += t.alpha * (rate - st.rate)
		}
	}
	st.requests++
	st.bytes += int64(bytes)
	st.last = t.now()
	t.seen++
	if t.seen%pruneEvery == 0 {
		t.pruneLocked(st.last)
	}
}

// pruneLocked drops peers that have been quiet for too long, so a long-lived
// daemon does not keep every device it ever met.
func (t *TransportStats) pruneLocked(now time.Time) {
	for peer, st := range t.peers {
		if now.Sub(st.last) > t.pruneAt {
			delete(t.peers, peer)
		}
	}
}

// Snapshot returns the estimates for a peer.
func (t *TransportStats) Snapshot(peer string) (TransportSample, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.peers[peer]
	if st == nil {
		return TransportSample{}, false
	}
	return TransportSample{
		Peer:           peer,
		Requests:       st.requests,
		Bytes:          st.bytes,
		RTT:            time.Duration(st.rtt),
		Throughput:     st.rate,
		SuggestedChunk: t.suggestLocked(st, MinTransferChunk, MaxTransferChunk),
		Last:           st.last,
	}, true
}

// SuggestedChunk returns the chunk size to ask a peer for, between minChunk
// and maxChunk. Until the estimate has enough samples it is the default
// chunk, clamped to the bounds.
func (t *TransportStats) SuggestedChunk(peer string, minChunk, maxChunk int) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.peers[peer]
	if st == nil {
		return clampChunk(defaultTunedChunk, minChunk, maxChunk)
	}
	return t.suggestLocked(st, minChunk, maxChunk)
}

// suggestLocked picks the chunk whose transfer is expected to last about
// targetRequestDuration: chunk = throughput * target. It is rounded down to a
// 4 KiB boundary so requests line up with pages and frames.
func (t *TransportStats) suggestLocked(st *peerStats, minChunk, maxChunk int) int {
	if maxChunk < minChunk {
		maxChunk = minChunk
	}
	if st.requests < minSamples || st.rate <= 0 {
		return clampChunk(defaultTunedChunk, minChunk, maxChunk)
	}
	want := st.rate * targetRequestDuration.Seconds()
	want = math.Floor(want/4096) * 4096
	if want >= float64(maxChunk) {
		return maxChunk
	}
	if want <= float64(minChunk) {
		return minChunk
	}
	return clampChunk(int(want), minChunk, maxChunk)
}

// clampChunk keeps a chunk size within the bounds the caller allows.
func clampChunk(chunk, minChunk, maxChunk int) int {
	if maxChunk < minChunk {
		maxChunk = minChunk
	}
	if chunk < minChunk {
		return minChunk
	}
	if chunk > maxChunk {
		return maxChunk
	}
	return chunk
}

// Reset drops every estimate; tests use it to isolate the global set.
func (t *TransportStats) Reset() {
	t.mu.Lock()
	t.peers = make(map[string]*peerStats)
	t.seen = 0
	t.mu.Unlock()
}
