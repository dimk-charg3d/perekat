package stream

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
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

func inject(t *testing.T, from *fakeLink, f Frame) {
	t.Helper()
	if err := from.Send(framePacket(f)); err != nil {
		t.Fatal(err)
	}
}

func readOut(t *testing.T, from *fakeLink) Frame {
	t.Helper()
	f, ok := readOutWithin(t, from, 5*time.Second)
	if !ok {
		t.Fatal("no outgoing frame")
	}
	return f
}

func readOutWithin(t *testing.T, from *fakeLink, d time.Duration) (Frame, bool) {
	t.Helper()
	if d <= 0 {
		return Frame{}, false
	}
	select {
	case p := <-from.in:
		f, err := DecodeFrame(p.Body)
		if err != nil {
			t.Fatal(err)
		}
		return f, true
	case <-time.After(d):
		return Frame{}, false
	}
}

func TestMuxRejectsWrongParity(t *testing.T) {
	la, lb := newPipePair()
	testMux(t, lb, "b", "a", nil) // b > a, so the peer must use odd ids
	inject(t, la, Frame{Stream: 2, Kind: KindOpen, Service: "compute.exec", Credit: 8})
	if f := readOut(t, la); f.Kind != KindReset {
		t.Fatalf("got %s, want reset", f.Kind)
	}
}

func TestMuxPeerIDMonotonicAndNoReuse(t *testing.T) {
	la, lb := newPipePair()
	testMux(t, lb, "b", "a", nil)

	inject(t, la, Frame{Stream: 1, Kind: KindOpen, Service: "compute.exec", Credit: 8})
	if f := readOut(t, la); f.Kind != KindWindow {
		t.Fatalf("first open answered with %s", f.Kind)
	}
	inject(t, la, Frame{Stream: 1, Kind: KindReset, Error: "test"})
	inject(t, la, Frame{Stream: 1, Kind: KindOpen, Service: "compute.exec", Credit: 8})
	if f := readOut(t, la); f.Kind != KindReset {
		t.Fatalf("reused id answered with %s, want reset", f.Kind)
	}
}

func TestMuxDataBeforeOpen(t *testing.T) {
	la, lb := newPipePair()
	testMux(t, lb, "b", "a", nil)
	inject(t, la, Frame{Stream: 1, Kind: KindData, Seq: 1, Data: []byte("x")})
	if f := readOut(t, la); f.Kind != KindReset {
		t.Fatalf("got %s, want reset", f.Kind)
	}
}

func TestMuxSequenceMismatch(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", nil)
	mb := testMux(t, lb, "b", "a", nil)
	sa, _ := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	sb, _ := mb.Accept()

	mb.handleFrame(Frame{Stream: sb.ID(), Kind: KindData, Seq: 99, Data: []byte("x")})
	if _, err := sa.Read(make([]byte, 8)); !errors.Is(err, ErrStreamReset) {
		t.Fatalf("got %v, want ErrStreamReset", err)
	}
}

func TestMuxDataAfterClose(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", nil)
	mb := testMux(t, lb, "b", "a", nil)
	sa, _ := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	sb, _ := mb.Accept()
	sa.CloseWrite()

	// Wait for the close to reach the peer.
	sbi := sb.(*streamImpl)
	deadline := time.Now().Add(5 * time.Second)
	for {
		sbi.mu.Lock()
		closed := sbi.peerClosed
		sbi.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("close did not reach the peer")
		}
		time.Sleep(time.Millisecond)
	}
	mb.handleFrame(Frame{Stream: sb.ID(), Kind: KindData, Seq: 2, Data: []byte("x")})
	if _, err := sa.Read(make([]byte, 8)); !errors.Is(err, ErrStreamReset) {
		t.Fatalf("got %v, want ErrStreamReset", err)
	}
}

func TestMuxPeerExceedsWindow(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", func(c *Config) { c.Window = 8 })
	mb := testMux(t, lb, "b", "a", func(c *Config) { c.Window = 8 })
	sa, _ := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	sb, _ := mb.Accept()

	mb.handleFrame(Frame{Stream: sb.ID(), Kind: KindData, Seq: 1, Data: make([]byte, 9)})
	if _, err := sa.Read(make([]byte, 8)); !errors.Is(err, ErrStreamReset) {
		t.Fatalf("got %v, want ErrStreamReset", err)
	}
}

