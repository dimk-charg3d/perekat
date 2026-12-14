package relay

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	mrand "math/rand/v2"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
)

const (
	dialTimeout  = 10 * time.Second
	awaitTimeout = sessionTimeout + dialTimeout
	// openWait is how long a stream another device asked for may take.
	openWait = 30 * time.Second
)

// Client keeps a device connected to a relay server.
type Client struct {
	Config Config
	Self   protocol.Identity
	Log    *slog.Logger
	// OnOnline is called for every device reachable through the server:
	// those already there when we connect and those that arrive later.
	OnOnline func(protocol.Identity)
	// OnIncoming is called with a stream another device opened to us.
	OnIncoming func(from, label string, conn net.Conn)

	// DialTimeout, AwaitTimeout and OpenWait bound the network waits; zero
	// uses the defaults. They exist so a hung relay cannot block the daemon.
	DialTimeout  time.Duration
	AwaitTimeout time.Duration
	OpenWait     time.Duration

	mu         sync.Mutex
	connected  bool
	peers      map[string]protocol.Identity
	expected   map[string]chan net.Conn
	latency    time.Duration
	reconnects int
	lastErr    error
	lastErrAt  time.Time
}

// Status is a snapshot of the relay connection for diagnostics.
type Status struct {
	Connected   bool          `json:"connected"`
	Peers       int           `json:"peers"`
	Latency     time.Duration `json:"latency,omitempty"`
	Reconnects  int           `json:"reconnects,omitempty"`
	LastError   string        `json:"lastError,omitempty"`
	LastErrorAt time.Time     `json:"lastErrorAt,omitempty"`
}

func (c *Client) dialTimeout() time.Duration {
	if c.DialTimeout > 0 {
		return c.DialTimeout
	}
	return dialTimeout
}

func (c *Client) awaitTimeout() time.Duration {
	if c.AwaitTimeout > 0 {
		return c.AwaitTimeout
	}
	return awaitTimeout
}

func (c *Client) openWait() time.Duration {
	if c.OpenWait > 0 {
		return c.OpenWait
	}
	return openWait
}

// Status reports the relay connection and the last failure.
func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := Status{
		Connected:  c.connected,
		Peers:      len(c.peers),
		Latency:    c.latency,
		Reconnects: c.reconnects,
	}
	if c.lastErr != nil {
		st.LastError = c.lastErr.Error()
		st.LastErrorAt = c.lastErrAt
	}
	return st
}

// noteError records a failed session or stream.
func (c *Client) noteError(err error) {
	if err == nil {
		return
	}
	c.mu.Lock()
	c.lastErr, c.lastErrAt = err, time.Now()
	c.mu.Unlock()
}

// Run stays connected to the server, reconnecting as needed, until ctx is cancelled.
func (c *Client) Run(ctx context.Context) {
	var delay time.Duration
	for ctx.Err() == nil {
		started := time.Now()
		err := c.session(ctx)
		c.mu.Lock()
		c.connected, c.peers = false, nil
		if ctx.Err() == nil {
			c.reconnects++
			if err != nil {
				c.lastErr, c.lastErrAt = err, time.Now()
			}
		}
		c.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		c.Log.Warn("relay connection lost", "server", c.Config.Host, "err", err)
		if time.Since(started) > time.Minute {
			delay = time.Second
		}
		if delay == 0 {
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(jittered(delay)):
		}
		delay = min(delay*2, 30*time.Second)
	}
}

// jittered spreads a delay over [d/2, d), so reconnecting devices do not
// hammer a relay that is coming back.
func jittered(d time.Duration) time.Duration {
	half := d / 2
	return half + time.Duration(mrand.Int64N(int64(half)+1))
}

