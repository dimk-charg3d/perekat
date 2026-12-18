//go:build phone

package input

import (
	"testing"

	"github.com/charg3d/perekat/internal/phonehost"
)

// recorder returns an injector that keeps the gestures instead of sending them.
func recorder(t *testing.T) (*gestureInjector, *[]phonehost.Gesture) {
	t.Helper()
	phonehost.SetAccessibility(true)
	t.Cleanup(func() { phonehost.SetAccessibility(false) })
	inj, err := NewInjector()
	if err != nil {
		t.Fatal(err)
	}
	g := inj.(*gestureInjector)
	var sent []phonehost.Gesture
	g.send = func(gesture phonehost.Gesture) { sent = append(sent, gesture) }
	return g, &sent
}

func TestInjectTap(t *testing.T) {
	g, sent := recorder(t)
	g.Inject(Event{Button: "left", Pressed: true})
	g.Inject(Event{Button: "left"})
	if len(*sent) != 1 || (*sent)[0].Kind != "tap" {
		t.Fatalf("gestures = %+v", *sent)
	}
	if at := (*sent)[0]; at.X != 0.5 || at.Y != 0.5 {
		t.Fatalf("tap at %v, %v", at.X, at.Y)
	}
}

func TestInjectSwipe(t *testing.T) {
	g, sent := recorder(t)
	g.Inject(Event{Button: "left", Pressed: true})
	g.Inject(Event{DX: 200, DY: 0})
	g.Inject(Event{DY: 100})
	g.Inject(Event{Button: "left"})
	if len(*sent) != 1 {
		t.Fatalf("gestures = %+v", *sent)
	}
	s := (*sent)[0]
	if s.Kind != "swipe" || s.X != 0.5 || s.Y != 0.5 || s.X2 != 0.7 || s.Y2 != 0.6 {
		t.Fatalf("swipe = %+v", s)
	}
	if s.Duration < 100 || s.Duration > 2000 {
		t.Fatalf("duration = %d", s.Duration)
	}
}

func TestInjectTextAndBack(t *testing.T) {
	g, sent := recorder(t)
	g.Inject(Event{Text: "привет"})
	g.Inject(Event{Key: "esc"})
	want := []phonehost.Gesture{{Kind: "text", Text: "привет"}, {Kind: "back"}}
	if len(*sent) != len(want) {
		t.Fatalf("gestures = %+v", *sent)
	}
	for i := range want {
		if (*sent)[i] != want[i] {
			t.Fatalf("gesture %d = %+v, want %+v", i, (*sent)[i], want[i])
		}
	}
}

func TestInjectWithoutAccessibility(t *testing.T) {
	phonehost.SetAccessibility(false)
	t.Cleanup(func() { phonehost.SetAccessibility(false) })
	g := &gestureInjector{x: 0.5, y: 0.5, send: func(phonehost.Gesture) { t.Fatal("sent without service") }}
	if err := g.Inject(Event{Text: "x"}); err == nil {
		t.Fatal("Inject succeeded without the accessibility service")
	}
}

// A key is acted on once: the release of a shared keyboard must not press
// it again.
func TestInjectKeyOnce(t *testing.T) {
	g, sent := recorder(t)
	g.Inject(Event{Code: 1, Pressed: true})
	g.Inject(Event{Code: 1, Pressed: false})
	if len(*sent) != 1 || (*sent)[0].Kind != "back" {
		t.Fatalf("gestures = %+v", *sent)
	}
}

func TestWheelScrolls(t *testing.T) {
	g, sent := recorder(t)
	g.Inject(Event{Wheel: 2})
	if len(*sent) != 1 || (*sent)[0].Kind != "swipe" {
		t.Fatalf("gestures = %+v", *sent)
	}
	if s := (*sent)[0]; s.Y != 0.5 || s.Y2 >= s.Y {
		t.Fatalf("wheel up should swipe up: %+v", s)
	}
}
