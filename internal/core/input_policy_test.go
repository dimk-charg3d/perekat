package core

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/input"
	"github.com/charg3d/perekat/internal/protocol"
)

type fakeInjector struct{ events []input.Event }

func (f *fakeInjector) Inject(e input.Event) error { f.events = append(f.events, e); return nil }
func (f *fakeInjector) Close() error               { return nil }

// withFakeInjector swaps the real virtual mouse for one that records events.
func withFakeInjector(t *testing.T, c *Core) *fakeInjector {
	t.Helper()
	f := &fakeInjector{}
	c.injectMu.Lock()
	c.injector = f
	c.injectorReady = time.Time{}
	c.injectMu.Unlock()
	return f
}

func inputPacket(t *testing.T, e input.Event) protocol.Packet {
	t.Helper()
	p, err := protocol.New(protocol.TypeInput, e)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHandleInputRequiresPermission(t *testing.T) {
	c := newTestCore(t)
	inj := withFakeInjector(t, c)
	l := testLink(t, c, "peer_device_0123456789abcdef0123", "peer", "desktop")
	p := inputPacket(t, input.Event{Code: 30, Pressed: true})

	// Input sharing is off by default: the event must not reach the machine.
	c.handleInput(l, p)
	if len(inj.events) != 0 {
		t.Fatalf("injected %d events without permission", len(inj.events))
	}

	if err := c.setPeerSync(l.Peer.DeviceID, peerSync{InputOn: true}); err != nil {
		t.Fatal(err)
	}
	c.handleInput(l, p)
	if len(inj.events) != 1 {
		t.Fatalf("injected %d events with permission, want 1", len(inj.events))
	}
}

func TestHandleInputAllowsKVMGuest(t *testing.T) {
	c := newTestCore(t)
	inj := withFakeInjector(t, c)
	l := testLink(t, c, "peer_device_0123456789abcdef0123", "peer", "desktop")

	c.kvm.Lock()
	c.kvm.guest = l.Peer.DeviceID
	c.kvm.Unlock()
	t.Cleanup(func() {
		c.kvm.Lock()
		c.kvm.guest = ""
		c.kvm.Unlock()
	})

	c.handleInput(l, inputPacket(t, input.Event{Code: 30, Pressed: true}))
	if len(inj.events) != 1 {
		t.Fatalf("guest input injected %d events, want 1", len(inj.events))
	}
}

func TestKVMConfigCannotGrantInput(t *testing.T) {
	c := newTestCore(t)
	l := testLink(t, c, "peer_device_0123456789abcdef0123", "peer", "desktop")
	body, _ := json.Marshal(kvmPacket{Op: "config", On: true, Main: l.Peer.DeviceID, Side: "left"})
	c.handleKVM(l, protocol.Packet{Type: protocol.TypeKVM, Body: body})

	if s := c.peerSync(l.Peer.DeviceID); s.InputOn {
		t.Fatal("a peer granted itself the mouse and keyboard")
	}
}

func TestKVMConfigCanWithdrawInput(t *testing.T) {
	c := newTestCore(t)
	l := testLink(t, c, "peer_device_0123456789abcdef0123", "peer", "desktop")
	if err := c.setPeerSync(l.Peer.DeviceID, peerSync{InputOn: true, Side: "left"}); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(kvmPacket{Op: "config", On: false, Main: l.Peer.DeviceID, Side: "left"})
	c.handleKVM(l, protocol.Packet{Type: protocol.TypeKVM, Body: body})

	if s := c.peerSync(l.Peer.DeviceID); s.InputOn {
		t.Fatal("a peer could not withdraw its input")
	}
}
