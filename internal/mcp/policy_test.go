package mcp

import (
	"context"
	"testing"

	"github.com/charg3d/perekat/internal/agentpolicy"
)

// Looking at a screen is a read: the workspace profile allows it without an
// approval.
func TestScreenCapturePolicyIsRead(t *testing.T) {
	f := &fakeDaemon{png: testPNG(t, 20, 10)}
	if _, _, err := New(f).screenCapture(context.Background(), nil, captureIn{Device: "adb:abc"}); err != nil {
		t.Fatal(err)
	}
	if f.lastRequest.Tool != "screen_capture" || f.lastRequest.Action != agentpolicy.ActionRead {
		t.Fatalf("request = %+v, want a read of the screen", f.lastRequest)
	}
}

func TestScreenCaptureDeniedDoesNotCapture(t *testing.T) {
	f := &fakeDaemon{decision: agentpolicy.Deny, png: testPNG(t, 20, 10)}
	if _, _, err := New(f).screenCapture(context.Background(), nil, captureIn{}); err == nil {
		t.Fatal("a denied capture succeeded")
	}
	if f.gotDevice != "" {
		t.Fatalf("the daemon was asked for %q despite the denial", f.gotDevice)
	}
}

// The accessibility tree is a read too, and it goes through the same policy
// as every other tool.
func TestDeviceUITreePolicyIsRead(t *testing.T) {
	f := &fakeDaemon{}
	if _, _, err := New(f).deviceUITree(context.Background(), nil, uiTreeIn{Device: "tablet"}); err != nil {
		t.Fatal(err)
	}
	if f.lastRequest.Tool != "device_ui_tree" || f.lastRequest.Action != agentpolicy.ActionRead {
		t.Fatalf("request = %+v, want a read of the UI tree", f.lastRequest)
	}
}

func TestDeviceUITreeDeniedDoesNotRead(t *testing.T) {
	f := &fakeDaemon{decision: agentpolicy.Deny}
	if _, _, err := New(f).deviceUITree(context.Background(), nil, uiTreeIn{Device: "tablet"}); err == nil {
		t.Fatal("a denied UI tree read succeeded")
	}
	if f.gotDevice != "" {
		t.Fatalf("the daemon was asked for %q despite the denial", f.gotDevice)
	}
}

// A gesture is not approved twice: the MCP server asks nothing locally, and
// the device that carries the gesture out (its broker, or this daemon for an
// adb device) asks its owner with the execute action. A deny-everything fake
// proves no local question is made.
func TestDeviceGestureIsApprovedByTheDevice(t *testing.T) {
	f := &fakeDaemon{decision: agentpolicy.Deny}
	if _, _, err := New(f).deviceGesture(context.Background(), nil, gestureIn{
		Device: "adb:abc", Op: "tap", X: 1, Y: 2,
	}); err != nil {
		t.Fatalf("gesture failed: %v (the MCP server must not ask locally)", err)
	}
	if f.gesture.Device != "adb:abc" || f.gesture.Op != "tap" {
		t.Fatalf("gesture = %+v", f.gesture)
	}
	if f.lastRequest.Tool != "" {
		t.Fatalf("the MCP server asked for %+v; the device approves the gesture", f.lastRequest)
	}
}
