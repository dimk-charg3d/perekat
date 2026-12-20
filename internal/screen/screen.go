// Package screen is the picture pipeline between a device and an agent: it
// turns one captured frame into the smallest useful answer, remembers the
// last frame of a device so an unchanged screen costs no bytes, can send only
// the tiles that changed, keeps a gesture tied to the frame it was drawn from,
// and masks what must not reach a model.
//
// It has no dependency on the daemon: everything here is pure Go over images
// and JSON, so the same code serves the stream service in internal/app, the
// core mux and the tests.
package screen

import (
	"encoding/json"
	"fmt"
	"image"
	"strings"
	"time"
)

// Region is a rectangle of a picture in pixels. It is written as [x,y,w,h] on
// the wire, the form the plan froze, and also accepts an object with named
// fields when a client finds that clearer.
type Region struct {
	X, Y, W, H int
}

// Valid reports whether the region has a positive size and a non-negative
// origin.
func (r Region) Valid() bool { return r.W > 0 && r.H > 0 && r.X >= 0 && r.Y >= 0 }

// Rect is the region as an image rectangle.
func (r Region) Rect() image.Rectangle { return image.Rect(r.X, r.Y, r.X+r.W, r.Y+r.H) }

// Contains reports whether the point lies inside the region.
func (r Region) Contains(x, y int) bool {
	return x >= r.X && y >= r.Y && x < r.X+r.W && y < r.Y+r.H
}

// Intersect clips the region to bounds. The second result is false when
// nothing is left.
func (r Region) Intersect(bounds image.Rectangle) (Region, bool) {
	rect := r.Rect().Intersect(bounds)
	if rect.Empty() {
		return Region{}, false
	}
	return Region{X: rect.Min.X, Y: rect.Min.Y, W: rect.Dx(), H: rect.Dy()}, true
}

// String is the [x,y,w,h] form used by logs and the wire.
func (r Region) String() string { return fmt.Sprintf("[%d,%d,%d,%d]", r.X, r.Y, r.W, r.H) }

// MarshalJSON writes the region as the frozen [x,y,w,h] array.
func (r Region) MarshalJSON() ([]byte, error) {
	return json.Marshal([4]int{r.X, r.Y, r.W, r.H})
}

// UnmarshalJSON accepts [x,y,w,h] or {"x":..,"y":..,"w":..,"h":..}.
func (r *Region) UnmarshalJSON(data []byte) error {
	var arr []int
	if err := json.Unmarshal(data, &arr); err == nil {
		if len(arr) != 4 {
			return fmt.Errorf("region must have 4 numbers, got %d", len(arr))
		}
		*r = Region{X: arr[0], Y: arr[1], W: arr[2], H: arr[3]}
		return nil
	}
	var obj struct {
		X int `json:"x"`
		Y int `json:"y"`
		W int `json:"w"`
		H int `json:"h"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return fmt.Errorf("region must be [x,y,w,h] or an object: %w", err)
	}
	*r = Region{X: obj.X, Y: obj.Y, W: obj.W, H: obj.H}
	return nil
}

// Orientation names how a screen is turned. It is derived from the picture
// size, so a frame and the display it came from can be compared without
// trusting the client.
type Orientation string

const (
	Portrait  Orientation = "portrait"
	Landscape Orientation = "landscape"
	Square    Orientation = "square"
)

// OrientationOf names the orientation of a width by height screen.
func OrientationOf(width, height int) Orientation {
	switch {
	case width > height:
		return Landscape
	case height > width:
		return Portrait
	default:
		return Square
	}
}

// NormalizeOrientation maps what a client sends to one of the known names. It
// understands the Android spellings ("portrait-upside-down", "reverse
// landscape") by their first word, and an unknown or empty value stays empty
// so it never causes a false match.
func NormalizeOrientation(name string) Orientation {
	name = strings.ToLower(strings.TrimSpace(name))
	switch {
	case name == "":
		return ""
	case strings.Contains(name, "portrait"):
		return Portrait
	case strings.Contains(name, "landscape"):
		return Landscape
	case strings.Contains(name, "square"):
		return Square
	}
	return ""
}

// RotationDegrees turns the Android Surface rotation constant (0..3) into the
// angle a person sees. It is here so the Android bridge and the daemon agree on
// one spelling of a turned screen.
func RotationDegrees(rotation int) int {
	switch rotation {
	case 1:
		return 90
	case 2:
		return 180
	case 3:
		return 270
	}
	return 0
}

// Frame is one rendered screen kept for a device: the picture, the geometry it
// came from, and the identity a later request or gesture refers to.
type Frame struct {
	// ID names this exact rendered picture. It is content-addressed, so two
	// requests that produce the same bytes share it.
	ID string
	// Data is the encoded picture, or the tile payload of a delta.
	Data []byte
	// Width and Height are the size of Data's picture.
	Width, Height int
	// SourceWidth and SourceHeight are the size of the capture before the
	// profile, region and redaction were applied.
	SourceWidth, SourceHeight int
	// Orientation is the orientation of the source capture.
	Orientation Orientation
	// Hash is the hash of Data; RawHash is the hash of the capture it came
	// from, which lets an unchanged screen be recognized before encoding.
	Hash    string
	RawHash string
	// RenderKey identifies the request settings that produced Data: a frame
	// made with another profile or region cannot answer "unchanged".
	RenderKey string
	// At is when the frame was made.
	At time.Time
	// DisplayID selects the display; 0 is the main one.
	DisplayID int
	// Profile is the quality profile used.
	Profile Profile
	// Region is the part of the source the picture shows; the whole source
	// when empty.
	Region Region
	// Redacted counts the masked areas.
	Redacted int

	// Format is "jpeg", "png" or "tiles".
	Format string
}

// Bounds is the whole source screen as a rectangle.
func (f Frame) Bounds() image.Rectangle {
	return image.Rect(0, 0, f.SourceWidth, f.SourceHeight)
}

// Shown is the part of the source the frame shows.
func (f Frame) Shown() Region {
	if f.Region.Valid() {
		return f.Region
	}
	return Region{W: f.SourceWidth, H: f.SourceHeight}
}
