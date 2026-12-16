package core

import (
	"net"
	"testing"

	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/trust"
)

// TestInfoMapping locks the fields DeviceInfo gets from a device and from the
// trust store, including the capability-derived flags that only apply to a
// paired device.
func TestInfoMapping(t *testing.T) {
	c := newTestCore(t)
	clearFakeLinks(t, c)

	id := "peer-1"
	l := testLink(t, c, id, "Peer", "desktop")
	l.Relayed = true
	d := &device{
		identity: protocol.Identity{
			DeviceID:             id,
			DeviceName:           "Peer",
			DeviceType:           "desktop",
			IncomingCapabilities: []string{protocol.TypePeer, protocol.TypeInput, protocol.TypeFSRequest, protocol.TypeRing, protocol.TypeLock},
		},
		addr:     net.ParseIP("10.0.0.5"),
		link:     l,
		commands: []Command{{Key: "lock", Name: "Lock", Command: "loginctl lock-session"}},
		battery:  &Battery{Charge: 80, Charging: true},
		office:   true,
		shares:   []Share{{Name: "Docs", Path: "/docs"}},
	}
	c.devices[id] = d
	if err := c.trust.Add(trust.Entry{ID: id, Name: "Peer", Type: "desktop", Cert: l.Cert.Raw}); err != nil {
		t.Fatal(err)
	}
	c.settingsMu.Lock()
	c.stored.Main = id
	c.settingsMu.Unlock()

	info := c.info(id, d)
	if info.ID != id || info.Name != "Peer" || info.Type != "desktop" {
		t.Fatalf("identity fields = %+v", info)
	}
	if info.Addr != "10.0.0.5" || !info.Connected || !info.Paired {
		t.Fatalf("connection fields = %+v", info)
	}
	if !info.Relayed || info.Foreign {
		t.Fatalf("transport fields = %+v", info)
	}
	if !info.CanRemote || !info.CanBrowse || !info.CanRing || !info.CanLock {
		t.Fatalf("capability flags = %+v", info)
	}
	if !info.Main {
		t.Fatal("the device chosen as main should be marked")
	}
	if info.Battery == nil || info.Battery.Charge != 80 || len(info.Commands) != 1 || len(info.Shares) != 1 || !info.CanConvert {
		t.Fatalf("device payload = %+v", info)
	}
	if info.Pairing != "" || info.Key != "" || info.Remote {
		t.Fatalf("pairing/remote fields = %+v", info)
	}

	// Without a pairing the capability flags are off even when listed.
	if err := c.trust.Remove(id); err != nil {
		t.Fatal(err)
	}
	info = c.info(id, d)
	if info.Paired || info.CanRemote || info.CanBrowse || info.CanRing || info.CanLock {
		t.Fatalf("unpaired device = %+v", info)
	}

	// A device that does not list perekat.peer is foreign.
	d.identity.IncomingCapabilities = []string{protocol.TypeInput}
	if info := c.info(id, d); !info.Foreign {
		t.Fatal("a device without perekat.peer should be foreign")
	}
}

func TestInfoPairingFields(t *testing.T) {
	c := newTestCore(t)
	clearFakeLinks(t, c)
	id := "peer-1"
	l := testLink(t, c, id, "Peer", "desktop")
	d := &device{identity: l.Peer, link: l}

	const ts = 1700000000
	d.pairCert = l.Cert
	d.setState(pairRequested, ts)
	info := c.info(id, d)
	if info.Pairing != "requested" || info.Key != c.key(l.Cert, ts) {
		t.Fatalf("requested info = %+v", info)
	}

	d.setState(pairIncoming, ts+1)
	info = c.info(id, d)
	if info.Pairing != "incoming" || info.Key != c.key(l.Cert, ts+1) {
		t.Fatalf("incoming info = %+v", info)
	}

	d.setState(pairNone, 0)
	if info := c.info(id, d); info.Pairing != "" || info.Key != "" {
		t.Fatalf("idle info = %+v", info)
	}
}

// TestInfoRemoteFlag checks that Remote follows the active remote session.
func TestInfoRemoteFlag(t *testing.T) {
	c := newTestCore(t)
	clearFakeLinks(t, c)
	id := "peer-1"
	d := &device{identity: protocol.Identity{DeviceID: id}, link: &link.Link{}}
	c.devices[id] = d
	c.remote = &remote{target: id}
	if info := c.info(id, d); !info.Remote {
		t.Fatal("the device under remote control should be marked")
	}
	c.remote = &remote{target: "other"}
	if info := c.info(id, d); info.Remote {
		t.Fatal("another device is under remote control")
	}
	c.remote = nil
}
