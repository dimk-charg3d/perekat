package ipc

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/charg3d/perekat/internal/adb"
	"github.com/charg3d/perekat/internal/compute"
)

// deviceQuery adds the device to a path when one is named.
func deviceQuery(path, device string) string {
	if device == "" {
		return path
	}
	sep := "?"
	if u, err := url.Parse(path); err == nil && u.RawQuery != "" {
		sep = "&"
	}
	return path + sep + "device=" + url.QueryEscape(device)
}

// ComputeRecipes lists the recipes of this device or of device.
func (c *Client) ComputeRecipes(ctx context.Context, device string) ([]compute.Info, error) {
	var out []compute.Info
	err := c.do(ctx, http.MethodGet, deviceQuery("/compute/recipes", device), nil, &out)
	return out, err
}

// ComputeSubmit starts a recipe on this device or on device.
func (c *Client) ComputeSubmit(ctx context.Context, device string, req compute.SubmitRequest) (compute.Task, error) {
	var out compute.Task
	err := c.do(ctx, http.MethodPost, deviceQuery("/compute/submit", device), req, &out)
	return out, err
}

// ComputeTasks lists the tasks of this device.
func (c *Client) ComputeTasks(ctx context.Context, device string) ([]compute.Task, error) {
	var out []compute.Task
	err := c.do(ctx, http.MethodGet, deviceQuery("/compute/tasks", device), nil, &out)
	return out, err
}

// ComputeStatus returns one task.
func (c *Client) ComputeStatus(ctx context.Context, device, id string) (compute.Task, error) {
	var out compute.Task
	err := c.do(ctx, http.MethodGet, deviceQuery("/compute/tasks/"+url.PathEscape(id), device), nil, &out)
	return out, err
}

// ComputeLogs reads a task's output from offset and reports whether more is
// left.
func (c *Client) ComputeLogs(ctx context.Context, device, id string, offset int64, limit int) ([]byte, bool, error) {
	q := url.Values{"offset": {strconv.FormatInt(offset, 10)}, "limit": {strconv.Itoa(limit)}}
	if device != "" {
		q.Set("device", device)
	}
	var out struct {
		Data []byte `json:"data"`
		More bool   `json:"more"`
	}
	err := c.do(ctx, http.MethodGet, "/compute/tasks/"+url.PathEscape(id)+"/logs?"+q.Encode(), nil, &out)
	return out.Data, out.More, err
}

// ComputeCancel stops a task.
func (c *Client) ComputeCancel(ctx context.Context, device, id string) error {
	return c.do(ctx, http.MethodPost, deviceQuery("/compute/tasks/"+url.PathEscape(id)+"/cancel", device), nil, nil)
}

// Screen returns the screen of a device as a PNG, at most maxBytes and at
// most maxWidth pixels wide (zero means the daemon's default).
func (c *Client) Screen(ctx context.Context, device string, maxWidth int, maxBytes int64) ([]byte, error) {
	return c.ScreenFormat(ctx, device, maxWidth, "", maxBytes)
}

// ScreenFormat is Screen with an explicit picture format ("png" or "jpeg";
// empty asks for PNG). The daemon answers what it could make: this device's
// own screen is always PNG.
func (c *Client) ScreenFormat(ctx context.Context, device string, maxWidth int, format string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 16 << 20
	}
	q := url.Values{"device": {device}}
	if maxWidth > 0 {
		q.Set("maxWidth", strconv.Itoa(maxWidth))
	}
	if format != "" {
		q.Set("format", format)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://perekat/screen?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, errorFromResponse(resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

// ADBDevices lists the Android devices reachable over adb.
func (c *Client) ADBDevices(ctx context.Context) ([]adb.Device, error) {
	var out []adb.Device
	err := c.do(ctx, http.MethodGet, "/adb/devices", nil, &out)
	return out, err
}

// DeviceGesture is one gesture or UI request for a device.
type DeviceGesture struct {
	Device     string `json:"device,omitempty"`
	Op         string `json:"op"`
	X          int    `json:"x,omitempty"`
	Y          int    `json:"y,omitempty"`
	X2         int    `json:"x2,omitempty"`
	Y2         int    `json:"y2,omitempty"`
	DurationMs int    `json:"durationMs,omitempty"`
	Key        string `json:"key,omitempty"`
	Text       string `json:"text,omitempty"`
	// FrameID and Orientation tie the gesture to the screenshot it was drawn
	// on; a device that does not know them ignores the empty fields.
	FrameID     string `json:"frameId,omitempty"`
	Orientation string `json:"orientation,omitempty"`
}

// Gesture carries out a gesture on a device after its policy approval.
func (c *Client) Gesture(ctx context.Context, g DeviceGesture) error {
	return c.do(ctx, http.MethodPost, "/device/gesture", g, nil)
}

// UITree reads the accessibility tree of a device.
func (c *Client) UITree(ctx context.Context, device string) (UITreeAnswer, error) {
	var out UITreeAnswer
	err := c.do(ctx, http.MethodGet, deviceQuery("/device/ui_tree", device), nil, &out)
	return out, err
}

// ErrTooLarge is returned when an answer is bigger than the caller allows.
var ErrTooLarge = errors.New("the answer is too large")
