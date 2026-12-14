package relay

import (
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/protocol"
)

func discardLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testCert(t *testing.T) tls.Certificate {
	t.Helper()
	cert, err := identity.LoadOrCreateCert(t.TempDir(), "relay-test-device")
	if err != nil {
		t.Fatalf("creating test certificate: %v", err)
	}
	return cert
}

// startTestServer runs a relay server on a loopback port until the test ends.
func startTestServer(t *testing.T, key string, cert tls.Certificate) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listening: %v", err)
	}
	srv := &Server{Key: key, Cert: cert, Log: discardLog()}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	t.Cleanup(func() {
		ln.Close()
		select {
		case <-served:
		case <-time.After(5 * time.Second):
			t.Error("relay server did not stop after the listener was closed")
		}
	})
	return ln.Addr().String()
}

func configFor(t *testing.T, addr, key string, cert tls.Certificate) Config {
	t.Helper()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("splitting %q: %v", addr, err)
	}
	p, err := strconv.Atoi(port)
	if err != nil {
		t.Fatalf("parsing port %q: %v", port, err)
	}
	return Config{Host: host, Port: p, Key: key, Fingerprint: Fingerprint(cert.Certificate[0])}
}

func testIdentity(id string) protocol.Identity {
	return protocol.Identity{DeviceID: id, DeviceName: id, DeviceType: "desktop"}
}

