package battery

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/feature/featuretest"
	"github.com/charg3d/perekat/internal/protocol"
)

func newModule(t *testing.T, h *featuretest.Host) *Module {
	t.Helper()
	m := New()
	if err := m.Init(h); err != nil {
		t.Fatalf("init: %v", err)
	}
	return m
}

func TestHandlePacketUpdatesTheDevice(t *testing.T) {
	h := featuretest.NewHost()
	h.Devices2.Add(feature.DeviceInfo{ID: "peer", Paired: true})
	m := newModule(t, h)

	body, _ := json.Marshal(feature.Battery{Charge: 55, Charging: true})
	if err := m.HandlePacket(context.Background(), feature.Packet{DeviceID: "peer", Body: body}); err != nil {
		t.Fatal(err)
	}
	d, _ := h.Devices2.Get("peer")
	if d.Battery == nil || d.Battery.Charge != 55 || !d.Battery.Charging {
		t.Fatalf("battery = %+v", d.Battery)
	}

	// A negative charge is not a real battery.
	bad, _ := json.Marshal(feature.Battery{Charge: -1})
	if err := m.HandlePacket(context.Background(), feature.Packet{DeviceID: "peer", Body: bad}); err != nil {
		t.Fatal(err)
	}
	d, _ = h.Devices2.Get("peer")
	if d.Battery.Charge != 55 {
		t.Fatalf("battery changed by a bad packet: %+v", d.Battery)
	}
}

func TestConnectedSendsTheLocalCharge(t *testing.T) {
	h := featuretest.NewHost()
	h.Desktop2.SetBattery(80, true, true)
	m := newModule(t, h)

	if err := m.Connected(context.Background(), feature.Peer{ID: "peer", Paired: true}); err != nil {
		t.Fatal(err)
	}
	sent := h.Sent()
	if len(sent) != 1 || sent[0].Type != protocol.TypeBattery || sent[0].DeviceID != "peer" {
		t.Fatalf("sent = %+v", sent)
	}
	if b, ok := sent[0].Body.(feature.Battery); !ok || b.Charge != 80 || !b.Charging {
		t.Fatalf("battery body = %#v", sent[0].Body)
	}

	// No battery on this machine: nothing is announced.
	h2 := featuretest.NewHost()
	m2 := newModule(t, h2)
	if err := m2.Connected(context.Background(), feature.Peer{ID: "peer", Paired: true}); err != nil {
		t.Fatal(err)
	}
	if got := h2.Sent(); len(got) != 0 {
		t.Fatalf("sent without a battery: %+v", got)
	}
}

func TestRunReportsChangesOnly(t *testing.T) {
	h := featuretest.NewHost()
	h.Devices2.Add(feature.DeviceInfo{ID: "peer", Paired: true})
	h.Desktop2.SetBattery(10, false, true)
	m := newModule(t, h)
	m.interval = 5 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(h.Sent()) == 1 })

	// The same charge again is not sent.
	time.Sleep(30 * time.Millisecond)
	if got := len(h.Sent()); got != 1 {
		t.Fatalf("sent %d packets for an unchanged battery", got)
	}

	h.Desktop2.SetBattery(11, true, true)
	waitFor(t, func() bool { return len(h.Sent()) == 2 })

	cancel()
	m.Stop(context.Background())
}

func TestStartRequiresInit(t *testing.T) {
	if err := New().Start(context.Background()); err == nil {
		t.Fatal("Start without Init was accepted")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition was not reached")
		}
		time.Sleep(2 * time.Millisecond)
	}
}
