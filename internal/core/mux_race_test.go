package core

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/stream"
)

// Opening streams while the mux closes must end every open, leave no stream
// behind and never panic. Run with -race.
func TestStreamOpenWhileClosing(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	connectCores(t, a, b)
	m := muxOf(t, a, b.Self().DeviceID)

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			s, err := m.Open(ctx, stream.OpenOptions{Service: taskService})
			if err == nil {
				s.Close()
			}
		}()
	}
	m.Close()
	wg.Wait()

	deadline := time.Now().Add(5 * time.Second)
	for m.ActiveStreams() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("streams left after close: %d", m.ActiveStreams())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// After the link is gone the device must not keep the dead mux: opening a
// stream fails at once instead of waiting on it.
func TestOpenStreamAfterDisconnect(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	connectCores(t, a, b)
	peer := b.Self().DeviceID
	muxOf(t, a, peer)

	if l := currentLink(a, peer); l != nil {
		_ = l.Close()
	}
	deadline := time.Now().Add(10 * time.Second)
	for currentMux(a, peer) != nil {
		if time.Now().After(deadline) {
			t.Fatal("the mux of the closed link was kept")
		}
		time.Sleep(5 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := a.OpenStream(ctx, peer, taskService); err == nil {
		t.Fatal("opening a stream on a disconnected device succeeded")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("opening waited %s on a dead mux", elapsed)
	}
}

// Installing and reading the stream services from many goroutines is safe;
// -race checks it.
func TestStreamServicesConcurrentAccess(t *testing.T) {
	c := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	svc := &StreamServices{Compute: func(protocol.Identity) stream.ServiceHandler { return nil }}
	t.Cleanup(func() { c.SetStreamServices(nil) })

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if i%2 == 0 {
					c.SetStreamServices(svc)
				} else {
					_ = c.hasStreamService(computeService)
				}
			}
		}(i)
	}
	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()
}
