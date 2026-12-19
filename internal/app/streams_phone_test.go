//go:build phone

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/input"
)

// touchRecorder is a phone-style injector: it takes absolute gestures and
// serves the UI tree, and records what injectLocal asked of it.
type touchRecorder struct {
	injected int

	tapX, tapY, tapDuration          int
	swipeX, swipeY, swipeX2, swipeY2 int
	swipeDuration                    int

	tree      []byte
	treeErr   error
	treeCalls int
}

func (f *touchRecorder) Inject(input.Event) error { f.injected++; return nil }
func (f *touchRecorder) Close() error             { return nil }

func (f *touchRecorder) Tap(x, y, durationMs int) error {
	f.tapX, f.tapY, f.tapDuration = x, y, durationMs
	return nil
}

func (f *touchRecorder) Swipe(x1, y1, x2, y2, durationMs int) error {
	f.swipeX, f.swipeY, f.swipeX2, f.swipeY2, f.swipeDuration = x1, y1, x2, y2, durationMs
	return nil
}

func (f *touchRecorder) UITree(context.Context) ([]byte, error) {
	f.treeCalls++
	return f.tree, f.treeErr
}

func TestInjectLocalTapGoesToTheTouchScreen(t *testing.T) {
	injector := &touchRecorder{}
	if _, err := injectLocal(context.Background(), injector, nil, core.InputRequest{Op: core.InputTap, X: 7, Y: 9, DurationMs: 150}); err != nil {
		t.Fatal(err)
	}
	if injector.tapX != 7 || injector.tapY != 9 || injector.tapDuration != 150 {
		t.Fatalf("tap = %d,%d for %d ms", injector.tapX, injector.tapY, injector.tapDuration)
	}
	if injector.injected != 0 {
		t.Fatal("a phone tap went through the pointer instead of the touch screen")
	}
}

func TestInjectLocalSwipeGoesToTheTouchScreen(t *testing.T) {
	injector := &touchRecorder{}
	req := core.InputRequest{Op: core.InputSwipe, X: 1, Y: 2, X2: 3, Y2: 4, DurationMs: 500}
	if _, err := injectLocal(context.Background(), injector, nil, req); err != nil {
		t.Fatal(err)
	}
	if injector.swipeX != 1 || injector.swipeY != 2 || injector.swipeX2 != 3 || injector.swipeY2 != 4 || injector.swipeDuration != 500 {
		t.Fatalf("swipe = %d,%d -> %d,%d for %d ms", injector.swipeX, injector.swipeY, injector.swipeX2, injector.swipeY2, injector.swipeDuration)
	}
	if injector.injected != 0 {
		t.Fatal("a phone swipe went through the pointer instead of the touch screen")
	}
}

func TestInjectLocalUITreeComesFromTheApplication(t *testing.T) {
	injector := &touchRecorder{tree: []byte(`{"class":"Root"}`)}
	tree, err := injectLocal(context.Background(), injector, nil, core.InputRequest{Op: core.InputUITree})
	if err != nil {
		t.Fatal(err)
	}
	if string(tree) != `{"class":"Root"}` || injector.treeCalls != 1 {
		t.Fatalf("tree = %q after %d calls", tree, injector.treeCalls)
	}
}

func TestInjectLocalUITreeReportsFailures(t *testing.T) {
	injector := &touchRecorder{treeErr: errors.New("no service")}
	if _, err := injectLocal(context.Background(), injector, nil, core.InputRequest{Op: core.InputUITree}); err == nil || err.Error() != "no service" {
		t.Fatalf("error = %v", err)
	}

	injector = &touchRecorder{}
	if _, err := injectLocal(context.Background(), injector, nil, core.InputRequest{Op: core.InputUITree}); err == nil {
		t.Fatal("an empty tree was accepted")
	}
}

func TestInjectLocalUITreeNeedsATouchInjector(t *testing.T) {
	if _, err := injectLocal(context.Background(), &fakeInjector{}, nil, core.InputRequest{Op: core.InputUITree}); err == nil {
		t.Fatal("a pointer-only injector answered a UI tree request")
	}
}
