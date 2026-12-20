package screen

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"image"
)

// Hash is the full hex SHA-256 of data. It is used for frame identity and for
// tile comparison, where a collision would show the wrong pixels.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ShortHash trims a hash to the 16 hex digits a frame id carries: long enough
// to tell screens apart, short enough to read in a log or a prompt.
func ShortHash(hash string) string {
	if len(hash) > 16 {
		return hash[:16]
	}
	return hash
}

// FrameID is the content address of a rendered picture: the same bytes always
// get the same id, so a client can say "I already have this one".
func FrameID(data []byte) string { return "f-" + ShortHash(Hash(data)) }

// PixelHash hashes the pixels of an image, ignoring how it was encoded. Two
// PNGs of the same screen saved differently share it.
func PixelHash(img image.Image) string {
	h := sha256.New()
	hashImage(h, img)
	return hex.EncodeToString(h.Sum(nil))
}

// hashImage writes the RGBA values of img, row by row, into h.
func hashImage(h hash.Hash, img image.Image) {
	b := img.Bounds()
	var row []byte
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row = appendPixels(row[:0], img, image.Rect(b.Min.X, y, b.Max.X, y+1))
		h.Write(row)
	}
}

// hashRect hashes one rectangle of an image; tiles compare these.
func hashRect(img image.Image, r image.Rectangle) string {
	sum, _ := hashRectDigest(sha256.New(), img, r, nil, make([]byte, 0, sha256.Size))
	return hex.EncodeToString(sum)
}

// hashRectDigest hashes r into h and returns the digest with the row buffer
// reused by the next call. The digest is written into sum, which the caller
// owns: a fresh hasher, digest array and hex string per tile were most of the
// allocations of a diff. The caller resets h between rectangles.
func hashRectDigest(h hash.Hash, img image.Image, r image.Rectangle, row, sum []byte) ([]byte, []byte) {
	r = r.Intersect(img.Bounds())
	if cap(row) < r.Dx()*4 {
		row = make([]byte, 0, r.Dx()*4)
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row = appendPixels(row[:0], img, image.Rect(r.Min.X, y, r.Max.X, y+1))
		h.Write(row)
	}
	return h.Sum(sum[:0]), row
}

// appendPixels appends the RGBA bytes of r to dst. An *image.RGBA is read
// straight from Pix: going through At boxes every pixel into a color.Color,
// which was one allocation per pixel of every compared tile.
func appendPixels(dst []byte, img image.Image, r image.Rectangle) []byte {
	if src, ok := img.(*image.RGBA); ok {
		for y := r.Min.Y; y < r.Max.Y; y++ {
			i := src.PixOffset(r.Min.X, y)
			dst = append(dst, src.Pix[i:i+r.Dx()*4]...)
		}
		return dst
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			rr, gg, bb, aa := img.At(x, y).RGBA()
			dst = append(dst, byte(rr>>8), byte(gg>>8), byte(bb>>8), byte(aa>>8))
		}
	}
	return dst
}
