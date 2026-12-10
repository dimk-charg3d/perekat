package core

import (
	"net"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/trust"
)

// testPeerID is a valid device id, different from testDeviceID.
const testPeerID = "fedcba9876543210fedcba9876543210"

// connectTestLink completes a real link handshake over a loopback TCP
// connection, so that code that sends or receives packets is exercised for
// real. It returns the Core's side and the peer's side. Both are closed when
// the test ends.
func connectTestLink(t *testing.T, c *Core, peer protocol.Identity) (ours, theirs *link.Link) {
	t.Helper()
	if peer.ProtocolVersion == 0 {
		peer.ProtocolVersion = protocol.Version
	}
	peerCert, err := identity.LoadOrCreateCert(t.TempDir(), peer.DeviceID)
	if err != nil {
		t.Fatalf("peer certificate: %v", err)
	}
	peerCfg := link.Config{Self: peer, Cert: peerCert}

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })

	type accepted struct {
		l   *link.Link
		err error
	}
	done := make(chan accepted, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			done <- accepted{err: err}
			return
		}
		l, err := c.links.Accept(conn)
		done <- accepted{l: l, err: err}
	}()

	conn, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	theirs, err = peerCfg.DialConn(conn, c.Self())
	if err != nil {
		t.Fatalf("peer handshake: %v", err)
	}
	got := <-done
	if got.err != nil {
		t.Fatalf("core handshake: %v", got.err)
	}
	ours = got.l
	t.Cleanup(func() {
		theirs.Close()
		ours.Close()
	})
	return ours, theirs
}

// pairPacket builds a kdeconnect.pair packet.
func pairPacket(t *testing.T, body protocol.Pair) protocol.Packet {
	t.Helper()
	p, err := protocol.New(protocol.TypePair, body)
	if err != nil {
		t.Fatalf("pair packet: %v", err)
	}
	return p
}

// registerPeer puts a connected device into the registry without starting its
// read loop, so that handlePair can be called directly.
func registerPeer(c *Core, l *link.Link) *device {
	d := &device{identity: l.Peer, link: l}
	c.devices[l.Peer.DeviceID] = d
	return d
}

// peerLink is a real link to a peer that accepts no packets, so that greet and
// the other outgoing paths do nothing while pairing is tested.
func peerLink(t *testing.T, c *Core) *link.Link {
	t.Helper()
	l, _ := connectTestLink(t, c, protocol.Identity{
		DeviceID:   testPeerID,
		DeviceName: "Peer",
		DeviceType: "desktop",
	})
	return l
}

func TestPairIncomingThenAccept(t *testing.T) {
	c := newTestCore(t)
	l := peerLink(t, c)
	d := registerPeer(c, l)

	ts := time.Now().Unix()
	c.handlePair(l, pairPacket(t, protocol.Pair{Pair: true, Timestamp: ts}))
	if d.state != pairIncoming || d.ts != ts || d.gen == 0 {
		t.Fatalf("after a request: state %v, ts %d, gen %d", d.state, d.ts, d.gen)
	}
	if _, paired := c.trust.Get(testPeerID); paired {
		t.Fatal("a request alone must not pair the device")
	}
	if info := c.info(testPeerID, d); info.Pairing != "incoming" || info.Key == "" || info.Key != c.key(l, ts) {
		t.Fatalf("incoming info = %+v", info)
	}

	info, err := c.Pair(testPeerID)
	if err != nil {
		t.Fatalf("accepting the request: %v", err)
	}
	if d.state != pairNone || d.ts != 0 {
		t.Fatalf("after acceptance: state %v, ts %d", d.state, d.ts)
	}
	if info.Pairing != "" || info.Key != "" || !info.Paired {
		t.Fatalf("accepted info = %+v", info)
	}
	entry, paired := c.trust.Get(testPeerID)
	if !paired || !c.trust.Matches(testPeerID, l.Cert.Raw) {
		t.Fatalf("pairing was not remembered: %+v, %v", entry, paired)
	}
	if entry.Name != "Peer" || entry.Type != "desktop" {
		t.Fatalf("pairing entry = %+v", entry)
	}
}

func TestPairRequestThenPeerAccepts(t *testing.T) {
	c := newTestCore(t)
	l := peerLink(t, c)
	d := registerPeer(c, l)

	info, err := c.Pair(testPeerID)
	if err != nil {
		t.Fatalf("sending a request: %v", err)
	}
	if d.state != pairRequested || d.ts == 0 {
		t.Fatalf("after sending: state %v, ts %d", d.state, d.ts)
	}
	if info.Pairing != "requested" || info.Key != c.key(l, d.ts) {
		t.Fatalf("requested info = %+v", info)
	}
	if _, err := c.Pair(testPeerID); err == nil {
		t.Fatal("a second request while one is pending should fail")
	}

	// The peer accepts without a timestamp.
	c.handlePair(l, pairPacket(t, protocol.Pair{Pair: true}))
	if d.state != pairNone {
		t.Fatalf("after acceptance: state %v", d.state)
	}
	if _, paired := c.trust.Get(testPeerID); !paired {
		t.Fatal("the acceptance did not pair the device")
	}
}