const (
	deviceA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	deviceB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

type runningClient struct {
	*Client
	cancel context.CancelFunc
}

// runClient starts a Client in the background and stops it at the end of the test.
func runClient(t *testing.T, cfg Config, self protocol.Identity, onOnline func(protocol.Identity), onIncoming func(from, label string, conn net.Conn)) *runningClient {
	t.Helper()
	if onOnline == nil {
		onOnline = func(protocol.Identity) {}
	}
	if onIncoming == nil {
		onIncoming = func(string, string, net.Conn) {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{Config: cfg, Self: self, Log: discardLog(), OnOnline: onOnline, OnIncoming: onIncoming}
	go c.Run(ctx)
	t.Cleanup(cancel)
	return &runningClient{Client: c, cancel: cancel}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func recvWithin[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestServerClientControlFlow(t *testing.T) {
	cert := testCert(t)
	addr := startTestServer(t, "secret", cert)
	cfg := configFor(t, addr, "secret", cert)

	onlineA := make(chan protocol.Identity, 8)
	a := runClient(t, cfg, testIdentity(deviceA), func(id protocol.Identity) { onlineA <- id }, nil)
	waitFor(t, "client A to connect", a.Connected)

	onlineB := make(chan protocol.Identity, 8)
	b := runClient(t, cfg, testIdentity(deviceB), func(id protocol.Identity) { onlineB <- id }, nil)
	waitFor(t, "client B to connect", b.Connected)

	if got := recvWithin(t, onlineA, "A to see B come online"); got.DeviceID != deviceB {
		t.Fatalf("A was told about %q, want %q", got.DeviceID, deviceB)
	}
	if got := recvWithin(t, onlineB, "B to see A online"); got.DeviceID != deviceA {
		t.Fatalf("B was told about %q, want %q", got.DeviceID, deviceA)
	}

	peers := b.Peers()
	if len(peers) != 1 || peers[0].DeviceID != deviceA {
		t.Fatalf("B peers = %+v, want just A", peers)
	}

	if err := a.Probe(testContext(t)); err != nil {
		t.Fatalf("Probe with the right key: %v", err)
	}

	wrongKey := &Client{Config: cfg, Log: discardLog()}
	wrongKey.Config.Key = "not-the-key"
	if err := wrongKey.Probe(testContext(t)); err == nil {
		t.Fatal("Probe with a wrong key should fail")
	}

	wrongFP := &Client{Config: cfg, Log: discardLog()}
	wrongFP.Config.Fingerprint = strings.Repeat("0", 64)
	err := wrongFP.Probe(testContext(t))
	if err == nil {
		t.Fatal("Probe against a wrong certificate fingerprint should fail")
	}
	if !strings.Contains(err.Error(), "not the relay server") {
		t.Fatalf("wrong fingerprint error = %v, want it to mention the relay server", err)
	}

	b.cancel()
	waitFor(t, "A to drop B after B disconnects", func() bool { return len(a.Peers()) == 0 })
}

type incomingStream struct {
	from, label string
	conn        net.Conn
}

func TestOpenStreamBetweenClients(t *testing.T) {
	cert := testCert(t)
	addr := startTestServer(t, "secret", cert)
	cfg := configFor(t, addr, "secret", cert)

	incoming := make(chan incomingStream, 1)
	a := runClient(t, cfg, testIdentity(deviceA), nil, func(from, label string, conn net.Conn) {
		incoming <- incomingStream{from: from, label: label, conn: conn}
	})
	b := runClient(t, cfg, testIdentity(deviceB), nil, nil)
	waitFor(t, "both clients to connect", func() bool { return a.Connected() && b.Connected() })

	ctx := testContext(t)
	conn, err := b.Open(ctx, deviceA, "test-label")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	stream := recvWithin(t, incoming, "A to receive the stream")
	defer stream.conn.Close()
	if stream.from != deviceB {
		t.Fatalf("stream from %q, want %q", stream.from, deviceB)
	}
	if stream.label != "test-label" {
		t.Fatalf("stream label %q, want test-label", stream.label)
	}

	deadline := time.Now().Add(5 * time.Second)
	conn.SetDeadline(deadline)
	stream.conn.SetDeadline(deadline)

	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatalf("writing from B: %v", err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(stream.conn, buf); err != nil {
		t.Fatalf("reading on A: %v", err)
	}
	if string(buf) != "ping" {
		t.Fatalf("A read %q, want ping", buf)
	}

	if _, err := io.WriteString(stream.conn, "pong"); err != nil {
		t.Fatalf("writing from A: %v", err)
	}
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("reading on B: %v", err)
	}
	if string(buf) != "pong" {
		t.Fatalf("B read %q, want pong", buf)
	}
}

func TestOpenUnknownDevice(t *testing.T) {
	cert := testCert(t)
	addr := startTestServer(t, "secret", cert)
	cfg := configFor(t, addr, "secret", cert)

	b := runClient(t, cfg, testIdentity(deviceB), nil, nil)
	waitFor(t, "client to connect", b.Connected)

	_, err := b.Open(testContext(t), "cccccccccccccccccccccccccccccccc", "label")
	if err == nil || !strings.Contains(err.Error(), "not online") {
		t.Fatalf("Open to an offline device = %v, want a not online error", err)
	}
}

func TestPayloadTransportRoundTrip(t *testing.T) {
	cert := testCert(t)
	addr := startTestServer(t, "secret", cert)
	cfg := configFor(t, addr, "secret", cert)

	a := runClient(t, cfg, testIdentity(deviceA), nil, nil)
	b := runClient(t, cfg, testIdentity(deviceB), nil, nil)
	waitFor(t, "both clients to connect", func() bool { return a.Connected() && b.Connected() })

	transport := a.Payload(deviceB)
	id, wait, cancel, err := transport.Offer()
	if err != nil {
		t.Fatalf("Offer: %v", err)
	}
	defer cancel()
	if id < 0 {
		t.Fatalf("Offer returned a negative id %d", id)
	}
	if got := payloadLabel(id); got != "payload:"+strconv.Itoa(id) {
		t.Fatalf("payloadLabel(%d) = %q", id, got)
	}

	// The device that offered the payload waits for the other side to connect.
	conn, err := b.Payload(deviceA).Open(testContext(t), id)
	if err != nil {
		t.Fatalf("Open payload: %v", err)
	}
	defer conn.Close()

	peer, err := wait()
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	defer peer.Close()

	deadline := time.Now().Add(5 * time.Second)
	conn.SetDeadline(deadline)
	peer.SetDeadline(deadline)
	if _, err := io.WriteString(conn, "data"); err != nil {
		t.Fatalf("writing payload: %v", err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(peer, buf); err != nil {
		t.Fatalf("reading payload: %v", err)
	}
	if string(buf) != "data" {
		t.Fatalf("read %q, want data", buf)
	}
}

func TestExpectCancelRemovesWaiter(t *testing.T) {
	c := &Client{Log: discardLog()}
	_, cancel := c.expect("peer", "label")
	cancel()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.expected) != 0 {
		t.Fatalf("expected map still has %d entries after cancel", len(c.expected))
	}
}

func TestAcceptUnknownSession(t *testing.T) {
	s := &Server{sessions: map[string]chan net.Conn{}, Log: discardLog()}
	serverSide, clientSide := net.Pipe()
	defer clientSide.Close()

	done := make(chan struct{})
	go func() {
		s.accept(serverSide, message{Session: "missing"})
		close(done)
	}()

	m, err := readMessage(clientSide)
	if err != nil {
		t.Fatalf("reading the error reply: %v", err)
	}
	if m.Op != "error" || m.Error != "no such session" {
		t.Fatalf("reply = %+v, want an error about the session", m)
	}
	<-done
}

func TestClientAcceptUnknownSession(t *testing.T) {
	cert := testCert(t)
	addr := startTestServer(t, "secret", cert)
	cfg := configFor(t, addr, "secret", cert)
	c := &Client{Config: cfg, Self: testIdentity(deviceA), Log: discardLog()}

	// No session was ever registered, so the server refuses and accept must
	// give up without calling OnIncoming.
	called := false
	c.OnIncoming = func(string, string, net.Conn) { called = true }
	c.accept(testContext(t), message{From: deviceB, Label: "label", Session: "missing"})
	if called {
		t.Fatal("OnIncoming was called for a refused stream")
	}
}

func TestClientStatus(t *testing.T) {
	cert := testCert(t)
	addr := startTestServer(t, "secret", cert)
	cfg := configFor(t, addr, "secret", cert)
	a := runClient(t, cfg, testIdentity(deviceA), nil, nil)
	waitFor(t, "client to connect", a.Connected)

	st := a.Status()
	if !st.Connected {
		t.Fatal("status should report a live connection")
	}
	if st.Latency <= 0 {
		t.Errorf("latency = %v, want the measured connect time", st.Latency)
	}

	probe := &Client{Config: cfg, Log: discardLog()}
	if err := probe.Probe(testContext(t)); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if got := probe.Status().Latency; got <= 0 {
		t.Errorf("probe latency = %v, want a measurement", got)
	}
}

func TestClientStatusRecordsFailure(t *testing.T) {
	cert := testCert(t)
	addr := startTestServer(t, "secret", cert)
	bad := configFor(t, addr, "wrong", cert)
	c := runClient(t, bad, testIdentity(deviceA), nil, nil)
	waitFor(t, "the failure to be recorded", func() bool { return c.Status().LastError != "" })
	if c.Connected() {
		t.Fatal("a client that was refused must not report a connection")
	}
	if c.Status().LastErrorAt.IsZero() {
		t.Error("the time of the last error should be kept")
	}
}
