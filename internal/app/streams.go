package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/input"
	"github.com/charg3d/perekat/internal/phonehost"
	"github.com/charg3d/perekat/internal/pointer"
	"github.com/charg3d/perekat/internal/protocol"
	"github.com/charg3d/perekat/internal/screen"
	"github.com/charg3d/perekat/internal/stream"
)

// installStreamServices connects the stream services a peer may open:
// compute.v1, screen.v1 and input.v1. Every handler binds its policy checks to
// the peer that opened the stream, so a remote request is authorized as that
// device's, never as this process's. The returned function removes the
// services and releases the injector.
func installStreamServices(c *core.Core, manager *compute.Manager, broker *agentpolicy.Broker) func() {
	// One injector is shared by the gestures; a platform that cannot inject
	// keeps the error and reports it when a gesture arrives.
	injector, injectErr := input.NewInjector()

	// One screen pipeline for every peer: it keeps the last frame per device
	// so an unchanged screen costs nothing and a gesture can be checked
	// against the picture it was drawn on.
	pipeline := screen.NewPipeline(screen.Options{
		Cache: screen.NewCache(screen.DefaultCacheSize, screen.DefaultCacheTTL),
		Redactor: &screen.Redactor{
			Denied:      screen.DeniedPackages(os.Getenv("PEREKAT_SCREEN_DENYLIST")),
			BlockDenied: true,
		},
	})

	c.SetStreamServices(&core.StreamServices{
		Compute: func(peer protocol.Identity) stream.ServiceHandler {
			return (&compute.RemoteServer{Manager: manager, Policy: broker, Peer: peer.DeviceID}).Handle
		},
		Screen: func(peer protocol.Identity) stream.ServiceHandler {
			return func(ctx context.Context, s stream.Stream) error {
				return serveScreen(ctx, s, peer.DeviceID,
					func(ctx context.Context) error {
						return authorizePeer(ctx, broker, peer.DeviceID, "screen_capture", agentpolicy.ActionRead, false)
					},
					core.CaptureScreen,
					pipeline,
					func(ctx context.Context) screen.Hints { return screenHints(ctx, injector) })
			}
		},
		Input: func(peer protocol.Identity) stream.ServiceHandler {
			return core.InputHandler(func(ctx context.Context, req core.InputRequest) error {
				gesture := req.Op != core.InputUITree
				action := agentpolicy.ActionRead
				if gesture {
					action = agentpolicy.ActionExecute
				}
				return authorizePeer(ctx, broker, peer.DeviceID, "device_"+string(req.Op), action, gesture)
			}, func(ctx context.Context, req core.InputRequest) (json.RawMessage, error) {
				// The policy has already allowed the gesture; now make sure it
				// still points at what the agent saw.
				if err := guardGesture(pipeline, peerDeviceScope(peer.DeviceID, 0), req); err != nil {
					return nil, err
				}
				return injectLocal(ctx, injector, injectErr, req)
			})
		},
	})
	return func() {
		c.SetStreamServices(nil)
		if injector != nil {
			injector.Close()
		}
	}
}

// peerDeviceScope keys a cached frame by the peer and the display it saw.
func peerDeviceScope(device string, displayID int) string {
	return device + "|" + strconv.Itoa(displayID)
}

