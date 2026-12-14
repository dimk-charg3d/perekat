// Package link establishes encrypted connections between devices.
//
// A link starts as plain TCP: the side that dialled sends its identity in the
// clear, then both switch to TLS with the roles inverted (the dialler is the
// TLS server) and exchange identities again over the encrypted channel.
package link

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/charg3d/perekat/internal/protocol"
)

const (
	handshakeTimeout = 10 * time.Second
	maxIdentitySize  = 8 * 1024
	readBufferSize   = 64 * 1024
	maxPacketSize    = 32 << 20

	// DefaultPingInterval is how often a peer that understands heartbeats is
	// probed. DefaultPongTimeout is how long it has to answer before the link
	// is closed.
	DefaultPingInterval = 15 * time.Second
	DefaultPongTimeout  = 10 * time.Second
)

// Config holds what this device presents to its peers.
type Config struct {
	Self protocol.Identity
	Cert tls.Certificate
	// PingInterval and PongTimeout tune dead-peer detection. Zero uses the
	// defaults; a negative PingInterval turns the heartbeat off.
	PingInterval time.Duration
	PongTimeout  time.Duration
}

// Link is an established encrypted connection to one device.
type Link struct {
	Peer protocol.Identity
	Cert *x509.Certificate
	// Dialed is set when this side opened the connection.
	Dialed bool
	// Relayed is set when the connection passes through a relay server
	// rather than going straight to the device.
	Relayed bool
	// Payload opens the side connections that carry files for this link.
	Payload PayloadTransport

	conn net.Conn
	r    *bufio.Reader
	wmu  sync.Mutex
	done chan struct{}
	once sync.Once

	// Heartbeat state. A probe is answered by the peer's link layer, so it
	// never reaches the packet handlers.
	pingInterval  time.Duration
	pongTimeout   time.Duration
	heartbeatPeer bool
	pong          chan struct{}
	hmu           sync.Mutex
	lastPing      time.Time
	rtt           time.Duration
}

// Done is closed when the link is.
func (l *Link) Done() <-chan struct{} { return l.done }

// keepAlive notices a peer that vanished (a laptop that left the network)
// within about twenty seconds, so a link through the relay can replace it.
var keepAlive = net.KeepAliveConfig{Enable: true, Idle: 10 * time.Second, Interval: 3 * time.Second, Count: 3}

// Listen opens the first free TCP port of the KDE Connect range.
func Listen(ctx context.Context) (net.Listener, int, error) {
	lc := net.ListenConfig{KeepAliveConfig: keepAlive}
	var lastErr error
	for port := protocol.DefaultPort; port <= protocol.MaxPort; port++ {
		ln, err := lc.Listen(ctx, "tcp4", ":"+strconv.Itoa(port))
		if err == nil {
			return ln, port, nil
		}
		lastErr = err
	}
	return nil, 0, fmt.Errorf("no free port in %d-%d: %w", protocol.DefaultPort, protocol.MaxPort, lastErr)
}

// Dial connects to a device that announced itself and expects it to prove the
// same device id over the encrypted channel.
func (c Config) Dial(ctx context.Context, ip net.IP, announced protocol.Identity) (*Link, error) {
	d := net.Dialer{Timeout: handshakeTimeout, KeepAliveConfig: keepAlive}
	conn, err := d.DialContext(ctx, "tcp4", net.JoinHostPort(ip.String(), strconv.Itoa(announced.TCPPort)))
	if err != nil {
		return nil, err
	}
	return c.DialConn(conn, announced)
}

// DialConn runs the dialling side of the handshake over an open connection.
func (c Config) DialConn(conn net.Conn, announced protocol.Identity) (*Link, error) {
	conn.SetDeadline(time.Now().Add(handshakeTimeout))
	if err := c.writeIdentity(conn); err != nil {
		conn.Close()
		return nil, err
	}
	tc := tls.Server(conn, &tls.Config{
		Certificates: []tls.Certificate{c.Cert},
		ClientAuth:   tls.RequireAnyClientCert,
		MinVersion:   tls.VersionTLS12,
	})
	l, err := c.secure(tc, announced.DeviceID)
	if err != nil {
		return nil, err
	}
	l.Dialed = true
	return l, nil
}

