package core

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/trust"
)

// recordedLog is one log line and its attributes.
type recordedLog struct {
	msg   string
	attrs map[string]string
}

// logRecorder is a slog.Handler that keeps what was logged, so that a branch
// can be observed without changing the code that logs.
type logRecorder struct {
	mu      sync.Mutex
	entries []recordedLog
}

func (r *logRecorder) Enabled(context.Context, slog.Level) bool { return true }
func (r *logRecorder) WithAttrs([]slog.Attr) slog.Handler       { return r }
func (r *logRecorder) WithGroup(string) slog.Handler            { return r }

func (r *logRecorder) Handle(_ context.Context, rec slog.Record) error {
	e := recordedLog{msg: rec.Message, attrs: map[string]string{}}
	rec.Attrs(func(a slog.Attr) bool {
		e.attrs[a.Key] = a.Value.String()
		return true
	})
	r.mu.Lock()
	r.entries = append(r.entries, e)
	r.mu.Unlock()
	return nil
}

// unhandled counts the packet types logged as unhandled.
func (r *logRecorder) unhandled() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]int{}
	for _, e := range r.entries {
		if e.msg == "unhandled packet" {
			out[e.attrs["type"]]++
		}
	}
	return out
}

// startPairedReadLoop puts a real, paired peer link into the registry, starts
// readLoop on it and drains what the Core sends back. The returned answer
// channel is filled by a perekat.fs.response with ID "sentinel", which is sent
// last to know that everything before it has been processed.
func startPairedReadLoop(t *testing.T, c *Core) (theirs *link.Link, answer chan FSResult) {
	t.Helper()
	peer := protocol.Identity{
		DeviceID:             testPeerID,
		DeviceName:           "Peer",
		DeviceType:           "desktop",
		ProtocolVersion:      protocol.Version,
		IncomingCapabilities: protocol.Capabilities,
		OutgoingCapabilities: protocol.Capabilities,
	}
	ours, theirs := connectTestLink(t, c, peer)
	d := &device{identity: peer, link: ours}
	c.mu.Lock()
	c.devices[testPeerID] = d
	c.mu.Unlock()
	if err := c.trust.Add(trust.Entry{ID: testPeerID, Name: "Peer", Type: "desktop", Cert: ours.Cert.Raw}); err != nil {
		t.Fatal(err)
	}
	go c.readLoop(ours)
	// The peer reads what the Core sends, so that a handler writing a
	// reply never blocks on the connection.
	go func() {
		for {
			if _, err := theirs.Receive(); err != nil {
				return
			}
		}
	}()
	answer = make(chan FSResult, 1)
	c.fsMu.Lock()
	c.fsPending = map[string]chan FSResult{"sentinel": answer}
	c.fsMu.Unlock()
	return theirs, answer
}

func (r *logRecorder) dropped() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]int{}
	for _, e := range r.entries {
		if e.msg == "ignored packet from an unpaired device" {
			out[e.attrs["type"]]++
		}
	}
	return out
}

// capabilityRoute is what readLoop does with a packet type that a peer may
// announce.
type capabilityRoute int

const (
	routed capabilityRoute = iota
	deliberatelyIgnored
	// moduleRouted is handled by a feature module, not by the core table.
	moduleRouted
)

// capabilityRouting is the expected routing of every capability. A new entry
// in protocol.Capabilities makes TestCapabilityRoutingTable fail until it is
// classed here, which is the point: the refactor must decide about it.
var capabilityRouting = map[string]capabilityRoute{
	protocol.TypePeer:             deliberatelyIgnored, // marks a perekat device; never sent
	protocol.TypeScroll:           deliberatelyIgnored, // marks fine wheel support; never sent
	protocol.TypeHeartbeat:        deliberatelyIgnored, // answered by the link layer, never reaches readLoop
	protocol.TypeStream:           deliberatelyIgnored, // carried to the stream mux, not the packet table
	protocol.TypeCaps:             routed,
	protocol.TypeInput:            routed,
	protocol.TypeFSRequest:        routed,
	protocol.TypeFSResponse:       routed,
	protocol.TypeShares:           routed,
	protocol.TypeAddrs:            routed,
	protocol.TypeMain:             routed,
	protocol.TypeLock:             moduleRouted, // features/ping
	protocol.TypeNotifyReply:      routed,
	protocol.TypeKVM:              routed,
	protocol.TypeNotification:     routed,
	protocol.TypeClipImage:        routed,
	protocol.TypeClipboard:        routed,
	protocol.TypeClipboardConnect: routed,
	protocol.TypeShare:            routed,
	protocol.TypeRunCommand:       routed,
	protocol.TypeRunRequest:       routed,
	protocol.TypePing:             moduleRouted, // features/ping
	protocol.TypeRing:             moduleRouted, // features/ping
	protocol.TypeBattery:          moduleRouted, // features/battery
}

