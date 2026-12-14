package discovery

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/protocol"
)

const (
	testIDa = "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa"
	testIDb = "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb"
)

func testIdentity(id string) protocol.Identity {
	return protocol.Identity{
		DeviceID:        id,
		DeviceName:      "dev-" + id[:4],
		DeviceType:      "desktop",
		ProtocolVersion: protocol.Version,
		TCPPort:         protocol.DefaultPort,
	}
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// useLocalNets sets the local networks for a test and restores the previous
// value afterwards.
func useLocalNets(t *testing.T, nets []*net.IPNet) {
	t.Helper()
	netsMu.Lock()
	prevNets, prevOK := hostNets, hostNetsOK
	netsMu.Unlock()
	SetLocalNets(nets)
	t.Cleanup(func() {
		netsMu.Lock()
		hostNets, hostNetsOK = prevNets, prevOK
		netsMu.Unlock()
	})
}

func equalIPs(a, b []net.IP) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].Equal(b[i]) {
			return false
		}
	}
	return true
}

func TestSameHost(t *testing.T) {
	useLocalNets(t, []*net.IPNet{{IP: net.IPv4(192, 168, 1, 5), Mask: net.CIDRMask(24, 32)}})
	t.Setenv("PEREKAT_SAME_HOST", "")

	if SameHost(nil) {
		t.Error("nil IP should not be the same host")
	}
	if !SameHost(net.IPv4(127, 0, 0, 1)) {
		t.Error("loopback should be the same host")
	}
	if !SameHost(net.IPv4(192, 168, 1, 5)) {
		t.Error("a local address should be the same host")
	}
	if SameHost(net.IPv4(192, 168, 1, 6)) {
		t.Error("a non-local address should not be the same host")
	}

	t.Setenv("PEREKAT_SAME_HOST", "1")
	if SameHost(net.IPv4(127, 0, 0, 1)) {
		t.Error("PEREKAT_SAME_HOST should disable the loopback check")
	}
	if SameHost(net.IPv4(192, 168, 1, 5)) {
		t.Error("PEREKAT_SAME_HOST should disable the local address check")
	}
}

