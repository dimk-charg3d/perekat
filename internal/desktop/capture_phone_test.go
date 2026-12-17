//go:build phone

package desktop

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/phonehost"
)

func testFrame(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 0x40, A: 0xff})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// capture runs Capture while the test plays the application: it waits for
// the request and answers with reply.
func capture(t *testing.T, reply []byte) ([]byte, error) {
	t.Helper()
	type result struct {
		data []byte
		err  error
	}
	got := make(chan result, 1)
	go func() {
		data, err := Capture()
		got <- result{data, err}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e, ok := phonehost.Next(ctx); !ok || e.Type != "screen" {
		t.Fatalf("request event = %+v, %v", e, ok)
	}
	phonehost.ScreenFrame(reply)
	r := <-got
	return r.data, r.err
}

func TestCaptureReturnsPNG(t *testing.T) {
	data, err := capture(t, testFrame(t, 400, 200))
	if err != nil {
		t.Fatal(err)
	}
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil || format != "png" {
		t.Fatalf("decode = %v, %q", err, format)
	}
	if b := img.Bounds(); b.Dx() != 400 || b.Dy() != 200 {
		t.Fatalf("bounds = %v", b)
	}
}

func TestCaptureShrinksWideFrame(t *testing.T) {
	data, err := capture(t, testFrame(t, 3200, 1600))
	if err != nil {
		t.Fatal(err)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != captureMaxWidth || b.Dy() != captureMaxWidth/2 {
		t.Fatalf("bounds = %v", b)
	}
}

func TestCaptureRejectsGarbage(t *testing.T) {
	if _, err := capture(t, []byte("not an image")); err == nil {
		t.Fatal("Capture accepted garbage")
	}
}
