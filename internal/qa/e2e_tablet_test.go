package qa

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/core"
)

// TestTabletScreenOverStream is the "check the tablet" frame path end to end
// with mocks: the tablet serves screen.v1, the desktop asks for a bounded
// picture and gets one.
func TestTabletScreenOverStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, server := streamPair(ctx, "screen.v1")

	served := make(chan error, 1)
	go func() {
		served <- core.ScreenHandler(nil, func(context.Context) ([]byte, error) {
			return makePNG(40, 20), nil
		})(ctx, server)
	}()

	info, data, err := core.RequestScreen(ctx, client, core.ScreenOptions{MaxWidth: 20, MaxHeight: 20})
	if err != nil {
		t.Fatalf("RequestScreen: %v", err)
	}
	if info.Width != 20 || info.Height != 10 {
		t.Fatalf("frame is %dx%d, want 20x10", info.Width, info.Height)
	}
	if len(data) == 0 || info.Bytes != len(data) {
		t.Fatalf("header says %d bytes, got %d", info.Bytes, len(data))
	}
	if err := <-served; err != nil {
		t.Fatalf("the tablet handler: %v", err)
	}
	client.Close()
}

// TestTabletInputOverStream is the gesture path end to end: a tap is
// authorized, injected and answered.
func TestTabletInputOverStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, server := streamPair(ctx, "input.v1")

	var authorized, injected core.InputRequest
	served := make(chan error, 1)
	go func() {
		served <- core.InputHandler(
			func(_ context.Context, req core.InputRequest) error {
				authorized = req
				return nil
			},
			func(_ context.Context, req core.InputRequest) (json.RawMessage, error) {
				injected = req
				return nil, nil
			},
		)(ctx, server)
	}()

	if _, err := core.RequestInput(ctx, client, core.InputRequest{Op: core.InputTap, X: 3, Y: 4}); err != nil {
		t.Fatalf("RequestInput: %v", err)
	}
	if authorized.Op != core.InputTap || injected.X != 3 || injected.Y != 4 {
		t.Fatalf("authorized = %+v, injected = %+v", authorized, injected)
	}
	if err := <-served; err != nil {
		t.Fatalf("the tablet handler: %v", err)
	}
	client.Close()
}

// TestTabletUITreeOverStream checks the read-only path: the tree is authorized
// as a read and comes back to the caller.
func TestTabletUITreeOverStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, server := streamPair(ctx, "input.v1")

	served := make(chan error, 1)
	go func() {
		served <- core.InputHandler(
			func(_ context.Context, req core.InputRequest) error {
				if req.Op != core.InputUITree {
					return errors.New("a tree read was treated as a gesture")
				}
				return nil
			},
			func(context.Context, core.InputRequest) (json.RawMessage, error) {
				return json.RawMessage(`{"class":"Root","children":[]}`), nil
			},
		)(ctx, server)
	}()

	res, err := core.RequestInput(ctx, client, core.InputRequest{Op: core.InputUITree})
	if err != nil {
		t.Fatalf("RequestInput: %v", err)
	}
	if !res.OK || !strings.Contains(string(res.Tree), "Root") {
		t.Fatalf("tree = %+v", res)
	}
	if err := <-served; err != nil {
		t.Fatalf("the tablet handler: %v", err)
	}
	client.Close()
}

// TestTabletDeniedGesture checks that a refusal reaches the caller as an error
// and nothing is injected.
func TestTabletDeniedGesture(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, server := streamPair(ctx, "input.v1")

	injected := false
	go func() {
		_ = core.InputHandler(
			func(context.Context, core.InputRequest) error { return errors.New("not authorized: deny") },
			func(context.Context, core.InputRequest) (json.RawMessage, error) {
				injected = true
				return nil, nil
			},
		)(ctx, server)
	}()
	if _, err := core.RequestInput(ctx, client, core.InputRequest{Op: core.InputTap}); err == nil || !strings.Contains(err.Error(), "deny") {
		t.Fatalf("RequestInput = %v", err)
	}
	if injected {
		t.Fatal("a denied gesture was injected")
	}
	client.Close()
}
