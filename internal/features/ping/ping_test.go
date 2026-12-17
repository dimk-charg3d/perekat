package ping

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/feature/featuretest"
	"github.com/charg3d/perekat/internal/protocol"
)

func newModule(t *testing.T) (*Module, *featuretest.Host) {
	t.Helper()
	h := featuretest.NewHost()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("init: %v", err)
	}
	return m, h
}

func TestPingNotifies(t *testing.T) {
	m, h := newModule(t)
	body, _ := json.Marshal(map[string]string{"message": "look here"})
	if err := m.HandlePacket(context.Background(), feature.Packet{
		Type: protocol.TypePing, Body: body, Peer: feature.Peer{ID: "p", Name: "Phone"},
	}); err != nil {
		t.Fatal(err)
	}
	if len(h.Desktop2.Notifications) != 1 || h.Desktop2.Notifications[0] != "Phone|look here" {
		t.Fatalf("notifications = %v", h.Desktop2.Notifications)
	}

	// An empty message falls back to the default.
	if err := m.HandlePacket(context.Background(), feature.Packet{Type: protocol.TypePing}); err != nil {
		t.Fatal(err)
	}
	if got := h.Desktop2.Notifications[1]; got != "|Пинг!" {
		t.Fatalf("default notification = %q", got)
	}
}

func TestRingAndLock(t *testing.T) {
	m, h := newModule(t)
	if err := m.HandlePacket(context.Background(), feature.Packet{Type: protocol.TypeRing}); err != nil {
		t.Fatal(err)
	}
	if err := m.HandlePacket(context.Background(), feature.Packet{Type: protocol.TypeLock}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for (h.Desktop2.RingedCount() != 1 || h.Desktop2.LockedCount() != 1) && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if h.Desktop2.RingedCount() != 1 || h.Desktop2.LockedCount() != 1 {
		t.Fatalf("ringed = %d, locked = %d", h.Desktop2.RingedCount(), h.Desktop2.LockedCount())
	}
}

func TestPacketTypes(t *testing.T) {
	m, _ := newModule(t)
	got := m.PacketTypes()
	want := []string{protocol.TypePing, protocol.TypeRing, protocol.TypeLock}
	if len(got) != len(want) {
		t.Fatalf("packet types = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("packet types = %v", got)
		}
	}
}
