package link

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/protocol"
)

const (
	testIDa = "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa"
	testIDb = "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb"
	testIDc = "cccccccc_cccc_4ccc_cccc_cccccccccccc"
)

func testConfig(t *testing.T, id string) Config {
	t.Helper()
	cert, err := identity.LoadOrCreateCert(t.TempDir(), id)
	if err != nil {
		t.Fatalf("load cert: %v", err)
	}
	return Config{
		Self: protocol.Identity{
			DeviceID:        id,
			DeviceName:      "test-" + id[:4],
			DeviceType:      "desktop",
			ProtocolVersion: protocol.Version,
			TCPPort:         protocol.DefaultPort,
		},
		Cert: cert,
	}
}

type linkResult struct {
	l   *Link
	err error
}

// connectPair runs one full handshake over a loopback listener.
func connectPair(t *testing.T, dialer, acceptor Config) (*Link, *Link) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	accepted := make(chan linkResult, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			accepted <- linkResult{err: err}
			return
		}
		l, err := acceptor.Accept(conn)
		accepted <- linkResult{l: l, err: err}
	}()

	conn, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	dl, err := dialer.DialConn(conn, acceptor.Self)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	ar := <-accepted
	if ar.err != nil {
		dl.Close()
		t.Fatalf("accept: %v", ar.err)
	}
	t.Cleanup(func() {
		dl.Close()
		ar.l.Close()
	})
	return dl, ar.l
}

// memoryAddr and memoryConn let the read-side tests run without a socket.
type memoryAddr struct{}

func (memoryAddr) Network() string { return "memory" }
func (memoryAddr) String() string  { return "memory" }

type memoryConn struct{ r *bytes.Reader }

func (c *memoryConn) Read(p []byte) (int, error)       { return c.r.Read(p) }
func (c *memoryConn) Write(p []byte) (int, error)      { return len(p), nil }
func (c *memoryConn) Close() error                     { return nil }
func (c *memoryConn) LocalAddr() net.Addr              { return memoryAddr{} }
func (c *memoryConn) RemoteAddr() net.Addr             { return memoryAddr{} }
func (c *memoryConn) SetDeadline(time.Time) error      { return nil }
func (c *memoryConn) SetReadDeadline(time.Time) error  { return nil }
func (c *memoryConn) SetWriteDeadline(time.Time) error { return nil }

