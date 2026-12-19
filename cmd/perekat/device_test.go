package main

import (
	"encoding/json"
	"io"
	"os"
	"testing"

	"github.com/charg3d/perekat/internal/ipc"
)

// captureStdout runs fn and returns what it printed.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	fn()
	w.Close()
	out, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestParseScreenArgs(t *testing.T) {
	opts, err := parseScreenArgs([]string{"tablet"})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Device != "tablet" || opts.Format != "png" || opts.Width != 0 || opts.Output != "" {
		t.Fatalf("opts = %+v", opts)
	}

	opts, err = parseScreenArgs([]string{"adb:abc", "-o", "/tmp/shot.png", "--width", "1200", "--format", "jpeg"})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Device != "adb:abc" || opts.Output != "/tmp/shot.png" || opts.Width != 1200 || opts.Format != "jpeg" {
		t.Fatalf("opts = %+v", opts)
	}

	// jpg is the same picture family as jpeg.
	if opts, err := parseScreenArgs([]string{"tablet", "--format", "JPG"}); err != nil || opts.Format != "jpeg" {
		t.Fatalf("opts = %+v, err %v", opts, err)
	}
}

func TestParseScreenArgsErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"no device":      {},
		"unknown format": {"tablet", "--format", "gif"},
		"negative width": {"tablet", "--width", "-1"},
		"extra argument": {"tablet", "phone"},
		"missing value":  {"tablet", "-o"},
	} {
		if _, err := parseScreenArgs(args); err == nil {
			t.Errorf("%s: %v was accepted", name, args)
		}
	}
}

func TestParseGestureArgs(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want ipc.DeviceGesture
	}{
		{"tap", []string{"tablet", "tap", "10", "20"}, ipc.DeviceGesture{Device: "tablet", Op: "tap", X: 10, Y: 20}},
		{"swipe with default duration", []string{"tablet", "swipe", "1", "2", "3", "4"}, ipc.DeviceGesture{Device: "tablet", Op: "swipe", X: 1, Y: 2, X2: 3, Y2: 4, DurationMs: 300}},
		{"swipe with duration", []string{"tablet", "swipe", "1", "2", "3", "4", "500"}, ipc.DeviceGesture{Device: "tablet", Op: "swipe", X: 1, Y: 2, X2: 3, Y2: 4, DurationMs: 500}},
		{"back", []string{"tablet", "back"}, ipc.DeviceGesture{Device: "tablet", Op: "back"}},
		{"text", []string{"tablet", "text", "hello", "world"}, ipc.DeviceGesture{Device: "tablet", Op: "text", Text: "hello world"}},
	}
	for _, tc := range cases {
		op, err := parseGestureArgs(tc.args)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if op.UITree || op.Gesture != tc.want {
			t.Errorf("%s: gesture = %+v, want %+v", tc.name, op.Gesture, tc.want)
		}
	}

	op, err := parseGestureArgs([]string{"adb:abc", "ui_tree"})
	if err != nil || !op.UITree || op.Device != "adb:abc" {
		t.Fatalf("ui_tree = %+v, err %v", op, err)
	}
}

func TestParseGestureArgsErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"no device":          {},
		"no op":              {"tablet"},
		"unknown op":         {"tablet", "pinch"},
		"tap missing y":      {"tablet", "tap", "1"},
		"tap not a number":   {"tablet", "tap", "1", "left"},
		"swipe too short":    {"tablet", "swipe", "1", "2", "3"},
		"swipe not a num":    {"tablet", "swipe", "1", "2", "3", "right"},
		"swipe bad ms":       {"tablet", "swipe", "1", "2", "3", "4", "fast"},
		"swipe negative ms":  {"tablet", "swipe", "1", "2", "3", "4", "-5"},
		"back with extra":    {"tablet", "back", "now"},
		"empty text":         {"tablet", "text"},
		"ui_tree with extra": {"tablet", "ui_tree", "now"},
	} {
		if _, err := parseGestureArgs(args); err == nil {
			t.Errorf("%s: %v was accepted", name, args)
		}
	}
}

func TestPictureExt(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nrest")
	jpeg := []byte{0xff, 0xd8, 0xff, 0xe0}
	if got := pictureExt(png, "jpeg"); got != "png" {
		t.Errorf("png bytes = %q", got)
	}
	if got := pictureExt(jpeg, "png"); got != "jpg" {
		t.Errorf("jpeg bytes = %q", got)
	}
	if got := pictureExt([]byte("unknown"), "jpeg"); got != "jpg" {
		t.Errorf("unknown bytes as jpeg = %q", got)
	}
	if got := pictureExt([]byte("unknown"), "png"); got != "png" {
		t.Errorf("unknown bytes as png = %q", got)
	}
}

func TestPrintUITreeFormats(t *testing.T) {
	// A Perekat peer sends JSON, an adb device sends the XML as a JSON string.
	tree := json.RawMessage(`{"ok":true}`)
	if out := captureStdout(t, func() { printUITree(ipc.UITreeAnswer{Format: "json", Tree: tree}) }); out == "" || out[0] != '{' {
		t.Errorf("json tree = %q", out)
	}
	xml, _ := json.Marshal("<hierarchy/>")
	if out := captureStdout(t, func() { printUITree(ipc.UITreeAnswer{Format: "xml", Tree: xml}) }); out != "<hierarchy/>\n" {
		t.Errorf("xml tree = %q", out)
	}
}