func TestBroadcastAddrs(t *testing.T) {
	useLocalNets(t, nil)
	broadcast := net.IPv4bcast
	cases := []struct {
		name string
		nets []*net.IPNet
		want []net.IP
	}{
		{
			name: "slash 24",
			nets: []*net.IPNet{{IP: net.IPv4(192, 168, 1, 10), Mask: net.CIDRMask(24, 32)}},
			want: []net.IP{net.IPv4(192, 168, 1, 255)},
		},
		{
			name: "slash 16",
			nets: []*net.IPNet{{IP: net.IPv4(10, 0, 5, 7), Mask: net.CIDRMask(16, 32)}},
			want: []net.IP{net.IPv4(10, 0, 255, 255)},
		},
		{
			name: "two networks",
			nets: []*net.IPNet{
				{IP: net.IPv4(192, 168, 1, 10), Mask: net.CIDRMask(24, 32)},
				{IP: net.IPv4(10, 0, 0, 1), Mask: net.CIDRMask(8, 32)},
			},
			want: []net.IP{net.IPv4(192, 168, 1, 255), net.IPv4(10, 255, 255, 255)},
		},
		{
			name: "ipv6 is skipped",
			nets: []*net.IPNet{{IP: net.ParseIP("fe80::1"), Mask: net.CIDRMask(64, 128)}},
			want: []net.IP{broadcast},
		},
		{
			name: "missing mask is skipped",
			nets: []*net.IPNet{{IP: net.IPv4(10, 0, 0, 1)}},
			want: []net.IP{broadcast},
		},
		{
			name: "no networks falls back to limited broadcast",
			nets: nil,
			want: []net.IP{broadcast},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			SetLocalNets(tc.nets)
			got := broadcastAddrs()
			if !equalIPs(got, tc.want) {
				t.Errorf("broadcastAddrs() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLocalIPs(t *testing.T) {
	useLocalNets(t, []*net.IPNet{
		{IP: net.IPv4(192, 168, 1, 5), Mask: net.CIDRMask(24, 32)},
		{IP: net.IPv4(10, 1, 2, 3), Mask: net.CIDRMask(8, 32)},
		{IP: net.IPv4(8, 8, 8, 8), Mask: net.CIDRMask(24, 32)},
		{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)},
		{IP: net.ParseIP("fc00::1"), Mask: net.CIDRMask(64, 128)},
	})
	got := LocalIPs()
	want := []net.IP{net.IPv4(192, 168, 1, 5), net.IPv4(10, 1, 2, 3)}
	if !equalIPs(got, want) {
		t.Errorf("LocalIPs() = %v, want %v", got, want)
	}
}

func TestLocalNetsFromInterfaces(t *testing.T) {
	netsMu.Lock()
	prevNets, prevOK := hostNets, hostNetsOK
	hostNets, hostNetsOK = nil, false
	netsMu.Unlock()
	t.Cleanup(func() {
		netsMu.Lock()
		hostNets, hostNetsOK = prevNets, prevOK
		netsMu.Unlock()
	})

	// Results depend on the machine, but it must not panic and loopback must
	// still be recognized as this host.
	_ = localNets()
	if !SameHost(net.IPv4(127, 0, 0, 1)) {
		t.Error("loopback should be the same host")
	}
}

func TestParse(t *testing.T) {
	useLocalNets(t, []*net.IPNet{{IP: net.IPv4(192, 168, 1, 7), Mask: net.CIDRMask(24, 32)}})
	t.Setenv("PEREKAT_SAME_HOST", "")

	self := testIdentity(testIDa)
	other := testIdentity(testIDb)
	noPort := other
	noPort.TCPPort = 0
	svc := &Service{Self: self, Log: discardLogger()}

	identityData := func(id protocol.Identity) []byte {
		p, err := protocol.New(protocol.TypeIdentity, id)
		if err != nil {
			t.Fatal(err)
		}
		wire, err := p.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return wire
	}
	ping, err := protocol.New(protocol.TypePing, map[string]string{})
	if err != nil {
		t.Fatal(err)
	}
	pingData, err := ping.Encode()
	if err != nil {
		t.Fatal(err)
	}
	from := func(ip string) net.Addr {
		return &net.UDPAddr{IP: net.ParseIP(ip), Port: protocol.DefaultPort}
	}

	cases := []struct {
		name    string
		data    []byte
		from    net.Addr
		wantID  string
		wantErr string
	}{
		{"other device", identityData(other), from("203.0.113.5"), testIDb, ""},
		{"self announcement", identityData(self), from("203.0.113.5"), "", "own announcement"},
		{"same host", identityData(other), from("192.168.1.7"), "", "own announcement"},
		{"loopback is same host", identityData(other), from("127.0.0.1"), "", "own announcement"},
		{"missing tcp port", identityData(noPort), from("203.0.113.5"), "", "without tcp port"},
		{"invalid identity", []byte(`{"type":"kdeconnect.identity","body":{"deviceId":"short"}}` + "\n"), from("203.0.113.5"), "", "invalid device id"},
		{"not an identity", pingData, from("203.0.113.5"), "", "not an identity"},
		{"malformed", []byte("nope\n"), from("203.0.113.5"), "", "invalid character"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			peer, err := svc.parse(tc.data, tc.from)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("parse() error = %v, want it to contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parse(): %v", err)
			}
			if peer.Identity.DeviceID != tc.wantID {
				t.Errorf("device id = %q, want %q", peer.Identity.DeviceID, tc.wantID)
			}
			if want := tc.from.(*net.UDPAddr).IP; !peer.Addr.Equal(want) {
				t.Errorf("addr = %v, want %v", peer.Addr, want)
			}
			if peer.SeenAt.IsZero() {
				t.Error("SeenAt should be set")
			}
		})
	}
}

func TestRefresh(t *testing.T) {
	s := New(testIdentity(testIDa), discardLogger())
	if len(s.refresh) != 0 {
		t.Fatalf("refresh channel should start empty, has %d", len(s.refresh))
	}
	s.Refresh()
	s.Refresh() // must coalesce into the pending one
	if len(s.refresh) != 1 {
		t.Fatalf("refresh channel should hold one signal, has %d", len(s.refresh))
	}
	<-s.refresh
	s.Refresh()
	if len(s.refresh) != 1 {
		t.Fatalf("refresh should work after draining, has %d", len(s.refresh))
	}
}

func TestRunReceivesPeer(t *testing.T) {
	probe, err := net.ListenPacket("udp4", ":1716")
	if err != nil {
		t.Skipf("discovery port unavailable: %v", err)
	}
	probe.Close()

	t.Setenv("PEREKAT_SAME_HOST", "1")
	// Keep announcements on loopback so the test touches no real network.
	useLocalNets(t, []*net.IPNet{{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(32, 32)}})

	self := testIdentity(testIDa)
	other := testIdentity(testIDb)
	svc := New(self, discardLogger())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	peers := make(chan Peer)
	errCh := make(chan error, 1)
	go func() { errCh <- svc.Run(ctx, peers) }()

	conn, err := net.Dial("udp4", "127.0.0.1:1716")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	p, err := protocol.New(protocol.TypeIdentity, other)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := p.Encode()
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.After(3 * time.Second)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()

	var got Peer
waiting:
	for {
		if _, err := conn.Write(wire); err != nil {
			t.Fatalf("send announcement: %v", err)
		}
		select {
		case peer, ok := <-peers:
			if !ok {
				t.Fatalf("peers channel closed early: %v", <-errCh)
			}
			got = peer
			break waiting
		case err := <-errCh:
			t.Fatalf("Run returned early: %v", err)
		case <-ticker.C:
		case <-deadline:
			t.Fatal("timed out waiting for the peer")
		}
	}

	if got.Identity.DeviceID != testIDb {
		t.Errorf("peer device id = %q, want %q", got.Identity.DeviceID, testIDb)
	}
	if !got.Addr.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Errorf("peer addr = %v, want loopback", got.Addr)
	}
	if got.SeenAt.IsZero() {
		t.Error("peer SeenAt should be set")
	}

	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("Run returned %v after cancel, want nil", err)
	}
	if _, ok := <-peers; ok {
		t.Error("peers channel should be closed when Run returns")
	}
}

