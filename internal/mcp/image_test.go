package mcp

import (
	"bytes"
	"image/png"
	"testing"
)

func TestBoundPNGKeepsSmallImages(t *testing.T) {
	data := testPNG(t, 20, 10)
	got, w, h, err := boundPNG(data, 100, 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if w != 20 || h != 10 || !bytes.Equal(got, data) {
		t.Fatalf("got %dx%d, changed=%v", w, h, !bytes.Equal(got, data))
	}
}

func TestBoundPNGScalesDown(t *testing.T) {
	data := testPNG(t, 200, 100)
	got, w, h, err := boundPNG(data, 50, 50, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if w > 50 || h > 50 || w <= 0 || h <= 0 {
		t.Fatalf("size = %dx%d", w, h)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != w || cfg.Height != h {
		t.Fatalf("decoded = %dx%d, reported %dx%d", cfg.Width, cfg.Height, w, h)
	}
	// Aspect ratio stays close to 2:1.
	if w != 2*h && w != 2*h+1 {
		t.Fatalf("aspect ratio lost: %dx%d", w, h)
	}
}

func TestBoundPNGRespectsByteLimit(t *testing.T) {
	data := testPNG(t, 400, 400)
	got, w, h, err := boundPNG(data, 400, 400, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > 2000 {
		t.Fatalf("%d bytes at %dx%d, want at most 2000", len(got), w, h)
	}
}

func TestBoundPNGRejectsGarbage(t *testing.T) {
	if _, _, _, err := boundPNG([]byte("not a png"), 10, 10, 100); err == nil {
		t.Fatal("garbage was accepted")
	}
}
