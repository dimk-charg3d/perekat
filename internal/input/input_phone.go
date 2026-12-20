//go:build phone

package input

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charg3d/perekat/internal/phonehost"
)

var errUnsupported = errors.New("a phone cannot be controlled with a mouse, and has none to share")

// Supported says whether this build can replay input: on a phone that means
// the accessibility service, which CoreService enables through the
// PEREKAT_ACCESSIBILITY variable when the user has turned it on.
var Supported = os.Getenv("PEREKAT_ACCESSIBILITY") == "1"

// NewInjector returns an injector that turns pointer and key events into
// touch gestures for the accessibility service.
func NewInjector() (Injector, error) {
	if !Supported && !phonehost.Accessibility() {
		return nil, phonehost.ErrNoAccessibility
	}
	return &gestureInjector{x: 0.5, y: 0.5, send: phonehost.SendGesture, clipboard: copyToClipboard}, nil
}

// copyToClipboard hands text to the application, which sets the phone's
// clipboard. It is the fallback when the accessibility service cannot type.
func copyToClipboard(text string) {
	phonehost.Push(phonehost.Event{Type: "clipboard", Text: text})
}

// StartCapture is not available on a phone: there is no mouse to share.
func StartCapture(emit func(Event), escape func()) (stop func(), err error) {
	return nil, errUnsupported
}

// gestureInjector keeps a virtual pointer over the screen and turns mouse
// and key events into the gestures a touch screen understands. Coordinates
// are fractions of the display, so no screen size is needed here.
type gestureInjector struct {
	mu     sync.Mutex
	x, y   float64
	down   bool
	downX  float64
	downY  float64
	downAt time.Time
	send   func(phonehost.Gesture)
	// clipboard keeps text that cannot be typed; nil means the fallback is
	// not available.
	clipboard func(text string)
}

// step is how much of the screen one pixel of mouse movement crosses.
const step = 1.0 / 1000.0

func clamp(v, low, high float64) float64 {
	return math.Max(low, math.Min(high, v))
}

func (g *gestureInjector) Inject(e Event) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case e.Text != "":
		// Text does not need the pointer state, and its fallback (the
		// clipboard) works without the accessibility service.
		return g.text(e.Text)
	case !phonehost.Accessibility():
		return phonehost.ErrNoAccessibility
	case e.Key != "":
		g.key(e.Key)
	case e.Code != 0:
		// A shared keyboard sends a key down and a key up; acting on both
		// would press the key twice.
		if e.Pressed {
			g.code(e.Code)
		}
	case e.Wheel != 0 || e.Scroll != 0:
		amount := e.Wheel
		if amount == 0 {
			amount = e.Scroll / 120
		}
		g.scroll(amount)
	case e.Button != "":
		g.button(e.Button, e.Pressed)
	case e.DX != 0 || e.DY != 0:
		g.x = clamp(g.x+float64(e.DX)*step, 0, 1)
		g.y = clamp(g.y+float64(e.DY)*step, 0, 1)
	}
	return nil
}

// maxTextBytes bounds one text gesture. The text travels in one binder
// transaction on the device, which has a hard limit; a larger string would
// be queued here and then fail there.
const maxTextBytes = 64 << 10

// ErrBadText says that text was refused before it reached the device.
var ErrBadText = errors.New("the text cannot be typed as it is")

// checkText rejects text the accessibility service would garble: invalid
// UTF-8 would become replacement characters, NUL truncates in many places,
// and other control characters have no meaning in a text field.
func checkText(text string) error {
	if text == "" {
		return fmt.Errorf("%w: it is empty", ErrBadText)
	}
	if len(text) > maxTextBytes {
		return fmt.Errorf("%w: it is %d bytes, more than %d", ErrBadText, len(text), maxTextBytes)
	}
	if !utf8.ValidString(text) {
		return fmt.Errorf("%w: it is not valid UTF-8", ErrBadText)
	}
	for _, r := range text {
		if r == '\n' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return fmt.Errorf("%w: it contains the control character %q", ErrBadText, r)
		}
	}
	return nil
}

// text types text through the accessibility service. Without the service it
// puts the exact text on the clipboard and says so: the characters are kept,
// nothing is typed as something else.
func (g *gestureInjector) text(text string) error {
	if err := checkText(text); err != nil {
		return err
	}
	if !phonehost.Accessibility() {
		if g.clipboard != nil {
			g.clipboard(text)
			return fmt.Errorf("%w; the text was put on the clipboard instead", phonehost.ErrNoAccessibility)
		}
		return phonehost.ErrNoAccessibility
	}
	g.send(phonehost.Gesture{Kind: "text", Text: text})
	return nil
}

