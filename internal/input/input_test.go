package input

import (
	"math"
	"testing"
	"time"
)

func TestEventIsMotion(t *testing.T) {
	cases := []struct {
		name string
		e    Event
		want bool
	}{
		{"move", Event{DX: 10, DY: -5}, true},
		{"wheel", Event{Wheel: 1, Scroll: 120}, true},
		{"empty", Event{}, true},
		{"button", Event{Button: "left", Pressed: true}, false},
		{"key name", Event{Key: "enter"}, false},
		{"text", Event{Text: "hello"}, false},
		{"key code", Event{Code: 28}, false},
		{"move and button", Event{DX: 1, Button: "right"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.e.IsMotion(); got != tc.want {
				t.Fatalf("IsMotion() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestKeys(t *testing.T) {
	if len(Keys) == 0 {
		t.Fatal("no named keys")
	}
	if Keys["enter"] != 28 || Keys["space"] != 57 {
		t.Fatalf("unexpected key codes: enter=%d space=%d", Keys["enter"], Keys["space"])
	}
}

func TestEscapeWatch(t *testing.T) {
	const ctrl = keyLeftCtrl

	t.Run("double press", func(t *testing.T) {
		var w escapeWatch
		if w.key(ctrl, true) {
			t.Fatal("first press reported an escape")
		}
		if w.key(ctrl, false) {
			t.Fatal("release reported an escape")
		}
		if !w.key(ctrl, true) {
			t.Fatal("second quick press did not report an escape")
		}
	})

	t.Run("held key repeats do not escape", func(t *testing.T) {
		var w escapeWatch
		w.key(ctrl, true)
		if w.key(ctrl, true) {
			t.Fatal("a repeat of a held key reported an escape")
		}
	})

	t.Run("another key resets the watch", func(t *testing.T) {
		var w escapeWatch
		w.key(ctrl, true)
		w.key(30, true) // 'a'
		w.key(ctrl, false)
		if w.key(ctrl, true) {
			t.Fatal("escape after another key")
		}
	})

	t.Run("slow second press", func(t *testing.T) {
		w := escapeWatch{last: time.Now().Add(-time.Second)}
		if w.key(ctrl, true) {
			t.Fatal("a slow second press reported an escape")
		}
	})
}

func almost(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestAccelerate(t *testing.T) {
	SetSpeed(1)
	t.Cleanup(func() { SetSpeed(1) })

	dx, dy := accelerate(10, 0, 10*time.Millisecond)
	if !almost(dx, 15.75) || !almost(dy, 0) {
		t.Fatalf("accelerate(10,0,10ms) = %v,%v, want 15.75,0", dx, dy)
	}

	// Short and long durations are clamped to 1..40 ms.
	if a, _ := accelerate(1, 0, 0); !almost(a, func() float64 { b, _ := accelerate(1, 0, time.Millisecond); return b }()) {
		t.Fatalf("zero duration was not clamped to 1ms: %v", a)
	}
	short, _ := accelerate(4, 0, time.Second)
	long, _ := accelerate(4, 0, 40*time.Millisecond)
	if !almost(short, long) {
		t.Fatalf("long duration was not clamped: %v vs %v", short, long)
	}

	// Fast movement is capped at a gain of 2.6.
	if dx, _ := accelerate(10000, 0, time.Millisecond); !almost(dx, 26000) {
		t.Fatalf("fast movement = %v, want 26000", dx)
	}

	// The diagonal keeps its direction and uses the length of the vector.
	dx, dy = accelerate(3, 4, 10*time.Millisecond)
	if !almost(dx, 3.375) || !almost(dy, 4.5) {
		t.Fatalf("accelerate(3,4,10ms) = %v,%v, want 3.375,4.5", dx, dy)
	}

	// The speed factor scales the result; out-of-range values mean 1.
	SetSpeed(2)
	dx, _ = accelerate(10, 0, 10*time.Millisecond)
	if !almost(dx, 31.5) {
		t.Fatalf("with speed 2: %v, want 31.5", dx)
	}
	for _, bad := range []float64{0.1, 10, 0} {
		SetSpeed(bad)
		dx, _ = accelerate(10, 0, 10*time.Millisecond)
		if !almost(dx, 15.75) {
			t.Fatalf("with invalid speed %v: %v, want 15.75", bad, dx)
		}
	}
}