// serveScreen answers one screen.v1 stream. It keeps the original wire fields
// (an old client still works) and adds the frame identity, profile, region,
// orientation and delta fields of screen.v1. An old request has none of them,
// so it gets exactly the old full JPEG.
func serveScreen(ctx context.Context, s stream.Stream, device string,
	authorize func(context.Context) error,
	capture func(context.Context) ([]byte, error),
	pipeline *screen.Pipeline,
	hints func(context.Context) screen.Hints) error {

	br := bufio.NewReaderSize(s, 4096)
	req, err := screen.ReadRequest(br, screen.MaxHeader)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	answer := func(resp screen.Response, data []byte) error {
		if err := screen.WriteResponse(s, resp, data); err != nil {
			return err
		}
		return s.CloseWrite()
	}
	if err := req.Validate(); err != nil {
		return answer(screen.Response{Error: err.Error()}, nil)
	}
	// The capture path sees the main display only. Saying so is better than
	// labelling a picture of display 0 as display 1.
	if req.DisplayID != 0 {
		return answer(screen.Response{Error: fmt.Sprintf("display %d is not available: this capture path takes the main display (0)", req.DisplayID)}, nil)
	}
	if authorize != nil {
		if err := authorize(ctx); err != nil {
			return answer(screen.Response{Error: err.Error()}, nil)
		}
	}
	if capture == nil {
		return answer(screen.Response{Error: "screen capture is not available on this device"}, nil)
	}
	timeout := req.Timeout()
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var h screen.Hints
	if hints != nil {
		h = hints(cctx)
	}
	// A denied application is refused before its screen is even captured.
	if err := pipeline.CheckHints(h); err != nil {
		return answer(screen.Response{Error: err.Error()}, nil)
	}
	raw, err := captureWithin(cctx, capture)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return answer(screen.Response{Error: fmt.Sprintf("screen capture took longer than %s", timeout)}, nil)
		}
		return answer(screen.Response{Error: err.Error()}, nil)
	}
	res, err := pipeline.Render(peerDeviceScope(device, req.DisplayID), req, raw, h)
	if err != nil {
		return answer(screen.Response{Error: err.Error()}, nil)
	}
	return answer(res.Response, res.Data)
}

