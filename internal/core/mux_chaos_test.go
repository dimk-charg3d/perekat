package core

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/event"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/stream"
)

// currentLink returns the link a core has for a device, or nil.
func currentLink(c *Core, id string) *link.Link {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := c.devices[id]; d != nil {
		return d.link
	}
	return nil
}

// currentMux returns the stream mux a core has for a device, or nil.
func currentMux(c *Core, id string) *stream.Mux {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d := c.devices[id]; d != nil {
		return d.mux
	}
	return nil
}

// waitClosed waits until a channel is closed.
func waitClosed(t *testing.T, name string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not finish in time", name)
	}
}

// waitStreamEnd expects a stream to fail instead of staying stuck.
func waitStreamEnd(t *testing.T, name string, s stream.Stream) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := s.Read(make([]byte, 64))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("%s: read succeeded after the link was cut", name)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: stream stayed stuck after the link was cut", name)
	}
}

// waitGoroutines waits for the goroutine count to settle back to want.
func waitGoroutines(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got := runtime.NumGoroutine()
		if got <= want+2 {
			return
		}
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<20)
			n := runtime.Stack(buf, true)
			t.Fatalf("goroutines = %d, want at most %d\n%s", got, want+2, buf[:n])
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// jsonLine writes one JSON line to a stream.
func jsonLine(s stream.Stream, line string) error {
	if !strings.HasSuffix(line, "\n") {
		line += "\n"
	}
	_, err := io.WriteString(s, line)
	return err
}

// writeLineWithin writes one JSON line and fails when the stream does not take
// it in time. A stream stuck waiting for a window grant blocks forever, which
// would hang the whole test binary instead of failing this test.
func writeLineWithin(t *testing.T, name string, s stream.Stream, line string, d time.Duration) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- jsonLine(s, line) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s: write: %v", name, err)
		}
	case <-time.After(d):
		t.Fatalf("%s: write stayed stuck", name)
	}
}

// TestChaosStreamsSurviveDisconnectAndHandover cuts the link, or hands the
// device over to a new link, while screen.v1, compute.v1 and task.run streams
// are active. Every stream must end, every handler must return, and no
// goroutine may be left behind.
func TestChaosStreamsSurviveDisconnectAndHandover(t *testing.T) {
	for _, handover := range []bool{false, true} {
		name := "disconnect"
		if handover {
			name = "handover"
		}
		t.Run(name, func(t *testing.T) {
			a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
			b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
			pairCores(t, a, b)
			peerID := b.Self().DeviceID

			screenStarted := make(chan struct{})
			screenDone := make(chan struct{})
			computeStarted := make(chan struct{})
			computeDone := make(chan struct{})

			b.SetStreamServices(&StreamServices{
				Screen: func(protocol.Identity) stream.ServiceHandler {
					return ScreenHandler(nil, func(ctx context.Context) ([]byte, error) {
						close(screenStarted)
						defer close(screenDone)
						<-ctx.Done()
						return nil, ctx.Err()
					})
				},
				Compute: func(protocol.Identity) stream.ServiceHandler {
					return func(ctx context.Context, s stream.Stream) error {
						_, _ = bufio.NewReader(s).ReadString('\n')
						close(computeStarted)
						defer close(computeDone)
						<-ctx.Done()
						return ctx.Err()
					}
				},
			})
			defer b.SetStreamServices(nil)

			connectCores(t, a, b)
			mux := muxOf(t, a, peerID)
			base := runtime.NumGoroutine()

			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			screenS, err := mux.Open(ctx, stream.OpenOptions{Service: screenService})
			if err != nil {
				t.Fatal(err)
			}
			defer screenS.Close()
			if _, err := fmt.Fprintln(screenS, `{"timeoutMs":60000}`); err != nil {
				t.Fatal(err)
			}
			computeS, err := mux.Open(ctx, stream.OpenOptions{Service: computeService})
			if err != nil {
				t.Fatal(err)
			}
			defer computeS.Close()
			if _, err := fmt.Fprintln(computeS, `{"version":1,"op":"recipes"}`); err != nil {
				t.Fatal(err)
			}
			taskS, err := mux.Open(ctx, stream.OpenOptions{Service: taskService})
			if err != nil {
				t.Fatal(err)
			}
			defer taskS.Close()

			waitClosed(t, "screen handler", screenStarted)
			waitClosed(t, "compute handler", computeStarted)

			// Keep the mux the server has before the cut: after a handover the
			// device already has a new one, and it is the old mux that must
			// drop the streams of the closed link.
			serverMux := currentMux(b, a.Self().DeviceID)

			if handover {
				// A second link to the same device replaces the first one and
				// the old link is closed, as a LAN-to-relay handover does.
				connectCores(t, a, b)
			} else if l := currentLink(a, peerID); l != nil {
				_ = l.Close()
			}

			waitStreamEnd(t, "screen.v1", screenS)
			waitStreamEnd(t, "compute.v1", computeS)
			waitStreamEnd(t, "task.run", taskS)

			waitClosed(t, "screen handler", screenDone)
			waitClosed(t, "compute handler", computeDone)

			// The server side drops every stream it held for the old link.
			deadline := time.Now().Add(10 * time.Second)
			for {
				if serverMux == nil || serverMux.ActiveStreams() == 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the server kept streams of the closed link")
				}
				time.Sleep(10 * time.Millisecond)
			}

			if handover {
				// The new link carries new work: the device is not stuck.
				newMux := muxOf(t, a, peerID)
				if newMux == serverMux {
					t.Fatal("the handover kept the mux of the replaced link")
				}
				updates, unsubscribe := b.Events().SubscribeTopics(event.TopicTaskState)
				defer unsubscribe()
				s, err := newMux.Open(ctx, stream.OpenOptions{Service: taskService})
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				writeLineWithin(t, "task.run after handover", s, `{"id":"chaos","service":"perekat.health"}`, 10*time.Second)
				select {
				case <-updates:
				case <-time.After(10 * time.Second):
					t.Fatal("the new link did not run a task")
				}
			}

			waitGoroutines(t, base)
		})
	}
}

// TestHandoverInstallsFreshMux replaces the link of a paired device several
// times. Every handover must install a new mux on both sides: when the mux of
// the replaced link is still registered, startMux refuses to run and the new
// link is left without one, so a stream opened on it waits forever for a
// window grant.
func TestHandoverInstallsFreshMux(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	connectCores(t, a, b)

	for i := 0; i < 60; i++ {
		oldA := muxOf(t, a, b.Self().DeviceID)
		oldB := muxOf(t, b, a.Self().DeviceID)
		connectCores(t, a, b)
		newA := muxOf(t, a, b.Self().DeviceID)
		newB := muxOf(t, b, a.Self().DeviceID)
		if newA == oldA {
			t.Fatalf("handover %d: the dialer kept the mux of the replaced link", i)
		}
		if newB == oldB {
			t.Fatalf("handover %d: the accepter kept the mux of the replaced link", i)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		s, err := newA.Open(ctx, stream.OpenOptions{Service: taskService})
		cancel()
		if err != nil {
			t.Fatalf("handover %d: open: %v", i, err)
		}
		// A write only succeeds once the peer's mux received the open and
		// granted a window, so it proves the new link is served.
		writeLineWithin(t, fmt.Sprintf("handover %d: task.run", i), s, `{"id":"h","service":"perekat.health"}`, 10*time.Second)
		s.Close()
	}
}
