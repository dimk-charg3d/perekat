package screen

import (
	"errors"
	"testing"
)

func frameFixture() Frame {
	return Frame{
		ID:           "f-1",
		Width:        800,
		Height:       600,
		SourceWidth:  1600,
		SourceHeight: 1200,
		Orientation:  Landscape,
		Region:       Region{X: 100, Y: 200, W: 800, H: 600},
	}
}

func TestBindMapsTheShownPictureToTheScreen(t *testing.T) {
	f := frameFixture()
	point, err := Bind(f, Gesture{FrameID: "f-1", Orientation: "landscape", X: 0, Y: 0})
	if err != nil {
		t.Fatal(err)
	}
	if point.X != 100 || point.Y != 200 {
		t.Fatalf("top left = %+v", point)
	}
	point, err = Bind(f, Gesture{FrameID: "f-1", X: 1, Y: 1, X2: 0.5, Y2: 0.5, Swipe: true})
	if err != nil {
		t.Fatal(err)
	}
	if point.X != 899 || point.Y != 799 || point.X2 != 500 || point.Y2 != 500 {
		t.Fatalf("far edge = %+v", point)
	}
}

func TestBindRefusesAStaleOrTurnedFrame(t *testing.T) {
	f := frameFixture()
	if _, err := Bind(Frame{}, Gesture{X: 0.5, Y: 0.5}); !errors.Is(err, ErrNoFrame) {
		t.Fatalf("no frame = %v", err)
	}
	if _, err := Bind(f, Gesture{FrameID: "f-0", X: 0.5, Y: 0.5}); !errors.Is(err, ErrStaleFrame) {
		t.Fatalf("old frame = %v", err)
	}
	if _, err := Bind(f, Gesture{Orientation: "portrait", X: 0.5, Y: 0.5}); !errors.Is(err, ErrOrientation) {
		t.Fatalf("turned frame = %v", err)
	}
	if _, err := Bind(f, Gesture{X: 1.5, Y: 0.5}); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("outside fraction = %v", err)
	}
	if _, err := Bind(f, Gesture{X: 0.5, Y: -0.1}); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("negative fraction = %v", err)
	}
}

func TestCheckOrientation(t *testing.T) {
	f := frameFixture()
	if err := CheckOrientation(f, 1600, 1200); err != nil {
		t.Fatalf("same orientation: %v", err)
	}
	if err := CheckOrientation(f, 1200, 1600); !errors.Is(err, ErrOrientation) {
		t.Fatalf("rotated display = %v", err)
	}
	if err := CheckOrientation(f, 0, 0); err != nil {
		t.Fatalf("unknown display size: %v", err)
	}
	if err := CheckOrientation(Frame{}, 1200, 1600); err != nil {
		t.Fatalf("a frame without orientation: %v", err)
	}
}

func TestCheckBounds(t *testing.T) {
	if err := CheckBounds(0, 0, 100, 200); err != nil {
		t.Fatal(err)
	}
	if err := CheckBounds(99, 199, 100, 200); err != nil {
		t.Fatal(err)
	}
	for _, p := range [][2]int{{100, 0}, {0, 200}, {-1, 0}, {0, -1}} {
		if err := CheckBounds(p[0], p[1], 100, 200); !errors.Is(err, ErrOutOfBounds) {
			t.Fatalf("point %v = %v", p, err)
		}
	}
	if err := CheckBounds(1000, 1000, 0, 0); err != nil {
		t.Fatalf("unknown size: %v", err)
	}
}