// captureWithin runs a capture and gives up when ctx ends, so a platform
// capture that ignores the context cannot hold a stream forever. The capture
// itself keeps running in the background until the platform's own timeout.
func captureWithin(ctx context.Context, capture func(context.Context) ([]byte, error)) ([]byte, error) {
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := capture(ctx)
		done <- result{data: data, err: err}
	}()
	select {
	case r := <-done:
		return r.data, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// screenHints reads the UI tree in front to learn which application is shown
// and where its secret fields are. It is a privacy aid, so any failure is
// ignored: no hints means no masking beyond the denylist, never a broken
// capture. The tree itself is never sent anywhere.
const screenHintTimeout = 2 * time.Second

func screenHints(ctx context.Context, injector input.Injector) screen.Hints {
	host, ok := injector.(touchInjector)
	if !ok {
		return screen.Hints{}
	}
	cctx, cancel := context.WithTimeout(ctx, screenHintTimeout)
	defer cancel()
	tree, err := host.UITree(cctx)
	if err != nil || len(tree) == 0 {
		return screen.Hints{}
	}
	hints, err := screen.ParseUITree(tree)
	if err != nil {
		return screen.Hints{}
	}
	// The tree is in display pixels; the capture may have been shrunk.
	if w, h, ok := phonehost.DisplaySize(); ok {
		hints.ScreenWidth, hints.ScreenHeight = w, h
	}
	return hints
}

// guardGesture checks a pixel gesture against the last frame of the device:
// the screen must not have turned since it was captured, and the point must be
// on it. Without a frame the old behaviour is kept, so a client that never
// takes a screenshot can still tap.
//
// The check needs to know the pixel space of the display. The Android
// application reports it; a desktop does not, and there several monitors and
// negative origins make a frame a bad judge of a pointer point, so only the
// frame-bound API (screen.Bind) is strict there.
func guardGesture(pipeline *screen.Pipeline, scope string, req core.InputRequest) error {
	if req.Op != core.InputTap && req.Op != core.InputSwipe {
		return nil
	}
	frame, ok := pipeline.Latest(scope)
	if !ok {
		if req.FrameID != "" || req.Orientation != "" {
			return screen.ErrNoFrame
		}
		return nil
	}
	// A gesture that names the frame it was drawn on goes through
	// screen.Bind: the frame must still be the last one and the orientation
	// must match what the client believed. Coordinates stay in display
	// pixels and are checked below, so an old client without these fields
	// keeps exactly the old behaviour.
	if req.FrameID != "" || req.Orientation != "" {
		if _, err := screen.Bind(frame, screen.Gesture{FrameID: req.FrameID, Orientation: req.Orientation}); err != nil {
			return err
		}
	}
	width, height, known := phonehost.DisplaySize()
	if !known {
		return nil
	}
	if err := screen.CheckOrientation(frame, width, height); err != nil {
		return err
	}
	if err := screen.CheckBounds(req.X, req.Y, width, height); err != nil {
		return err
	}
	if req.Op == core.InputSwipe {
		return screen.CheckBounds(req.X2, req.Y2, width, height)
	}
	return nil
}

// authorizePeer applies the device policy to a stream request from a peer.
// Reading a screen needs the workspace profile; a gesture needs the
// interactive one, where the broker asks a person.
func authorizePeer(ctx context.Context, b *agentpolicy.Broker, device, tool string, action agentpolicy.Action, gesture bool) error {
	if b == nil {
		return errors.New("agent policy is not configured")
	}
	profile := b.Profile()
	if action == agentpolicy.ActionRead && profile == agentpolicy.ProfileReadOnly {
		return errors.New("reading a device screen needs the workspace profile")
	}
	if gesture && profile != agentpolicy.ProfileInteractive {
		return errors.New("controlling a device needs the interactive profile")
	}
	res, err := b.AuthorizeResult(ctx, agentpolicy.Request{DeviceID: device, Tool: tool, Action: action})
	if err != nil {
		return err
	}
	if res.Decision != agentpolicy.Allow {
		return errors.New("not authorized: " + string(res.Decision))
	}
	return nil
}

// touchInjector is what an injector on a touch-only device adds to the plain
// one: absolute gestures and the UI tree of its accessibility service. A
// desktop injector does not implement it, so its pointer path stays.
type touchInjector interface {
	Tap(x, y, durationMs int) error
	Swipe(x1, y1, x2, y2, durationMs int) error
	UITree(ctx context.Context) ([]byte, error)
}

// injectLocal carries out an input.v1 request on this machine.
func injectLocal(ctx context.Context, injector input.Injector, injectErr error, req core.InputRequest) (json.RawMessage, error) {
	if req.Op == core.InputUITree {
		host, ok := injector.(touchInjector)
		if !ok {
			return nil, errors.New("the UI tree is not available on this device")
		}
		tree, err := host.UITree(ctx)
		if err != nil {
			return nil, err
		}
		if len(tree) == 0 {
			return nil, errors.New("the UI tree is empty")
		}
		return json.RawMessage(tree), nil
	}
	if injectErr != nil {
		return nil, injectErr
	}
	if injector == nil {
		return nil, errors.New("this device cannot inject input")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch req.Op {
	case core.InputTap:
		// A touch screen takes the point itself; a desktop has only a
		// pointer to move there first.
		if host, ok := injector.(touchInjector); ok {
			return nil, host.Tap(req.X, req.Y, req.DurationMs)
		}
		pointer.Warp(req.X, req.Y)
		return nil, click(injector)
	case core.InputSwipe:
		if host, ok := injector.(touchInjector); ok {
			return nil, host.Swipe(req.X, req.Y, req.X2, req.Y2, req.DurationMs)
		}
		return nil, swipe(ctx, injector, req)
	case core.InputKey:
		name := desktopKey(req.Key)
		if name == "" {
			return nil, errors.New("unknown key " + req.Key)
		}
		return nil, injector.Inject(input.Event{Key: name})
	case core.InputText:
		return nil, injector.Inject(input.Event{Text: req.Text})
	}
	return nil, errors.New("unknown input operation " + string(req.Op))
}

// click presses and releases the left button.
func click(injector input.Injector) error {
	if err := injector.Inject(input.Event{Button: "left", Pressed: true}); err != nil {
		return err
	}
	return injector.Inject(input.Event{Button: "left", Pressed: false})
}

// swipe drags the pointer in small steps so the target sees a motion, not a
// jump, and lets go even when the context ends.
func swipe(ctx context.Context, injector input.Injector, req core.InputRequest) error {
	pointer.Warp(req.X, req.Y)
	if err := injector.Inject(input.Event{Button: "left", Pressed: true}); err != nil {
		return err
	}
	defer injector.Inject(input.Event{Button: "left", Pressed: false})
	steps := max(1, req.DurationMs/16)
	for i := 1; i <= steps; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		x := req.X + (req.X2-req.X)*i/steps
		y := req.Y + (req.Y2-req.Y)*i/steps
		pointer.Warp(x, y)
		time.Sleep(time.Duration(req.DurationMs/steps) * time.Millisecond)
	}
	return nil
}

// desktopKey maps an input.v1 key name to the injector's.
func desktopKey(name string) string {
	switch name {
	case "back":
		return "esc"
	case "escape":
		return "esc"
	case "up", "down", "left", "right", "home", "enter", "tab":
		return name
	}
	if _, ok := input.Keys[name]; ok {
		return name
	}
	return ""
}