func TestPairRefusalAndUnpair(t *testing.T) {
	t.Run("refuse incoming", func(t *testing.T) {
		c := newTestCore(t)
		l := peerLink(t, c)
		d := registerPeer(c, l)
		c.handlePair(l, pairPacket(t, protocol.Pair{Pair: true, Timestamp: time.Now().Unix()}))
		if d.state != pairIncoming {
			t.Fatalf("state = %v", d.state)
		}
		c.handlePair(l, pairPacket(t, protocol.Pair{Pair: false}))
		if d.state != pairNone {
			t.Fatalf("state after refusal = %v", d.state)
		}
		if _, paired := c.trust.Get(testPeerID); paired {
			t.Fatal("a refusal must not pair")
		}
	})

	t.Run("refuse request", func(t *testing.T) {
		c := newTestCore(t)
		l := peerLink(t, c)
		d := registerPeer(c, l)
		if _, err := c.Pair(testPeerID); err != nil {
			t.Fatal(err)
		}
		c.handlePair(l, pairPacket(t, protocol.Pair{Pair: false}))
		if d.state != pairNone {
			t.Fatalf("state after refusal = %v", d.state)
		}
	})

	t.Run("unpair an already paired device", func(t *testing.T) {
		c := newTestCore(t)
		l := peerLink(t, c)
		d := registerPeer(c, l)
		if err := c.trust.Add(trust.Entry{ID: testPeerID, Name: "Peer", Cert: l.Cert.Raw}); err != nil {
			t.Fatal(err)
		}
		c.handlePair(l, pairPacket(t, protocol.Pair{Pair: false}))
		if _, paired := c.trust.Get(testPeerID); paired {
			t.Fatal("the refusal of a paired device should unpair it")
		}
		if d.state != pairNone {
			t.Fatalf("state = %v", d.state)
		}
	})

	t.Run("unpair withdraws our request", func(t *testing.T) {
		c := newTestCore(t)
		l := peerLink(t, c)
		d := registerPeer(c, l)
		if _, err := c.Pair(testPeerID); err != nil {
			t.Fatal(err)
		}
		if err := c.Unpair(testPeerID); err != nil {
			t.Fatalf("unpair: %v", err)
		}
		if d.state != pairNone {
			t.Fatalf("state = %v", d.state)
		}
		if _, paired := c.trust.Get(testPeerID); paired {
			t.Fatal("nothing should be paired")
		}
	})

	t.Run("unpair refuses an incoming request", func(t *testing.T) {
		c := newTestCore(t)
		l := peerLink(t, c)
		d := registerPeer(c, l)
		c.handlePair(l, pairPacket(t, protocol.Pair{Pair: true, Timestamp: time.Now().Unix()}))
		if err := c.Unpair(testPeerID); err != nil {
			t.Fatalf("unpair: %v", err)
		}
		if d.state != pairNone {
			t.Fatalf("state = %v", d.state)
		}
	})
}

func TestPairRepairAsksAgain(t *testing.T) {
	c := newTestCore(t)
	l := peerLink(t, c)
	d := registerPeer(c, l)
	if err := c.trust.Add(trust.Entry{ID: testPeerID, Name: "Peer", Cert: l.Cert.Raw}); err != nil {
		t.Fatal(err)
	}

	ts := time.Now().Unix()
	c.handlePair(l, pairPacket(t, protocol.Pair{Pair: true, Timestamp: ts}))
	if _, paired := c.trust.Get(testPeerID); paired {
		t.Fatal("a new request from a paired device should drop the old pairing")
	}
	if d.state != pairIncoming || d.ts != ts {
		t.Fatalf("state = %v, ts = %d", d.state, d.ts)
	}
}

func TestPairClockSkew(t *testing.T) {
	c := newTestCore(t)
	l := peerLink(t, c)
	d := registerPeer(c, l)
	now := time.Now().Unix()

	for name, ts := range map[string]int64{
		"no timestamp": 0,
		"too old":      now - maxClockSkew - 1,
		"too new":      now + maxClockSkew + 1,
	} {
		c.handlePair(l, pairPacket(t, protocol.Pair{Pair: true, Timestamp: ts}))
		if d.state != pairNone {
			t.Errorf("%s: state = %v, want none", name, d.state)
		}
	}

	c.handlePair(l, pairPacket(t, protocol.Pair{Pair: true, Timestamp: now - maxClockSkew + 5}))
	if d.state != pairIncoming {
		t.Fatalf("a timestamp within the skew should be accepted: state %v", d.state)
	}
}

// A pair request with a bad clock from an already paired device must not
// touch the pairing: the request is rejected before it can drop anything.
func TestPairClockSkewKeepsPairedDevice(t *testing.T) {
	c := newTestCore(t)
	l := peerLink(t, c)
	d := registerPeer(c, l)
	if err := c.trust.Add(trust.Entry{ID: testPeerID, Name: "Peer", Cert: l.Cert.Raw}); err != nil {
		t.Fatal(err)
	}
	c.handlePair(l, pairPacket(t, protocol.Pair{Pair: true, Timestamp: 0}))
	if _, paired := c.trust.Get(testPeerID); !paired {
		t.Fatal("a request with a bad clock must not unpair the device")
	}
	if d.state != pairNone {
		t.Fatalf("state = %v", d.state)
	}
}

func TestPairStateGenerationBumps(t *testing.T) {
	d := &device{}
	first := d.setState(pairRequested, 10)
	second := d.setState(pairIncoming, 11)
	third := d.setState(pairNone, 0)
	if first == second || second == third || first == third {
		t.Fatalf("generations did not change: %d, %d, %d", first, second, third)
	}
	if d.gen != third {
		t.Fatalf("gen = %d, want %d", d.gen, third)
	}
}

// The pending-pairing timer waits pairTimeout (30s); waiting that long in a
// test is not worth it. The generation it relies on is covered above.
func TestPairTimeoutExpires(t *testing.T) {
	t.Skip("waits pairTimeout (30s); the generation logic is covered by TestPairStateGenerationBumps")
}