type udpWrite struct {
	addr *net.UDPAddr
	data []byte
}

// fakePacketConn records announcements instead of putting them on the network.
type fakePacketConn struct {
	mu     sync.Mutex
	writes []udpWrite
	fail   map[string]error
	notify chan struct{}
}

func newFakePacketConn() *fakePacketConn {
	return &fakePacketConn{notify: make(chan struct{}, 64)}
}

func (f *fakePacketConn) ReadFrom([]byte) (int, net.Addr, error) { return 0, nil, io.EOF }
func (f *fakePacketConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	f.mu.Lock()
	if err := f.fail[addr.String()]; err != nil {
		f.mu.Unlock()
		return 0, err
	}
	f.writes = append(f.writes, udpWrite{addr: addr.(*net.UDPAddr), data: append([]byte(nil), p...)})
	f.mu.Unlock()
	select {
	case f.notify <- struct{}{}:
	default:
	}
	return len(p), nil
}
func (f *fakePacketConn) Close() error { return nil }
func (f *fakePacketConn) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.IPv4zero, Port: protocol.DefaultPort}
}
func (f *fakePacketConn) SetDeadline(time.Time) error      { return nil }
func (f *fakePacketConn) SetReadDeadline(time.Time) error  { return nil }
func (f *fakePacketConn) SetWriteDeadline(time.Time) error { return nil }

func (f *fakePacketConn) snapshot() []udpWrite {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]udpWrite(nil), f.writes...)
}

func TestAnnounce(t *testing.T) {
	useLocalNets(t, []*net.IPNet{
		{IP: net.IPv4(192, 168, 1, 10), Mask: net.CIDRMask(24, 32)},
		{IP: net.IPv4(10, 0, 0, 1), Mask: net.CIDRMask(8, 32)},
	})
	self := testIdentity(testIDa)
	svc := New(self, discardLogger())
	pc := newFakePacketConn()

	if err := svc.announce(pc); err != nil {
		t.Fatalf("announce: %v", err)
	}
	writes := pc.snapshot()
	wantAddrs := []net.IP{net.IPv4(192, 168, 1, 255), net.IPv4(10, 255, 255, 255)}
	if len(writes) != len(wantAddrs) {
		t.Fatalf("wrote %d packets, want %d", len(writes), len(wantAddrs))
	}
	for i, w := range writes {
		if !w.addr.IP.Equal(wantAddrs[i]) || w.addr.Port != protocol.DefaultPort {
			t.Errorf("write %d went to %v, want %v:%d", i, w.addr, wantAddrs[i], protocol.DefaultPort)
		}
		p, err := protocol.Decode(w.data)
		if err != nil {
			t.Fatalf("write %d is not a packet: %v", i, err)
		}
		id, err := p.Identity()
		if err != nil {
			t.Fatalf("write %d is not an identity: %v", i, err)
		}
		if id.DeviceID != testIDa {
			t.Errorf("write %d device id = %q, want %q", i, id.DeviceID, testIDa)
		}
	}
}

