package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/input"
	"github.com/charg3d/perekat/internal/phonehost"
	"github.com/charg3d/perekat/internal/screen"
)

// duplexStream is one stream.v1 connection with an input and an output side.
type duplexStream struct {
	in  *bytes.Buffer
	out bytes.Buffer
	ctx context.Context
}

func newDuplex(ctx context.Context) *duplexStream {
	return &duplexStream{in: &bytes.Buffer{}, ctx: ctx}
}

func (d *duplexStream) Read(p []byte) (int, error)  { return d.in.Read(p) }
func (d *duplexStream) Write(p []byte) (int, error) { return d.out.Write(p) }
func (d *duplexStream) Close() error                { return nil }
func (d *duplexStream) Context() context.Context    { return d.ctx }
func (d *duplexStream) ID() uint64                  { return 1 }
func (d *duplexStream) Service() string             { return "screen.v1" }
func (d *duplexStream) Reset(error) error           { return nil }
func (d *duplexStream) CloseWrite() error           { return nil }

func picture(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newScreenPipeline() *screen.Pipeline {
	return screen.NewPipeline(screen.Options{
		Redactor: &screen.Redactor{Denied: []string{"com.bitwarden"}, BlockDenied: true},
	})
}

// runScreen serves one request and reads the answer header and picture.
func runScreen(t *testing.T, pipeline *screen.Pipeline, req screen.Request,
	capture func(context.Context) ([]byte, error), hints screen.Hints) (screen.Response, []byte, error) {
	t.Helper()
	ds := newDuplex(context.Background())
	if err := screen.WriteRequest(ds.in, req); err != nil {
		t.Fatal(err)
	}
	if err := serveScreen(context.Background(), ds, "peer", nil, capture, pipeline,
		func(context.Context) screen.Hints { return hints }); err != nil {
		t.Fatal(err)
	}
	return screen.ReadResponse(bufio.NewReader(&ds.out), screen.MaxHeader)
}

func TestServeScreenLegacyFullFrame(t *testing.T) {
	raw := picture(t, 400, 300)
	resp, data, err := runScreen(t, newScreenPipeline(), screen.Request{},
		func(context.Context) ([]byte, error) { return raw, nil }, screen.Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Width != 400 || resp.Height != 300 || resp.Format != "jpeg" || resp.FrameID == "" || !resp.Full {
		t.Fatalf("response = %+v", resp)
	}
	if len(data) != resp.Bytes || len(data) == 0 {
		t.Fatalf("picture = %d bytes, header says %d", len(data), resp.Bytes)
	}
	if resp.Orientation != "landscape" {
		t.Fatalf("orientation = %q", resp.Orientation)
	}
}

func TestServeScreenUnchanged(t *testing.T) {
	pipeline := newScreenPipeline()
	raw := picture(t, 200, 100)
	capture := func(context.Context) ([]byte, error) { return raw, nil }
	first, _, err := runScreen(t, pipeline, screen.Request{}, capture, screen.Hints{})
	if err != nil {
		t.Fatal(err)
	}
	second, data, err := runScreen(t, pipeline, screen.Request{LastFrameID: first.FrameID}, capture, screen.Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if !second.Unchanged || second.FrameID != first.FrameID || len(data) != 0 {
		t.Fatalf("unchanged = %+v, %d bytes", second, len(data))
	}
}

func TestServeScreenProfileAndRegion(t *testing.T) {
	raw := picture(t, 800, 600)
	region := screen.Region{X: 100, Y: 50, W: 300, H: 200}
	resp, _, err := runScreen(t, newScreenPipeline(), screen.Request{Profile: "tiny", Region: &region},
		func(context.Context) ([]byte, error) { return raw, nil }, screen.Hints{})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Profile != "tiny" || resp.Width != 300 || resp.Height != 200 {
		t.Fatalf("response = %+v", resp)
	}
	if resp.Region == nil || *resp.Region != region || resp.SourceWidth != 800 || resp.SourceHeight != 600 {
		t.Fatalf("region/source = %+v", resp)
	}
}

func TestServeScreenAuthorizeRefusal(t *testing.T) {
	ds := newDuplex(context.Background())
	if err := screen.WriteRequest(ds.in, screen.Request{}); err != nil {
		t.Fatal(err)
	}
	captured := false
	err := serveScreen(context.Background(), ds, "peer",
		func(context.Context) error { return errors.New("not authorized: deny") },
		func(context.Context) ([]byte, error) { captured = true; return nil, nil },
		newScreenPipeline(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if captured {
		t.Fatal("the screen was captured after a refusal")
	}
	if _, _, err := screen.ReadResponse(bufio.NewReader(&ds.out), screen.MaxHeader); err == nil || !strings.Contains(err.Error(), "not authorized") {
		t.Fatalf("answer = %v", err)
	}
}

func TestServeScreenDisplayRefused(t *testing.T) {
	resp, _, err := runScreen(t, newScreenPipeline(), screen.Request{DisplayID: 1},
		func(context.Context) ([]byte, error) { return picture(t, 10, 10), nil }, screen.Hints{})
	if err == nil || !strings.Contains(err.Error(), "display 1") {
		t.Fatalf("answer = %v (%+v)", err, resp)
	}
}

func TestServeScreenPrivacyBlocksBeforeCapture(t *testing.T) {
	captured := false
	resp, _, err := runScreen(t, newScreenPipeline(), screen.Request{},
		func(context.Context) ([]byte, error) { captured = true; return picture(t, 10, 10), nil },
		screen.Hints{Package: "com.bitwarden"})
	if err == nil || !strings.Contains(err.Error(), screen.ErrBlockedApp.Error()) {
		t.Fatalf("answer = %v (%+v)", err, resp)
	}
	if captured {
		t.Fatal("a denied application was captured")
	}
}

func TestServeScreenCaptureTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	ds := newDuplex(ctx)
	if err := screen.WriteRequest(ds.in, screen.Request{TimeoutMs: 1000}); err != nil {
		t.Fatal(err)
	}
	err := serveScreen(ctx, ds, "peer", nil, func(ctx context.Context) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}, newScreenPipeline(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := screen.ReadResponse(bufio.NewReader(&ds.out), screen.MaxHeader); err == nil || !strings.Contains(err.Error(), "took longer") {
		t.Fatalf("answer = %v", err)
	}
}

// fakeTouch is a phone-style injector for the hint and guard tests.
type fakeTouch struct {
	tree []byte
	err  error
}

func (f *fakeTouch) Inject(input.Event) error { return nil }
func (f *fakeTouch) Close() error             { return nil }
func (f *fakeTouch) Tap(int, int, int) error  { return nil }
func (f *fakeTouch) Swipe(int, int, int, int, int) error {
	return nil
}
func (f *fakeTouch) UITree(context.Context) ([]byte, error) { return f.tree, f.err }

func TestScreenHints(t *testing.T) {
	phonehost.SetDisplaySize(1080, 2400)
	t.Cleanup(func() { phonehost.SetDisplaySize(0, 0) })

	tree := []byte(`{"package":"com.example","children":[{"password":true,"bounds":[10,20,110,80]}]}`)
	hints := screenHints(context.Background(), &fakeTouch{tree: tree})
	if hints.Package != "com.example" || len(hints.Regions) != 1 || hints.Regions[0] != (screen.Region{X: 10, Y: 20, W: 100, H: 60}) {
		t.Fatalf("hints = %+v", hints)
	}
	if hints.ScreenWidth != 1080 || hints.ScreenHeight != 2400 {
		t.Fatalf("hint screen = %dx%d", hints.ScreenWidth, hints.ScreenHeight)
	}

	if hints := screenHints(context.Background(), &fakeTouch{err: errors.New("no service")}); hints.Package != "" || len(hints.Regions) != 0 {
		t.Fatalf("failed tree gave hints: %+v", hints)
	}
	if hints := screenHints(context.Background(), &fakeInjector{}); hints.Package != "" || len(hints.Regions) != 0 {
		t.Fatalf("desktop injector gave hints: %+v", hints)
	}
}

func TestGuardGesture(t *testing.T) {
	phonehost.SetDisplaySize(0, 0)
	t.Cleanup(func() { phonehost.SetDisplaySize(0, 0) })
	pipeline := newScreenPipeline()
	scope := peerDeviceScope("peer", 0)
	if _, err := pipeline.Render(scope, screen.Request{}, picture(t, 400, 300), screen.Hints{}); err != nil {
		t.Fatal(err)
	}

	// Without a reported display size the pixel space is unknown: the frame
	// does not judge the point.
	if err := guardGesture(pipeline, scope, core.InputRequest{Op: core.InputTap, X: 500, Y: 20}); err != nil {
		t.Fatalf("no display size: %v", err)
	}

	phonehost.SetDisplaySize(400, 300)
	if err := guardGesture(pipeline, scope, core.InputRequest{Op: core.InputTap, X: 10, Y: 20}); err != nil {
		t.Fatalf("inside tap: %v", err)
	}
	if err := guardGesture(pipeline, scope, core.InputRequest{Op: core.InputTap, X: 500, Y: 20}); !errors.Is(err, screen.ErrOutOfBounds) {
		t.Fatalf("outside tap = %v", err)
	}
	if err := guardGesture(pipeline, scope, core.InputRequest{Op: core.InputSwipe, X: 0, Y: 0, X2: 400, Y2: 0}); !errors.Is(err, screen.ErrOutOfBounds) {
		t.Fatalf("outside swipe = %v", err)
	}
	if err := guardGesture(pipeline, scope, core.InputRequest{Op: core.InputSwipe, X: 0, Y: 0, X2: 399, Y2: 299}); err != nil {
		t.Fatalf("inside swipe: %v", err)
	}
	if err := guardGesture(pipeline, scope, core.InputRequest{Op: core.InputKey, Key: "back"}); err != nil {
		t.Fatalf("a key is not a pixel gesture: %v", err)
	}

	// The screen turned since the frame was taken.
	phonehost.SetDisplaySize(300, 400)
	if err := guardGesture(pipeline, scope, core.InputRequest{Op: core.InputTap, X: 10, Y: 20}); !errors.Is(err, screen.ErrOrientation) {
		t.Fatalf("turned screen = %v", err)
	}
}

func TestGuardGestureFrameBinding(t *testing.T) {
	phonehost.SetDisplaySize(400, 300)
	t.Cleanup(func() { phonehost.SetDisplaySize(0, 0) })
	pipeline := newScreenPipeline()
	scope := peerDeviceScope("peer", 0)
	if _, err := pipeline.Render(scope, screen.Request{}, picture(t, 400, 300), screen.Hints{}); err != nil {
		t.Fatal(err)
	}
	frame, ok := pipeline.Latest(scope)
	if !ok {
		t.Fatal("no frame after a render")
	}

	if err := guardGesture(pipeline, scope, core.InputRequest{Op: core.InputTap, X: 10, Y: 20, FrameID: frame.ID, Orientation: string(frame.Orientation)}); err != nil {
		t.Fatalf("gesture on the last frame: %v", err)
	}
	if err := guardGesture(pipeline, scope, core.InputRequest{Op: core.InputTap, X: 10, Y: 20, FrameID: "f-other"}); !errors.Is(err, screen.ErrStaleFrame) {
		t.Fatalf("gesture on another frame = %v", err)
	}
	if err := guardGesture(pipeline, scope, core.InputRequest{Op: core.InputTap, X: 10, Y: 20, Orientation: "portrait"}); !errors.Is(err, screen.ErrOrientation) {
		t.Fatalf("gesture with another orientation = %v", err)
	}
}

func TestGuardGestureWithoutFrame(t *testing.T) {
	if err := guardGesture(newScreenPipeline(), "nothing", core.InputRequest{Op: core.InputTap, X: 1, Y: 2}); err != nil {
		t.Fatalf("without a frame: %v", err)
	}
	// Naming a frame that does not exist is refused: the gesture may have
	// been drawn on a screen that is no longer there.
	if err := guardGesture(newScreenPipeline(), "nothing", core.InputRequest{Op: core.InputTap, X: 1, Y: 2, FrameID: "f-1"}); !errors.Is(err, screen.ErrNoFrame) {
		t.Fatalf("named frame without one = %v", err)
	}
}
