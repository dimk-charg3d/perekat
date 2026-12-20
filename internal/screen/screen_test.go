package screen

import (
	"encoding/json"
	"image"
	"testing"
)

func TestRegionJSON(t *testing.T) {
	var r Region
	if err := json.Unmarshal([]byte(`[10,20,30,40]`), &r); err != nil {
		t.Fatal(err)
	}
	if r != (Region{X: 10, Y: 20, W: 30, H: 40}) {
		t.Fatalf("array region = %+v", r)
	}
	out, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `[10,20,30,40]` {
		t.Fatalf("marshaled region = %s", out)
	}
	if err := json.Unmarshal([]byte(`{"x":1,"y":2,"w":3,"h":4}`), &r); err != nil {
		t.Fatal(err)
	}
	if r != (Region{X: 1, Y: 2, W: 3, H: 4}) {
		t.Fatalf("object region = %+v", r)
	}
	if err := json.Unmarshal([]byte(`[1,2,3]`), &r); err == nil {
		t.Fatal("a three-number region was accepted")
	}
	if err := json.Unmarshal([]byte(`"nope"`), &r); err == nil {
		t.Fatal("a string region was accepted")
	}
}

func TestRegionIntersectAndContains(t *testing.T) {
	r := Region{X: 10, Y: 10, W: 20, H: 20}
	bounds := image.Rect(0, 0, 15, 15)
	got, ok := r.Intersect(bounds)
	if !ok || got != (Region{X: 10, Y: 10, W: 5, H: 5}) {
		t.Fatalf("intersect = %+v, %v", got, ok)
	}
	if _, ok := (Region{X: 20, Y: 20, W: 5, H: 5}).Intersect(bounds); ok {
		t.Fatal("a region outside the bounds intersected")
	}
	if !r.Contains(10, 10) || !r.Contains(29, 29) || r.Contains(30, 30) {
		t.Fatal("contains is wrong at the edges")
	}
	if (Region{X: -1, Y: 0, W: 5, H: 5}).Valid() {
		t.Fatal("a negative region is valid")
	}
}

func TestOrientation(t *testing.T) {
	cases := []struct {
		w, h int
		want Orientation
	}{
		{1080, 2400, Portrait},
		{2400, 1080, Landscape},
		{100, 100, Square},
	}
	for _, tc := range cases {
		if got := OrientationOf(tc.w, tc.h); got != tc.want {
			t.Errorf("OrientationOf(%d,%d) = %s, want %s", tc.w, tc.h, got, tc.want)
		}
	}
	for in, want := range map[string]Orientation{
		"portrait":             Portrait,
		"PORTRAIT-UPSIDE-DOWN": Portrait,
		"reverse landscape":    Landscape,
		"square":               Square,
		"":                     "",
		"sideways":             "",
	} {
		if got := NormalizeOrientation(in); got != want {
			t.Errorf("NormalizeOrientation(%q) = %q, want %q", in, got, want)
		}
	}
	if got := RotationDegrees(3); got != 270 {
		t.Fatalf("RotationDegrees(3) = %d", got)
	}
}
