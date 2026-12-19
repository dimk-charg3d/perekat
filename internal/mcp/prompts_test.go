package mcp

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The tablet prompt spells out the working order: find the device, look at it,
// then read the tree before a gesture.
func TestTabletPrompt(t *testing.T) {
	s := New(&fakeDaemon{})
	res, err := s.promptTablet(context.Background(), promptReq("work-with-tablet", map[string]string{"device": "adb:abc"}))
	if err != nil || len(res.Messages) != 1 {
		t.Fatalf("res = %+v, err %v", res, err)
	}
	text := res.Messages[0].Content.(*sdk.TextContent).Text
	for _, want := range []string{"adb:abc", "perekat_devices_list", "perekat_screen_capture", "perekat_device_ui_tree", "perekat_device_gesture"} {
		if !strings.Contains(text, want) {
			t.Errorf("prompt does not mention %q: %s", want, text)
		}
	}

	// Without a device the order is still there; only the name is missing.
	res, _ = s.promptTablet(context.Background(), promptReq("work-with-tablet", nil))
	text = res.Messages[0].Content.(*sdk.TextContent).Text
	if strings.Contains(text, "The device is") || !strings.Contains(text, "perekat_devices_list") {
		t.Fatalf("text = %q", text)
	}
}
