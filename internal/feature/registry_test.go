package feature

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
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

type packetRouteModule struct {
	packetModule
	routes []PacketRoute
}

func (m packetRouteModule) Handle(string, PacketHandler) error { return nil }
func (m packetRouteModule) PacketRoutes() []PacketRoute        { return m.routes }

type handlerFunc struct {
	types []string
	fn    func(context.Context, Packet) error
}

func (h handlerFunc) PacketTypes() []string { return h.types }
func (h handlerFunc) HandlePacket(ctx context.Context, p Packet) error {
	return h.fn(ctx, p)
}

type stopModule struct {
	baseModule
	stops   *[]string
	stopErr error
}

func (m stopModule) Stop(context.Context) error {
	*m.stops = append(*m.stops, m.name)
	return m.stopErr
}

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
	r.Register(m)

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
	r.Register(first)
	mustPanic(t, func() { r.Register(second) })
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
	r.Register(first)
	mustPanic(t, func() { r.Register(second) })
}

func TestRegisterAcceptsValidPacketRoutes(t *testing.T) {
	r := NewRegistry()
	var handled string
	m := packetRouteModule{
		packetModule: packetModule{
			baseModule: baseModule{name: "router", version: Version{1, 0}},
			types:      []string{"a", "b"},
		},
		routes: []PacketRoute{
			{Type: "a", Handler: handlerFunc{
				types: []string{"a"},
				fn: func(context.Context, Packet) error {
					handled = "a"
					return nil
				},
			}},
			{Type: "b", Handler: handlerFunc{
				types: []string{"b"},
				fn: func(context.Context, Packet) error {
					handled = "b"
					return nil
				},
			}},
		},
	}
	r.Register(m)

	if err := r.PacketHandler().HandlePacket(context.Background(), Packet{Type: "a"}); err != nil {
		t.Fatalf("HandlePacket(a): %v", err)
	}
	if handled != "a" {
		t.Fatalf("handled = %q, want the route handler for a", handled)
	}
}

func TestRegisterRejectsDuplicatePacketRoute(t *testing.T) {
	r := NewRegistry()
	handler := handlerFunc{types: []string{"a"}, fn: func(context.Context, Packet) error { return nil }}
	m := packetRouteModule{
		packetModule: packetModule{
			baseModule: baseModule{name: "router", version: Version{1, 0}},
			types:      []string{"a"},
		},
		routes: []PacketRoute{
			{Type: "a", Handler: handler},
			{Type: "a", Handler: handler},
		},
	}
	mustPanic(t, func() { r.Register(m) })
}

func TestRegisterRejectsPacketRouteForUndeclaredType(t *testing.T) {
	r := NewRegistry()
	m := packetRouteModule{
		packetModule: packetModule{
			baseModule: baseModule{name: "router", version: Version{1, 0}},
			types:      []string{"a"},
		},
		routes: []PacketRoute{{
			Type: "b",
			Handler: handlerFunc{
				types: []string{"b"},
				fn:    func(context.Context, Packet) error { return nil },
			},
		}},
	}
	mustPanic(t, func() { r.Register(m) })
}

func TestRegisterRejectsCapabilityWithoutPacketHandler(t *testing.T) {
	r := NewRegistry()
	m := capabilityModule{
		baseModule: baseModule{name: "cap", version: Version{1, 0}},
		caps:       []Capability{{Name: "cap", Version: Version{1, 0}, MinPeer: Version{1, 0}}},
	}
	mustPanic(t, func() { r.Register(m) })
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
	mustPanic(t, func() { r.Register(m) })
}

func TestRegisterRejectsDuplicateName(t *testing.T) {
	r := NewRegistry()
	first := baseModule{name: "same", version: Version{1, 0}}
	second := baseModule{name: "same", version: Version{1, 0}}
	r.Register(first)
	mustPanic(t, func() { r.Register(second) })
}

func TestRegisterRejectsInvalidName(t *testing.T) {
	for _, name := range []string{"", "Upper", "1bad", "a", "with_underscore"} {
		t.Run(name, func(t *testing.T) {
			r := NewRegistry()
			mustPanic(t, func() {
				r.Register(baseModule{name: name, version: Version{1, 0}})
			})
		})
	}
}

