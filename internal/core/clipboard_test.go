package core

import (
	"strings"
	"testing"

	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
)

// TestLocalClipboardEchoGuard locks the rule that text already recorded as
// coming from a peer is not broadcast again by the local clipboard watcher.
func TestLocalClipboardEchoGuard(t *testing.T) {
	c := newTestCore(t)
	c.clipMu.Lock()
	c.clip, c.clipTime = "from-peer", 1234
	c.clipMu.Unlock()

	c.localClipboard("from-peer", false)
	c.clipMu.Lock()
	clip, at := c.clip, c.clipTime
	c.clipMu.Unlock()
	if clip != "from-peer" || at != 1234 {
		t.Fatalf("echo changed the clip state: %q, %d", clip, at)
	}
	if clips := c.Clips(); len(clips) != 0 {
		t.Fatalf("echo was added to the history: %+v", clips)
	}

	// Empty and oversized texts are ignored too.
	c.localClipboard("", false)
	c.localClipboard(strings.Repeat("x", maxClipboard+1), false)
	c.clipMu.Lock()
	clip = c.clip
	c.clipMu.Unlock()
	if clip != "from-peer" {
		t.Fatalf("clip = %q", clip)
	}

	// A new local copy is recorded and remembered.
	c.localClipboard("local", false)
	c.clipMu.Lock()
	clip, at = c.clip, c.clipTime
	c.clipMu.Unlock()
	if clip != "local" || at == 0 {
		t.Fatalf("local copy: %q, %d", clip, at)
	}
	clips := c.Clips()
	if len(clips) != 1 || clips[0].Text != "local" || clips[0].From != c.links.Self.DeviceName {
		t.Fatalf("history = %+v", clips)
	}

	// What is already in the clipboard at startup is kept but not shared.
	c.localClipboard("startup", true)
	c.clipMu.Lock()
	clip, at = c.clip, c.clipTime
	c.clipMu.Unlock()
	if clip != "startup" || at != 0 {
		t.Fatalf("initial copy: %q, %d", clip, at)
	}
	for _, e := range c.Clips() {
		if e.Text == "startup" {
			t.Fatal("the startup clipboard was added to the history")
		}
	}
}

// TestSeenImage locks the picture echo guard: a picture is reported as seen
// only the second time.
func TestSeenImage(t *testing.T) {
	a := []byte("png-A-from-TestSeenImage")
	b := []byte("png-B-from-TestSeenImage")
	if seenImage(a) {
		t.Fatal("a new picture is not seen")
	}
	if !seenImage(a) {
		t.Fatal("the same picture should be seen the second time")
	}
	if seenImage(b) {
		t.Fatal("a different picture is not seen")
	}
	if !seenImage(b) {
		t.Fatal("the second picture should be seen the second time")
	}
}

// TestClipboardConnectStaleIgnored locks the timestamp comparison of the
// connect offer: an older or untimed offer does not replace the local copy.
func TestClipboardConnectStaleIgnored(t *testing.T) {
	c := newTestCore(t)
	c.clipMu.Lock()
	c.clip, c.clipTime = "keep", 1000
	c.clipMu.Unlock()

	l := &link.Link{Peer: protocol.Identity{DeviceID: testPeerID, DeviceName: "Peer"}}
	for _, ts := range []int64{0, 500, 1000} {
		p, err := protocol.New(protocol.TypeClipboardConnect, clipboardBody{Content: "older", Timestamp: ts})
		if err != nil {
			t.Fatal(err)
		}
		c.handleClipboard(l, p)
		c.clipMu.Lock()
		clip := c.clip
		c.clipMu.Unlock()
		if clip != "keep" {
			t.Fatalf("timestamp %d replaced the clipboard: %q", ts, clip)
		}
	}
}
