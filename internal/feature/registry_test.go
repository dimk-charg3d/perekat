package feature

import (
	"context"
	"net/http"
	"testing"
)

type baseModule struct {
	name    string
	version Version
}

func (m baseModule) Name() string                { return m.name }
func (m baseModule) Version() Version            { return m.version }
func (m baseModule) Init(Host) error             { return nil }
func (m baseModule) Start(context.Context) error { return nil }
func (m baseModule) Stop(context.Context) error  { return nil }

type packetModule struct {
	baseModule
	types []string
}

func (m packetModule) PacketTypes() []string { return m.types }
func (m packetModule) HandlePacket(context.Context, Packet) error {
	return nil
}

type capabilityModule struct {
	baseModule
	caps []Capability
}

func (m capabilityModule) Capabilities() []Capability { return m.caps }

type packetCapabilityModule struct {
	packetModule
	caps []Capability
}

func (m packetCapabilityModule) Capabilities() []Capability { return m.caps }

type routeModule struct {
	baseModule
	routes []Route
}

func (m routeModule) Routes() []Route { return m.routes }

type uiModule struct {
	baseModule
	ui UIModule
}

func (m uiModule) UIManifest() UIModule { return m.ui }

func mustPanic(t *testing.T, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	fn()
}

func TestRegisterAcceptsValidSet(t *testing.T) {
	r := NewRegistry()
	m := packetCapabilityModule{
		packetModule: packetModule{
			baseModule: baseModule{name: "battery", version: Version{1, 0}},
			types:      []string{"kdeconnect.battery", "kdeconnect.battery.request"},
		},
		caps: []Capability{{Name: "battery", Version: Version{1, 0}, MinPeer: Version{1, 0}}},
	}
	if err := r.Register(m); err != nil {
		t.Fatalf("Register: %v", err)
	}

	h := r.PacketHandler()
	if h == nil {
		t.Fatal("PacketHandler is nil")
	}
	if got := h.PacketTypes(); len(got) != 2 {
		t.Fatalf("PacketTypes = %v, want 2 types", got)
	}
	if err := h.HandlePacket(context.Background(), Packet{Type: "kdeconnect.battery"}); err != nil {
		t.Fatalf("HandlePacket: %v", err)
	}
	if err := h.HandlePacket(context.Background(), Packet{Type: "unknown"}); err == nil {
		t.Fatal("HandlePacket(unknown) = nil, want error")
	}
	if got := r.Capabilities(); len(got) != 1 || got[0].Name != "battery" {
		t.Fatalf("Capabilities = %v", got)
	}
}

func TestRegisterRejectsDuplicatePacketType(t *testing.T) {
	r := NewRegistry()
	first := packetModule{baseModule: baseModule{name: "first", version: Version{1, 0}}, types: []string{"dup"}}
	second := packetModule{baseModule: baseModule{name: "second", version: Version{1, 0}}, types: []string{"dup"}}
	if err := r.Register(first); err != nil {
		t.Fatalf("Register(first): %v", err)
	}
	mustPanic(t, func() { _ = r.Register(second) })
}

func TestRegisterRejectsDuplicateRoute(t *testing.T) {
	r := NewRegistry()
	handler := func(http.ResponseWriter, *http.Request) {}
	first := routeModule{
		baseModule: baseModule{name: "first", version: Version{1, 0}},
		routes:     []Route{{Method: "GET", Pattern: "/x", Handler: handler}},
	}
	second := routeModule{
		baseModule: baseModule{name: "second", version: Version{1, 0}},
		routes:     []Route{{Method: "GET", Pattern: "/x", Handler: handler}},
	}
	if err := r.Register(first); err != nil {
		t.Fatalf("Register(first): %v", err)
	}
	mustPanic(t, func() { _ = r.Register(second) })
}

func TestRegisterRejectsCapabilityWithoutPacketHandler(t *testing.T) {
	r := NewRegistry()
	m := capabilityModule{
		baseModule: baseModule{name: "cap", version: Version{1, 0}},
		caps:       []Capability{{Name: "cap", Version: Version{1, 0}, MinPeer: Version{1, 0}}},
	}
	mustPanic(t, func() { _ = r.Register(m) })
}

func TestRegisterRejectsCapabilityMinPeerAboveVersion(t *testing.T) {
	r := NewRegistry()
	m := packetCapabilityModule{
		packetModule: packetModule{
			baseModule: baseModule{name: "cap", version: Version{1, 0}},
			types:      []string{"cap.packet"},
		},
		caps: []Capability{{Name: "cap", Version: Version{1, 0}, MinPeer: Version{2, 0}}},
	}
	mustPanic(t, func() { _ = r.Register(m) })
}

func TestRegisterRejectsDuplicateName(t *testing.T) {
	r := NewRegistry()
	first := baseModule{name: "same", version: Version{1, 0}}
	second := baseModule{name: "same", version: Version{1, 0}}
	if err := r.Register(first); err != nil {
		t.Fatalf("Register(first): %v", err)
	}
	mustPanic(t, func() { _ = r.Register(second) })
}

func TestRegisterRejectsInvalidName(t *testing.T) {
	for _, name := range []string{"", "Upper", "1bad", "a", "with_underscore"} {
		t.Run(name, func(t *testing.T) {
			r := NewRegistry()
			mustPanic(t, func() {
				_ = r.Register(baseModule{name: name, version: Version{1, 0}})
			})
		})
	}
}

func TestRegisterRejectsZeroMajorVersion(t *testing.T) {
	r := NewRegistry()
	mustPanic(t, func() {
		_ = r.Register(baseModule{name: "zero", version: Version{0, 1}})
	})
}

func TestRegisterRejectsDuplicateUIID(t *testing.T) {
	r := NewRegistry()
	first := uiModule{
		baseModule: baseModule{name: "first", version: Version{1, 0}},
		ui:         UIModule{ID: "first", Title: "First", Entry: "first.js"},
	}
	second := uiModule{
		baseModule: baseModule{name: "second", version: Version{1, 0}},
		ui:         UIModule{ID: "first", Title: "Second", Entry: "second.js"},
	}
	if err := r.Register(first); err != nil {
		t.Fatalf("Register(first): %v", err)
	}
	mustPanic(t, func() { _ = r.Register(second) })
}

func TestRegisterRejectsUIMismatchedID(t *testing.T) {
	r := NewRegistry()
	m := uiModule{
		baseModule: baseModule{name: "battery", version: Version{1, 0}},
		ui:         UIModule{ID: "other", Title: "Battery", Entry: "battery.js"},
	}
	mustPanic(t, func() { _ = r.Register(m) })
}

func TestVersionAtLeast(t *testing.T) {
	cases := []struct {
		v, w Version
		want bool
	}{
		{Version{2, 0}, Version{1, 9}, true},
		{Version{1, 2}, Version{1, 2}, true},
		{Version{1, 1}, Version{1, 2}, false},
		{Version{0, 9}, Version{1, 0}, false},
	}
	for _, c := range cases {
		if got := c.v.AtLeast(c.w); got != c.want {
			t.Errorf("%v.AtLeast(%v) = %v, want %v", c.v, c.w, got, c.want)
		}
	}
}