// Accept completes the handshake on a connection opened by another device.
func (c Config) Accept(conn net.Conn) (*Link, error) {
	conn.SetDeadline(time.Now().Add(handshakeTimeout))
	line, err := readLine(conn, maxIdentitySize)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("read identity: %w", err)
	}
	plain, err := decodeIdentity(line)
	if err != nil {
		conn.Close()
		return nil, err
	}
	// Trust comes from pinning the certificate at pairing time, not from a CA.
	tc := tls.Client(conn, &tls.Config{
		Certificates:       []tls.Certificate{c.Cert},
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS12,
	})
	return c.secure(tc, plain.DeviceID)
}

func (c Config) secure(tc *tls.Conn, expectID string) (*Link, error) {
	fail := func(err error) (*Link, error) {
		tc.Close()
		return nil, err
	}
	if expectID == c.Self.DeviceID {
		return fail(errors.New("connection from ourselves"))
	}
	if err := tc.Handshake(); err != nil {
		return fail(fmt.Errorf("tls handshake: %w", err))
	}
	if err := c.writeIdentity(tc); err != nil {
		return fail(err)
	}
	r := bufio.NewReaderSize(tc, readBufferSize)
	line, err := r.ReadSlice('\n')
	if err != nil {
		return fail(fmt.Errorf("read secure identity: %w", err))
	}
	peer, err := decodeIdentity(line)
	if err != nil {
		return fail(err)
	}
	if peer.DeviceID != expectID {
		return fail(fmt.Errorf("device id changed during handshake: %s, then %s", expectID, peer.DeviceID))
	}
	certs := tc.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return fail(errors.New("peer sent no certificate"))
	}
	if certs[0].Subject.CommonName != peer.DeviceID {
		return fail(fmt.Errorf("certificate is for %q, not %s", certs[0].Subject.CommonName, peer.DeviceID))
	}
	tc.SetDeadline(time.Time{})
	ping, pong := c.PingInterval, c.PongTimeout
	if ping == 0 {
		ping = DefaultPingInterval
	}
	if pong <= 0 {
		pong = DefaultPongTimeout
	}
	l := &Link{
		Peer:          peer,
		Cert:          certs[0],
		conn:          tc,
		r:             r,
		done:          make(chan struct{}),
		pingInterval:  ping,
		pongTimeout:   pong,
		heartbeatPeer: acceptsType(peer, protocol.TypeHeartbeat),
		pong:          make(chan struct{}, 1),
	}
	l.Payload = directPayload{l}
	l.startHeartbeat()
	return l, nil
}

// acceptsType reports whether the identity says it handles a packet type.
func acceptsType(id protocol.Identity, typ string) bool {
	for _, t := range id.IncomingCapabilities {
		if t == typ {
			return true
		}
	}
	return false
}

func (c Config) writeIdentity(conn net.Conn) error {
	p, err := protocol.New(protocol.TypeIdentity, c.Self)
	if err != nil {
		return err
	}
	wire, err := p.Encode()
	if err != nil {
		return err
	}
	_, err = conn.Write(wire)
	return err
}

func decodeIdentity(line []byte) (protocol.Identity, error) {
	p, err := protocol.Decode(line)
	if err != nil {
		return protocol.Identity{}, err
	}
	id, err := p.Identity()
	if err != nil {
		return protocol.Identity{}, err
	}
	if id.ProtocolVersion < protocol.Version {
		return protocol.Identity{}, fmt.Errorf("protocol version %d is too old", id.ProtocolVersion)
	}
	return id, nil
}

// readLine reads up to a newline one byte at a time, so nothing past it is
// consumed before the connection is handed to TLS.
func readLine(conn net.Conn, limit int) ([]byte, error) {
	var line []byte
	b := make([]byte, 1)
	for len(line) < limit {
		if _, err := conn.Read(b); err != nil {
			return nil, err
		}
		if b[0] == '\n' {
			return line, nil
		}
		line = append(line, b[0])
	}
	return nil, errors.New("line too long")
}

// Send writes one packet. It is safe for concurrent use.
func (l *Link) Send(p protocol.Packet) error {
	wire, err := p.Encode()
	if err != nil {
		return err
	}
	l.wmu.Lock()
	defer l.wmu.Unlock()
	_, err = l.conn.Write(wire)
	return err
}

// SetWriteDeadline sets the deadline for future writes, or clears it when t is
// the zero time. It takes the write mutex so it cannot race a Send.
func (l *Link) SetWriteDeadline(t time.Time) error {
	l.wmu.Lock()
	defer l.wmu.Unlock()
	return l.conn.SetWriteDeadline(t)
}

