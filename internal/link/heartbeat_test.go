package link

import (
	"bufio"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/protocol"
)

// stallConn models a half-open connection: reads block until Close and writes
// are accepted and dropped, so only a heartbeat can notice the peer is gone.
type stallConn struct {
	closed chan struct{}
	once   sync.Once
	writes atomic.Int64
	fail   error
}

func newStallConn() *stallConn { return &stallConn{closed: make(chan struct{})} }

func (c *stallConn) Read([]byte) (int, error) {
	<-c.closed
	return 0, io.EOF
}

func (c *stallConn) Write(p []byte) (int, error) {
	if c.fail != nil {
		return 0, c.fail
	}
	c.writes.Add(1)
	return len(p), nil
}

func (c *stallConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *stallConn) LocalAddr() net.Addr              { return memoryAddr{} }
func (c *stallConn) RemoteAddr() net.Addr             { return memoryAddr{} }
func (c *stallConn) SetDeadline(time.Time) error      { return nil }
func (c *stallConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stallConn) SetWriteDeadline(time.Time) error { return nil }

// heartbeatPeer is an identity that announces support for the liveness probe.
func heartbeatPeer(id string, caps ...string) protocol.Identity {
	return protocol.Identity{
		DeviceID:             id,
		DeviceName:           "test-" + id[:4],
		DeviceType:           "desktop",
		ProtocolVersion:      protocol.Version,
		IncomingCapabilities: caps,
		OutgoingCapabilities: caps,
		TCPPort:              protocol.DefaultPort,
	}
}

// newHeartbeatLink builds a Link around conn without a TLS handshake, so a
// test can freeze the connection at will.
func newHeartbeatLink(conn net.Conn, peer protocol.Identity, ping, pong time.Duration) *Link {
	l := &Link{
		Peer:          peer,
		conn:          conn,
		r:             bufio.NewReader(conn),
		done:          make(chan struct{}),
		pingInterval:  ping,
		pongTimeout:   pong,
		pong:          make(chan struct{}, 1),
		heartbeatPeer: acceptsType(peer, protocol.TypeHeartbeat),
	}
	l.Payload = directPayload{l}
	l.startHeartbeat()
	return l
}

func TestHeartbeatClosesFrozenPeer(t *testing.T) {
	conn := newStallConn()
	l := newHeartbeatLink(conn, heartbeatPeer(testIDb, protocol.TypePeer, protocol.TypeHeartbeat), 20*time.Millisecond, 50*time.Millisecond)
	defer l.Close()

	select {
	case <-l.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("link did not close after the peer stopped answering")
	}
	if conn.writes.Load() == 0 {
		t.Error("no heartbeat probe was written before closing")
	}
}

func TestHeartbeatWriteFailureCloses(t *testing.T) {
	conn := newStallConn()
	conn.fail = errors.New("broken pipe")
	l := newHeartbeatLink(conn, heartbeatPeer(testIDb, protocol.TypePeer, protocol.TypeHeartbeat), 10*time.Millisecond, time.Second)
	defer l.Close()

	select {
	case <-l.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("link did not close after its heartbeat write failed")
	}
}

// A KDE Connect peer never answers perekat probes. Silence must not be taken
// for death there: an idle but healthy device would be disconnected.
func TestHeartbeatKeepsQuietLegacyPeer(t *testing.T) {
	conn := newStallConn()
	l := newHeartbeatLink(conn, heartbeatPeer(testIDb, protocol.TypePeer), 10*time.Millisecond, 20*time.Millisecond)
	defer l.Close()

	select {
	case <-l.Done():
		t.Fatal("a silent legacy peer must not be disconnected")
	case <-time.After(150 * time.Millisecond):
	}
	if conn.writes.Load() == 0 {
		t.Error("the safe probe was never written")
	}
}

func TestHeartbeatRoundTrip(t *testing.T) {
	a := testConfig(t, testIDa)
	b := testConfig(t, testIDb)
	a.Self = heartbeatPeer(testIDa, protocol.TypePeer, protocol.TypeHeartbeat)
	b.Self = heartbeatPeer(testIDb, protocol.TypePeer, protocol.TypeHeartbeat)
	a.PingInterval, a.PongTimeout = 10*time.Millisecond, 500*time.Millisecond
	b.PingInterval, b.PongTimeout = 10*time.Millisecond, 500*time.Millisecond
	la, lb := connectPair(t, a, b)

	// Both read loops must run: a probe is answered while reading. Only one
	// goroutine may read a link, so ordinary packets are forwarded.
	packets := make(chan protocol.Packet, 4)
	readErr := make(chan error, 2)
	go func() {
		for {
			p, err := la.Receive()
			if err != nil {
				readErr <- err
				return
			}
			packets <- p
		}
	}()
	go func() {
		for {
			if _, err := lb.Receive(); err != nil {
				readErr <- err
				return
			}
		}
	}()

	deadline := time.Now().Add(2 * time.Second)
	for la.RTT() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no round-trip time was measured")
		}
		select {
		case err := <-readErr:
			t.Fatalf("read loop ended early: %v", err)
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-la.Done():
		t.Fatal("responsive peer was disconnected")
	default:
	}

	// Ordinary packets still arrive; heartbeat packets never surface.
	ping, err := protocol.New(protocol.TypePing, map[string]string{"message": "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if err := lb.Send(ping); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-packets:
		if got.Type != protocol.TypePing {
			t.Fatalf("received %q, want %q", got.Type, protocol.TypePing)
		}
	case err := <-readErr:
		t.Fatalf("read loop ended early: %v", err)
	case <-time.After(time.Second):
		t.Fatal("ordinary packet did not arrive")
	}
}

// feedConn returns its data once and then blocks until closed.
type feedConn struct {
	mu     sync.Mutex
	data   []byte
	closed chan struct{}
	once   sync.Once
}

func newFeedConn(data []byte) *feedConn {
	return &feedConn{data: data, closed: make(chan struct{})}
}

func (c *feedConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	if len(c.data) > 0 {
		n := copy(p, c.data)
		c.data = c.data[n:]
		c.mu.Unlock()
		return n, nil
	}
	c.mu.Unlock()
	<-c.closed
	return 0, io.EOF
}

func (c *feedConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *feedConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}
func (c *feedConn) LocalAddr() net.Addr              { return memoryAddr{} }
func (c *feedConn) RemoteAddr() net.Addr             { return memoryAddr{} }
func (c *feedConn) SetDeadline(time.Time) error      { return nil }
func (c *feedConn) SetReadDeadline(time.Time) error  { return nil }
func (c *feedConn) SetWriteDeadline(time.Time) error { return nil }

func TestHeartbeatMalformedProbeIsIgnored(t *testing.T) {
	bad, err := protocol.New(protocol.TypeHeartbeat, map[string]string{"unexpected": "field"})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := bad.Encode()
	if err != nil {
		t.Fatal(err)
	}
	conn := newFeedConn(wire)
	l := newHeartbeatLink(conn, heartbeatPeer(testIDb, protocol.TypePeer), -1, time.Second)
	defer l.Close()

	got := make(chan protocol.Packet, 1)
	go func() {
		p, err := l.Receive()
		if err == nil {
			got <- p
		}
	}()
	// A malformed probe must not be handed to the packet handlers.
	select {
	case p := <-got:
		t.Fatalf("Receive returned a heartbeat packet: %+v", p)
	case <-time.After(50 * time.Millisecond):
	}
}