func TestMuxWindowInflation(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", func(c *Config) { c.Window = 8 })
	mb := testMux(t, lb, "b", "a", func(c *Config) { c.Window = 8 })
	sa, _ := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	sb, _ := mb.Accept()

	if err := sb.(*streamImpl).sendWindow(1000); err != nil {
		t.Fatal(err)
	}
	if _, err := sa.Read(make([]byte, 8)); !errors.Is(err, ErrWindowExceeded) {
		t.Fatalf("got %v, want ErrWindowExceeded", err)
	}
}

func TestMuxWindowOverflow(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", func(c *Config) { c.Window = math.MaxInt })
	mb := testMux(t, lb, "b", "a", func(c *Config) { c.Window = math.MaxInt })
	sa, _ := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	sb, _ := mb.Accept()

	_ = sb.(*streamImpl).sendWindow(math.MaxInt)
	_ = sb.(*streamImpl).sendWindow(math.MaxInt)
	if _, err := sa.Read(make([]byte, 8)); !errors.Is(err, ErrWindowExceeded) {
		t.Fatalf("got %v, want ErrWindowExceeded", err)
	}
}

func TestMuxCloseRemovesStream(t *testing.T) {
	la, _ := newPipePair()
	ma := testMux(t, la, "a", "b", func(c *Config) { c.MaxStreams = 2 })
	for i := 0; i < 6; i++ {
		s, err := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
	}
}

func TestMuxIdleReaper(t *testing.T) {
	la, _ := newPipePair()
	ma := testMux(t, la, "a", "b", func(c *Config) { c.IdleTimeout = 50 * time.Millisecond })
	s, err := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.Read(make([]byte, 1))
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v, want DeadlineExceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("idle stream was not reaped")
	}
}

// Received payloads are queued as segments instead of being copied into one
// buffer, and past maxQueuedSegments the queue coalesces. Reading must still
// return every byte in order, across segment boundaries.
func TestMuxReadAcrossQueuedSegments(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", nil)
	mb := testMux(t, lb, "b", "a", nil)
	if _, err := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"}); err != nil {
		t.Fatal(err)
	}
	sb, err := mb.Accept()
	if err != nil {
		t.Fatal(err)
	}

	var want []byte
	for i := 1; i <= maxQueuedSegments+40; i++ {
		b := []byte{byte(i)}
		want = append(want, b...)
		mb.handleFrame(Frame{Stream: sb.ID(), Kind: KindData, Seq: uint64(i), Data: b})
	}

	got := make([]byte, len(want))
	for off := 0; off < len(got); {
		end := off + 10
		if end > len(got) {
			end = len(got)
		}
		n, err := sb.Read(got[off:end])
		if err != nil {
			t.Fatalf("read at %d: %v", off, err)
		}
		off += n
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("read %q, want %q", got, want)
	}
}

func TestMuxAcceptAfterClose(t *testing.T) {
	la, lb := newPipePair()
	mb := testMux(t, lb, "b", "a", nil)
	inject(t, la, Frame{Stream: 1, Kind: KindOpen, Service: "compute.exec", Credit: 8})
	_ = readOut(t, la) // the open was processed and answered
	mb.Close()
	if _, err := mb.Accept(); err == nil {
		t.Fatal("Accept returned a stream after close")
	}
}

func TestMuxCreditReturnThreshold(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", func(c *Config) { c.Window = 8 })
	mb := testMux(t, lb, "b", "a", func(c *Config) { c.Window = 8 })
	sa, _ := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	sb, _ := mb.Accept()

	if _, err := sa.Write(make([]byte, 6)); err != nil {
		t.Fatal(err)
	}
	si := sa.(*streamImpl)
	if _, err := sb.Read(make([]byte, 3)); err != nil {
		t.Fatal(err)
	}
	si.mu.Lock()
	credit := si.sendCredit
	si.mu.Unlock()
	if credit != 2 {
		t.Fatalf("credit = %d before half the window was read", credit)
	}
	if _, err := sb.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		si.mu.Lock()
		credit = si.sendCredit
		si.mu.Unlock()
		if credit == 6 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("credit = %d after half the window was read, want 6", credit)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestMuxStreamIsolation(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", func(c *Config) { c.Window = 4 })
	mb := testMux(t, lb, "b", "a", func(c *Config) { c.Window = 4 })

	s1a, _ := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	s1b, _ := mb.Accept()
	s2a, _ := ma.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	s2b, _ := mb.Accept()

	// s1 fills its window and blocks; nobody reads s1b.
	go func() { _, _ = s1a.Write(make([]byte, 8)) }()
	time.Sleep(50 * time.Millisecond)

	done := make(chan error, 1)
	go func() {
		_, err := s2a.Write([]byte("ok"))
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a blocked stream stalled another stream")
	}
	buf := make([]byte, 2)
	if _, err := io.ReadFull(s2b, buf); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ok" {
		t.Fatalf("read %q", buf)
	}
	_ = s1b
}

