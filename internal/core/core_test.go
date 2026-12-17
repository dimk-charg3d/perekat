package core

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/feature"
	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/trust"
)

// testDeviceID is a valid device id: 32 characters, the lower bound the
// protocol accepts.
const testDeviceID = "0123456789abcdef0123456789abcdef"

// newTestCore builds a Core that is not connected to anything. Its
// configuration directory is a temporary one, so every test leaves no trace.
func newTestCore(t *testing.T) *Core {
	t.Helper()
	dir := t.TempDir()
	cert, err := identity.LoadOrCreateCert(t.TempDir(), testDeviceID)
	if err != nil {
		t.Fatalf("certificate: %v", err)
	}
	store, err := trust.Open(filepath.Join(dir, "paired.json"))
	if err != nil {
		t.Fatalf("trust store: %v", err)
	}
	c, err := New(slog.New(slog.NewTextHandler(io.Discard, nil)), link.Config{
		Self: protocol.Identity{
			DeviceID:             testDeviceID,
			DeviceName:           "test-device",
			DeviceType:           "desktop",
			ProtocolVersion:      protocol.Version,
			IncomingCapabilities: protocol.Capabilities,
			OutgoingCapabilities: protocol.Capabilities,
		},
		Cert: cert,
	}, store, dir)
	if err != nil {
		t.Fatalf("new core: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

// clearFakeLinks drops the hand-made links before the Core is closed, since a
// link without a connection cannot be closed.
func clearFakeLinks(t *testing.T, c *Core) {
	t.Cleanup(func() {
		c.mu.Lock()
		for _, d := range c.devices {
			d.link = nil
		}
		c.mu.Unlock()
	})
}

// testLink builds a link that carries just enough for the code that only
// looks at the peer and its certificate.
func testLink(t *testing.T, c *Core, id, name, typ string) *link.Link {
	t.Helper()
	leaf, err := x509.ParseCertificate(c.links.Cert.Certificate[0])
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return &link.Link{
		Peer: protocol.Identity{DeviceID: id, DeviceName: name, DeviceType: typ},
		Cert: leaf,
	}
}

func TestFind(t *testing.T) {
	c := newTestCore(t)
	clearFakeLinks(t, c)
	c.devices["peer-a"] = &device{
		identity: protocol.Identity{DeviceID: "peer-a", DeviceName: "Alpha"},
		link:     &link.Link{},
	}
	c.devices["peer-b"] = &device{
		identity: protocol.Identity{DeviceID: "peer-b", DeviceName: "Beta"},
		link:     &link.Link{},
	}

	if got, err := c.find("peer-a"); err != nil || got != "peer-a" {
		t.Fatalf("find by id = %q, %v", got, err)
	}
	if got, err := c.find("beta"); err != nil || got != "peer-b" {
		t.Fatalf("find by name (case-insensitive) = %q, %v", got, err)
	}
	if _, err := c.find("gamma"); err == nil {
		t.Fatal("find of an unknown device should fail")
	}

	c.devices["peer-c"] = &device{
		identity: protocol.Identity{DeviceID: "peer-c", DeviceName: "alpha"},
		link:     &link.Link{},
	}
	_, err := c.find("ALPHA")
	if err == nil {
		t.Fatal("find of an ambiguous name should fail")
	}
	if got, err := c.find("peer-c"); err != nil || got != "peer-c" {
		t.Fatalf("find by id among equal names = %q, %v", got, err)
	}

	// Paired but offline devices are found by the name the trust store keeps.
	if err := c.trust.Add(trust.Entry{ID: "peer-off", Name: "Offline"}); err != nil {
		t.Fatal(err)
	}
	if got, err := c.find("offline"); err != nil || got != "peer-off" {
		t.Fatalf("find of an offline paired device = %q, %v", got, err)
	}
}

func TestKeyIsOrderIndependent(t *testing.T) {
	one, two := newTestCore(t), newTestCore(t)
	linkOne, linkTwo := testLink(t, one, "one", "One", "desktop"), testLink(t, two, "two", "Two", "desktop")

	const ts = 1700000000
	a := one.key(linkTwo.Cert, ts)
	b := two.key(linkOne.Cert, ts)
	if a != b {
		t.Fatalf("key depends on which device asks: %q != %q", a, b)
	}
	if len(a) != 8 {
		t.Fatalf("key %q is not eight characters", a)
	}
	for _, r := range a {
		if !(r >= '0' && r <= '9' || r >= 'A' && r <= 'F') {
			t.Fatalf("key %q is not uppercase hex", a)
		}
	}
	if other := one.key(linkTwo.Cert, ts+1); other == a {
		t.Fatal("key should depend on the timestamp")
	}
	if again := one.key(linkTwo.Cert, ts); again != a {
		t.Fatal("key is not deterministic")
	}
}

func TestDevices(t *testing.T) {
	c := newTestCore(t)
	clearFakeLinks(t, c)
	c.devices["peer-1"] = &device{
		identity: protocol.Identity{
			DeviceID:             "peer-1",
			DeviceName:           "Phone",
			DeviceType:           "phone",
			IncomingCapabilities: []string{protocol.TypeInput, protocol.TypeRing},
		},
		addr:    net.ParseIP("192.168.1.7"),
		link:    &link.Link{},
		battery: &Battery{Charge: 42, Charging: true},
		commands: []Command{
			{Key: "lock", Name: "Lock", Command: "loginctl lock-session"},
		},
	}
	if err := c.trust.Add(trust.Entry{ID: "peer-1", Name: "Phone", Type: "phone"}); err != nil {
		t.Fatal(err)
	}
	if err := c.trust.Add(trust.Entry{ID: "peer-2", Name: "Laptop", Type: "desktop"}); err != nil {
		t.Fatal(err)
	}

	list := c.Devices()
	if len(list) != 2 {
		t.Fatalf("got %d devices, want 2: %+v", len(list), list)
	}
	if list[0].Name != "Laptop" || list[0].Connected || !list[0].Paired {
		t.Fatalf("offline paired device = %+v", list[0])
	}
	phone := list[1]
	if phone.Name != "Phone" || !phone.Connected || !phone.Paired {
		t.Fatalf("connected device = %+v", phone)
	}
	if phone.Addr != "192.168.1.7" {
		t.Fatalf("addr = %q", phone.Addr)
	}
	if !phone.CanRemote || !phone.CanRing || phone.CanLock || phone.CanBrowse {
		t.Fatalf("capabilities = %+v", phone)
	}
	if phone.Battery == nil || phone.Battery.Charge != 42 || len(phone.Commands) != 1 {
		t.Fatalf("battery/commands = %+v / %+v", phone.Battery, phone.Commands)
	}
}

func TestPairAndRemoteErrorPaths(t *testing.T) {
	c := newTestCore(t)
	clearFakeLinks(t, c)
	if _, err := c.Pair("missing"); err == nil {
		t.Fatal("pairing an unknown device should fail")
	}
	if _, err := c.Pair(testDeviceID); err == nil {
		t.Fatal("pairing a device that is not connected should fail")
	}

	c.devices["peer-1"] = &device{
		identity: protocol.Identity{DeviceID: "peer-1", DeviceName: "Peer"},
	}
	if _, err := c.Pair("peer-1"); err == nil {
		t.Fatal("pairing when the peer is not connected should fail")
	}

	c.devices["peer-1"].link = testLink(t, c, "peer-1", "Peer", "desktop")
	if err := c.trust.Add(trust.Entry{ID: "peer-1", Name: "Peer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Pair("peer-1"); err == nil {
		t.Fatal("pairing an already paired device should fail")
	}

	if _, err := c.Remote("missing"); err == nil {
		t.Fatal("remote control of an unknown device should fail")
	}
	if _, err := c.Remote("peer-2"); err == nil {
		t.Fatal("remote control of an unknown device should fail")
	}
	c.devices["peer-2"] = &device{
		identity: protocol.Identity{DeviceID: "peer-2", DeviceName: "Other"},
		link:     testLink(t, c, "peer-2", "Other", "desktop"),
	}
	if _, err := c.Remote("peer-2"); err == nil {
		t.Fatal("remote control of an unpaired device should fail")
	}

	// Unpairing a paired device with no live link only forgets it.
	c.devices["peer-1"].link = nil
	if err := c.Unpair("peer-1"); err != nil {
		t.Fatalf("unpair: %v", err)
	}
	if _, paired := c.trust.Get("peer-1"); paired {
		t.Fatal("the device is still paired after unpairing")
	}
	if err := c.Unpair("peer-1"); err == nil {
		t.Fatal("unpairing a device that is not paired should fail")
	}
}

func TestAcceptsAndSpeaksPerekat(t *testing.T) {
	perekat := protocol.Identity{IncomingCapabilities: []string{protocol.TypePeer, protocol.TypeFSRequest}}
	if !accepts(perekat, protocol.TypeFSRequest) {
		t.Fatal("accepts should see a listed capability")
	}
	if accepts(perekat, protocol.TypeShare) {
		t.Fatal("accepts should reject a capability that is not listed")
	}
	if !speaksPerekat(perekat) {
		t.Fatal("a device listing perekat.peer runs perekat")
	}
	if speaksPerekat(protocol.Identity{}) {
		t.Fatal("a device listing nothing does not run perekat")
	}
	if portString(1716) != "1716" {
		t.Fatalf("portString = %q", portString(1716))
	}
}

func TestSelfAndRefresh(t *testing.T) {
	c := newTestCore(t)
	if self := c.Self(); self.DeviceID != testDeviceID || self.DeviceName != "test-device" {
		t.Fatalf("self = %+v", self)
	}
	calls := 0
	c.OnRefresh = func() { calls++ }
	c.Refresh()
	if calls != 1 {
		t.Fatalf("refresh called %d times", calls)
	}
	c.OnRefresh = nil
	c.Refresh() // nothing to call
}

func TestPairedLink(t *testing.T) {
	c := newTestCore(t)
	clearFakeLinks(t, c)

	if _, err := c.pairedLink("missing"); err == nil {
		t.Fatal("an unknown device has no link")
	}
	c.devices["peer-1"] = &device{identity: protocol.Identity{DeviceID: "peer-1", DeviceName: "Peer"}}
	if _, err := c.pairedLink("peer-1"); err == nil {
		t.Fatal("a device that is not connected has no link")
	}
	l := testLink(t, c, "peer-1", "Peer", "desktop")
	c.devices["peer-1"].link = l
	if _, err := c.pairedLink("peer-1"); err == nil {
		t.Fatal("a device that is not paired has no usable link")
	}
	if len(c.pairedLinks()) != 0 {
		t.Fatal("an unpaired link should not be listed")
	}
	if err := c.trust.Add(trust.Entry{ID: "peer-1", Name: "Peer", Cert: l.Cert.Raw}); err != nil {
		t.Fatal(err)
	}
	if got, err := c.pairedLink("peer-1"); err != nil || got != l {
		t.Fatalf("paired link = %v, %v", got, err)
	}
	if links := c.pairedLinks(); len(links) != 1 || links[0] != l {
		t.Fatalf("paired links = %v", links)
	}
}

func TestPeerUpdates(t *testing.T) {
	c := newTestCore(t)
	clearFakeLinks(t, c)
	l := testLink(t, c, "peer-1", "Peer", "desktop")
	c.devices["peer-1"] = &device{identity: l.Peer, link: l}
	d := c.devices["peer-1"]

	shares, _ := protocol.New(protocol.TypeShares, map[string]any{
		"shares": []Share{{Name: "Docs", Path: "/docs"}},
		"office": true,
	})
	c.handleShares(l, shares)
	if len(d.shares) != 1 || d.shares[0].Name != "Docs" || !d.office {
		t.Fatalf("shares = %+v, office = %v", d.shares, d.office)
	}

	list, _ := json.Marshal(map[string]map[string]string{
		"lock": {"name": "Lock", "command": "loginctl lock-session"},
	})
	commands, _ := protocol.New(protocol.TypeRunCommand, map[string]any{"commandList": string(list)})
	c.handleCommandList(l, commands)
	if len(d.commands) != 1 || d.commands[0].Key != "lock" || d.commands[0].Name != "Lock" {
		t.Fatalf("commands = %+v", d.commands)
	}

	hello, _ := protocol.New(protocol.TypeKVM, kvmPacket{Op: "hello", Pointer: true})
	c.handleKVM(l, hello)
	if !d.pointer {
		t.Fatal("the peer's pointer capability was not recorded")
	}
}

// recordingModule is a feature module that keeps the packets it handled.
type recordingModule struct {
	mu      sync.Mutex
	packets []string
}

func (m *recordingModule) Name() string                { return "recording" }
func (m *recordingModule) Version() feature.Version    { return feature.Version{Major: 1} }
func (m *recordingModule) Init(feature.Host) error     { return nil }
func (m *recordingModule) Start(context.Context) error { return nil }
func (m *recordingModule) Stop(context.Context) error  { return nil }
func (m *recordingModule) PacketTypes() []string       { return []string{protocol.TypePing} }
func (m *recordingModule) HandlePacket(_ context.Context, p feature.Packet) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.packets = append(m.packets, p.Type)
	return nil
}

func (m *recordingModule) handled() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.packets...)
}

// A registered module takes its packet types before the core routing table.
func TestModulesHandlePackets(t *testing.T) {
	c := newTestCore(t)
	m := &recordingModule{}
	reg := feature.NewRegistry()
	reg.Register(m)
	c.UseModules(reg)

	theirs, _ := startPairedReadLoop(t, c)
	ping, _ := protocol.New(protocol.TypePing, map[string]string{"message": "hi"})
	if err := theirs.Send(ping); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(m.handled()) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := m.handled(); len(got) != 1 || got[0] != protocol.TypePing {
		t.Fatalf("module handled %v", got)
	}
}

// The module device view reads and writes the same state as the core.
func TestFeatureDeviceViewUpdates(t *testing.T) {
	c := newTestCore(t)
	clearFakeLinks(t, c)
	l := testLink(t, c, "peer-1", "Peer", "desktop")
	c.devices["peer-1"] = &device{identity: l.Peer, link: l}

	view := c.FeatureDevices()
	if !view.Update("peer-1", func(d *feature.DeviceInfo) {
		d.Battery = &feature.Battery{Charge: 42, Charging: true}
	}) {
		t.Fatal("Update of a known device returned false")
	}
	d, _ := view.Get("peer-1")
	if d.Battery == nil || d.Battery.Charge != 42 {
		t.Fatalf("view battery = %+v", d.Battery)
	}
	c.mu.Lock()
	stored := c.devices["peer-1"].battery
	c.mu.Unlock()
	if stored == nil || stored.Charge != 42 {
		t.Fatalf("core battery = %+v", stored)
	}
	if view.Update("missing", func(*feature.DeviceInfo) {}) {
		t.Fatal("Update of an unknown device returned true")
	}
}
