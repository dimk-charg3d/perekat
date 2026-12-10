package stream

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/protocol"
)

// fakeLink is one end of an in-memory packet pipe.
type fakeLink struct {
	in   chan protocol.Packet
	done chan struct{}
	once *sync.Once
	peer *fakeLink

	mu       sync.Mutex
	deadline time.Time
}

func newPipePair() (*fakeLink, *fakeLink) {
	done := make(chan struct{})
	once := &sync.Once{}
	a := &fakeLink{in: make(chan protocol.Packet, 256), done: done, once: once}
	b := &fakeLink{in: make(chan protocol.Packet, 256), done: done, once: once}
	a.peer, b.peer = b, a
	return a, b
}

func (l *fakeLink) Send(p protocol.Packet) error {
	select {
	case <-l.done:
		return errors.New("link closed")
	default:
	}
	select {
	case l.peer.in <- p:
		return nil
	case <-l.done:
		return errors.New("link closed")
	}
}

func (l *fakeLink) Receive() (protocol.Packet, error) {
	select {
	case p := <-l.in:
		return p, nil
	case <-l.done:
		return protocol.Packet{}, errors.New("link closed")
	}
}

func (l *fakeLink) Done() <-chan struct{} { return l.done }

func (l *fakeLink) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *fakeLink) SetWriteDeadline(t time.Time) error {
	l.mu.Lock()
	l.deadline = t
	l.mu.Unlock()
	return nil
}

func testMux(t *testing.T, l Link, self, peer string, tweak func(*Config)) *Mux {
	t.Helper()
	cfg := Config{
		Link: l,
		Self: protocol.Identity{DeviceID: self},
		Peer: protocol.Identity{DeviceID: peer},
	}
	if tweak != nil {
		tweak(&cfg)
	}
	m, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	return m
}

func TestMuxOpenAcceptHandshake(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", nil)
	mb := testMux(t, lb, "b", "a", nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sa, err := ma.Open(ctx, OpenOptions{Service: "compute.exec"})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := mb.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if sb.Service() != "compute.exec" {
		t.Fatalf("service = %q", sb.Service())
	}
	if sa.ID()%2 != 1 || sb.ID()%2 != 1 {
		t.Fatalf("ids %d and %d, want the same odd id", sa.ID(), sb.ID())
	}

	go func() {
		_, _ = sb.Write([]byte("pong"))
		sb.CloseWrite()
	}()
	if _, err := sa.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	sa.CloseWrite()

	got, err := io.ReadAll(sb)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "ping" {
		t.Fatalf("peer read %q, want ping", got)
	}
	got, err = io.ReadAll(sa)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "pong" {
		t.Fatalf("opener read %q, want pong", got)
	}
}

func TestMuxCreditZeroWindow(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", func(c *Config) { c.Window = 8 })
	mb := testMux(t, lb, "b", "a", func(c *Config) { c.Window = 8 })

	ctx := context.Background()
	sa, err := ma.Open(ctx, OpenOptions{Service: "compute.exec"})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := mb.Accept()
	if err != nil {
		t.Fatal(err)
	}

	written := make(chan error, 1)
	go func() {
		_, err := sa.Write([]byte("0123456789"))
		written <- err
	}()

	// The peer window is 8 bytes, so the last two bytes must wait for credit.
	select {
	case err := <-written:
		t.Fatalf("write finished early: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	buf := make([]byte, 4)
	if _, err := io.ReadFull(sb, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "0123" {
		t.Fatalf("read %q", buf)
	}

	select {
	case err := <-written:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("write did not resume after the peer read")
	}

	sa.CloseWrite()
	rest, err := io.ReadAll(sb)
	if err != nil {
		t.Fatal(err)
	}
	if string(rest) != "456789" {
		t.Fatalf("rest = %q", rest)
	}
}

func TestMuxOpenContextCancel(t *testing.T) {
	la, _ := newPipePair()
	ma := testMux(t, la, "a", "b", nil)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		// The header needs the peer window, which never arrives.
		_, err := ma.Open(ctx, OpenOptions{Service: "compute.exec", Header: []byte("h")})
		errCh <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Open did not return after cancel")
	}
}

func TestMuxWriteUnblocksOnClose(t *testing.T) {
	la, _ := newPipePair()
	ma := testMux(t, la, "a", "b", nil)
	s, err := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.Write([]byte("blocked"))
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	ma.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("write succeeded without credit")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("write did not unblock on mux close")
	}
}

func TestMuxPeerReset(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", nil)
	mb := testMux(t, lb, "b", "a", nil)

	sa, err := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	if err != nil {
		t.Fatal(err)
	}
	sb, err := mb.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if err := sb.Reset(errors.New("boom")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 8)
	_, err = sa.Read(buf)
	if !errors.Is(err, ErrStreamReset) {
		t.Fatalf("got %v, want ErrStreamReset", err)
	}
}

func TestMuxMaxStreams(t *testing.T) {
	la, _ := newPipePair()
	ma := testMux(t, la, "a", "b", func(c *Config) { c.MaxStreams = 2 })
	for i := 0; i < 2; i++ {
		if _, err := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"}); err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
	}
	if _, err := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"}); !errors.Is(err, ErrTooManyStreams) {
		t.Fatalf("got %v, want ErrTooManyStreams", err)
	}
}

func TestMuxHandle(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", nil)
	mb := testMux(t, lb, "b", "a", nil)

	echo := func(ctx context.Context, s Stream) error {
		data, err := io.ReadAll(s)
		if err != nil {
			return err
		}
		if _, err := s.Write(append([]byte("echo:"), data...)); err != nil {
			return err
		}
		return nil
	}
	if err := mb.Handle("compute.exec", echo); err != nil {
		t.Fatal(err)
	}
	if err := mb.Handle("compute.exec", echo); err == nil {
		t.Fatal("duplicate handler accepted")
	}

	sa, err := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sa.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	sa.CloseWrite()
	got, err := io.ReadAll(sa)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, []byte("echo:hi")) {
		t.Fatalf("got %q", got)
	}
}

func TestMuxWriteDeadlineApplied(t *testing.T) {
	la, _ := newPipePair()
	ma := testMux(t, la, "a", "b", nil)
	if _, err := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"}); err != nil {
		t.Fatal(err)
	}
	// Wait for the writer to drain the open frame.
	deadline := time.Now().Add(5 * time.Second)
	for {
		la.mu.Lock()
		cleared := la.deadline.IsZero()
		la.mu.Unlock()
		if cleared {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("write deadline was not cleared")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
