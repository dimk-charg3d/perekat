package screen

import (
	"image"
	"image/color"
	"testing"
)

func TestGridCoversThePicture(t *testing.T) {
	grid := Grid(image.Rect(0, 0, 130, 70), 64)
	if len(grid) != 6 {
		t.Fatalf("grid has %d tiles, want 6", len(grid))
	}
	last := grid[len(grid)-1]
	if last.Index != 5 || last.X != 128 || last.Y != 64 || last.W != 2 || last.H != 6 {
		t.Fatalf("last tile = %+v", last)
	}
	for i, tile := range grid {
		if tile.Index != i {
			t.Fatalf("tile %d has index %d", i, tile.Index)
		}
	}
}

func TestDiffTiles(t *testing.T) {
	before := testImage(128, 128, gradient)
	after := testImage(128, 128, func(x, y int) color.RGBA {
		if x >= 70 && x < 80 && y >= 10 && y < 20 {
			return color.RGBA{255, 255, 255, 255}
		}
		return gradient(x, y)
	})
	changed, full := DiffTiles(before, after, 64)
	if full {
		t.Fatal("same size asked for a full frame")
	}
	if len(changed) != 1 {
		t.Fatalf("changed tiles = %d, want 1: %+v", len(changed), changed)
	}
	if changed[0].X != 64 || changed[0].Y != 0 {
		t.Fatalf("changed tile = %+v", changed[0])
	}
	if changed[0].Hash == "" {
		t.Fatal("changed tile has no hash")
	}

	unchanged, full := DiffTiles(before, testImage(128, 128, gradient), 64)
	if full || len(unchanged) != 0 {
		t.Fatalf("an identical picture changed %d tiles, full=%v", len(unchanged), full)
	}

	all, full := DiffTiles(before, testImage(64, 64, gradient), 64)
	if !full || len(all) != 1 {
		t.Fatalf("a resized picture = %d tiles, full=%v", len(all), full)
	}
}

func TestEncodeAndApplyTiles(t *testing.T) {
	base := testImage(128, 100, gradient)
	next := testImage(128, 100, func(x, y int) color.RGBA {
		if x >= 64 {
			return color.RGBA{10, 20, 30, 255}
		}
		return gradient(x, y)
	})
	changed, full := DiffTiles(base, next, 64)
	if full || len(changed) == 0 {
		t.Fatalf("diff = %d tiles, full=%v", len(changed), full)
	}
	tiles, payload, err := EncodeTiles(next, changed, "png", 80)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) == 0 {
		t.Fatal("empty payload")
	}
	for _, tile := range tiles {
		if tile.Len <= 0 {
			t.Fatalf("tile %+v has no length", tile)
		}
	}
	rebuilt, err := ApplyTiles(base, tiles, payload)
	if err != nil {
		t.Fatal(err)
	}
	if PixelHash(rebuilt) != PixelHash(next) {
		t.Fatal("the rebuilt picture differs from the full one")
	}
}

func TestApplyTilesRejectsBadPayload(t *testing.T) {
	base := testImage(64, 64, gradient)
	tiles, payload, err := EncodeTiles(base, Grid(base.Bounds(), 64), "png", 80)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyTiles(base, tiles, payload[:len(payload)-1]); err == nil {
		t.Fatal("a truncated payload was applied")
	}
	if _, err := ApplyTiles(base, tiles, append(payload, 0)); err == nil {
		t.Fatal("trailing bytes were accepted")
	}
	bad := tiles[0]
	bad.W++
	if _, err := ApplyTiles(base, []Tile{bad}, payload); err == nil {
		t.Fatal("a tile with the wrong size was applied")
	}
	if _, err := ApplyTiles(base, []Tile{{Index: 0, Len: 0}}, nil); err == nil {
		t.Fatal("a tile without data was applied")
	}
}
