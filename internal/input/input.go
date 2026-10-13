// Package input captures the local mouse and keyboard and replays the events
// received from another device.
package input

import (
	"math"
	"sync/atomic"
	"time"
)

// Event is one mouse action: a movement, a wheel step or a button change.
type Event struct {
	DX int `json:"dx,omitempty"`
	DY int `json:"dy,omitempty"`
	// Wheel and HWheel count notches; positive is up and right.
	Wheel  int `json:"wheel,omitempty"`
	HWheel int `json:"hwheel,omitempty"`
	// Scroll and HScroll are fine wheel movement, 120 to a notch, which is
	// what a touchpad gives; positive is up and right.
	Scroll  int `json:"scroll,omitempty"`
	HScroll int `json:"hscroll,omitempty"`
	// Button is "left", "right", "middle", "back" or "forward".
	Button  string `json:"button,omitempty"`
	Pressed bool   `json:"pressed,omitempty"`
	// Code is a key going down or up, as a Linux key code: what a keyboard
	// shared between two computers sends.
	Code int `json:"code,omitempty"`
	// Key is a key to press and let go, by name: see Keys.
	Key string `json:"key,omitempty"`
	// Text is typed as it is, whatever the keyboard layout.
	Text string `json:"text,omitempty"`
}

// Keys are the keys that can be pressed by name, with their Linux key codes.
var Keys = map[string]uint16{
	"esc": 1, "backspace": 14, "tab": 15, "enter": 28, "space": 57,
	"home": 102, "up": 103, "pageup": 104, "left": 105, "right": 106, "end": 107, "down": 108, "pagedown": 109, "delete": 111,
	"mute": 113, "voldown": 114, "volup": 115, "next": 163, "playpause": 164, "prev": 165,
}

// IsMotion reports whether the event only moves the pointer or the wheel.
func (e Event) IsMotion() bool {
	return e.Button == "" && e.Key == "" && e.Text == "" && e.Code == 0
}

// Injector replays events on this machine.
type Injector interface {
	Inject(Event) error
	Close() error
}

// speed scales the movement of a captured pointer, in thousandths.
var speed atomic.Int64

// SetSpeed sets how fast a captured mouse moves the pointer of the other
// computer: 1 is as measured, 2 twice as fast.
func SetSpeed(factor float64) {
	if factor < 0.2 || factor > 5 {
		factor = 1
	}
	speed.Store(int64(factor * 1000))
}

// accelerate turns a movement measured over dt into the distance the pointer
// should travel: slow movements stay precise, fast ones carry further. This
// is what makes a pointer feel the same as on the machine itself.
func accelerate(dx, dy float64, dt time.Duration) (float64, float64) {
	factor := float64(speed.Load()) / 1000
	if factor == 0 {
		factor = 1
	}
	ms := float64(dt) / float64(time.Millisecond)
	if ms < 1 {
		ms = 1
	}
	if ms > 40 {
		ms = 40
	}
	v := math.Hypot(dx, dy) / ms // pixels per millisecond
	gain := 0.9
	if v > 0.25 {
		gain = 0.9 + (v-0.25)*0.9
	}
	if gain > 2.6 {
		gain = 2.6
	}
	return dx * gain * factor, dy * gain * factor
}