func packetLine(t *testing.T, p protocol.Packet) []byte {
	t.Helper()
	wire, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

func identityLine(t *testing.T, id protocol.Identity) []byte {
	t.Helper()
	p, err := protocol.New(protocol.TypeIdentity, id)
	if err != nil {
		t.Fatal(err)
	}
	return packetLine(t, p)
}

func TestHandshake(t *testing.T) {
	a := testConfig(t, testIDa)
	b := testConfig(t, testIDb)
	la, lb := connectPair(t, a, b)

	if la.Peer.DeviceID != testIDb {
		t.Errorf("dialer peer = %q, want %q", la.Peer.DeviceID, testIDb)
	}
	if lb.Peer.DeviceID != testIDa {
		t.Errorf("acceptor peer = %q, want %q", lb.Peer.DeviceID, testIDa)
	}
	if !la.Dialed {
		t.Error("dialer link should have Dialed set")
	}
	if lb.Dialed {
		t.Error("accepted link should not have Dialed set")
	}
	if la.Relayed || lb.Relayed {
		t.Error("direct links must not be marked relayed")
	}
	if la.Cert == nil || la.Cert.Subject.CommonName != testIDb {
		t.Errorf("dialer cert = %+v, want CN %q", la.Cert, testIDb)
	}
	if lb.Cert == nil || lb.Cert.Subject.CommonName != testIDa {
		t.Errorf("acceptor cert = %+v, want CN %q", lb.Cert, testIDa)
	}
	loopback := net.IPv4(127, 0, 0, 1)
	if got := la.RemoteIP(); !got.Equal(loopback) {
		t.Errorf("dialer RemoteIP = %v, want %v", got, loopback)
	}
	if got := lb.RemoteIP(); !got.Equal(loopback) {
		t.Errorf("acceptor RemoteIP = %v, want %v", got, loopback)
	}

	ping, err := protocol.New(protocol.TypePing, map[string]string{"message": "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if err := la.Send(ping); err != nil {
		t.Fatalf("send: %v", err)
	}
	got, err := lb.Receive()
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	if got.Type != ping.Type || !bytes.Equal(got.Body, ping.Body) {
		t.Errorf("received %+v, want %+v", got, ping)
	}

	if err := lb.Send(ping); err != nil {
		t.Fatalf("send back: %v", err)
	}
	if _, err := la.Receive(); err != nil {
		t.Fatalf("receive back: %v", err)
	}
}

func TestDial(t *testing.T) {
	a := testConfig(t, testIDa)
	b := testConfig(t, testIDb)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	accepted := make(chan linkResult, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			accepted <- linkResult{err: err}
			return
		}
		l, err := b.Accept(conn)
		accepted <- linkResult{l: l, err: err}
	}()

	announced := b.Self
	announced.TCPPort = port
	la, err := a.Dial(context.Background(), net.IPv4(127, 0, 0, 1), announced)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer la.Close()
	ar := <-accepted
	if ar.err != nil {
		t.Fatalf("accept: %v", ar.err)
	}
	defer ar.l.Close()
	if la.Peer.DeviceID != testIDb {
		t.Errorf("peer = %q, want %q", la.Peer.DeviceID, testIDb)
	}
	if !la.Dialed {
		t.Error("Dial result should have Dialed set")
	}
}

func TestDialConnRejectsSelf(t *testing.T) {
	a := testConfig(t, testIDa)
	b := testConfig(t, testIDb)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan linkResult, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			accepted <- linkResult{err: err}
			return
		}
		l, err := b.Accept(conn)
		accepted <- linkResult{l: l, err: err}
	}()

	conn, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.DialConn(conn, a.Self)
	if err == nil || !strings.Contains(err.Error(), "ourselves") {
		t.Fatalf("DialConn(self) = %v, want an 'ourselves' error", err)
	}
	ar := <-accepted
	if ar.l != nil {
		ar.l.Close()
	}
}

func TestAcceptRejectsSelfAnnouncement(t *testing.T) {
	a := testConfig(t, testIDa)
	conn := &memoryConn{r: bytes.NewReader(identityLine(t, a.Self))}
	_, err := a.Accept(conn)
	if err == nil || !strings.Contains(err.Error(), "ourselves") {
		t.Fatalf("Accept(self) = %v, want an 'ourselves' error", err)
	}
}

func TestDialConnRejectsWrongDeviceID(t *testing.T) {
	a := testConfig(t, testIDa)
	b := testConfig(t, testIDb)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan linkResult, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			accepted <- linkResult{err: err}
			return
		}
		l, err := b.Accept(conn)
		accepted <- linkResult{l: l, err: err}
	}()

	conn, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	wrong := protocol.Identity{DeviceID: testIDc, ProtocolVersion: protocol.Version}
	_, err = a.DialConn(conn, wrong)
	if err == nil || !strings.Contains(err.Error(), "device id changed") {
		t.Fatalf("DialConn(wrong id) = %v, want a 'device id changed' error", err)
	}
	ar := <-accepted
	if ar.l != nil {
		ar.l.Close()
	}
}

func TestHandshakeRejectsCertificateMismatch(t *testing.T) {
	a := testConfig(t, testIDa)
	// The acceptor claims to be b but presents a certificate for c.
	certC, err := identity.LoadOrCreateCert(t.TempDir(), testIDc)
	if err != nil {
		t.Fatal(err)
	}
	b := Config{
		Self: protocol.Identity{
			DeviceID:        testIDb,
			ProtocolVersion: protocol.Version,
			TCPPort:         protocol.DefaultPort,
		},
		Cert: certC,
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan linkResult, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			accepted <- linkResult{err: err}
			return
		}
		l, err := b.Accept(conn)
		accepted <- linkResult{l: l, err: err}
	}()

	conn, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.DialConn(conn, b.Self)
	if err == nil || !strings.Contains(err.Error(), "certificate is for") {
		t.Fatalf("DialConn(mismatched cert) = %v, want a certificate error", err)
	}
	ar := <-accepted
	if ar.l != nil {
		ar.l.Close()
	}
}

