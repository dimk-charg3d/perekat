package screen

import (
	"errors"
	"fmt"
	"math"
)

// The errors of a gesture that no longer matches what the person sees. They
// are values so a caller can tell a stale frame from a policy refusal, and the
// message says what to do next.
var (
	// ErrNoFrame is returned when a gesture arrives before any screenshot.
	ErrNoFrame = errors.New("no screenshot yet: take one before touching the screen")
	// ErrStaleFrame is returned when the frame the gesture was drawn on is no
	// longer the one the device shows.
	ErrStaleFrame = errors.New("stale_frame: the screen changed since that screenshot; take a new one")
	// ErrOrientation is returned when the screen turned between the picture
	// and the touch: the same point would land somewhere else.
	ErrOrientation = errors.New("orientation_changed: the screen rotated since that screenshot; take a new one")
	// ErrOutOfBounds is returned for a point outside the screen. adb refuses
	// only negative points and the Android service clamps silently, so the
	// check has to happen here.
	ErrOutOfBounds = errors.New("the point is outside the screen")
)

// Gesture is a touch described against one frame. Coordinates are fractions of
// the picture the client saw, not pixels: 0 is the left/top edge and 1 the
// right/bottom edge. FrameID ties the gesture to that exact picture, and
// Orientation is what the client believed the screen was; both are checked
// before anything is injected.
type Gesture struct {
	FrameID     string
	Orientation string
	X, Y        float64
	X2, Y2      float64
	Swipe       bool
}

// Point is a gesture resolved to pixels of the source screen.
type Point struct {
	X, Y, X2, Y2 int
}

// Bind resolves a gesture against the last frame of a device. It refuses when
// the frame is unknown, when the client names another frame, when the screen
// turned, or when a fraction is outside the picture. The fractions are of the
// shown picture, so a cropped frame maps through its region back to the screen.
func Bind(f Frame, g Gesture) (Point, error) {
	if f.ID == "" {
		return Point{}, ErrNoFrame
	}
	if g.FrameID != "" && g.FrameID != f.ID {
		return Point{}, fmt.Errorf("%w (have %s, the gesture names %s)", ErrStaleFrame, f.ID, g.FrameID)
	}
	if want := NormalizeOrientation(g.Orientation); want != "" && f.Orientation != "" && want != f.Orientation {
		return Point{}, fmt.Errorf("%w (the frame is %s, the gesture says %s)", ErrOrientation, f.Orientation, want)
	}
	shown := f.Shown()
	if !shown.Valid() {
		return Point{}, ErrNoFrame
	}
	px, py, err := fractionPoint(shown, g.X, g.Y)
	if err != nil {
		return Point{}, err
	}
	out := Point{X: px, Y: py}
	if g.Swipe {
		px2, py2, err := fractionPoint(shown, g.X2, g.Y2)
		if err != nil {
			return Point{}, err
		}
		out.X2, out.Y2 = px2, py2
	}
	return out, nil
}

// fractionPoint maps a fraction of a region to a pixel of it. The far edge is
// the last pixel, not one past it, which is what a touch screen accepts.
func fractionPoint(r Region, fx, fy float64) (int, int, error) {
	if math.IsNaN(fx) || math.IsNaN(fy) || fx < 0 || fx > 1 || fy < 0 || fy > 1 {
		return 0, 0, fmt.Errorf("%w (fraction %.3f,%.3f is not between 0 and 1)", ErrOutOfBounds, fx, fy)
	}
	x := r.X + int(math.Round(fx*float64(r.W-1)))
	y := r.Y + int(math.Round(fy*float64(r.H-1)))
	return x, y, nil
}

// CheckOrientation compares a frame with a display size. It reports an error
// only when both are known and disagree, so a device that does not report its
// size (a desktop, for one) never blocks a gesture.
func CheckOrientation(f Frame, width, height int) error {
	if f.Orientation == "" || width <= 0 || height <= 0 {
		return nil
	}
	if now := OrientationOf(width, height); now != f.Orientation {
		return fmt.Errorf("%w (the frame is %s, the screen is now %s)", ErrOrientation, f.Orientation, now)
	}
	return nil
}

// CheckBounds refuses a point outside a screen of width by height pixels.
func CheckBounds(x, y, width, height int) error {
	if width <= 0 || height <= 0 {
		return nil
	}
	if x < 0 || y < 0 || x >= width || y >= height {
		return fmt.Errorf("%w (%d,%d is not inside %dx%d)", ErrOutOfBounds, x, y, width, height)
	}
	return nil
}