func (g *gestureInjector) button(name string, pressed bool) {
	if !pressed {
		if !g.down {
			return
		}
		g.down = false
		held := time.Since(g.downAt)
		dist := math.Hypot(g.x-g.downX, g.y-g.downY)
		switch {
		case dist > 0.02:
			g.swipe(g.downX, g.downY, g.x, g.y, int(clamp(held.Seconds()*1000, 100, 2000)))
		case name == "right" || held > 500*time.Millisecond:
			g.tap(g.x, g.y, 700)
		default:
			g.tap(g.x, g.y, 40)
		}
		return
	}
	if g.down {
		return
	}
	g.down = true
	g.downX, g.downY = g.x, g.y
	g.downAt = time.Now()
}

func (g *gestureInjector) key(name string) {
	switch name {
	case "esc", "backspace":
		g.send(phonehost.Gesture{Kind: "back"})
	case "home":
		g.send(phonehost.Gesture{Kind: "home"})
	case "enter", "space":
		g.tap(g.x, g.y, 40)
	case "left":
		g.swipe(0.7, g.y, 0.3, g.y, 250)
	case "right":
		g.swipe(0.3, g.y, 0.7, g.y, 250)
	case "up":
		g.swipe(g.x, 0.7, g.x, 0.3, 250)
	case "down":
		g.swipe(g.x, 0.3, g.x, 0.7, 250)
	}
}

// code maps a Linux key code, which a shared keyboard sends, to a gesture.
func (g *gestureInjector) code(code int) {
	switch code {
	case 1, 14, 158: // Esc, Backspace, Back
		g.send(phonehost.Gesture{Kind: "back"})
	case 102: // Home
		g.send(phonehost.Gesture{Kind: "home"})
	case 125: // Menu key doubles as Recents
		g.send(phonehost.Gesture{Kind: "recents"})
	case 28, 57: // Enter, Space
		g.tap(g.x, g.y, 40)
	case 105:
		g.swipe(0.7, g.y, 0.3, g.y, 250)
	case 106:
		g.swipe(0.3, g.y, 0.7, g.y, 250)
	case 103:
		g.swipe(g.x, 0.7, g.x, 0.3, 250)
	case 108:
		g.swipe(g.x, 0.3, g.x, 0.7, 250)
	}
}

func (g *gestureInjector) scroll(notches int) {
	if notches == 0 {
		return
	}
	distance := clamp(float64(notches)*0.1, -0.6, 0.6)
	g.swipe(g.x, g.y, g.x, clamp(g.y-distance, 0, 1), 200)
}

func (g *gestureInjector) tap(x, y float64, duration int) {
	g.send(phonehost.Gesture{Kind: "tap", X: x, Y: y, Duration: duration})
}

func (g *gestureInjector) swipe(x1, y1, x2, y2 float64, duration int) {
	g.send(phonehost.Gesture{Kind: "swipe", X: x1, Y: y1, X2: x2, Y2: y2, Duration: duration})
}

// errNoScreenSize says why a pixel gesture cannot be placed: the application
// has not told the daemon how large the display is yet.
var errNoScreenSize = errors.New("the screen size is not known yet: the application has not reported it")

// fraction converts a point in display pixels, as input.v1 sends it, to the
// fractions of the display the accessibility service expects, clamped to the
// screen. A point on the far edge maps to 1, which the service clamps to the
// last pixel.
func fraction(x, y int) (fx, fy float64, err error) {
	width, height, ok := phonehost.DisplaySize()
	if !ok {
		return 0, 0, errNoScreenSize
	}
	return clamp(float64(x)/float64(width), 0, 1), clamp(float64(y)/float64(height), 0, 1), nil
}

// Tap sends a tap at the point input.v1 gave. input.v1 counts pixels, while the
// accessibility service places the touch in fractions of the display, so the
// point is scaled by the size the application reported.
func (g *gestureInjector) Tap(x, y, durationMs int) error {
	if !phonehost.Accessibility() {
		return phonehost.ErrNoAccessibility
	}
	fx, fy, err := fraction(x, y)
	if err != nil {
		return err
	}
	if durationMs <= 0 {
		durationMs = 40
	}
	g.send(phonehost.Gesture{Kind: "tap", X: fx, Y: fy, Duration: min(durationMs, 60000)})
	return nil
}

// Swipe drags from the first point to the second over durationMs. Both points
// arrive in pixels and are scaled like a tap.
func (g *gestureInjector) Swipe(x1, y1, x2, y2, durationMs int) error {
	if !phonehost.Accessibility() {
		return phonehost.ErrNoAccessibility
	}
	fx1, fy1, err := fraction(x1, y1)
	if err != nil {
		return err
	}
	fx2, fy2, err := fraction(x2, y2)
	if err != nil {
		return err
	}
	if durationMs <= 0 {
		durationMs = 300
	}
	g.send(phonehost.Gesture{
		Kind: "swipe", X: fx1, Y: fy1,
		X2: fx2, Y2: fy2, Duration: min(durationMs, 60000),
	})
	return nil
}

// UITree reads the accessibility tree the application in front exposes.
func (g *gestureInjector) UITree(ctx context.Context) ([]byte, error) {
	return phonehost.UITree(ctx)
}

func (g *gestureInjector) Close() error { return nil }