func TestAcceptRejectsBadInput(t *testing.T) {
	a := testConfig(t, testIDa)
	old := a.Self
	old.ProtocolVersion = protocol.Version - 1
	badID := a.Self
	badID.DeviceID = "short"
	ping, err := protocol.New(protocol.TypePing, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"garbage", []byte("garbage\n"), ""},
		{"truncated", []byte("abc"), "read identity"},
		{"too long", []byte(strings.Repeat("x", maxIdentitySize+1)), "read identity"},
		{"old protocol", identityLine(t, old), "too old"},
		{"bad device id", identityLine(t, badID), "invalid device id"},
		{"self", identityLine(t, a.Self), "ourselves"},
		{"not identity", packetLine(t, ping), "not an identity"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.Accept(&memoryConn{r: bytes.NewReader(tc.data)})
			if err == nil {
				t.Fatal("expected an error")
			}
			if tc.want != "" && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestReadLine(t *testing.T) {
	conn := &memoryConn{r: bytes.NewReader([]byte("hello\nrest"))}
	line, err := readLine(conn, 32)
	if err != nil {
		t.Fatalf("readLine: %v", err)
	}
	if string(line) != "hello" {
		t.Fatalf("line = %q, want %q", line, "hello")
	}
	rest, _ := io.ReadAll(conn)
	if string(rest) != "rest" {
		t.Errorf("readLine consumed past the newline: rest = %q", rest)
	}

	_, err = readLine(&memoryConn{r: bytes.NewReader(bytes.Repeat([]byte("x"), 10))}, 5)
	if err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("readLine(over limit) = %v, want a 'too long' error", err)
	}

	_, err = readLine(&memoryConn{r: bytes.NewReader([]byte("abc"))}, 10)
	if !errors.Is(err, io.EOF) {
		t.Errorf("readLine(truncated) = %v, want EOF", err)
	}
}

func TestDecodeIdentity(t *testing.T) {
	valid := protocol.Identity{DeviceID: testIDa, ProtocolVersion: protocol.Version, TCPPort: protocol.DefaultPort}
	old := valid
	old.ProtocolVersion = protocol.Version - 1
	badID := valid
	badID.DeviceID = "short"
	ping, err := protocol.New(protocol.TypePing, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		line    []byte
		wantErr bool
	}{
		{"valid", identityLine(t, valid), false},
		{"old protocol", identityLine(t, old), true},
		{"bad device id", identityLine(t, badID), true},
		{"not identity", packetLine(t, ping), true},
		{"invalid json", []byte("nope\n"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, err := decodeIdentity(tc.line)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got identity %+v", id)
				}
				return
			}
			if err != nil {
				t.Fatalf("decodeIdentity: %v", err)
			}
			if id.DeviceID != valid.DeviceID {
				t.Errorf("device id = %q, want %q", id.DeviceID, valid.DeviceID)
			}
		})
	}
}

func readerLink(r io.Reader) *Link {
	return &Link{r: bufio.NewReaderSize(r, readBufferSize)}
}

// pingLineOfSize builds a valid ping packet whose wire form, newline included,
// is exactly size bytes.
func pingLineOfSize(t *testing.T, size int) []byte {
	t.Helper()
	const head = `{"id":1,"type":"kdeconnect.ping","body":{"m":"`
	const tail = `"}}` + "\n"
	if size < len(head)+len(tail) {
		t.Fatalf("size %d is too small for a ping packet", size)
	}
	wire := head + strings.Repeat("x", size-len(head)-len(tail)) + tail
	if len(wire) != size {
		t.Fatalf("built %d bytes, want %d", len(wire), size)
	}
	return []byte(wire)
}

func TestReceiveSizeBoundaries(t *testing.T) {
	const limit = 128
	atLimit := &Link{r: bufio.NewReaderSize(bytes.NewReader(pingLineOfSize(t, limit)), readBufferSize), maxPacket: limit}
	if _, err := atLimit.Receive(); err != nil {
		t.Fatalf("Receive(exactly at the limit): %v", err)
	}

	oneOver := &Link{r: bufio.NewReaderSize(bytes.NewReader(pingLineOfSize(t, limit+1)), readBufferSize), maxPacket: limit}
	if _, err := oneOver.Receive(); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("Receive(one over the limit) = %v, want a 'too large' error", err)
	}
}

