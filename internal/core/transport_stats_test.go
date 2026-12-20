package core

import (
	"sync"
	"testing"
	"time"
)

func TestTransportStatsUnknownPeer(t *testing.T) {
	ts := NewTransportStats()
	if got := ts.SuggestedChunk("nobody", MinTransferChunk, MaxTransferChunk); got != defaultTunedChunk {
		t.Fatalf("unknown peer chunk = %d, want %d", got, defaultTunedChunk)
	}
	if got := ts.SuggestedChunk("nobody", 1<<20, 4<<20); got != 1<<20 {
		t.Fatalf("unknown peer chunk with a high minimum = %d", got)
	}
	if _, ok := ts.Snapshot("nobody"); ok {
		t.Fatal("an unobserved peer has a snapshot")
	}
}

func TestTransportStatsGrowsAndShrinks(t *testing.T) {
	ts := NewTransportStats()
	// One megabyte in a tenth of a second is ~10 MiB/s: a chunk of one
	// megabyte keeps a request near the target duration.
	for i := 0; i < 8; i++ {
		ts.Observe("fast", 1<<20, 100*time.Millisecond)
	}
	fast := ts.SuggestedChunk("fast", MinTransferChunk, MaxTransferChunk)
	if fast <= defaultTunedChunk || fast > MaxTransferChunk {
		t.Fatalf("fast peer chunk = %d, want above %d and at most %d", fast, defaultTunedChunk, MaxTransferChunk)
	}
	if fast%4096 != 0 {
		t.Fatalf("chunk %d is not on a 4 KiB boundary", fast)
	}

	// A tiny payload over a whole second is a slow link: the chunk drops
	// to the floor instead of asking for half a megabyte every time.
	for i := 0; i < 8; i++ {
		ts.Observe("slow", 16<<10, time.Second)
	}
	if got := ts.SuggestedChunk("slow", MinTransferChunk, MaxTransferChunk); got != MinTransferChunk {
		t.Fatalf("slow peer chunk = %d, want %d", got, MinTransferChunk)
	}

	// Fewer than minSamples observations keep the default.
	ts.Observe("new", 1<<20, time.Millisecond)
	if got := ts.SuggestedChunk("new", MinTransferChunk, MaxTransferChunk); got != defaultTunedChunk {
		t.Fatalf("new peer chunk = %d, want %d", got, defaultTunedChunk)
	}
}

func TestTransportStatsSnapshot(t *testing.T) {
	ts := NewTransportStats()
	ts.Observe("peer-a", 1000, 10*time.Millisecond)
	ts.Observe("peer-a", 3000, 20*time.Millisecond)
	s, ok := ts.Snapshot("peer-a")
	if !ok {
		t.Fatal("no snapshot after observations")
	}
	if s.Peer != "peer-a" || s.Requests != 2 || s.Bytes != 4000 {
		t.Fatalf("snapshot = %+v", s)
	}
	if s.RTT <= 0 || s.Throughput <= 0 {
		t.Fatalf("snapshot has no estimate: %+v", s)
	}
	if s.SuggestedChunk <= 0 {
		t.Fatalf("snapshot has no chunk: %+v", s)
	}
}

func TestTransportStatsIgnoresEmptyPeer(t *testing.T) {
	ts := NewTransportStats()
	ts.Observe("", 1<<20, time.Second)
	if _, ok := ts.Snapshot(""); ok {
		t.Fatal("an empty peer was recorded")
	}
}

func TestTransportStatsPrune(t *testing.T) {
	ts := NewTransportStats()
	now := time.Unix(1000, 0)
	ts.now = func() time.Time { return now }
	ts.pruneAt = time.Minute
	ts.Observe("old", 10, time.Millisecond)
	ts.Observe("new", 10, time.Millisecond)

	now = now.Add(2 * time.Minute)
	ts.Observe("new", 10, time.Millisecond) // keeps "new" fresh
	ts.mu.Lock()
	ts.pruneLocked(now)
	ts.mu.Unlock()

	if _, ok := ts.Snapshot("old"); ok {
		t.Fatal("the quiet peer was not pruned")
	}
	if _, ok := ts.Snapshot("new"); !ok {
		t.Fatal("the active peer was pruned")
	}
}

// TestTransportStatsConcurrent runs under -race: the estimates are read while
// they are written, as the daemon does from its diagnostics view.
func TestTransportStatsConcurrent(t *testing.T) {
	ts := NewTransportStats()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				ts.Observe("peer", 4096*(i+1), time.Duration(j+1)*time.Microsecond)
				ts.SuggestedChunk("peer", MinTransferChunk, MaxTransferChunk)
				ts.Snapshot("peer")
			}
		}(i)
	}
	wg.Wait()
	if s, ok := ts.Snapshot("peer"); !ok || s.Requests != 8*200 {
		t.Fatalf("requests after concurrency = %+v, %v", s, ok)
	}
}

func TestTransportStatsReset(t *testing.T) {
	ts := NewTransportStats()
	ts.Observe("peer", 10, time.Millisecond)
	ts.Reset()
	if _, ok := ts.Snapshot("peer"); ok {
		t.Fatal("reset kept a peer")
	}
}
