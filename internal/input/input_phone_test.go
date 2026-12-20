//go:build phone

package input

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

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

// setScreen installs a display size for a test and forgets it afterwards.
func setScreen(t *testing.T, width, height int) {
	t.Helper()
	phonehost.SetDisplaySize(width, height)
	t.Cleanup(func() { phonehost.SetDisplaySize(0, 0) })
}

// at compares a fraction with what it should be, allowing for the rounding of
// the division.
func at(got, want float64) bool { return math.Abs(got-want) < 1e-9 }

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
	if err := g.Inject(Event{Key: "esc"}); err == nil {
		t.Fatal("a key succeeded without the accessibility service")
	}
}

// Text that would arrive as replacement characters or be cut at a NUL is
// refused before it is queued, and nothing is sent.
func TestInjectTextRejectsBrokenText(t *testing.T) {
	g, sent := recorder(t)
	for _, text := range []string{
		string([]byte{0xff, 0xfe}),           // not UTF-8
		"a\x00b",                             // NUL truncates in many places
		"a\x01b",                             // a control character
		string(make([]byte, maxTextBytes+1)), // too long
	} {
		if err := g.Inject(Event{Text: text}); !errors.Is(err, ErrBadText) {
			t.Fatalf("Inject(%q) = %v, want ErrBadText", text, err)
		}
	}
	if len(*sent) != 0 {
		t.Fatalf("broken text was sent: %+v", *sent)
	}
}

// Without the accessibility service the exact text goes to the clipboard
// instead of being typed as something else.
func TestInjectTextFallsBackToClipboard(t *testing.T) {
	phonehost.SetAccessibility(false)
	t.Cleanup(func() { phonehost.SetAccessibility(false) })
	var copied string
	g := &gestureInjector{
		send:      func(phonehost.Gesture) { t.Fatal("typed without the accessibility service") },
		clipboard: func(text string) { copied = text },
	}
	err := g.Inject(Event{Text: "привет, мир"})
	if !errors.Is(err, phonehost.ErrNoAccessibility) {
		t.Fatalf("Inject = %v, want ErrNoAccessibility", err)
	}
	if copied != "привет, мир" {
		t.Fatalf("clipboard = %q", copied)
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

// A tap and a swipe from input.v1 carry their own points in display pixels:
// they must reach the accessibility service as fractions of the display.
func TestTapAndSwipeUseRequestCoordinates(t *testing.T) {
	g, sent := recorder(t)
	setScreen(t, 1000, 500)
	if err := g.Tap(3, 7, 0); err != nil {
		t.Fatal(err)
	}
	if err := g.Swipe(0, 1, 2, 3, 0); err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 2 {
		t.Fatalf("gestures = %+v", *sent)
	}
	tap := (*sent)[0]
	if tap.Kind != "tap" || !at(tap.X, 0.003) || !at(tap.Y, 0.014) || tap.Duration != 40 {
		t.Fatalf("tap = %+v", tap)
	}
	drag := (*sent)[1]
	if drag.Kind != "swipe" || !at(drag.X, 0) || !at(drag.Y, 0.002) ||
		!at(drag.X2, 0.002) || !at(drag.Y2, 0.006) || drag.Duration != 300 {
		t.Fatalf("swipe = %+v", drag)
	}
}

// The corners are exact and a point outside the screen is kept on it, so a
// stray coordinate can never leave the touch surface.
func TestTapAndSwipeClampToTheScreen(t *testing.T) {
	g, sent := recorder(t)
	setScreen(t, 1000, 500)
	if err := g.Tap(1000, 500, 0); err != nil {
		t.Fatal(err)
	}
	if err := g.Tap(5000, -20, 0); err != nil {
		t.Fatal(err)
	}
	if err := g.Swipe(-100, -100, 5000, 5000, 100); err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 3 {
		t.Fatalf("gestures = %+v", *sent)
	}
	if corner := (*sent)[0]; !at(corner.X, 1) || !at(corner.Y, 1) {
		t.Fatalf("the far corner = %+v, want 1,1", corner)
	}
	if outside := (*sent)[1]; !at(outside.X, 1) || !at(outside.Y, 0) {
		t.Fatalf("a point beyond the screen = %+v, want 1,0", outside)
	}
	if drag := (*sent)[2]; !at(drag.X, 0) || !at(drag.Y, 0) || !at(drag.X2, 1) || !at(drag.Y2, 1) {
		t.Fatalf("a drag across the whole screen = %+v", drag)
	}
}

// Without a reported screen size a pixel point cannot be placed, so nothing
// is sent rather than a touch in the wrong place.
func TestTapAndSwipeNeedTheScreenSize(t *testing.T) {
	g, _ := recorder(t)
	setScreen(t, 0, 0)
	if err := g.Tap(1, 1, 0); err == nil {
		t.Fatal("a tap succeeded without a screen size")
	}
	if err := g.Swipe(0, 0, 1, 1, 0); err == nil {
		t.Fatal("a swipe succeeded without a screen size")
	}
}

func TestTapAndSwipeKeepRequestDuration(t *testing.T) {
	g, sent := recorder(t)
	setScreen(t, 100, 100)
	if err := g.Tap(0, 0, 120); err != nil {
		t.Fatal(err)
	}
	if err := g.Swipe(0, 0, 1, 1, 900); err != nil {
		t.Fatal(err)
	}
	if (*sent)[0].Duration != 120 || (*sent)[1].Duration != 900 {
		t.Fatalf("gestures = %+v", *sent)
	}
}

func TestTapAndSwipeWithoutAccessibility(t *testing.T) {
	phonehost.SetAccessibility(false)
	g := &gestureInjector{send: func(phonehost.Gesture) { t.Fatal("sent without service") }}
	if err := g.Tap(0, 0, 0); err == nil {
		t.Fatal("a tap succeeded without the accessibility service")
	}
	if err := g.Swipe(0, 0, 1, 1, 0); err == nil {
		t.Fatal("a swipe succeeded without the accessibility service")
	}
}

func TestUITreeAsksTheApplication(t *testing.T) {
	g, _ := recorder(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type answer struct {
		tree []byte
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		tree, err := g.UITree(ctx)
		got <- answer{tree, err}
	}()
	e, ok := phonehost.Next(ctx)
	if !ok || e.Type != "ui" {
		t.Fatalf("request event = %+v, %v", e, ok)
	}
	phonehost.UITreeJSON([]byte(`{"class":"Root"}`))
	a := <-got
	if a.err != nil || string(a.tree) != `{"class":"Root"}` {
		t.Fatalf("UITree = %q, %v", a.tree, a.err)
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
