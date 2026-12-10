package core

import (
	"testing"

	"github.com/charg3d/perekat/internal/discovery"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
)

func linkClosed(l *link.Link) bool {
	select {
	case <-l.Done():
		return true
	default:
		return false
	}
}

// TestAttachLinkPreference locks the rule that decides which of two links to
// the same device is kept: a link of the preferred kind is never traded away,
// and between two links of the same kind the one dialled by the smaller device
// id wins.
func TestAttachLinkPreference(t *testing.T) {
	// selfID is smaller than biggerID and larger than smallerID.
	const biggerID = "ffffffffffffffffffffffffffffffff"
	const smallerID = "00000000000000000000000000000000"

	peer := func(id string) protocol.Identity {
		return protocol.Identity{
			DeviceID:             id,
			DeviceName:           "Peer",
			DeviceType:           "desktop",
			ProtocolVersion:      protocol.Version,
			IncomingCapabilities: []string{protocol.TypePeer},
			OutgoingCapabilities: []string{protocol.TypePeer},
		}
	}

	type testCase struct {
		name                  string
		peerID                string
		preferRelay           bool
		oldRelayed, oldDialed bool
		newRelayed, newDialed bool
		keepNew               bool
	}

	cases := []testCase{
		// A direct link is preferred by default: never replace it with a relayed one.
		{name: "direct kept over relay", peerID: testPeerID, oldRelayed: false, newRelayed: true},
		// A relayed link is replaced by a direct one.
		{name: "relay replaced by direct", peerID: testPeerID, oldRelayed: true, newRelayed: false, keepNew: true},
		// With the relay preferred the rule is reversed.
		{name: "relay kept when preferred", peerID: testPeerID, preferRelay: true, oldRelayed: true, newRelayed: false},
		{name: "direct replaced when relay preferred", peerID: testPeerID, preferRelay: true, oldRelayed: false, newRelayed: true, keepNew: true},

		// Same kind: the smaller id dials, here the peer is bigger, so we dial.
		{name: "smaller id keeps its dial", peerID: biggerID, oldDialed: true, newDialed: false},
		{name: "smaller id takes over dial", peerID: biggerID, oldDialed: false, newDialed: true, keepNew: true},
		// Here the peer is smaller, so the peer dials.
		{name: "bigger id keeps peer dial", peerID: smallerID, oldDialed: false, newDialed: true},
		{name: "bigger id takes over peer dial", peerID: smallerID, oldDialed: true, newDialed: false, keepNew: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestCore(t)
			if tc.preferRelay {
				c.settingsMu.Lock()
				c.stored.Via = "relay"
				c.settingsMu.Unlock()
			}

			oldLink, _ := connectTestLink(t, c, peer(tc.peerID))
			oldLink.Relayed, oldLink.Dialed = tc.oldRelayed, tc.oldDialed
			c.attach(oldLink)

			newLink, _ := connectTestLink(t, c, peer(tc.peerID))
			newLink.Relayed, newLink.Dialed = tc.newRelayed, tc.newDialed
			c.attach(newLink)

			c.mu.Lock()
			d := c.devices[tc.peerID]
			kept := d.link
			c.mu.Unlock()

			if tc.keepNew {
				if kept != newLink {
					t.Fatalf("kept the old link, want the new one")
				}
				if !linkClosed(oldLink) {
					t.Fatal("the old link should be closed")
				}
			} else {
				if kept != oldLink {
					t.Fatalf("kept the new link, want the old one")
				}
				if !linkClosed(newLink) {
					t.Fatal("the new link should be closed")
				}
			}
		})
	}
}

// TestHandlePeerSkipsConnectedDevice checks the early return of HandlePeer
// when a link of the preferred kind already exists. The other branch dials,
// which needs a real network, so it is left alone.
func TestHandlePeerSkipsConnectedDevice(t *testing.T) {
	c := newTestCore(t)
	peer := protocol.Identity{
		DeviceID:             testPeerID,
		DeviceName:           "Peer",
		DeviceType:           "desktop",
		ProtocolVersion:      protocol.Version,
		IncomingCapabilities: []string{protocol.TypePeer},
	}
	l, _ := connectTestLink(t, c, peer)
	c.mu.Lock()
	c.devices[testPeerID] = &device{identity: peer, link: l}
	c.mu.Unlock()

	c.HandlePeer(t.Context(), discovery.Peer{Identity: peer})
	c.mu.Lock()
	dialing := c.dialing[testPeerID]
	c.mu.Unlock()
	if dialing {
		t.Fatal("HandlePeer should not dial a device that already has a preferred link")
	}
}
