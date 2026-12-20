//go:build phone

package desktop

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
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

// The application may send a JPEG frame; the daemon always answers PNG.
func TestCaptureAcceptsJPEGFrame(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 64, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 4), G: uint8(y * 8), B: 0x20, A: 0xff})
		}
	}
	var frame bytes.Buffer
	if err := jpeg.Encode(&frame, img, nil); err != nil {
		t.Fatal(err)
	}
	data, err := capture(t, frame.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, format, err := image.DecodeConfig(bytes.NewReader(data)); err != nil || format != "png" {
		t.Fatalf("captured frame = %q, %v", format, err)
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

// hugePNGHeader is a valid PNG header that claims w x h pixels without
// carrying them: decoding it would allocate the whole picture.
func hugePNGHeader(w, h uint32) []byte {
	var ihdr []byte
	ihdr = binary.BigEndian.AppendUint32(ihdr, w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, 8, 2, 0, 0, 0) // 8-bit RGB, no interlace
	chunk := func(typ string, data []byte) []byte {
		var b []byte
		b = binary.BigEndian.AppendUint32(b, uint32(len(data)))
		b = append(b, typ...)
		b = append(b, data...)
		return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	}
	out := []byte("\x89PNG\r\n\x1a\n")
	out = append(out, chunk("IHDR", ihdr)...)
	return append(out, chunk("IEND", nil)...)
}

func TestCaptureRefusesHugeFrame(t *testing.T) {
	if _, err := capture(t, hugePNGHeader(20000, 20000)); err == nil {
		t.Fatal("a 400-megapixel frame was decoded")
	}
}
