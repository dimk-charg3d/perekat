package link

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/protocol"
)

type fetchResult struct {
	data []byte
	err  error
}

func TestPayloadRoundTrip(t *testing.T) {
	a := testConfig(t, testIDa)
	b := testConfig(t, testIDb)
	la, lb := connectPair(t, a, b)

	id, wait, cancel, err := la.Payload.Offer()
	if err != nil {
		t.Skipf("no free payload port: %v", err)
	}
	defer cancel()

	payload := []byte("payload bytes over the side connection")
	ctx, cancelCtx := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelCtx()

	resCh := make(chan fetchResult, 1)
	go func() {
		var dst bytes.Buffer
		err := b.FetchPayload(ctx, lb, id, &dst, int64(len(payload)))
		resCh <- fetchResult{data: dst.Bytes(), err: err}
	}()

	if err := a.SendPayload(la, wait, bytes.NewReader(payload)); err != nil {
		t.Fatalf("send payload: %v", err)
	}
	res := <-resCh
	if res.err != nil {
		t.Fatalf("fetch payload: %v", res.err)
	}
	if !bytes.Equal(res.data, payload) {
		t.Errorf("payload = %q, want %q", res.data, payload)
	}
}

func TestPayloadRejectsUnpairedCertificate(t *testing.T) {
	a := testConfig(t, testIDa)
	b := testConfig(t, testIDb)
	c := testConfig(t, testIDc)
	la, lb := connectPair(t, a, b)
	laC, _ := connectPair(t, a, c)

	id, wait, cancel, err := lb.Payload.Offer()
	if err != nil {
		t.Skipf("no free payload port: %v", err)
	}
	defer cancel()

	ctx, cancelCtx := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelCtx()

	sendErr := make(chan error, 1)
	go func() {
		sendErr <- a.SendPayload(la, wait, strings.NewReader("secret"))
	}()

	var dst bytes.Buffer
	fetchErr := c.FetchPayload(ctx, laC, id, &dst, 6)
	if fetchErr == nil {
		t.Error("fetch over an unpaired link should fail")
	}
	if err := <-sendErr; err == nil {
		t.Error("send over an unpaired link should fail")
	}
}

func TestPayloadOfferCancel(t *testing.T) {
	a := testConfig(t, testIDa)
	b := testConfig(t, testIDb)
	la, _ := connectPair(t, a, b)

	_, wait, cancel, err := la.Payload.Offer()
	if err != nil {
		t.Skipf("no free payload port: %v", err)
	}
	cancel()
	if _, err := wait(); err == nil {
		t.Fatal("wait after cancel should fail")
	}
}

func TestSendPayloadWaitError(t *testing.T) {
	a := testConfig(t, testIDa)
	b := testConfig(t, testIDb)
	la, _ := connectPair(t, a, b)

	sentinel := errors.New("no download")
	err := a.SendPayload(la, func() (net.Conn, error) { return nil, sentinel }, strings.NewReader("x"))
	if !errors.Is(err, sentinel) {
		t.Fatalf("SendPayload = %v, want it to wrap %v", err, sentinel)
	}
}

func TestFetchPayloadDialError(t *testing.T) {
	a := testConfig(t, testIDa)
	b := testConfig(t, testIDb)
	la, _ := connectPair(t, a, b)

	// Reserve a port, then close it, so nothing listens there.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var dst bytes.Buffer
	if err := a.FetchPayload(ctx, la, port, &dst, 0); err == nil {
		t.Fatal("FetchPayload to a closed port should fail")
	}
}

func TestPayloadSizeLimits(t *testing.T) {
	cases := []struct {
		name string
		size int64
		ok   bool
	}{
		{"zero", 0, true},
		{"small", 1024, true},
		{"exactly at the limit", protocol.MaxPayloadSize, true},
		{"one over", protocol.MaxPayloadSize + 1, false},
		{"negative", -1, false},
		{"huge declared", math.MaxInt64, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkPayloadSize(c.size)
			if c.ok && err != nil {
				t.Fatalf("size %d: %v", c.size, err)
			}
			if !c.ok && err == nil {
				t.Fatalf("size %d was accepted", c.size)
			}
		})
	}
}

// An oversized declared size must be refused before a connection is opened:
// the link has no payload transport, so dialing would panic.
func TestFetchPayloadRejectsOversizedBeforeDial(t *testing.T) {
	l := &Link{}
	for _, size := range []int64{-1, protocol.MaxPayloadSize + 1, math.MaxInt64} {
		if err := (Config{}).FetchPayload(context.Background(), l, 1, &bytes.Buffer{}, size); err == nil {
			t.Errorf("FetchPayload(size %d) was accepted", size)
		}
	}
}

// gateReader sends nothing until its gate is closed, like a file that is
// offered but never delivered.
type gateReader struct{ gate <-chan struct{} }

func (g gateReader) Read([]byte) (int, error) {
	<-g.gate
	return 0, io.EOF
}

// A peer that offers a payload and then goes silent must not hold the
// receiver forever: the side connection has an idle deadline.
func TestFetchPayloadDropsIdlePeer(t *testing.T) {
	old := payloadIdle
	payloadIdle = 200 * time.Millisecond

	a := testConfig(t, testIDa)
	b := testConfig(t, testIDb)
	la, lb := connectPair(t, a, b)

	id, wait, cancel, err := la.Payload.Offer()
	if err != nil {
		payloadIdle = old
		t.Skipf("no free payload port: %v", err)
	}
	defer cancel()

	gate := make(chan struct{})
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		_ = a.SendPayload(la, wait, gateReader{gate: gate})
	}()
	// The sender reads payloadIdle while copying, so it must be over before
	// the value is put back.
	defer func() {
		close(gate)
		<-sent
		payloadIdle = old
	}()

	done := make(chan error, 1)
	go func() {
		var dst bytes.Buffer
		done <- b.FetchPayload(context.Background(), lb, id, &dst, 10)
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("fetching from a silent peer succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("FetchPayload waited forever on a silent peer")
	}
}