func TestCapabilityRoutingTable(t *testing.T) {
	for _, typ := range protocol.Capabilities {
		if _, ok := capabilityRouting[typ]; !ok {
			t.Errorf("capability %q has no routing expectation: decide whether readLoop handles it", typ)
		}
	}
	for typ := range capabilityRouting {
		if !slices.Contains(protocol.Capabilities, typ) {
			t.Errorf("routing entry %q is no longer a capability", typ)
		}
	}
	// Marker types and the link-level heartbeat are ignored by readLoop.
	for typ, route := range capabilityRouting {
		wantIgnored := typ == protocol.TypePeer || typ == protocol.TypeScroll || typ == protocol.TypeHeartbeat || typ == protocol.TypeStream
		if (route == deliberatelyIgnored) != wantIgnored {
			t.Errorf("%q routing = %v, want ignored = %v", typ, route, wantIgnored)
		}
	}
}
func TestPacketRoutesCoverCapabilities(t *testing.T) {
	c := newTestCore(t)
	routes := c.packetRoutes()
	for _, typ := range protocol.Capabilities {
		if capabilityRouting[typ] == moduleRouted {
			continue
		}
		_, routed := routes[typ]
		_, ignored := ignoredPackets[typ]
		if !routed && !ignored {
			t.Errorf("capability %s is neither routed nor explicitly ignored", typ)
		}
		if routed && ignored {
			t.Errorf("capability %s is both routed and ignored", typ)
		}
	}
}

// TestReadLoopDropsUnpaired sends every capability that is safe to fake from
// an unpaired peer and checks that readLoop logged each one as dropped. The
// three that act on the machine when handled (ring, lock, ping) are left out:
// a regression that let them through would ring or lock the test machine.
func TestReadLoopDropsUnpaired(t *testing.T) {
	c := newTestCore(t)
	rec := &logRecorder{}
	c.log = slog.New(rec)

	peer := protocol.Identity{
		DeviceID:             testPeerID,
		DeviceName:           "Peer",
		DeviceType:           "desktop",
		ProtocolVersion:      protocol.Version,
		IncomingCapabilities: protocol.Capabilities,
		OutgoingCapabilities: protocol.Capabilities,
	}
	ours, theirs := connectTestLink(t, c, peer)
	c.attach(ours)

	var sent []string
	for _, typ := range protocol.Capabilities {
		switch typ {
		case protocol.TypeRing, protocol.TypeLock, protocol.TypePing, protocol.TypeHeartbeat:
			// Heartbeat is answered by the link layer, not by readLoop.
			continue
		}
		sent = append(sent, typ)
		// Not an object: every handler that decodes the body gives up at
		// once, so even a missing drop check could not act on this.
		p := protocol.Packet{Type: typ, Body: json.RawMessage(`"not an object"`)}
		if err := theirs.Send(p); err != nil {
			t.Fatalf("send %s: %v", typ, err)
		}
	}
	theirs.Close()
	select {
	case <-ours.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the read loop did not stop")
	}

	dropped := rec.dropped()
	for _, typ := range sent {
		if dropped[typ] != 1 {
			t.Errorf("%q was dropped %d times, want once", typ, dropped[typ])
		}
	}
}

