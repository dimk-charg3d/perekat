package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/charg3d/perekat/internal/adb"
	"github.com/charg3d/perekat/internal/agentpolicy"
	"github.com/charg3d/perekat/internal/core"
	"github.com/charg3d/perekat/internal/desktop"
)

// adbPrefix names an Android device reached over ADB, as "adb:<serial>".
const adbPrefix = "adb:"

// adbSerial splits an adb device name.
func adbSerial(device string) (string, bool) {
	serial, ok := strings.CutPrefix(device, adbPrefix)
	return serial, ok
}

// remoteTimeout bounds one remote screen or input request.
const remoteTimeout = 30 * time.Second

// The two refusals the interface can act on: it offers to raise the profile
// and repeat the call. They are values, not strings, so a handler can tell
// them apart from a denial that a person made.
var (
	errNeedsWorkspace   = errors.New("reading a device screen needs the workspace profile")
	errNeedsInteractive = errors.New("controlling a device needs the interactive profile")
)

// writeForbidden answers a refused device call with a code that the interface
// can act on: needs_workspace and needs_interactive say which profile is
// missing, plain forbidden is a decision of the policy or of a person.
func writeForbidden(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNeedsWorkspace):
		WriteError(w, http.StatusForbidden, "needs_workspace", err.Error())
	case errors.Is(err, errNeedsInteractive):
		WriteError(w, http.StatusForbidden, "needs_interactive", err.Error())
	default:
		WriteError(w, http.StatusForbidden, "forbidden", err.Error())
	}
}

// authorizeDevice asks the agent policy before a device without its own
// Perekat policy (a bare ADB tablet) is read or controlled. Reading needs the
// workspace profile; a gesture needs the interactive one and an approval.
func authorizeDevice(ctx context.Context, b *agentpolicy.Broker, tool string, action agentpolicy.Action, device, summary string) error {
	if b == nil {
		return errors.New("agent policy is not configured")
	}
	switch action {
	case agentpolicy.ActionRead:
		if b.Profile() == agentpolicy.ProfileReadOnly {
			return errNeedsWorkspace
		}
	case agentpolicy.ActionExecute:
		if b.Profile() != agentpolicy.ProfileInteractive {
			return errNeedsInteractive
		}
	}
	// An adb device is local: the broker's paired check must not see its
	// serial as an unknown Perekat device. The summary names it instead.
	policyDevice := device
	if _, ok := adbSerial(device); ok {
		policyDevice = ""
	}
	res, err := b.AuthorizeResult(ctx, agentpolicy.Request{
		DeviceID: policyDevice, Tool: tool, Action: action, Summary: summary,
	})
	if err != nil {
		return err
	}
	if res.Decision != agentpolicy.Allow {
		return fmt.Errorf("not authorized: %s", res.Decision)
	}
	return nil
}

// atoiDefault reads an optional integer query value.
func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// contentType names the picture format a screen answer carries.
func contentType(format string) string {
	switch strings.ToLower(format) {
	case "jpeg", "jpg":
		return "image/jpeg"
	default:
		return "image/png"
	}
}