func TestAnnounceReportsWriteErrors(t *testing.T) {
	useLocalNets(t, []*net.IPNet{
		{IP: net.IPv4(192, 168, 1, 10), Mask: net.CIDRMask(24, 32)},
		{IP: net.IPv4(10, 0, 0, 1), Mask: net.CIDRMask(8, 32)},
	})
	svc := New(testIdentity(testIDa), discardLogger())
	pc := newFakePacketConn()
	badAddr := (&net.UDPAddr{IP: net.IPv4(192, 168, 1, 255), Port: protocol.DefaultPort}).String()
	pc.fail = map[string]error{badAddr: errors.New("boom")}

	err := svc.announce(pc)
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("announce() = %v, want a 'boom' error", err)
	}
	if got := len(pc.snapshot()); got != 1 {
		t.Errorf("wrote %d packets, want the one working network", got)
	}
}

func TestAnnounceLoopRefreshAndCancel(t *testing.T) {
	useLocalNets(t, []*net.IPNet{{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(32, 32)}})
	svc := New(testIdentity(testIDa), discardLogger())
	pc := newFakePacketConn()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		svc.announceLoop(ctx, pc)
		close(done)
	}()
	waitWrite := func() {
		t.Helper()
		select {
		case <-pc.notify:
		case <-time.After(time.Second):
			t.Fatal("announceLoop did not announce")
		}
	}

	waitWrite()
	svc.Refresh()
	waitWrite()

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("announceLoop did not stop after cancel")
	}
}

func TestAnnounceDedup(t *testing.T) {
	s := New(testIdentity(testIDa), discardLogger())
	now := time.Now()

	if !s.allow(testIDb, now) {
		t.Fatal("first announcement in a window should pass")
	}
	if s.allow(testIDb, now.Add(s.window/2)) {
		t.Fatal("a repeat inside the window should be dropped")
	}
	if !s.allow(testIDa, now.Add(s.window/2)) {
		t.Fatal("another device is a different key and should pass")
	}
	if !s.allow(testIDb, now.Add(s.window)) {
		t.Fatal("an announcement after the window should pass")
	}
}

func TestAnnounceDedupPrunes(t *testing.T) {
	s := New(testIdentity(testIDa), discardLogger())
	now := time.Now()
	for i := range 100 {
		s.allow(fmt.Sprintf("device-%d", i), now)
	}
	s.allow("late", now.Add(2*s.window))
	s.seenMu.Lock()
	n := len(s.seen)
	s.seenMu.Unlock()
	if n > 2 {
		t.Errorf("seen map kept %d entries, want only the fresh ones", n)
	}
}

func TestLocalNetsKeepsLastGoodOnInterfaceError(t *testing.T) {
	netsMu.Lock()
	prevNets, prevOK := hostNets, hostNetsOK
	hostNets, hostNetsOK = nil, false
	netsMu.Unlock()
	t.Cleanup(func() {
		netsMu.Lock()
		hostNets, hostNetsOK = prevNets, prevOK
		netsMu.Unlock()
	})

	prev := listInterfaces
	t.Cleanup(func() { listInterfaces = prev })
	fail := false
	listInterfaces = func() ([]net.Interface, error) {
		if fail {
			return nil, errors.New("network stack unavailable")
		}
		return net.Interfaces()
	}

	good := localNets()
	fail = true
	after := localNets()
	if len(good) != len(after) {
		t.Fatalf("after a transient failure got %d networks, want the last %d", len(after), len(good))
	}
	for i := range good {
		if !good[i].IP.Equal(after[i].IP) {
			t.Errorf("network %d = %v, want %v", i, after[i].IP, good[i].IP)
		}
	}
}
