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
	var buf [4]byte
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			buf[0], buf[1], buf[2], buf[3] = byte(r>>8), byte(g>>8), byte(bl>>8), byte(a>>8)
			h.Write(buf[:])
		}
	}
}

// hashRect hashes one rectangle of an image; tiles compare these.
func hashRect(img image.Image, r image.Rectangle) string {
	h := sha256.New()
	var buf [4]byte
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			rr, gg, bb, aa := img.At(x, y).RGBA()
			buf[0], buf[1], buf[2], buf[3] = byte(rr>>8), byte(gg>>8), byte(bb>>8), byte(aa>>8)
			h.Write(buf[:])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
