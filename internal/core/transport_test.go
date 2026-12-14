package core

import (
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
)

func TestJitterBounds(t *testing.T) {
	d := time.Second
	if got := jitter(d, 0); got != d/2 {
		t.Errorf("jitter at 0 = %v, want %v", got, d/2)
	}
	if got := jitter(d, 0.999); got < d/2 || got >= d {
		t.Errorf("jitter at 0.999 = %v, want it within [%v, %v)", got, d/2, d)
	}
	// A zero delay stays zero.
	if got := jitter(0, 0.5); got != 0 {
		t.Errorf("jitter of zero = %v, want 0", got)
	}
}

func TestBackoffGrowsAndResets(t *testing.T) {
	var b backoff
	now := time.Unix(1000, 0)
	if !b.ready(now) {
		t.Fatal("a zero backoff must be ready")
	}
	b.fail(now, 0)
	if b.delay != dialBackoffBase {
		t.Fatalf("first delay = %v, want %v", b.delay, dialBackoffBase)
	}
	if b.ready(now) {
		t.Fatal("must not be ready right after a failure")
	}
	if !b.ready(now.Add(dialBackoffBase)) {
		t.Fatal("must be ready after the delay")
	}
	b.fail(now, 0)
	if b.delay != 2*dialBackoffBase {
		t.Fatalf("second delay = %v, want %v", b.delay, 2*dialBackoffBase)
	}
	for range 20 {
		b.fail(now, 0)
	}
	if b.delay > dialBackoffMax {
		t.Fatalf("delay grew past the cap: %v", b.delay)
	}
	b.ok()
	if !b.ready(now) || b.delay != 0 {
		t.Fatalf("ok() left delay %v, ready %v", b.delay, b.ready(now))
	}
}

func linkFor(id string, relayed, dialed bool) *link.Link {
	return &link.Link{
		Peer: protocol.Identity{
			DeviceID:             id,
			ProtocolVersion:      protocol.Version,
			IncomingCapabilities: []string{protocol.TypePeer},
		},
		Relayed: relayed,
		Dialed:  dialed,
	}
}

func TestKeepNewLink(t *testing.T) {
	const self = "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa"
	const peer = "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb"
	// self is smaller, so the link dialled by self is the agreed one.
	agreed := linkFor(peer, false, true)
	other := linkFor(peer, false, false)

	cases := []struct {
		name        string
		old, next   *link.Link
		preferRelay bool
		want        bool
	}{
		{"no current link", nil, agreed, false, true},
		{"relay upgraded to lan", linkFor(peer, true, false), agreed, false, true},
		{"lan is not traded for relay", agreed, linkFor(peer, true, false), false, false},
		{"relay preferred wins", agreed, linkFor(peer, true, false), true, true},
		{"direct kept over relay when relay preferred", linkFor(peer, true, false), agreed, true, false},
		{"same transport, agreed link replaces other", other, agreed, false, true},
		{"same transport, other link is rejected", agreed, other, false, false},
		{"same transport, both dialed is fine", agreed, linkFor(peer, false, true), false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := keepNewLink(tc.old, tc.next, self, tc.preferRelay); got != tc.want {
				t.Errorf("keepNewLink(...) = %v, want %v", got, tc.want)
			}
		})
	}
}