func TestReceive(t *testing.T) {
	ping, err := protocol.New(protocol.TypePing, map[string]string{"message": "hi"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := readerLink(bytes.NewReader(packetLine(t, ping))).Receive()
	if err != nil {
		t.Fatalf("Receive: %v", err)
	}
	if got.Type != ping.Type || !bytes.Equal(got.Body, ping.Body) {
		t.Errorf("received %+v, want %+v", got, ping)
	}

	_, err = readerLink(bytes.NewReader([]byte("not a packet\n"))).Receive()
	if !errors.Is(err, ErrMalformed) {
		t.Errorf("Receive(malformed) = %v, want ErrMalformed", err)
	}

	_, err = readerLink(bytes.NewReader(nil)).Receive()
	if !errors.Is(err, io.EOF) {
		t.Errorf("Receive(empty) = %v, want EOF", err)
	}
}

func TestReceiveRecoversAfterMalformed(t *testing.T) {
	ping, err := protocol.New(protocol.TypePing, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	data := append([]byte("broken\n"), packetLine(t, ping)...)
	l := readerLink(bytes.NewReader(data))
	if _, err := l.Receive(); !errors.Is(err, ErrMalformed) {
		t.Fatalf("first Receive = %v, want ErrMalformed", err)
	}
	got, err := l.Receive()
	if err != nil {
		t.Fatalf("second Receive: %v", err)
	}
	if got.Type != ping.Type {
		t.Errorf("second packet type = %q, want %q", got.Type, ping.Type)
	}
}

func TestReceiveLongPacket(t *testing.T) {
	// A packet larger than the 64 KiB read buffer exercises the accumulation path.
	body := strings.Repeat("x", readBufferSize+1024)
	ping, err := protocol.New(protocol.TypePing, map[string]string{"message": body})
	if err != nil {
		t.Fatal(err)
	}
	got, err := readerLink(bytes.NewReader(packetLine(t, ping))).Receive()
	if err != nil {
		t.Fatalf("Receive(long): %v", err)
	}
	if !bytes.Equal(got.Body, ping.Body) {
		t.Errorf("long packet body differs: got %d bytes, want %d", len(got.Body), len(ping.Body))
	}
}

func TestReceiveTooLarge(t *testing.T) {
	// No newline and comfortably more than maxPacketSize bytes must be
	// rejected. The check only runs on full read-buffer chunks, so the data
	// needs one buffer beyond the limit.
	data := bytes.Repeat([]byte("a"), protocol.MaxPacketSize+readBufferSize)
	_, err := readerLink(bytes.NewReader(data)).Receive()
	if err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("Receive(oversized) = %v, want a 'too large' error", err)
	}
}

func TestSendEncodeError(t *testing.T) {
	l := &Link{}
	p := protocol.Packet{Type: protocol.TypePing, Body: json.RawMessage("{not json")}
	if err := l.Send(p); err == nil {
		t.Fatal("Send with an invalid body should fail")
	}
}

func TestClose(t *testing.T) {
	a := testConfig(t, testIDa)
	b := testConfig(t, testIDb)
	la, _ := connectPair(t, a, b)

	select {
	case <-la.Done():
		t.Fatal("Done closed before Close")
	default:
	}
	la.Close()
	select {
	case <-la.Done():
	case <-time.After(time.Second):
		t.Fatal("Done was not closed by Close")
	}
}

func TestListen(t *testing.T) {
	ln, port, err := Listen(context.Background())
	if err != nil {
		t.Skipf("no free port in the KDE Connect range: %v", err)
	}
	defer ln.Close()
	if port < protocol.DefaultPort || port > protocol.MaxPort {
		t.Fatalf("port = %d, want %d-%d", port, protocol.DefaultPort, protocol.MaxPort)
	}

	accepted := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			accepted <- err
			return
		}
		conn.Close()
		accepted <- nil
	}()
	conn, err := net.Dial("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("dial listener: %v", err)
	}
	conn.Close()
	if err := <-accepted; err != nil {
		t.Fatalf("accept: %v", err)
	}
}
