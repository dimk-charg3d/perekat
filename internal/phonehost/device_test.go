package phonehost

import (
	"context"
	"errors"
	"testing"
	"time"
)

// answerScreen serves one screen request the way the application does.
func answerScreen(t *testing.T, reply func()) {
	t.Helper()
	go func() {
		if _, ok := Next(context.Background()); !ok {
			return
		}
		reply()
	}()
}

func TestScreenDeliversFrame(t *testing.T) {
	drainEvents()
	answerScreen(t, func() { ScreenFrame([]byte("png")) })
	got, err := Screen(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "png" {
		t.Fatalf("Screen() = %q", got)
	}
}

func TestScreenFailed(t *testing.T) {
	drainEvents()
	answerScreen(t, func() { ScreenFailed(errors.New("no consent")) })
	if _, err := Screen(context.Background()); err == nil || err.Error() != "no consent" {
		t.Fatalf("Screen() error = %v", err)
	}
}

func TestScreenHonoursContext(t *testing.T) {
	drainEvents()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := Screen(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Screen() error = %v, want deadline", err)
	}
}

func TestUITreeDeliversJSON(t *testing.T) {
	drainEvents()
	answerScreen(t, func() { UITreeJSON([]byte(`{"text":"hi"}`)) })
	got, err := UITree(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"text":"hi"}` {
		t.Fatalf("UITree() = %q", got)
	}
}

func TestUITreeFailed(t *testing.T) {
	drainEvents()
	answerScreen(t, func() { UITreeFailed(errors.New("service off")) })
	if _, err := UITree(context.Background()); err == nil || err.Error() != "service off" {
		t.Fatalf("UITree() error = %v", err)
	}
}

func TestSendGestureQueuesEvent(t *testing.T) {
	drainEvents()
	SendGesture(Gesture{Kind: "tap", X: 0.5, Y: 0.25, Duration: 40})
	e, ok := Next(context.Background())
	if !ok || e.Type != "gesture" || e.Gesture == nil {
		t.Fatalf("Next() = %+v, %v", e, ok)
	}
	if *e.Gesture != (Gesture{Kind: "tap", X: 0.5, Y: 0.25, Duration: 40}) {
		t.Fatalf("gesture = %+v", *e.Gesture)
	}
}

func TestAccessibility(t *testing.T) {
	SetAccessibility(true)
	if !Accessibility() {
		t.Fatal("Accessibility() = false after true")
	}
	SetAccessibility(false)
	if Accessibility() {
		t.Fatal("Accessibility() = true after false")
	}
}
