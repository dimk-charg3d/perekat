package core

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

// benchCapture builds a PNG of w x h with a gradient, so the encoder sees
// realistic work rather than a flat colour.
func benchCapture(b *testing.B, w, h int) []byte {
	b.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: uint8(x ^ y), A: 255})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		b.Fatal(err)
	}
	return out.Bytes()
}

// BenchmarkEncodeScreen measures the mux.go screen path: decode a capture,
// scale it down and encode it again.
func BenchmarkEncodeScreen(b *testing.B) {
	raw := benchCapture(b, 1600, 900)
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, _, _, err := EncodeScreen(raw, 800, 800, MaxScreenBytes, "jpeg", DefaultScreenQuality); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkScaleImage isolates the resize step, which is a pure allocation
// and pixel loop.
func BenchmarkScaleImage(b *testing.B) {
	img := image.NewRGBA(image.Rect(0, 0, 1600, 900))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		dst := scaleImage(img, 800, 450)
		if dst.Bounds().Dx() != 800 {
			b.Fatal("bad bounds")
		}
	}
}
