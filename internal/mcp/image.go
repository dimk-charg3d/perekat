package mcp

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
)

// boundPNG keeps an image within maxWidth, maxHeight and maxBytes by scaling
// it down. It returns the PNG and its size.
func boundPNG(data []byte, maxWidth, maxHeight, maxBytes int) ([]byte, int, int, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("not a supported image: %w", err)
	}
	if cfg.Width <= maxWidth && cfg.Height <= maxHeight && len(data) <= maxBytes {
		return data, cfg.Width, cfg.Height, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, err
	}
	w, h := fit(cfg.Width, cfg.Height, maxWidth, maxHeight)
	for {
		var buf bytes.Buffer
		if err := png.Encode(&buf, scaleNearest(img, w, h)); err != nil {
			return nil, 0, 0, err
		}
		if buf.Len() <= maxBytes || (w <= 1 && h <= 1) {
			return buf.Bytes(), w, h, nil
		}
		// Still too heavy: shrink by a quarter and try again.
		w, h = max(1, w*3/4), max(1, h*3/4)
	}
}

// fit scales (w, h) down to the box, never up.
func fit(w, h, maxW, maxH int) (int, int) {
	if maxW <= 0 {
		maxW = w
	}
	if maxH <= 0 {
		maxH = h
	}
	if w <= maxW && h <= maxH {
		return w, h
	}
	// Integer arithmetic keeps the aspect ratio close enough.
	if w*maxH >= h*maxW {
		return maxW, max(1, h*maxW/w)
	}
	return max(1, w*maxH/h), maxH
}

// scaleNearest resizes with nearest-neighbour sampling: fast, allocation-light
// and good enough for a screenshot that is only read by a model.
func scaleNearest(src image.Image, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	for y := 0; y < h; y++ {
		sy := b.Min.Y + y*sh/h
		for x := 0; x < w; x++ {
			sx := b.Min.X + x*sw/w
			r, g, bl, a := src.At(sx, sy).RGBA()
			i := dst.PixOffset(x, y)
			dst.Pix[i] = uint8(r >> 8)
			dst.Pix[i+1] = uint8(g >> 8)
			dst.Pix[i+2] = uint8(bl >> 8)
			dst.Pix[i+3] = uint8(a >> 8)
		}
	}
	return dst
}
