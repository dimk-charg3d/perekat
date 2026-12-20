package screen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
)

// DefaultTile is the tile edge in pixels: 64 keeps a row of a tablet screen to
// a few dozen tiles, so a small change touches one or two of them.
const DefaultTile = 64

// Tile is one cell of a frame. Index is row-major, X and Y are absolute in the
// picture, and Len is the encoded size of the tile in a delta payload.
type Tile struct {
	Index int    `json:"index"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
	W     int    `json:"w"`
	H     int    `json:"h"`
	Hash  string `json:"hash,omitempty"`
	Len   int    `json:"len,omitempty"`
}

// Rect is the tile as an image rectangle.
func (t Tile) Rect() image.Rectangle { return image.Rect(t.X, t.Y, t.X+t.W, t.Y+t.H) }

// Grid lays a tile grid over bounds without looking at pixels. The geometry is
// deterministic, so a client can rebuild the same grid from the frame size.
func Grid(bounds image.Rectangle, size int) []Tile {
	if size <= 0 {
		size = DefaultTile
	}
	// The grid size is known before the loop, so the slice is made once: a
	// growing slice copied every tile several times per frame.
	cols := (bounds.Dx() + size - 1) / size
	rows := (bounds.Dy() + size - 1) / size
	tiles := make([]Tile, 0, cols*rows)
	index := 0
	for y := bounds.Min.Y; y < bounds.Max.Y; y += size {
		for x := bounds.Min.X; x < bounds.Max.X; x += size {
			tiles = append(tiles, Tile{
				Index: index,
				X:     x,
				Y:     y,
				W:     min(size, bounds.Max.X-x),
				H:     min(size, bounds.Max.Y-y),
			})
			index++
		}
	}
	return tiles
}

// DiffTiles compares two pictures tile by tile and returns the changed ones.
// The second result is true when a full frame is needed: the pictures differ in
// size, so no tile of one maps onto the other.
func DiffTiles(prev, next image.Image, size int) ([]Tile, bool) {
	if size <= 0 {
		size = DefaultTile
	}
	pb, nb := prev.Bounds(), next.Bounds()
	if pb.Dx() != nb.Dx() || pb.Dy() != nb.Dy() {
		return Grid(nb, size), true
	}
	grid := Grid(nb, size)
	changed := make([]Tile, 0, 8)
	// One hasher and one row buffer serve every tile: a fresh hasher and a
	// hex string per tile were millions of allocations per frame.
	h := sha256.New()
	row := make([]byte, 0, size*4)
	before := make([]byte, 0, sha256.Size)
	after := make([]byte, 0, sha256.Size)
	for _, t := range grid {
		h.Reset()
		before, row = hashRectDigest(h, prev, t.Rect(), row, before[:0])
		h.Reset()
		after, row = hashRectDigest(h, next, t.Rect(), row, after[:0])
		if !bytes.Equal(before, after) {
			t.Hash = hex.EncodeToString(after)
			changed = append(changed, t)
		}
	}
	return changed, false
}

// EncodeTiles encodes every tile of img and returns them with their lengths
// filled in, plus the concatenated payload a client applies in order.
func EncodeTiles(img image.Image, tiles []Tile, format string, quality int) ([]Tile, []byte, error) {
	if format != "jpeg" && format != "png" {
		return nil, nil, fmt.Errorf("unknown tile format %q (want jpeg or png)", format)
	}
	out := make([]Tile, len(tiles))
	var payload bytes.Buffer
	for i, t := range tiles {
		sub := cropImage(img, t.Rect())
		var buf bytes.Buffer
		var err error
		if format == "png" {
			err = png.Encode(&buf, sub)
		} else {
			err = jpeg.Encode(&buf, sub, &jpeg.Options{Quality: min(max(quality, 1), 100)})
		}
		if err != nil {
			return nil, nil, fmt.Errorf("encode tile %d: %w", t.Index, err)
		}
		out[i] = t
		out[i].Len = buf.Len()
		payload.Write(buf.Bytes())
	}
	return out, payload.Bytes(), nil
}

// ApplyTiles rebuilds a picture from a base frame and the changed tiles. It is
// the client side of the delta, and the check that a delta never silently
// corrupts a frame: a tile that does not fit its rectangle is an error.
func ApplyTiles(base image.Image, tiles []Tile, payload []byte) (image.Image, error) {
	dst := copyToRGBA(base)
	offset := 0
	for _, t := range tiles {
		if t.Len <= 0 {
			return nil, fmt.Errorf("tile %d has no data", t.Index)
		}
		if offset+t.Len > len(payload) {
			return nil, fmt.Errorf("tile %d wants %d bytes, only %d left", t.Index, t.Len, len(payload)-offset)
		}
		sub, _, err := image.Decode(bytes.NewReader(payload[offset : offset+t.Len]))
		if err != nil {
			return nil, fmt.Errorf("decode tile %d: %w", t.Index, err)
		}
		if sub.Bounds().Dx() != t.W || sub.Bounds().Dy() != t.H {
			return nil, fmt.Errorf("tile %d is %dx%d, expected %dx%d", t.Index, sub.Bounds().Dx(), sub.Bounds().Dy(), t.W, t.H)
		}
		draw.Draw(dst, t.Rect(), sub, sub.Bounds().Min, draw.Src)
		offset += t.Len
	}
	if offset != len(payload) {
		return nil, fmt.Errorf("%d trailing bytes after the last tile", len(payload)-offset)
	}
	return dst, nil
}

// cropImage returns the rectangle of img as a new RGBA picture. A rectangle
// outside the picture is an empty result rather than a panic.
func cropImage(img image.Image, r image.Rectangle) *image.RGBA {
	r = r.Intersect(img.Bounds())
	if r.Empty() {
		return image.NewRGBA(image.Rect(0, 0, 0, 0))
	}
	dst := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(dst, dst.Bounds(), img, r.Min, draw.Src)
	return dst
}

// copyToRGBA returns the whole picture as RGBA, leaving the source untouched.
func copyToRGBA(img image.Image) *image.RGBA {
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst
}
