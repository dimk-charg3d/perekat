//go:build phone

package input

import (
	"errors"
	"math"
	"os"
	"sync"
	"time"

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
	return &gestureInjector{x: 0.5, y: 0.5, send: phonehost.SendGesture}, nil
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
}

// step is how much of the screen one pixel of mouse movement crosses.
const step = 1.0 / 1000.0

func clamp(v, low, high float64) float64 {
	return math.Max(low, math.Min(high, v))
}

func (g *gestureInjector) Inject(e Event) error {
	if !phonehost.Accessibility() {
		return phonehost.ErrNoAccessibility
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch {
	case e.Text != "":
		g.send(phonehost.Gesture{Kind: "text", Text: e.Text})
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

func (g *gestureInjector) Close() error { return nil }