// registerRemoteRoutes serves the screen and the input of another device:
// another Perekat device over screen.v1/input.v1, or an Android tablet over
// adb:<serial>.
func registerRemoteRoutes(c *core.Core, broker *agentpolicy.Broker, adbClient *adb.Client) []route {
	adbUnavailable := func(w http.ResponseWriter) bool {
		if adbClient != nil {
			return false
		}
		WriteError(w, http.StatusServiceUnavailable, "unavailable", "adb is not configured")
		return true
	}
	return []route{
		// adb_devices lists the Android devices wired over USB or Wi-Fi ADB.
		{http.MethodGet, "/adb/devices", func(w http.ResponseWriter, r *http.Request) {
			if adbUnavailable(w) {
				return
			}
			devices, err := adbClient.List(r.Context())
			if err != nil {
				WriteError(w, http.StatusBadGateway, "adb_failed", err.Error())
				return
			}
			if devices == nil {
				devices = []adb.Device{}
			}
			writeJSON(w, devices)
		}},
		// screen captures this device, another Perekat device or an adb one.
		{http.MethodGet, "/screen", func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			device := q.Get("device")
			maxWidth := atoiDefault(q.Get("maxWidth"), 0)
			maxHeight := atoiDefault(q.Get("maxHeight"), 0)
			// The local API has always answered PNG; callers that want the
			// smaller JPEG ask for it.
			format := q.Get("format")
			if format == "" {
				format = "png"
			}
			quality := atoiDefault(q.Get("quality"), 0)
			if serial, ok := adbSerial(device); ok {
				if adbUnavailable(w) {
					return
				}
				if err := authorizeDevice(r.Context(), broker, "screen_capture", agentpolicy.ActionRead, device, "take a screenshot of "+device); err != nil {
					writeForbidden(w, err)
					return
				}
				opts := adb.CaptureOptions{MaxWidth: maxWidth, MaxHeight: maxHeight, Format: format, Quality: quality}
				data, err := adbClient.Capture(r.Context(), serial, opts)
				if err != nil {
					WriteError(w, http.StatusBadGateway, "capture_failed", err.Error())
					return
				}
				w.Header().Set("Content-Type", contentType(format))
				w.Write(data)
				return
			}
			if device != "" && device != core.SelfDevice {
				ctx, cancel := context.WithTimeout(r.Context(), remoteTimeout)
				defer cancel()
				s, err := c.OpenStream(ctx, device, "screen.v1")
				if err != nil {
					WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
					return
				}
				defer s.Close()
				opts := core.ScreenOptions{
					MaxWidth: maxWidth, MaxHeight: maxHeight, MaxBytes: core.MaxScreenBytes,
					Format: format, Quality: quality,
				}
				info, data, err := core.RequestScreen(ctx, s, opts)
				if err != nil {
					WriteError(w, http.StatusBadGateway, "capture_failed", err.Error())
					return
				}
				w.Header().Set("Content-Type", contentType(info.Format))
				w.Write(data)
				return
			}
			png, err := desktop.Capture()
			if err != nil {
				WriteError(w, http.StatusInternalServerError, "capture_failed", err.Error())
				return
			}
			w.Header().Set("Content-Type", "image/png")
			w.Write(png)
		}},
		// device_gesture controls a device's screen: a gesture needs the
		// interactive profile and an approval on the device that carries it
		// out.
		{http.MethodPost, "/device/gesture", func(w http.ResponseWriter, r *http.Request) {
			var g DeviceGesture
			if err := json.NewDecoder(r.Body).Decode(&g); err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			req, err := g.inputRequest()
			if err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			if serial, ok := adbSerial(g.Device); ok {
				if adbUnavailable(w) {
					return
				}
				if err := authorizeDevice(r.Context(), broker, "device_gesture", agentpolicy.ActionExecute, g.Device, describeInput(req)); err != nil {
					writeForbidden(w, err)
					return
				}
				if err := adbInput(r.Context(), adbClient, serial, req); err != nil {
					WriteError(w, http.StatusBadGateway, "gesture_failed", err.Error())
					return
				}
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if g.Device == "" || g.Device == core.SelfDevice {
				WriteError(w, http.StatusBadRequest, "bad_request", "name the device to control")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), remoteTimeout)
			defer cancel()
			s, err := c.OpenStream(ctx, g.Device, "input.v1")
			if err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			defer s.Close()
			if _, err := core.RequestInput(ctx, s, req); err != nil {
				writeForbidden(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}},
		// device_ui_tree reads the accessibility tree; reading needs the
		// workspace profile and is audited.
		{http.MethodGet, "/device/ui_tree", func(w http.ResponseWriter, r *http.Request) {
			device := r.URL.Query().Get("device")
			if serial, ok := adbSerial(device); ok {
				if adbUnavailable(w) {
					return
				}
				if err := authorizeDevice(r.Context(), broker, "device_ui_tree", agentpolicy.ActionRead, device, "read the UI tree of "+device); err != nil {
					writeForbidden(w, err)
					return
				}
				xml, err := adbClient.UITree(r.Context(), serial)
				if err != nil {
					WriteError(w, http.StatusBadGateway, "ui_tree_failed", err.Error())
					return
				}
				tree, _ := json.Marshal(string(xml))
				writeJSON(w, UITreeAnswer{Device: device, Format: "xml", Tree: tree})
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), remoteTimeout)
			defer cancel()
			s, err := c.OpenStream(ctx, device, "input.v1")
			if err != nil {
				WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
			defer s.Close()
			res, err := core.RequestInput(ctx, s, core.InputRequest{Op: core.InputUITree})
			if err != nil {
				writeForbidden(w, err)
				return
			}
			writeJSON(w, UITreeAnswer{Device: device, Format: "json", Tree: res.Tree})
		}},
	}
}

// UITreeAnswer is the tree of a device's screen. Format is "xml" for the
// uiautomator dump of an adb device and "json" for a Perekat peer.
type UITreeAnswer struct {
	Device string          `json:"device"`
	Format string          `json:"format"`
	Tree   json.RawMessage `json:"tree"`
}

// inputRequest turns a device gesture into an input.v1 request.
func (g DeviceGesture) inputRequest() (core.InputRequest, error) {
	req := core.InputRequest{
		X: g.X, Y: g.Y, X2: g.X2, Y2: g.Y2,
		DurationMs: g.DurationMs, Key: g.Key, Text: g.Text,
		FrameID: g.FrameID, Orientation: g.Orientation,
	}
	switch g.Op {
	case "tap":
		req.Op = core.InputTap
	case "swipe":
		req.Op = core.InputSwipe
	case "key":
		req.Op = core.InputKey
	case "back":
		req.Op = core.InputKey
		req.Key = "back"
	case "text":
		req.Op = core.InputText
	default:
		return core.InputRequest{}, fmt.Errorf("unknown gesture %q (want tap, swipe, key, back or text)", g.Op)
	}
	return req, nil
}

// describeInput is the approval card's one line.
func describeInput(req core.InputRequest) string {
	switch req.Op {
	case core.InputTap:
		return fmt.Sprintf("tap at %d,%d", req.X, req.Y)
	case core.InputSwipe:
		return fmt.Sprintf("swipe from %d,%d to %d,%d", req.X, req.Y, req.X2, req.Y2)
	case core.InputKey:
		return "press " + req.Key
	case core.InputText:
		return fmt.Sprintf("type %d characters", len(req.Text))
	}
	return string(req.Op)
}

// adbInput carries out a gesture on an Android device over adb.
func adbInput(ctx context.Context, client *adb.Client, serial string, req core.InputRequest) error {
	switch req.Op {
	case core.InputTap:
		return client.Tap(ctx, serial, req.X, req.Y)
	case core.InputSwipe:
		return client.Swipe(ctx, serial, req.X, req.Y, req.X2, req.Y2, time.Duration(req.DurationMs)*time.Millisecond)
	case core.InputKey:
		return client.Key(ctx, serial, req.Key)
	case core.InputText:
		return client.Text(ctx, serial, req.Text)
	}
	return fmt.Errorf("adb cannot carry out %q", req.Op)
}
