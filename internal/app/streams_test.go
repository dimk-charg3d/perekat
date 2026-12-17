package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/input"
)

type fakeInjector struct {
	events []input.Event
	err    error
}

func (f *fakeInjector) Inject(e input.Event) error {
	f.events = append(f.events, e)
	return f.err
}

func (f *fakeInjector) Close() error { return nil }

func TestAuthorizePeerProfiles(t *testing.T) {
	ctx := context.Background()
	readOnly := agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileReadOnly})
	if err := authorizePeer(ctx, readOnly, "peer", "screen_capture", agentpolicy.ActionRead, false); err == nil {
		t.Fatal("a read-only profile captured a screen")
	}
	workspace := agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileWorkspace})
	if err := authorizePeer(ctx, workspace, "peer", "screen_capture", agentpolicy.ActionRead, false); err != nil {
		t.Fatalf("workspace read: %v", err)
	}
	if err := authorizePeer(ctx, workspace, "peer", "device_tap", agentpolicy.ActionExecute, true); err == nil {
		t.Fatal("a workspace profile carried out a gesture")
	}
}

func TestAuthorizePeerGestureNeedsApproval(t *testing.T) {
	b := agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileInteractive, Timeout: 20 * time.Millisecond})
	if err := authorizePeer(context.Background(), b, "peer", "device_tap", agentpolicy.ActionExecute, true); err == nil {
		t.Fatal("an unanswered gesture was allowed")
	}

	b = agentpolicy.New(agentpolicy.Config{Profile: agentpolicy.ProfileInteractive, Timeout: 5 * time.Second})
	go func() {
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
			if list := b.Pending(); len(list) > 0 {
				b.Decide(list[0].ID, agentpolicy.AllowOnce)
				return
			}
		}
	}()
	if err := authorizePeer(context.Background(), b, "peer", "device_tap", agentpolicy.ActionExecute, true); err != nil {
		t.Fatalf("approved gesture: %v", err)
	}
}

func TestInjectLocal(t *testing.T) {
	ctx := context.Background()
	injector := &fakeInjector{}

	if _, err := injectLocal(ctx, injector, nil, core.InputRequest{Op: core.InputTap, X: 5, Y: 6}); err != nil {
		t.Fatal(err)
	}
	if len(injector.events) != 2 || !injector.events[0].Pressed || injector.events[1].Pressed {
		t.Fatalf("tap events = %+v", injector.events)
	}

	injector.events = nil
	if _, err := injectLocal(ctx, injector, nil, core.InputRequest{Op: core.InputSwipe, X: 0, Y: 0, X2: 10, Y2: 10, DurationMs: 48}); err != nil {
		t.Fatal(err)
	}
	if len(injector.events) != 2 || !injector.events[0].Pressed || injector.events[1].Pressed {
		t.Fatalf("swipe events = %+v", injector.events)
	}

	injector.events = nil
	if _, err := injectLocal(ctx, injector, nil, core.InputRequest{Op: core.InputText, Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	if len(injector.events) != 1 || injector.events[0].Text != "hi" {
		t.Fatalf("text events = %+v", injector.events)
	}

	injector.events = nil
	if _, err := injectLocal(ctx, injector, nil, core.InputRequest{Op: core.InputKey, Key: "back"}); err != nil {
		t.Fatal(err)
	}
	if len(injector.events) != 1 || injector.events[0].Key != "esc" {
		t.Fatalf("key events = %+v", injector.events)
	}

	if _, err := injectLocal(ctx, injector, nil, core.InputRequest{Op: core.InputKey, Key: "nope"}); err == nil {
		t.Fatal("an unknown key was accepted")
	}
	if _, err := injectLocal(ctx, injector, nil, core.InputRequest{Op: core.InputUITree}); err == nil {
		t.Fatal("the desktop answered a UI tree")
	}
	if _, err := injectLocal(ctx, injector, errors.New("no uinput"), core.InputRequest{Op: core.InputTap}); err == nil {
		t.Fatal("an injector error was hidden")
	}
}
