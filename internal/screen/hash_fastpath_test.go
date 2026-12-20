package screen

import (
	"image"
	"testing"
)

// hiddenImage keeps the pixel data but hides the concrete type, so the hasher
// takes the generic image.Image path.
type hiddenImage struct{ image.Image }

// TestHashFastPathMatchesGeneric guards the *image.RGBA shortcut in hashImage
// and hashRect: it must produce exactly the hash of the At-based path, or a
// frame would get a different id depending on its decoder.
func TestHashFastPathMatchesGeneric(t *testing.T) {
	img := testImage(37, 23, gradient)
	generic := hiddenImage{img}
	if got, want := PixelHash(img), PixelHash(generic); got != want {
		t.Fatalf("PixelHash fast path = %s, generic = %s", got, want)
	}
	for _, r := range []image.Rectangle{
		image.Rect(0, 0, 37, 23),
		image.Rect(3, 5, 21, 19),
		image.Rect(30, 18, 37, 23),
	} {
		if got, want := hashRect(img, r), hashRect(generic, r); got != want {
			t.Fatalf("hashRect(%v) fast path = %s, generic = %s", r, got, want)
		}
	}
}