// ErrMalformed is returned by Receive for a packet that cannot be parsed. The
// link stays usable.
var ErrMalformed = errors.New("malformed packet")

// Receive blocks until the next packet arrives. Heartbeat probes and answers
// are handled here and never returned.
func (l *Link) Receive() (protocol.Packet, error) {
	for {
		p, err := l.receive()
		if err != nil {
			return protocol.Packet{}, err
		}
		if p.Type == protocol.TypeHeartbeat {
			l.handleHeartbeat(p)
			continue
		}
		return p, nil
	}
}

func (l *Link) receive() (protocol.Packet, error) {
	var long []byte
	for {
		chunk, err := l.r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(long)+len(chunk) > maxPacketSize {
				return protocol.Packet{}, errors.New("packet too large")
			}
			long = append(long, chunk...)
			continue
		}
		if err != nil {
			return protocol.Packet{}, err
		}
		if long != nil {
			chunk = append(long, chunk...)
		}
		p, err := protocol.Decode(chunk)
		if err != nil {
			return protocol.Packet{}, fmt.Errorf("%w: %v", ErrMalformed, err)
		}
		return p, nil
	}
}

// handleHeartbeat answers a probe or records the answer to ours.
func (l *Link) handleHeartbeat(p protocol.Packet) {
	var hb protocol.Heartbeat
	if err := json.Unmarshal(p.Body, &hb); err != nil {
		return
	}
	if hb.Reply {
		select {
		case l.pong <- struct{}{}:
		default:
		}
		return
	}
	if answer, err := protocol.New(protocol.TypeHeartbeat, protocol.Heartbeat{ID: hb.ID, Reply: true}); err == nil {
		_ = l.send(answer, l.pongTimeout)
	}
}

// startHeartbeat begins probing the peer. Probes only close the link when the
// peer advertised that it answers them (or the write itself fails): a KDE
// Connect device is silent by design and must not be dropped for it.
func (l *Link) startHeartbeat() {
	if l.pingInterval <= 0 {
		return
	}
	go l.heartbeat()
}

func (l *Link) heartbeat() {
	t := time.NewTicker(l.pingInterval)
	defer t.Stop()
	for {
		select {
		case <-l.done:
			return
		case <-t.C:
		}
		if err := l.probe(); err != nil {
			l.Close()
			return
		}
	}
}

func (l *Link) probe() error {
	// A stale answer from a previous probe must not count for this one.
	select {
	case <-l.pong:
	default:
	}
	p, err := protocol.New(protocol.TypeHeartbeat, protocol.Heartbeat{ID: time.Now().UnixNano()})
	if err != nil {
		return err
	}
	l.hmu.Lock()
	l.lastPing = time.Now()
	l.hmu.Unlock()
	if err := l.send(p, l.pongTimeout); err != nil {
		return err
	}
	if !l.heartbeatPeer {
		return nil
	}
	select {
	case <-l.pong:
		l.hmu.Lock()
		l.rtt = time.Since(l.lastPing)
		l.hmu.Unlock()
		return nil
	case <-time.After(l.pongTimeout):
		return fmt.Errorf("peer did not answer a heartbeat within %s", l.pongTimeout)
	case <-l.done:
		return nil
	}
}

// RTT is the round-trip time of the last answered heartbeat, or zero before
// the first answer.
func (l *Link) RTT() time.Duration {
	l.hmu.Lock()
	defer l.hmu.Unlock()
	return l.rtt
}

// send writes a packet with a write deadline, so a dead peer cannot hold the
// write mutex forever.
func (l *Link) send(p protocol.Packet, timeout time.Duration) error {
	wire, err := p.Encode()
	if err != nil {
		return err
	}
	l.wmu.Lock()
	defer l.wmu.Unlock()
	if timeout > 0 {
		_ = l.conn.SetWriteDeadline(time.Now().Add(timeout))
		defer l.conn.SetWriteDeadline(time.Time{})
	}
	_, err = l.conn.Write(wire)
	return err
}

// RemoteIP returns the address the link is connected to: the peer itself, or
// the relay server for a relayed link.
func (l *Link) RemoteIP() net.IP {
	if addr, ok := l.conn.RemoteAddr().(*net.TCPAddr); ok {
		return addr.IP
	}
	return nil
}

func (l *Link) Close() error {
	l.once.Do(func() { close(l.done) })
	return l.conn.Close()
}
