//go:build phone

package desktop

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"time"

	"github.com/charg3d/perekat/internal/phonehost"
)

// captureMaxWidth limits a captured frame: a tablet screen is wider than
// anyone needs to see it, and a smaller picture travels faster.
const captureMaxWidth = 1600

// captureTimeout is how long the application has to hand over a frame: the
// first one may wait for the user to allow screen capture.
const captureTimeout = 20 * time.Second

// captureMaxPixels refuses to decode a frame larger than this: a broken frame
// must not exhaust the daemon's memory before it is shrunk.
const captureMaxPixels = 40 << 20

// Capture takes one frame of the phone's screen as PNG. The application
// captures it on request through MediaProjection; nothing runs in between.
func Capture() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), captureTimeout)
	defer cancel()
	raw, err := phonehost.Screen(ctx)
	if err != nil {
		return nil, fmt.Errorf("phone screen: %w", err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode frame header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > captureMaxPixels {
		return nil, fmt.Errorf("the frame is %dx%d, too large to decode", cfg.Width, cfg.Height)
	}
	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode %s frame: %w", format, err)
	}
	var out bytes.Buffer
	if err := png.Encode(&out, shrink(img, captureMaxWidth)); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// shrink scales a picture down to at most maxWidth, keeping its proportions.
// Each target pixel is the average of the source pixels it covers, which
// keeps text readable. A picture already narrow enough is returned as is.
func shrink(img image.Image, maxWidth int) image.Image {
	b := img.Bounds()
	if b.Dx() <= maxWidth {
		return img
	}
	w := maxWidth
	h := b.Dy() * maxWidth / b.Dx()
	if h < 1 {
		h = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	scaleX := float64(b.Dx()) / float64(w)
	scaleY := float64(b.Dy()) / float64(h)
	for y := 0; y < h; y++ {
		y0 := b.Min.Y + int(float64(y)*scaleY)
		y1 := b.Min.Y + int(float64(y+1)*scaleY)
		if y1 <= y0 {
			y1 = y0 + 1
		}
		if y1 > b.Max.Y {
			y1 = b.Max.Y
		}
		for x := 0; x < w; x++ {
			x0 := b.Min.X + int(float64(x)*scaleX)
			x1 := b.Min.X + int(float64(x+1)*scaleX)
			if x1 <= x0 {
				x1 = x0 + 1
			}
			if x1 > b.Max.X {
				x1 = b.Max.X
			}
			var r, g, bl, a uint64
			var n uint64
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					cr, cg, cb, ca := img.At(xx, yy).RGBA()
					r += uint64(cr)
					g += uint64(cg)
					bl += uint64(cb)
					a += uint64(ca)
					n++
				}
			}
			if n == 0 {
				continue
			}
			dst.Set(x, y, color.RGBA64{
				R: uint16(r / n), G: uint16(g / n), B: uint16(bl / n), A: uint16(a / n),
			})
		}
	}
	return dst
}