func TestRegisterRejectsZeroMajorVersion(t *testing.T) {
	r := NewRegistry()
	mustPanic(t, func() {
		r.Register(baseModule{name: "zero", version: Version{0, 1}})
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
	r.Register(first)
	mustPanic(t, func() { r.Register(second) })
}

func TestRegisterRejectsUIMismatchedID(t *testing.T) {
	r := NewRegistry()
	m := uiModule{
		baseModule: baseModule{name: "battery", version: Version{1, 0}},
		ui:         UIModule{ID: "other", Title: "Battery", Entry: "battery.js"},
	}
	mustPanic(t, func() { r.Register(m) })
}

func TestStopAllStopsInReverseRegistrationOrder(t *testing.T) {
	r := NewRegistry()
	var stops []string
	for _, name := range []string{"first", "second", "third"} {
		r.Register(stopModule{
			baseModule: baseModule{name: name, version: Version{1, 0}},
			stops:      &stops,
		})
	}

	if err := r.StopAll(context.Background()); err != nil {
		t.Fatalf("StopAll: %v", err)
	}
	want := []string{"third", "second", "first"}
	if strings.Join(stops, ",") != strings.Join(want, ",") {
		t.Fatalf("stop order = %v, want %v", stops, want)
	}
}

func TestStopAllLogsErrorAndKeepsStopping(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)

	r := NewRegistry()
	var stops []string
	for _, m := range []stopModule{
		{baseModule: baseModule{name: "first", version: Version{1, 0}}, stops: &stops},
		{baseModule: baseModule{name: "failing", version: Version{1, 0}}, stops: &stops, stopErr: errors.New("boom")},
		{baseModule: baseModule{name: "third", version: Version{1, 0}}, stops: &stops},
	} {
		r.Register(m)
	}

	if err := r.StopAll(context.Background()); err != nil {
		t.Fatalf("StopAll: %v", err)
	}
	want := []string{"third", "failing", "first"}
	if strings.Join(stops, ",") != strings.Join(want, ",") {
		t.Fatalf("stop order = %v, want %v", stops, want)
	}
	if !strings.Contains(logs.String(), "boom") {
		t.Fatalf("stop error was not logged: %q", logs.String())
	}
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

type connectorModule struct {
	baseModule
	connected    *[]string
	disconnected *[]string
}

func (m connectorModule) Connected(_ context.Context, p Peer) error {
	*m.connected = append(*m.connected, p.ID)
	return nil
}

func (m connectorModule) Disconnected(p Peer) {
	*m.disconnected = append(*m.disconnected, p.ID)
}

type recordingModule struct {
	baseModule
	types []string
	fn    func(context.Context, Packet) error
}

func (m recordingModule) PacketTypes() []string { return m.types }
func (m recordingModule) HandlePacket(ctx context.Context, p Packet) error {
	return m.fn(ctx, p)
}

func TestDispatchReportsHandled(t *testing.T) {
	var got []string
	r := NewRegistry()
	r.Register(recordingModule{
		baseModule: baseModule{name: "rec", version: Version{1, 0}},
		types:      []string{"a"},
		fn: func(_ context.Context, p Packet) error {
			got = append(got, p.Type)
			return nil
		},
	})

	handled, err := r.Dispatch(context.Background(), Packet{Type: "a"})
	if !handled || err != nil || len(got) != 1 {
		t.Fatalf("Dispatch(a) = %v, %v, handled %v", got, err, handled)
	}
	handled, err = r.Dispatch(context.Background(), Packet{Type: "other"})
	if handled || err != nil {
		t.Fatalf("Dispatch(other) = handled %v, err %v", handled, err)
	}
}

func TestConnectedAndDisconnected(t *testing.T) {
	var connected, disconnected []string
	r := NewRegistry()
	r.Register(connectorModule{
		baseModule:   baseModule{name: "conn", version: Version{1, 0}},
		connected:    &connected,
		disconnected: &disconnected,
	})
	r.Connected(context.Background(), Peer{ID: "peer-1"})
	r.Disconnected(Peer{ID: "peer-1"})
	if len(connected) != 1 || connected[0] != "peer-1" {
		t.Fatalf("connected = %v", connected)
	}
	if len(disconnected) != 1 || disconnected[0] != "peer-1" {
		t.Fatalf("disconnected = %v", disconnected)
	}
}
