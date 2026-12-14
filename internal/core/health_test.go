package core

import (
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/trust"
)

func TestDeviceHealthConnected(t *testing.T) {
	c := newTestCore(t)
	clearFakeLinks(t, c)
	const id = "peer-1"
	l := testLink(t, c, id, "Peer", "desktop")
	l.Relayed = true
	l.Peer.IncomingCapabilities = []string{protocol.TypeStream}
	d := &device{
		identity:    l.Peer,
		link:        l,
		connectedAt: time.Now().Add(-90 * time.Second),
		reconnects:  3,
		lastError:   "previous link timed out",
		caps:        PeerCaps{Features: map[string]int{"stream": 1}},
	}
	c.devices[id] = d

	info := c.info(id, d)
	if info.Health == nil {
		t.Fatal("a connected device should have health telemetry")
	}
	h := info.Health
	if h.Transport != "relay" {
		t.Errorf("transport = %q, want relay", h.Transport)
	}
	if h.UptimeSec < 89 {
		t.Errorf("uptime = %d, want at least 89", h.UptimeSec)
	}
	if h.Reconnects != 3 {
		t.Errorf("reconnects = %d, want 3", h.Reconnects)
	}
	if !h.Streams {
		t.Error("a peer with the stream feature should report stream support")
	}
	if h.LastError != "previous link timed out" {
		t.Errorf("last error = %q", h.LastError)
	}

	// A direct link is reported as lan.
	l.Relayed = false
	if h := c.info(id, d).Health; h.Transport != "lan" {
		t.Errorf("transport = %q, want lan", h.Transport)
	}
}

func TestDeviceHealthOffline(t *testing.T) {
	c := newTestCore(t)
	const id = "peer-offline"
	l := testLink(t, c, id, "Peer", "desktop")
	if err := c.trust.Add(trust.Entry{ID: id, Name: "Peer", Type: "desktop", Cert: l.Cert.Raw}); err != nil {
		t.Fatal(err)
	}
	c.devices[id] = &device{identity: l.Peer, reconnects: 2, lastError: "connection reset"}

	list := c.Devices()
	if len(list) != 1 {
		t.Fatalf("devices = %+v, want one offline device", list)
	}
	h := list[0].Health
	if h == nil || h.Transport != "offline" {
		t.Fatalf("health = %+v, want offline", h)
	}
	if h.Reconnects != 2 || h.LastError != "connection reset" {
		t.Errorf("offline health lost the counters: %+v", h)
	}
}

func TestAttachCountsReconnects(t *testing.T) {
	c := newTestCore(t)
	peer := protocol.Identity{
		DeviceID:             testPeerID,
		DeviceName:           "Peer",
		DeviceType:           "desktop",
		ProtocolVersion:      protocol.Version,
		IncomingCapabilities: []string{protocol.TypePeer},
	}
	first, _ := connectTestLink(t, c, peer)
	c.attach(first)
	c.mu.Lock()
	if got := c.devices[testPeerID].reconnects; got != 0 {
		c.mu.Unlock()
		t.Fatalf("first connection counted %d reconnects", got)
	}
	c.mu.Unlock()

	first.Close()
	second, _ := connectTestLink(t, c, peer)
	c.attach(second)
	c.mu.Lock()
	got := c.devices[testPeerID].reconnects
	c.mu.Unlock()
	if got != 1 {
		t.Fatalf("reconnects = %d, want 1", got)
	}
}