// TestReadLoopDispatchesPaired drives a paired peer through a real link and
// checks the handlers with an observable effect. The last packet answers a
// file request of ours, which also proves that everything sent before it was
// processed in order.
func TestReadLoopDispatchesPaired(t *testing.T) {
	c := newTestCore(t)
	theirs, answer := startPairedReadLoop(t, c)
	c.mu.Lock()
	d := c.devices[testPeerID]
	c.mu.Unlock()

	c.clipMu.Lock()
	c.clip, c.clipTime = "keep", time.Now().UnixMilli()
	clipTime := c.clipTime
	c.clipMu.Unlock()

	sendBody := func(typ string, body any) {
		t.Helper()
		p, err := protocol.New(typ, body)
		if err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		if err := theirs.Send(p); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
	}

	sendBody(protocol.TypeShares, map[string]any{
		"shares": []Share{{Name: "Docs", Path: "/docs"}},
		"office": true,
	})
	list, _ := json.Marshal(map[string]map[string]string{
		"lock": {"name": "Lock", "command": "loginctl lock-session"},
	})
	sendBody(protocol.TypeRunCommand, map[string]any{"commandList": string(list)})
	sendBody(protocol.TypeKVM, kvmPacket{Op: "hello", Pointer: true})
	sendBody(protocol.TypeMain, mainPacket{ID: testPeerID, Time: time.Now().UnixMilli()})
	sendBody(protocol.TypeClipboardConnect, clipboardBody{Content: "older", Timestamp: clipTime - 1000})
	sendBody(protocol.TypeFSResponse, FSResult{ID: "sentinel"})

	select {
	case res := <-answer:
		if res.ID != "sentinel" {
			t.Fatalf("answer = %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the sentinel answer never arrived")
	}

	c.mu.Lock()
	shares, commands, pointer, office, main := d.shares, d.commands, d.pointer, d.office, c.stored.Main
	c.mu.Unlock()
	if len(shares) != 1 || shares[0].Name != "Docs" || !office {
		t.Fatalf("shares = %+v, office = %v", shares, d.office)
	}
	if len(commands) != 1 || commands[0].Key != "lock" {
		t.Fatalf("commands = %+v", commands)
	}
	if !pointer {
		t.Fatal("the pointer capability was not recorded")
	}
	if main != testPeerID {
		t.Fatalf("main = %q", main)
	}
	c.clipMu.Lock()
	clip := c.clip
	c.clipMu.Unlock()
	if clip != "keep" {
		t.Fatalf("a stale clipboard offer replaced %q with %q", "keep", clip)
	}
}

// stubDesktopCommands puts harmless stand-ins for the programs the desktop
// actions run, so that routing every capability cannot ring, lock or notify on
// the machine running the test.
func stubDesktopCommands(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the stub programs are shell scripts, used on Linux")
	}
	bin := t.TempDir()
	for _, name := range []string{
		"notify-send", "canberra-gtk-play", "pw-play", "paplay",
		"loginctl", "pgrep", "playerctl", "wl-copy", "wl-paste",
	} {
		path := filepath.Join(bin, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

// TestReadLoopRoutesEveryCapability sends each capability through a paired
// readLoop and checks which ones reach the default branch. A capability that
// stops being handled shows up here even when its handler has no state worth
// checking.
func TestReadLoopRoutesEveryCapability(t *testing.T) {
	stubDesktopCommands(t)
	c := newTestCore(t)
	rec := &logRecorder{}
	c.log = slog.New(rec)
	theirs, answer := startPairedReadLoop(t, c)

	for _, typ := range protocol.Capabilities {
		switch typ {
		case protocol.TypeRing, protocol.TypeLock:
			// Their handlers start a goroutine that acts on the machine;
			// there is no way to wait for it before the stub PATH goes
			// away. The routing table still classes them as handled.
			continue
		}
		if capabilityRouting[typ] == moduleRouted {
			// A module handles it; this core has none registered.
			continue
		}
		// Not an object: handlers that decode the body give up at once,
		// while the switch still takes their case.
		p := protocol.Packet{Type: typ, Body: json.RawMessage(`"not an object"`)}
		if err := theirs.Send(p); err != nil {
			t.Fatalf("send %s: %v", typ, err)
		}
	}
	sentinel, err := protocol.New(protocol.TypeFSResponse, FSResult{ID: "sentinel"})
	if err != nil {
		t.Fatal(err)
	}
	if err := theirs.Send(sentinel); err != nil {
		t.Fatal(err)
	}
	select {
	case <-answer:
	case <-time.After(5 * time.Second):
		t.Fatal("the sentinel answer never arrived")
	}

	unhandled := rec.unhandled()
	for _, typ := range []string{protocol.TypePeer, protocol.TypeScroll, protocol.TypeStream} {
		if unhandled[typ] != 1 {
			t.Errorf("%q was unhandled %d times, want once", typ, unhandled[typ])
		}
		delete(unhandled, typ)
	}
	for typ, n := range unhandled {
		t.Errorf("%q reached the default branch %d times", typ, n)
	}
}
