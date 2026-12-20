package adb

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Screen is what a device shows: the size commands use, and the rotation when
// it could be read.
type Screen struct {
	// Width and Height are the size in use: an override if one is set,
	// otherwise the physical size.
	Width  int `json:"width"`
	Height int `json:"height"`
	// PhysicalWidth and PhysicalHeight are what the panel reports.
	PhysicalWidth  int `json:"physicalWidth"`
	PhysicalHeight int `json:"physicalHeight"`
	// Overridden is set when the size was changed with `wm size`.
	Overridden bool `json:"overridden"`
	// Rotation is the display rotation in quarter turns, 0 to 3.
	Rotation int `json:"rotation"`
	// RotationKnown is false when the device did not print an orientation.
	RotationKnown bool `json:"rotationKnown"`
}

// sizePattern reads "Physical size: 1080x2400" and "Override size: ...".
var sizePattern = regexp.MustCompile(`(?i)(physical|override)\s+size:\s*(\d+)\s*x\s*(\d+)`)

// rotationPattern matches the several ways Android versions print the
// surface orientation in `dumpsys input`.
var rotationPattern = regexp.MustCompile(`(?i)(?:SurfaceOrientation|orientation)\s*[:=]\s*(\d)`)

// ScreenInfo reads the display size and rotation. A size it cannot read is an
// error; a rotation it cannot read is not, because old versions print none.
func (c *Client) ScreenInfo(ctx context.Context, serial string) (Screen, error) {
	out, err := c.run(ctx, serial, "shell", "wm", "size")
	if err != nil {
		return Screen{}, err
	}
	var s Screen
	for _, match := range sizePattern.FindAllStringSubmatch(string(out), -1) {
		w, _ := strconv.Atoi(match[2])
		h, _ := strconv.Atoi(match[3])
		if w <= 0 || h <= 0 {
			continue
		}
		switch strings.ToLower(match[1]) {
		case "physical":
			s.PhysicalWidth, s.PhysicalHeight = w, h
		case "override":
			s.Overridden = true
			s.Width, s.Height = w, h
		}
	}
	if s.Width == 0 || s.Height == 0 {
		s.Width, s.Height = s.PhysicalWidth, s.PhysicalHeight
	}
	if s.Width <= 0 || s.Height <= 0 {
		return Screen{}, fmt.Errorf("adb: %s did not report a screen size", serial)
	}
	rotation, known, err := c.Orientation(ctx, serial)
	if err == nil {
		s.Rotation, s.RotationKnown = rotation, known
	}
	return s, nil
}

// Orientation reads the display rotation in quarter turns. known is false
// when the dump has no orientation line; that is not an error.
func (c *Client) Orientation(ctx context.Context, serial string) (rotation int, known bool, err error) {
	out, err := c.run(ctx, serial, "shell", "dumpsys", "input")
	if err != nil {
		return 0, false, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		match := rotationPattern.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		value, convErr := strconv.Atoi(match[1])
		if convErr != nil {
			continue
		}
		return ((value % 4) + 4) % 4, true, nil
	}
	return 0, false, nil
}

// VirtualDisplaySupport says whether a device can address a secondary
// display. It does not create one: that needs a helper on the device (the
// scrcpy server, or Perekat's own application), which this package does not
// ship. Addressing one is still useful: screencap and input both take a
// display id.
type VirtualDisplaySupport struct {
	Supported bool   `json:"supported"`
	SDK       int    `json:"sdk"`
	Reason    string `json:"reason,omitempty"`
}

// DetectVirtualDisplay reads the Android version. A secondary display for
// input needs Android 10 (SDK 29) or newer.
func (c *Client) DetectVirtualDisplay(ctx context.Context, serial string) VirtualDisplaySupport {
	out, err := c.run(ctx, serial, "shell", "getprop", "ro.build.version.sdk")
	if err != nil {
		return VirtualDisplaySupport{Reason: "the Android version could not be read: " + err.Error()}
	}
	sdk, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	if sdk < 29 {
		return VirtualDisplaySupport{SDK: sdk, Reason: fmt.Sprintf("Android 10 (SDK 29) or newer is needed for a secondary display; this device is SDK %d", sdk)}
	}
	return VirtualDisplaySupport{Supported: true, SDK: sdk}
}

// DisplayChoice is the display a capture will use.
type DisplayChoice struct {
	ID int `json:"id"`
	// Virtual is set when a secondary display was asked for and is supported.
	Virtual bool `json:"virtual"`
	// Reason explains a fallback to the primary display.
	Reason string `json:"reason,omitempty"`
}

// ChooseDisplay decides which display to capture. It never fails because a
// virtual one is unavailable: it returns the primary display and the reason.
func (m *Manager) ChooseDisplay(ctx context.Context, query string, requested int) (DisplayChoice, error) {
	device, err := m.Choose(ctx, query)
	if err != nil {
		return DisplayChoice{}, err
	}
	return m.displayFor(ctx, device, requested), nil
}

// displayFor decides the display of an already chosen device.
func (m *Manager) displayFor(ctx context.Context, device Device, requested int) DisplayChoice {
	if requested <= 0 {
		return DisplayChoice{ID: 0}
	}
	support := m.Client.DetectVirtualDisplay(ctx, device.Serial)
	if !support.Supported {
		return DisplayChoice{ID: 0, Reason: support.Reason}
	}
	return DisplayChoice{ID: requested, Virtual: true}
}

// Screen reads the size and rotation of a device.
func (m *Manager) Screen(ctx context.Context, query string) (Screen, error) {
	device, err := m.Choose(ctx, query)
	if err != nil {
		return Screen{}, err
	}
	return m.Client.ScreenInfo(ctx, device.Serial)
}

// CaptureResult is a frame and which display it came from.
type CaptureResult struct {
	Data    []byte
	Choice  DisplayChoice
	Options CaptureOptions
}

// CaptureDisplay takes a screenshot, from a secondary display when one was
// asked for and works, and from the primary display otherwise. A failure of
// the secondary display is a fallback, not an error, as long as the primary
// one answers.
func (m *Manager) CaptureDisplay(ctx context.Context, query string, requested int, opt CaptureOptions) (CaptureResult, error) {
	device, err := m.Choose(ctx, query)
	if err != nil {
		return CaptureResult{}, err
	}
	choice := m.displayFor(ctx, device, requested)
	if choice.Virtual {
		opt.Display = choice.ID
		data, err := m.Client.Capture(ctx, device.Serial, opt)
		if err == nil {
			return CaptureResult{Data: data, Choice: choice, Options: opt}, nil
		}
		if ctx.Err() != nil {
			return CaptureResult{}, ctx.Err()
		}
		choice = DisplayChoice{ID: 0, Reason: fmt.Sprintf("display %d failed: %v", requested, err)}
	}
	opt.Display = 0
	data, err := m.Client.Capture(ctx, device.Serial, opt)
	if err != nil {
		return CaptureResult{}, err
	}
	return CaptureResult{Data: data, Choice: choice, Options: opt}, nil
}