// dial opens an authenticated connection and sends the first message.
func (c *Client) dial(ctx context.Context, first message) (net.Conn, error) {
	d := tls.Dialer{
		NetDialer: &net.Dialer{Timeout: c.dialTimeout()},
		Config: &tls.Config{
			MinVersion: tls.VersionTLS12,
			// The server's certificate is self-signed; it is recognised by
			// its fingerprint instead of by a certificate authority.
			InsecureSkipVerify: true,
			VerifyPeerCertificate: func(certs [][]byte, _ [][]*x509.Certificate) error {
				if len(certs) == 0 || Fingerprint(certs[0]) != c.Config.Fingerprint {
					return errors.New("this is not the relay server that was set up")
				}
				return nil
			},
		},
	}
	conn, err := d.DialContext(ctx, "tcp", c.Config.addr())
	if err != nil {
		return nil, err
	}
	first.Key = c.Config.Key
	conn.SetDeadline(time.Now().Add(c.dialTimeout()))
	if err := writeMessage(conn, first); err != nil {
		conn.Close()
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	return conn, nil
}

func (c *Client) session(ctx context.Context) error {
	started := time.Now()
	conn, err := c.dial(ctx, message{Op: "hello", Identity: &c.Self})
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	go func() {
		t := time.NewTicker(pingInterval)
		defer t.Stop()
		for range t.C {
			conn.SetWriteDeadline(time.Now().Add(c.dialTimeout()))
			if writeMessage(conn, message{Op: "ping"}) != nil {
				conn.Close()
				return
			}
		}
	}()

	for {
		m, err := readMessage(conn)
		if err != nil {
			return err
		}
		switch m.Op {
		case "peers":
			c.mu.Lock()
			c.connected = true
			c.latency = time.Since(started)
			c.peers = map[string]protocol.Identity{}
			for _, p := range m.Peers {
				c.peers[p.DeviceID] = p
			}
			c.mu.Unlock()
			c.Log.Info("connected to relay", "server", c.Config.Host, "devices", len(m.Peers))
			for _, p := range m.Peers {
				go c.OnOnline(p)
			}
		case "online":
			if m.Identity != nil {
				c.mu.Lock()
				c.peers[m.Identity.DeviceID] = *m.Identity
				c.mu.Unlock()
				go c.OnOnline(*m.Identity)
			}
		case "offline":
			c.mu.Lock()
			delete(c.peers, m.ID)
			c.mu.Unlock()
		case "incoming":
			go c.accept(ctx, m)
		}
	}
}

// accept opens our end of a stream another device asked for.
func (c *Client) accept(ctx context.Context, m message) {
	conn, err := c.dial(ctx, message{Op: "accept", Session: m.Session})
	if err == nil {
		err = c.awaitOK(conn)
	}
	if err != nil {
		c.noteError(err)
		c.Log.Debug("relay stream failed", "from", m.From, "err", err)
		return
	}
	c.mu.Lock()
	waiting := c.expected[m.From+"\x00"+m.Label]
	delete(c.expected, m.From+"\x00"+m.Label)
	c.mu.Unlock()
	if waiting != nil {
		waiting <- conn
		return
	}
	c.OnIncoming(m.From, m.Label, conn)
}

func (c *Client) awaitOK(conn net.Conn) error {
	conn.SetDeadline(time.Now().Add(c.awaitTimeout()))
	reply, err := readMessage(conn)
	conn.SetDeadline(time.Time{})
	if err == nil && reply.Op != "ok" {
		err = errors.New(reply.Error)
	}
	if err != nil {
		conn.Close()
	}
	return err
}

// Probe checks that the server is reachable and accepts the key, without
// announcing this device.
func (c *Client) Probe(ctx context.Context) error {
	conn, err := c.dial(ctx, message{Op: "probe"})
	if err != nil {
		return err
	}
	defer conn.Close()
	started := time.Now()
	err = c.awaitOK(conn)
	c.mu.Lock()
	if err == nil {
		c.latency = time.Since(started)
	}
	if err != nil {
		c.lastErr, c.lastErrAt = err, time.Now()
	}
	c.mu.Unlock()
	return err
}

// Open asks the server for a stream to another device.
func (c *Client) Open(ctx context.Context, to, label string) (net.Conn, error) {
	conn, err := c.dial(ctx, message{Op: "connect", From: c.Self.DeviceID, To: to, Label: label})
	if err != nil {
		c.noteError(err)
		return nil, err
	}
	if err := c.awaitOK(conn); err != nil {
		c.noteError(err)
		return nil, fmt.Errorf("relay: %w", err)
	}
	return conn, nil
}

// expect arranges for the next stream with this label from a device to be
// returned by wait instead of going to OnIncoming.
func (c *Client) expect(from, label string) (wait func() (net.Conn, error), cancel func()) {
	key := from + "\x00" + label
	arrived := make(chan net.Conn, 1)
	c.mu.Lock()
	if c.expected == nil {
		c.expected = map[string]chan net.Conn{}
	}
	c.expected[key] = arrived
	c.mu.Unlock()

	cancel = func() {
		c.mu.Lock()
		if c.expected[key] == arrived {
			delete(c.expected, key)
		}
		c.mu.Unlock()
	}
	wait = func() (net.Conn, error) {
		defer cancel()
		select {
		case conn := <-arrived:
			return conn, nil
		case <-time.After(c.openWait()):
			return nil, errors.New("timed out")
		}
	}
	return wait, cancel
}

// Connected reports whether the control connection is up.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

// Peers lists the devices currently reachable through the server.
func (c *Client) Peers() []protocol.Identity {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]protocol.Identity, 0, len(c.peers))
	for _, p := range c.peers {
		out = append(out, p)
	}
	return out
}

// Payload returns the transport that carries a relayed link's payloads
// through the server.
func (c *Client) Payload(peer string) link.PayloadTransport {
	return relayPayload{c, peer}
}

type relayPayload struct {
	c    *Client
	peer string
}

func payloadLabel(id int) string { return "payload:" + strconv.Itoa(id) }

func (p relayPayload) Offer() (int, func() (net.Conn, error), func(), error) {
	var raw [4]byte
	rand.Read(raw[:])
	id := int(binary.BigEndian.Uint32(raw[:]) >> 1)
	wait, cancel := p.c.expect(p.peer, payloadLabel(id))
	return id, wait, cancel, nil
}

func (p relayPayload) Open(ctx context.Context, id int) (net.Conn, error) {
	return p.c.Open(ctx, p.peer, payloadLabel(id))
}
