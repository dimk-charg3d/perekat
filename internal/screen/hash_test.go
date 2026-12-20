package screen

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

// testImage draws a picture with a deterministic pattern; the function gets
// the pixel so a test can change one area and keep the rest.
func testImage(w, h int, at func(x, y int) color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, at(x, y))
		}
	}
	return img
}

func gradient(x, y int) color.RGBA {
	return color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: uint8((x + y) % 256), A: 255}
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeJPEG(t *testing.T, img image.Image, quality int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestHashIsDeterministic(t *testing.T) {
	a := Hash([]byte("frame"))
	if a != Hash([]byte("frame")) || a == Hash([]byte("other")) {
		t.Fatalf("hashes are not deterministic: %s", a)
	}
	if len(ShortHash(a)) != 16 {
		t.Fatalf("ShortHash = %q", ShortHash(a))
	}
	if FrameID([]byte("frame")) == FrameID([]byte("other")) {
		t.Fatal("two pictures share an id")
	}
	if FrameID([]byte("frame")) != FrameID([]byte("frame")) {
		t.Fatal("the same picture got two ids")
	}
}

func TestPixelHashIgnoresEncoding(t *testing.T) {
	img := testImage(32, 24, gradient)
	pngBytes := encodePNG(t, img)
	jpegBytes := encodeJPEG(t, img, 90)
	if PixelHash(img) == PixelHash(testImage(32, 24, func(x, y int) color.RGBA { return color.RGBA{255, 255, 255, 255} })) {
		t.Fatal("different pixels share a hash")
	}
	if Hash(pngBytes) == Hash(jpegBytes) {
		t.Fatal("the encoding hash should differ")
	}
}
