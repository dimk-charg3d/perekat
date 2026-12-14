package core

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/relay"
)

// TestLinkLossTriggersRelayDial checks that losing a direct link immediately
// starts a relay dial instead of waiting for the next retry tick.
func TestLinkLossTriggersRelayDial(t *testing.T) {
	// A port that was just free refuses connections at once.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().(*net.TCPAddr)
	ln.Close()

	c := newTestCore(t)
	c.relayCtx = context.Background()
	cfg := relay.Config{Host: "127.0.0.1", Port: addr.Port}
	c.relay = &relaySession{
		cfg:    cfg,
		stop:   func() {},
		client: &relay.Client{Config: cfg, Self: c.Self(), Log: c.log},
	}

	l := testLink(t, c, testPeerID, "Peer", "desktop")
	d := &device{identity: l.Peer, link: l}
	c.devices[testPeerID] = d

	c.noteDisconnected(l)

	deadline := time.Now().Add(3 * time.Second)
	for {
		c.mu.Lock()
		b := c.relayBackoff[testPeerID]
		failed := b != nil && !b.next.IsZero()
		c.mu.Unlock()
		if failed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the lost link did not trigger a relay dial")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
