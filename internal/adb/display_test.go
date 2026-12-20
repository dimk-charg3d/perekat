package adb

import (
	"bytes"
	"context"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScreenInfoParsesOverrideAndRotation(t *testing.T) {
	c := fakeADB(t, `case "$*" in
  *"wm size"*) printf 'Physical size: 1080x2400\nOverride size: 720x1600\n' ;;
  *"dumpsys input"*) echo '    SurfaceOrientation: 1' ;;
esac
`)
	s, err := c.ScreenInfo(context.Background(), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if s.Width != 720 || s.Height != 1600 || !s.Overridden {
		t.Fatalf("screen = %+v", s)
	}
	if s.PhysicalWidth != 1080 || s.PhysicalHeight != 2400 {
		t.Fatalf("physical size = %+v", s)
	}
	if !s.RotationKnown || s.Rotation != 1 {
		t.Fatalf("rotation = %+v", s)
	}
}

// Old devices print no orientation: that is not an error, just unknown.
func TestScreenInfoWithoutRotation(t *testing.T) {
	c := fakeADB(t, `case "$*" in
  *"wm size"*) echo 'Physical size: 1080x2400' ;;
  *"dumpsys input"*) echo 'KeyedIn: nothing here' ;;
esac
`)
	s, err := c.ScreenInfo(context.Background(), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if s.Width != 1080 || s.Height != 2400 || s.Overridden || s.RotationKnown {
		t.Fatalf("screen = %+v", s)
	}
}

func TestOrientationNormalizes(t *testing.T) {
	c := fakeADB(t, `echo '  orientation=5'`)
	rotation, known, err := c.Orientation(context.Background(), "abc")
	if err != nil || !known || rotation != 1 {
		t.Fatalf("orientation = %d, %v, %v", rotation, known, err)
	}
}

func TestScreenInfoRejectsNoSize(t *testing.T) {
	c := fakeADB(t, `echo 'nothing'`)
	if _, err := c.ScreenInfo(context.Background(), "abc"); err == nil {
		t.Fatal("a screen without a size was accepted")
	}
}

func TestDetectVirtualDisplay(t *testing.T) {
	cases := []struct {
		sdk    string
		want   bool
		reason bool
	}{
		{sdk: "28", want: false, reason: true},
		{sdk: "29", want: true},
		{sdk: "33", want: true},
	}
	for _, tc := range cases {
		c := fakeADB(t, `echo `+tc.sdk)
		got := c.DetectVirtualDisplay(context.Background(), "abc")
		if got.Supported != tc.want || got.SDK != atoiOr0(tc.sdk) {
			t.Fatalf("sdk %s: %+v", tc.sdk, got)
		}
		if tc.reason && got.Reason == "" {
			t.Fatalf("sdk %s: no reason for the fallback", tc.sdk)
		}
	}
	c := fakeADB(t, `exit 1`)
	if got := c.DetectVirtualDisplay(context.Background(), "abc"); got.Supported || got.Reason == "" {
		t.Fatalf("a failed read = %+v", got)
	}
}

func atoiOr0(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func TestChooseDisplayFallsBack(t *testing.T) {
	c := fakeADB(t, `case "$*" in
  devices*) printf 'List of devices attached\nAAA\tdevice\n' ;;
  *getprop*) echo 28 ;;
esac
`)
	m := NewManager(c)
	choice, err := m.ChooseDisplay(context.Background(), "AAA", 2)
	if err != nil {
		t.Fatal(err)
	}
	if choice.ID != 0 || choice.Virtual || choice.Reason == "" {
		t.Fatalf("an unsupported virtual display = %+v", choice)
	}
}

func TestChooseDisplayUsesRequestedWhenSupported(t *testing.T) {
	c := fakeADB(t, `case "$*" in
  devices*) printf 'List of devices attached\nAAA\tdevice\n' ;;
  *getprop*) echo 33 ;;
esac
`)
	choice, err := NewManager(c).ChooseDisplay(context.Background(), "AAA", 2)
	if err != nil {
		t.Fatal(err)
	}
	if choice.ID != 2 || !choice.Virtual || choice.Reason != "" {
		t.Fatalf("choice = %+v", choice)
	}
}

func TestCaptureDisplayFallsBackToPrimary(t *testing.T) {
	pngPath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(pngPath, testPNG(t, 40, 20), 0o644); err != nil {
		t.Fatal(err)
	}
	c := fakeADB(t, `case "$*" in
  devices*) printf 'List of devices attached\nAAA\tdevice\n' ;;
  *getprop*) echo 33 ;;
  *"screencap -d 2"*) echo 'error: display 2 not found' >&2; exit 1 ;;
  *screencap*) cat '`+pngPath+`' ;;
esac
`)
	m := NewManager(c)
	result, err := m.CaptureDisplay(context.Background(), "AAA", 2, CaptureOptions{MaxWidth: 10, Format: "png"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Choice.ID != 0 || result.Choice.Virtual {
		t.Fatalf("choice = %+v", result.Choice)
	}
	if !strings.Contains(result.Choice.Reason, "display 2 failed") {
		t.Fatalf("reason = %q", result.Choice.Reason)
	}
	if result.Options.Display != 0 {
		t.Fatalf("fallback capture used display %d", result.Options.Display)
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(result.Data)); err != nil || cfg.Width != 10 {
		t.Fatalf("capture = %+v, %v", cfg, err)
	}
}
