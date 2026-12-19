package app

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/input"
	"github.com/charg3d/perekat/internal/pointer"
	"github.com/charg3d/perekat/internal/protocol"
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

	c.SetStreamServices(&core.StreamServices{
		Compute: func(peer protocol.Identity) stream.ServiceHandler {
			return (&compute.RemoteServer{Manager: manager, Policy: broker, Peer: peer.DeviceID}).Handle
		},
		Screen: func(peer protocol.Identity) stream.ServiceHandler {
			return core.ScreenHandler(func(ctx context.Context) error {
				return authorizePeer(ctx, broker, peer.DeviceID, "screen_capture", agentpolicy.ActionRead, false)
			}, core.CaptureScreen)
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
