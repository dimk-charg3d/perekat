package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/event"
	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/link"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/stream"
	"github.com/charg3d/perekat/internal/task"
	"github.com/charg3d/perekat/internal/trust"
)

// newTestCoreID is newTestCore with a chosen device id, so two cores can talk.
func newTestCoreID(t *testing.T, id string) *Core {
	t.Helper()
	dir := t.TempDir()
	cert, err := identity.LoadOrCreateCert(t.TempDir(), id)
	if err != nil {
		t.Fatalf("certificate: %v", err)
	}
	store, err := trust.Open(filepath.Join(dir, "paired.json"))
	if err != nil {
		t.Fatalf("trust store: %v", err)
	}
	c, err := New(slog.New(slog.NewTextHandler(io.Discard, nil)), link.Config{
		Self: protocol.Identity{
			DeviceID:             id,
			DeviceName:           "test-" + id[:4],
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

func leafCert(t *testing.T, c *Core) *x509.Certificate {
	t.Helper()
	leaf, err := x509.ParseCertificate(c.links.Cert.Certificate[0])
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return leaf
}

// pairCores makes each core trust the other's certificate before they link.
func pairCores(t *testing.T, a, b *Core) {
	t.Helper()
	if err := a.trust.Add(trust.Entry{ID: b.Self().DeviceID, Name: "B", Type: "desktop", Cert: leafCert(t, b).Raw}); err != nil {
		t.Fatal(err)
	}
	if err := b.trust.Add(trust.Entry{ID: a.Self().DeviceID, Name: "A", Type: "desktop", Cert: leafCert(t, a).Raw}); err != nil {
		t.Fatal(err)
	}
}

// connectCores links two cores over loopback and starts both read loops.
func connectCores(t *testing.T, a, b *Core) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	accepted := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			accepted <- err
			return
		}
		l, err := a.links.Accept(conn)
		if err != nil {
			accepted <- err
			return
		}
		a.attach(l)
		accepted <- nil
	}()

	conn, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	l, err := b.links.DialConn(conn, a.Self())
	if err != nil {
		t.Fatalf("dialing core B: %v", err)
	}
	b.attach(l)
	if err := <-accepted; err != nil {
		t.Fatalf("accepting core A: %v", err)
	}
}

func muxOf(t *testing.T, c *Core, peerID string) *stream.Mux {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c.mu.Lock()
		var m *stream.Mux
		if d := c.devices[peerID]; d != nil {
			m = d.mux
		}
		c.mu.Unlock()
		if m != nil {
			return m
		}
		if time.Now().After(deadline) {
			t.Fatal("stream mux was not started")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStreamTaskRoundTrip(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	connectCores(t, a, b)

	ma := muxOf(t, a, b.Self().DeviceID)
	_ = muxOf(t, b, a.Self().DeviceID)

	updates, cancel := b.Events().SubscribeTopics(event.TopicTaskState)
	defer cancel()

	ctx, cancelCtx := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelCtx()
	s, err := ma.Open(ctx, stream.OpenOptions{Service: taskService})
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	defer s.Close()
	if err := json.NewEncoder(s).Encode(task.Request{ID: "t1", Service: "perekat.health"}); err != nil {
		t.Fatalf("send request: %v", err)
	}

	dec := json.NewDecoder(s)
	var final task.Update
	for {
		var u task.Update
		if err := dec.Decode(&u); err != nil {
			t.Fatalf("read update: %v", err)
		}
		if u.IsFinal() {
			final = u
			break
		}
	}
	if final.State != task.StateDone {
		t.Fatalf("final state = %q (%s), want done", final.State, final.Err)
	}
	var health []LinkHealth
	if err := json.Unmarshal(final.Result, &health); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(health) == 0 {
		t.Fatal("the health task returned nothing")
	}

	select {
	case env := <-updates:
		if env.Topic != event.TopicTaskState {
			t.Fatalf("event topic = %q", env.Topic)
		}
		if u, ok := env.Payload.(task.Update); !ok || u.ID != "t1" {
			t.Fatalf("event payload = %#v", env.Payload)
		}
	case <-time.After(time.Second):
		t.Fatal("task progress was not published on the event bus")
	}
}

// A peer without the stream capability keeps the old payload path: no mux is
// started and nothing is forwarded.
func TestNoMuxWithoutStreamCapability(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	peer := protocol.Identity{
		DeviceID:             "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb",
		DeviceName:           "Legacy",
		DeviceType:           "desktop",
		ProtocolVersion:      protocol.Version,
		IncomingCapabilities: []string{protocol.TypePeer},
		OutgoingCapabilities: []string{protocol.TypePeer},
	}
	ours, _ := connectTestLink(t, a, peer)
	a.attach(ours)

	time.Sleep(50 * time.Millisecond)
	a.mu.Lock()
	m := a.devices[peer.DeviceID].mux
	a.mu.Unlock()
	if m != nil {
		t.Fatal("a peer without perekat.stream must not get a mux")
	}
	a.mu.Lock()
	health := health(a.devices[peer.DeviceID])
	a.mu.Unlock()
	if health.Streams {
		t.Error("stream support should be reported as absent")
	}
}

// openOn opens a stream service from a to b.
func openOn(t *testing.T, a, b *Core, service string) stream.Stream {
	t.Helper()
	m := muxOf(t, a, b.Self().DeviceID)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := m.Open(ctx, stream.OpenOptions{Service: service})
	if err != nil {
		t.Fatalf("open %s: %v", service, err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestStreamComputeService(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)

	var seen string
	b.SetStreamServices(&StreamServices{Compute: func(peer protocol.Identity) stream.ServiceHandler {
		return func(ctx context.Context, s stream.Stream) error {
			seen = peer.DeviceID
			line, err := bufio.NewReader(s).ReadString('\n')
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(s, "pong %s", line)
			return err
		}
	}})
	defer b.SetStreamServices(nil)
	connectCores(t, a, b)

	s := openOn(t, a, b, computeService)
	if _, err := fmt.Fprintln(s, "ping"); err != nil {
		t.Fatal(err)
	}
	got, err := bufio.NewReader(s).ReadString('\n')
	if err != nil && got == "" {
		t.Fatal(err)
	}
	if got != "pong ping\n" {
		t.Fatalf("answer = %q", got)
	}
	if seen != a.Self().DeviceID {
		t.Fatalf("handler saw peer %q, want %q", seen, a.Self().DeviceID)
	}
}

// Without an installed handler the service is not authorized: the open is
// reset instead of reaching a handler.
func TestStreamServiceNotInstalled(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	connectCores(t, a, b)

	s := openOn(t, a, b, computeService)
	if _, err := s.Read(make([]byte, 16)); err == nil {
		t.Fatal("an uninstalled service was accepted")
	}
}

// tinyPNG encodes a w x h opaque image.
func tinyPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestStreamScreenLimits(t *testing.T) {
	cases := []struct {
		name      string
		authorize error
		capture   func(context.Context) ([]byte, error)
		request   string
		wantError bool
		wantW     int
		wantH     int
	}{
		{name: "fits", capture: func(context.Context) ([]byte, error) { return tinyPNG(t, 8, 4), nil }, request: `{"maxWidth":64,"maxHeight":64}`, wantW: 8, wantH: 4},
		{name: "scales down", capture: func(context.Context) ([]byte, error) { return tinyPNG(t, 32, 8), nil }, request: `{"maxWidth":16,"format":"png"}`, wantW: 16, wantH: 4},
		{name: "bytes", capture: func(context.Context) ([]byte, error) { return tinyPNG(t, 8, 4), nil }, request: `{"maxBytes":8}`, wantError: true},
		{name: "denied", authorize: errors.New("no"), capture: func(context.Context) ([]byte, error) { return tinyPNG(t, 8, 4), nil }, wantError: true},
		{name: "capture fails", capture: func(context.Context) ([]byte, error) { return nil, errors.New("no display") }, wantError: true},
		{name: "times out", capture: func(ctx context.Context) ([]byte, error) { <-ctx.Done(); return nil, ctx.Err() }, request: `{"timeoutMs":1}`, wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
			b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
			pairCores(t, a, b)
			b.SetStreamServices(&StreamServices{Screen: func(protocol.Identity) stream.ServiceHandler {
				return ScreenHandler(func(context.Context) error { return tc.authorize }, tc.capture)
			}})
			defer b.SetStreamServices(nil)
			connectCores(t, a, b)

			s := openOn(t, a, b, screenService)
			if _, err := fmt.Fprintln(s, tc.request); err != nil {
				t.Fatal(err)
			}
			br := bufio.NewReader(s)
			line, err := br.ReadBytes('\n')
			if err != nil {
				t.Fatal(err)
			}
			var head screenHeader
			if err := json.Unmarshal(line, &head); err != nil {
				t.Fatal(err)
			}
			if tc.wantError {
				if head.Error == "" {
					t.Fatalf("header = %+v, want an error", head)
				}
				return
			}
			if head.Error != "" {
				t.Fatalf("header = %+v", head)
			}
			data := make([]byte, head.Bytes)
			if _, err := io.ReadFull(br, data); err != nil {
				t.Fatal(err)
			}
			if head.Width != 8 && tc.name != "scales down" || head.Height != 4 && tc.name != "scales down" || len(data) == 0 {
				t.Fatalf("header = %+v, %d bytes", head, len(data))
			}
			if tc.name == "scales down" && (head.Width != 16 || head.Height != 4) {
				t.Fatalf("header = %+v, want 16x4", head)
			}
		})
	}
}

// The default request asks for 1600 pixels of width and JPEG.
func TestEncodeScreenDefaults(t *testing.T) {
	raw := tinyPNG(t, 2000, 1000)
	data, w, h, err := EncodeScreen(raw, screenWidth(0), clampScreenLimit(0, MaxScreenHeight), MaxScreenBytes, screenFormat(""), 0)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if w != 1600 || h != 800 || cfg.Width != 1600 || cfg.Height != 800 {
		t.Fatalf("picture = %dx%d (config %dx%d), want 1600x800", w, h, cfg.Width, cfg.Height)
	}
	if format != "jpeg" {
		t.Fatalf("format = %q, want jpeg", format)
	}
}

// A small PNG asked back as PNG is not re-encoded.
func TestEncodeScreenKeepsSmallPNG(t *testing.T) {
	raw := tinyPNG(t, 8, 4)
	data, w, h, err := EncodeScreen(raw, 64, 64, MaxScreenBytes, "png", 0)
	if err != nil {
		t.Fatal(err)
	}
	if w != 8 || h != 4 || !bytes.Equal(data, raw) {
		t.Fatalf("picture = %dx%d, %d bytes; want the original", w, h, len(data))
	}
}

func TestOpenStream(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	b.SetStreamServices(&StreamServices{Screen: func(protocol.Identity) stream.ServiceHandler {
		return ScreenHandler(nil, func(context.Context) ([]byte, error) { return tinyPNG(t, 16, 8), nil })
	}})
	defer b.SetStreamServices(nil)
	connectCores(t, a, b)
	muxOf(t, a, b.Self().DeviceID)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := a.OpenStream(ctx, b.Self().DeviceID, screenService)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	info, data, err := RequestScreen(ctx, s, ScreenOptions{Format: "png"})
	if err != nil {
		t.Fatal(err)
	}
	if info.Width != 16 || info.Height != 8 || info.Format != "png" || len(data) == 0 {
		t.Fatalf("answer = %+v, %d bytes", info, len(data))
	}

	if _, err := a.OpenStream(ctx, "no-such-device", screenService); err == nil {
		t.Fatal("opening a stream to an unknown device succeeded")
	}
}

// bufferStream is an in-memory stream for the client helpers.
type bufferStream struct{ bytes.Buffer }

func (b *bufferStream) Close() error             { return nil }
func (b *bufferStream) Context() context.Context { return context.Background() }
func (b *bufferStream) ID() uint64               { return 1 }
func (b *bufferStream) Service() string          { return screenService }
func (b *bufferStream) Reset(error) error        { return nil }
func (b *bufferStream) CloseWrite() error        { return nil }

func TestRequestScreenAnswers(t *testing.T) {
	s := &bufferStream{}
	s.WriteString(`{"width":2,"height":1,"bytes":3,"format":"png"}` + "\n" + "abc")
	info, data, err := RequestScreen(context.Background(), s, ScreenOptions{Format: "png"})
	if err != nil {
		t.Fatal(err)
	}
	if info.Width != 2 || info.Height != 1 || info.Format != "png" || string(data) != "abc" {
		t.Fatalf("info = %+v, data = %q", info, data)
	}

	for _, answer := range []string{
		`{"error":"denied"}` + "\n",
		fmt.Sprintf(`{"bytes":%d}`+"\n", MaxScreenBytes+1),
		"not json\n",
	} {
		if _, _, err := RequestScreen(context.Background(), &bufferStream{Buffer: *bytes.NewBufferString(answer)}, ScreenOptions{}); err == nil {
			t.Fatalf("answer %q was accepted", answer)
		}
	}
}

// readStreamLine keeps what bufio.ReadBytes promises for ordinary lines and a
// last line at EOF, but stops a line that would grow past the limit.
func TestReadStreamLine(t *testing.T) {
	br := bufio.NewReaderSize(strings.NewReader("{\"a\":1}\n{\"b\":2}"), 4)
	line, err := readStreamLine(br, 32)
	if err != nil || string(line) != "{\"a\":1}\n" {
		t.Fatalf("first line = %q, %v", line, err)
	}
	line, err = readStreamLine(br, 32)
	if !errors.Is(err, io.EOF) || string(line) != "{\"b\":2}" {
		t.Fatalf("last line = %q, %v; want the line and EOF", line, err)
	}

	// Exactly at the limit still fits.
	br = bufio.NewReaderSize(strings.NewReader(strings.Repeat("y", 32)), 8)
	if line, err := readStreamLine(br, 32); len(line) != 32 || !errors.Is(err, io.EOF) {
		t.Fatalf("line at the limit = %d bytes, %v", len(line), err)
	}
	// One byte more is refused instead of buffered whole.
	br = bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 33)), 8)
	if _, err := readStreamLine(br, 32); !errors.Is(err, errStreamHeaderTooLarge) {
		t.Fatalf("line over the limit = %v, want errStreamHeaderTooLarge", err)
	}
}

func TestScreenHandlerRejectsOversizedRequest(t *testing.T) {
	s := &bufferStream{}
	s.WriteString(strings.Repeat("x", maxStreamHeader+1))
	authorized := false
	h := ScreenHandler(
		func(context.Context) error { authorized = true; return nil },
		func(context.Context) ([]byte, error) { return tinyPNG(t, 8, 4), nil },
	)
	if err := h(context.Background(), s); !errors.Is(err, errStreamHeaderTooLarge) {
		t.Fatalf("ScreenHandler = %v, want errStreamHeaderTooLarge", err)
	}
	if authorized {
		t.Fatal("an oversized request reached the policy")
	}
}

func TestRequestScreenRejectsOversizedAnswer(t *testing.T) {
	s := &bufferStream{}
	s.WriteString(strings.Repeat("x", maxStreamHeader+1))
	if _, _, err := RequestScreen(context.Background(), s, ScreenOptions{}); !errors.Is(err, errStreamHeaderTooLarge) {
		t.Fatalf("RequestScreen = %v, want errStreamHeaderTooLarge", err)
	}
}

func TestScreenDefaults(t *testing.T) {
	if got := screenWidth(0); got != DefaultScreenWidth {
		t.Fatalf("default width = %d", got)
	}
	if got := screenWidth(MaxScreenWidth + 100); got != MaxScreenWidth {
		t.Fatalf("wide request = %d", got)
	}
	if got := screenWidth(320); got != 320 {
		t.Fatalf("small request = %d", got)
	}
	if got := screenTimeout(0); got != DefaultScreenTimeout {
		t.Fatalf("default timeout = %s", got)
	}
	if got := screenTimeout(1); got != MinScreenTimeout {
		t.Fatalf("tiny timeout = %s", got)
	}
	if got := screenTimeout(1 << 30); got != MaxScreenTimeout {
		t.Fatalf("huge timeout = %s", got)
	}
}