func TestMuxAuthorizeOutsideLock(t *testing.T) {
	la, lb := newPipePair()
	var mb *Mux
	var err error
	mb, err = New(Config{
		Link: lb,
		Self: protocol.Identity{DeviceID: "b"},
		Peer: protocol.Identity{DeviceID: "a"},
		Authorize: func(peer protocol.Identity, service string) error {
			// Handle takes the mux lock; this must not deadlock.
			return mb.Handle("audit.hook", func(context.Context, Stream) error { return nil })
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	processed := make(chan struct{})
	go func() {
		inject(t, la, Frame{Stream: 1, Kind: KindOpen, Service: "compute.exec", Credit: 8})
		_ = readOut(t, la)
		close(processed)
	}()
	select {
	case <-processed:
		mb.Close()
	case <-time.After(2 * time.Second):
		t.Fatal("Authorize ran under the mux lock")
	}
}

func TestNewValidatesConfig(t *testing.T) {
	la, _ := newPipePair()
	bad := []Config{
		{Link: la},
		{Link: la, Self: protocol.Identity{DeviceID: "a"}},
		{Link: la, Self: protocol.Identity{DeviceID: "a"}, Peer: protocol.Identity{DeviceID: "a"}},
	}
	for i, cfg := range bad {
		if _, err := New(cfg); err == nil {
			t.Errorf("config %d accepted", i)
		}
	}
}

// blockingLink blocks in Send until unblocked, so a test can control exactly
// when the writer drains its queue.
type blockingLink struct {
	in      chan protocol.Packet
	done    chan struct{}
	once    sync.Once
	started chan struct{}
	start   sync.Once
	release chan struct{}
	rel     sync.Once

	mu   sync.Mutex
	sent []protocol.Packet
}

func newBlockingLink() *blockingLink {
	return &blockingLink{
		in:      make(chan protocol.Packet, 8),
		done:    make(chan struct{}),
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (l *blockingLink) Send(p protocol.Packet) error {
	l.start.Do(func() { close(l.started) })
	select {
	case <-l.release:
	case <-l.done:
		return errors.New("link closed")
	}
	l.mu.Lock()
	l.sent = append(l.sent, p)
	l.mu.Unlock()
	return nil
}

func (l *blockingLink) Receive() (protocol.Packet, error) {
	select {
	case p := <-l.in:
		return p, nil
	case <-l.done:
		return protocol.Packet{}, errors.New("link closed")
	}
}

func (l *blockingLink) Done() <-chan struct{} { return l.done }
func (l *blockingLink) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}
func (l *blockingLink) unblock() { l.rel.Do(func() { close(l.release) }) }

func TestMuxIdleTimeoutDefaultAndDisable(t *testing.T) {
	la, _ := newPipePair()
	m := testMux(t, la, "a", "b", nil)
	if got, want := m.cfg.IdleTimeout, 5*time.Minute; got != want {
		t.Fatalf("default IdleTimeout = %v, want %v", got, want)
	}

	lb, _ := newPipePair()
	disabled := testMux(t, lb, "a", "b", func(c *Config) { c.IdleTimeout = -1 })
	if disabled.cfg.IdleTimeout != 0 {
		t.Fatalf("negative IdleTimeout = %v, want the reaper disabled", disabled.cfg.IdleTimeout)
	}
}

func TestMuxSlowAuthorizeDoesNotStallReadLoop(t *testing.T) {
	la, lb := newPipePair()
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	testMux(t, lb, "b", "a", func(c *Config) {
		c.Authorize = func(_ protocol.Identity, service string) error {
			if service == "slow.svc" {
				close(entered)
				<-release
			}
			return nil
		}
	})

	inject(t, la, Frame{Stream: 1, Kind: KindOpen, Service: "slow.svc", Credit: 8})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Authorize was not called")
	}

	// A second open must be processed while the first Authorize call blocks.
	inject(t, la, Frame{Stream: 3, Kind: KindOpen, Service: "fast.svc", Credit: 8})
	deadline := time.Now().Add(2 * time.Second)
	for {
		f, ok := readOutWithin(t, la, time.Until(deadline))
		if !ok {
			t.Fatal("read loop stalled behind Authorize")
		}
		if f.Stream == 3 && f.Kind == KindWindow {
			return
		}
	}
}

func TestMuxSlowOnOpenDoesNotStallReadLoop(t *testing.T) {
	la, lb := newPipePair()
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	testMux(t, lb, "b", "a", func(c *Config) {
		c.OnOpen = func(info StreamInfo) {
			if info.Service == "slow.svc" {
				close(entered)
				<-release
			}
		}
	})

	inject(t, la, Frame{Stream: 1, Kind: KindOpen, Service: "slow.svc", Credit: 8})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("OnOpen was not called")
	}

	inject(t, la, Frame{Stream: 3, Kind: KindOpen, Service: "fast.svc", Credit: 8})
	deadline := time.Now().Add(2 * time.Second)
	for {
		f, ok := readOutWithin(t, la, time.Until(deadline))
		if !ok {
			t.Fatal("read loop stalled behind OnOpen")
		}
		if f.Stream == 3 && f.Kind == KindWindow {
			return
		}
	}
}

func TestMuxAuthorizeBeforeHandler(t *testing.T) {
	la, lb := newPipePair()
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseFn()

	handlerStarted := make(chan struct{})
	mb := testMux(t, lb, "b", "a", func(c *Config) {
		c.Authorize = func(protocol.Identity, string) error {
			close(entered)
			<-release
			return nil
		}
	})
	if err := mb.Handle("compute.exec", func(context.Context, Stream) error {
		close(handlerStarted)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	inject(t, la, Frame{Stream: 1, Kind: KindOpen, Service: "compute.exec", Credit: 8})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Authorize was not called")
	}
	select {
	case <-handlerStarted:
		t.Fatal("handler started before Authorize returned")
	case <-time.After(100 * time.Millisecond):
	}

	releaseFn()
	select {
	case <-handlerStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not start after Authorize allowed it")
	}
}

func TestMuxAuthorizeDeniedResets(t *testing.T) {
	la, lb := newPipePair()
	handlerCalled := make(chan struct{}, 1)
	mb := testMux(t, lb, "b", "a", func(c *Config) {
		c.Authorize = func(protocol.Identity, string) error { return errors.New("denied") }
	})
	if err := mb.Handle("compute.exec", func(context.Context, Stream) error {
		handlerCalled <- struct{}{}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	inject(t, la, Frame{Stream: 1, Kind: KindOpen, Service: "compute.exec", Credit: 8})
	f := readOut(t, la)
	if f.Kind != KindReset || f.Error != "unauthorized" {
		t.Fatalf("got %+v, want reset unauthorized", f)
	}
	select {
	case <-handlerCalled:
		t.Fatal("handler ran for a denied stream")
	case <-time.After(100 * time.Millisecond):
	}
	if mb.lookup(1) != nil {
		t.Fatal("denied stream is still registered")
	}
}

func TestMuxRateLimitedOpenReset(t *testing.T) {
	la, lb := newPipePair()
	testMux(t, lb, "b", "a", nil)

	for i := 0; i < 11; i++ {
		inject(t, la, Frame{Stream: uint64(2*i + 1), Kind: KindOpen, Service: "compute.exec", Credit: 8})
	}
	sawReset := false
	for i := 0; i < 11; i++ {
		f := readOut(t, la)
		if f.Kind == KindReset && f.Error == "rate_limited" {
			sawReset = true
		}
	}
	if !sawReset {
		t.Fatal("11 rapid opens produced no rate_limited reset")
	}
}

func TestMuxHandlerExitsOnClose(t *testing.T) {
	la, lb := newPipePair()
	mb := testMux(t, lb, "b", "a", nil)
	started := make(chan struct{})
	exited := make(chan error, 1)
	if err := mb.Handle("compute.exec", func(_ context.Context, s Stream) error {
		close(started)
		_, err := s.Read(make([]byte, 1))
		exited <- err
		return err
	}); err != nil {
		t.Fatal(err)
	}

	inject(t, la, Frame{Stream: 1, Kind: KindOpen, Service: "compute.exec", Credit: 8})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not start")
	}
	mb.Close()
	select {
	case err := <-exited:
		if err == nil {
			t.Fatal("handler read succeeded after close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handler goroutine leaked after mux close")
	}
}

func TestWriterQueueBounded(t *testing.T) {
	l := newBlockingLink()
	m, err := New(Config{
		Link: l,
		Self: protocol.Identity{DeviceID: "a"},
		Peer: protocol.Identity{DeviceID: "b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.sendFrame(context.Background(), Frame{Stream: 1, Kind: KindWindow, Credit: 0}); err != nil {
		t.Fatal(err)
	}
	<-l.started // the writer holds one frame in Send

	f := Frame{Stream: 1, Kind: KindWindow, Credit: 0}
	for i := 0; i < cap(m.writer.q); i++ {
		if !m.writer.tryEnqueue(f) {
			t.Fatalf("enqueue %d failed before the queue was full", i)
		}
	}
	if m.writer.tryEnqueue(f) {
		t.Fatal("writer queue accepted a frame beyond its capacity")
	}
	l.unblock()
}

func TestMuxCloseWriteConcurrentPeerCloseNoLeak(t *testing.T) {
	l := newBlockingLink()
	m, err := New(Config{
		Link: l,
		Self: protocol.Identity{DeviceID: "a"},
		Peer: protocol.Identity{DeviceID: "b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	s, err := m.Open(context.Background(), OpenOptions{Service: "compute.exec"})
	if err != nil {
		t.Fatal(err)
	}
	<-l.started // the writer is blocked sending the open frame

	// Fill the bounded queue so CloseWrite blocks while enqueueing its frame.
	f := outbound{frame: Frame{Stream: s.ID(), Kind: KindWindow, Credit: 0}}
	for i := 0; i < cap(m.writer.q); i++ {
		m.writer.q <- f
	}

	closed := make(chan error, 1)
	go func() { closed <- s.CloseWrite() }()
	time.Sleep(50 * time.Millisecond) // let CloseWrite block on the full queue

	// The peer close is processed while our close frame is still unqueued.
	m.handleClose(Frame{Stream: s.ID(), Kind: KindClose, Seq: 1})

	l.unblock()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("CloseWrite did not return")
	}
	if m.lookup(s.ID()) != nil {
		t.Fatal("stream leaked after concurrent close")
	}
}

// TestStreamWritePrefersResetReason checks that a write waiting for credit
// reports the peer's reset reason when the stream context ends, instead of
// masking it as context canceled.
func TestStreamWritePrefersResetReason(t *testing.T) {
	la, _ := newPipePair()
	m := testMux(t, la, "a", "b", nil)
	s := m.newStream(1, "compute.exec", 0, 8) // no send credit yet

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.write(ctx, []byte("x"))
		done <- err
	}()

	// Wait until the write holds the stream's write lock, then record the
	// peer's reset reason and cancel the context the way abort does.
	deadline := time.Now().Add(time.Second)
	for s.wmu.TryLock() {
		s.wmu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("write never started")
		}
		time.Sleep(time.Millisecond)
	}
	s.mu.Lock()
	s.resetErr = &StreamError{Stream: 1, Code: "rate_limited", Err: ErrStreamReset}
	s.mu.Unlock()
	cancel()

	select {
	case err := <-done:
		var se *StreamError
		if !errors.As(err, &se) || se.Code != "rate_limited" {
			t.Fatalf("write = %v, want rate_limited", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("write did not return")
	}
}

// TestMuxRateLimitedWriteReportsReason opens more streams than the peer's
// burst allows and checks that a write on a rejected stream reports the
// peer's rate_limited reset.
func TestMuxRateLimitedWriteReportsReason(t *testing.T) {
	la, lb := newPipePair()
	ma := testMux(t, la, "a", "b", nil)
	testMux(t, lb, "b", "a", nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	const extra = 5
	var opened []Stream
	for i := 0; i < int(openBurst)+extra; i++ {
		s, err := ma.Open(ctx, OpenOptions{Service: "compute.exec"})
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		opened = append(opened, s)
	}
	for i, s := range opened[int(openBurst):] {
		_, err := s.Write([]byte("x"))
		var se *StreamError
		if !errors.As(err, &se) || se.Code != "rate_limited" {
			t.Fatalf("write on rejected stream %d = %v, want rate_limited", i, err)
		}
	}
}
