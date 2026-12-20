// Package adb talks to Android devices over the Android Debug Bridge.
//
// It is the fallback for a tablet that is reachable by USB or Wi-Fi ADB but
// does not run Perekat's own screen and accessibility services. Every command
// runs with a context and a timeout, and the device serial is passed as one
// argv element, never through a shell.
package adb

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// DefaultTimeout bounds one adb command when the caller sets none.
const DefaultTimeout = 20 * time.Second

// MaxOutput bounds what one adb command may print. A screenshot or a UI dump
// comes from the device, so a broken or hostile one must not exhaust memory.
const MaxOutput = 64 << 20

// errOutputTooLarge stops a command that prints more than its limit.
var errOutputTooLarge = errors.New("output too large")

// limitedBuffer keeps at most max bytes and remembers that it had to stop.
// Returning an error makes the copying goroutine close the pipe, so the
// command is not left writing into nothing.
type limitedBuffer struct {
	buf bytes.Buffer
	max int
	err error
}

func (w *limitedBuffer) Write(p []byte) (int, error) {
	left := w.max - w.buf.Len()
	if left < len(p) {
		if left > 0 {
			w.buf.Write(p[:left])
		}
		w.err = errOutputTooLarge
		return len(p), errOutputTooLarge
	}
	return w.buf.Write(p)
}

// EnvPath overrides where adb is looked up, for a build or a test that ships
// its own.
const EnvPath = "PEREKAT_ADB"

// Locate finds the adb program: the one named by PEREKAT_ADB, else the first
// adb on PATH, else the platform-tools of an Android SDK installed in the
// usual places.
func Locate() (string, error) {
	if p := os.Getenv(EnvPath); p != "" {
		info, err := os.Stat(p)
		if err != nil {
			return "", fmt.Errorf("adb: %w", err)
		}
		if info.IsDir() {
			return "", fmt.Errorf("adb: %s is a directory", p)
		}
		return p, nil
	}
	if path, err := exec.LookPath("adb"); err == nil {
		return path, nil
	}
	for _, candidate := range sdkAdbCandidates() {
		// A path with a separator is checked as it is, and on Windows the
		// executable extension is tried too.
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", errors.New("adb: the adb program was not found (install Android platform-tools or set PEREKAT_ADB)")
}

// sdkAdbCandidates lists where an Android SDK keeps platform-tools when adb is
// not on PATH: the directories ANDROID_HOME and ANDROID_SDK_ROOT name, then
// the default install under the home directory.
func sdkAdbCandidates() []string {
	var paths []string
	for _, env := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT"} {
		if dir := os.Getenv(env); dir != "" {
			paths = append(paths, filepath.Join(dir, "platform-tools", "adb"))
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		paths = append(paths, filepath.Join(home, "Android", "Sdk", "platform-tools", "adb"))
	}
	return paths
}

// Client runs adb commands against devices.
type Client struct {
	// Path is the adb program. Empty means Locate at every call.
	Path string
	// Timeout bounds one command; zero uses DefaultTimeout and a negative
	// value leaves the bound to the caller's context.
	Timeout time.Duration
	// OutputLimit bounds what one command may print; zero uses MaxOutput.
	OutputLimit int
}

// outputLimit is the number of bytes one command may print.
func (c *Client) outputLimit() int {
	if c.OutputLimit <= 0 {
		return MaxOutput
	}
	return c.OutputLimit
}

// New returns a client for the adb found on this machine.
func New() (*Client, error) {
	path, err := Locate()
	if err != nil {
		return nil, err
	}
	return &Client{Path: path}, nil
}

// Device is one entry of `adb devices -l`.
type Device struct {
	Serial string `json:"serial"`
	// State is "device" for a usable device, "unauthorized" until the person
	// accepts the key on the tablet, "offline" for a stale entry.
	State   string `json:"state"`
	Product string `json:"product,omitempty"`
	Model   string `json:"model,omitempty"`
	Device  string `json:"device,omitempty"`
	// Transport is the transport id adb assigned.
	Transport string `json:"transport,omitempty"`
	// USB is set for a device on the USB bus: its serial has no host:port.
	USB bool `json:"usb"`
}

// usable reports whether commands can run on the device.
func (d Device) Usable() bool { return d.State == "device" }

// List reads the connected devices.
func (c *Client) List(ctx context.Context) ([]Device, error) {
	out, err := c.global(ctx, "devices", "-l")
	if err != nil {
		return nil, err
	}
	var devices []Device
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		d := Device{Serial: fields[0], State: fields[1], USB: !strings.Contains(fields[0], ":")}
		for _, f := range fields[2:] {
			key, value, ok := strings.Cut(f, ":")
			if !ok {
				continue
			}
			switch key {
			case "product":
				d.Product = value
			case "model":
				d.Model = value
			case "device":
				d.Device = value
			case "transport_id":
				d.Transport = value
			}
		}
		devices = append(devices, d)
	}
	return devices, nil
}

// serialPattern is what adb accepts as a serial: a USB serial or host:port.
var serialPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// checkSerial rejects a serial that could be read as an adb option or that a
// device would never have.
func checkSerial(serial string) error {
	if !serialPattern.MatchString(serial) {
		return fmt.Errorf("adb: invalid device serial %q", serial)
	}
	return nil
}

// command prepares one adb invocation for a device. It also returns the
// context the command runs under, so a caller can tell its own timeout from a
// failure of the device.
func (c *Client) command(ctx context.Context, serial string, args ...string) (*exec.Cmd, context.Context, context.CancelFunc, error) {
	if err := checkSerial(serial); err != nil {
		return nil, nil, nil, err
	}
	path := c.Path
	if path == "" {
		var err error
		if path, err = Locate(); err != nil {
			return nil, nil, nil, err
		}
	}
	runCtx, cancel := c.withTimeout(ctx)
	argv := append([]string{"-s", serial}, args...)
	cmd := exec.CommandContext(runCtx, path, argv...)
	// A killed adb may leave a child holding the pipe; do not wait for it.
	cmd.WaitDelay = time.Second
	return cmd, runCtx, cancel, nil
}

// global prepares an adb invocation that is not tied to a device.
func (c *Client) global(ctx context.Context, args ...string) ([]byte, error) {
	path := c.Path
	if path == "" {
		var err error
		if path, err = Locate(); err != nil {
			return nil, err
		}
	}
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out := &limitedBuffer{max: c.outputLimit()}
	cmd.Stdout = out
	err := cmd.Run()
	if out.err != nil {
		return nil, fmt.Errorf("adb %s: the output is larger than %d bytes", strings.Join(args, " "), out.max)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("adb %s: %w", strings.Join(args, " "), ctx.Err())
		}
		return nil, fmt.Errorf("adb %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out.buf.Bytes(), nil
}

// withTimeout applies the client's timeout unless the caller already set a
// shorter deadline.
func (c *Client) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := c.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	if timeout < 0 {
		return ctx, func() {}
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= timeout {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, timeout)
}

// run executes an adb command on a device and returns its standard output.
func (c *Client) run(ctx context.Context, serial string, args ...string) ([]byte, error) {
	cmd, runCtx, cancel, err := c.command(ctx, serial, args...)
	if err != nil {
		return nil, err
	}
	defer cancel()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out := &limitedBuffer{max: c.outputLimit()}
	cmd.Stdout = out
	err = cmd.Run()
	if out.err != nil {
		return nil, fmt.Errorf("adb %s on %s: the output is larger than %d bytes", args[0], serial, out.max)
	}
	if err != nil {
		// A deadline that the client itself set is reported as such, not as
		// a killed process, which looks like the device dying.
		if runCtx.Err() != nil {
			return nil, fmt.Errorf("adb %s on %s: %w", args[0], serial, runCtx.Err())
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("adb %s on %s: %s", args[0], serial, msg)
	}
	return out.buf.Bytes(), nil
}

// CaptureOptions bounds a screenshot.
type CaptureOptions struct {
	// MaxWidth and MaxHeight bound the picture; zero means the default width
	// or no height limit.
	MaxWidth  int
	MaxHeight int
	// Format is "jpeg" (default) or "png".
	Format string
	// Quality is the JPEG quality, 1 to 100; zero means 80.
	Quality int
	// Display is the display to capture, 0 for the default one. A secondary
	// display id is only meaningful when the device has one.
	Display int
}

// DefaultCaptureWidth is the widest screenshot returned when none is asked.
const DefaultCaptureWidth = 1600

// MaxCapturePixels refuses to decode a picture larger than this; a broken or
// hostile device must not exhaust the daemon's memory.
const MaxCapturePixels = 40 << 20

// Capture takes a screenshot of a device and returns it resized and encoded
// as asked.
func (c *Client) Capture(ctx context.Context, serial string, opt CaptureOptions) ([]byte, error) {
	args := []string{"exec-out", "screencap"}
	if opt.Display > 0 {
		args = append(args, "-d", strconv.Itoa(opt.Display))
	}
	args = append(args, "-p")
	raw, err := c.run(ctx, serial, args...)
	if err != nil {
		return nil, err
	}
	return Process(raw, opt)
}

// Process resizes and re-encodes a PNG screenshot. It is separate from
// Capture so the same bounds apply to a picture from another source.
func Process(raw []byte, opt CaptureOptions) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("adb: the screenshot is not an image: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > MaxCapturePixels {
		return nil, fmt.Errorf("adb: the screenshot is %dx%d, too large to decode", cfg.Width, cfg.Height)
	}
	maxW := opt.MaxWidth
	if maxW <= 0 {
		maxW = DefaultCaptureWidth
	}
	format := strings.ToLower(opt.Format)
	if format == "" {
		format = "jpeg"
	}
	if format != "jpeg" && format != "png" {
		return nil, fmt.Errorf("adb: unknown image format %q (want jpeg or png)", opt.Format)
	}
	scale := float64(maxW) / float64(cfg.Width)
	if opt.MaxHeight > 0 {
		scale = min(scale, float64(opt.MaxHeight)/float64(cfg.Height))
	}
	if scale >= 1 && format == "png" && bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) {
		// Nothing to change: the device's own PNG is already what was asked.
		return raw, nil
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("adb: decode screenshot: %w", err)
	}
	if scale < 1 {
		w := max(1, int(float64(cfg.Width)*scale))
		h := max(1, int(float64(cfg.Height)*scale))
		img = Fit(img, w, h)
	}
	var out bytes.Buffer
	if format == "png" {
		err = png.Encode(&out, img)
	} else {
		err = jpeg.Encode(&out, img, &jpeg.Options{Quality: clampQuality(opt.Quality)})
	}
	if err != nil {
		return nil, fmt.Errorf("adb: encode screenshot: %w", err)
	}
	return out.Bytes(), nil
}

func clampQuality(q int) int {
	if q <= 0 {
		return 80
	}
	if q > 100 {
		return 100
	}
	return q
}

// Fit scales an image to exactly w x h with four samples per pixel, which
// softens what plain skipping would alias.
func Fit(img image.Image, w, h int) image.Image {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, bl, a uint32
			for _, o := range [4][2]float64{{0.25, 0.25}, {0.75, 0.25}, {0.25, 0.75}, {0.75, 0.75}} {
				sx := b.Min.X + int((float64(x)+o[0])*float64(sw)/float64(w))
				sy := b.Min.Y + int((float64(y)+o[1])*float64(sh)/float64(h))
				pr, pg, pb, pa := img.At(min(sx, b.Max.X-1), min(sy, b.Max.Y-1)).RGBA()
				r, g, bl, a = r+pr, g+pg, bl+pb, a+pa
			}
			dst.SetRGBA(x, y, color.RGBA{R: uint8(r >> 10), G: uint8(g >> 10), B: uint8(bl >> 10), A: uint8(a >> 10)})
		}
	}
	return dst
}

// Tap touches a point.
func (c *Client) Tap(ctx context.Context, serial string, x, y int) error {
	if x < 0 || y < 0 {
		return errors.New("adb: tap coordinates must not be negative")
	}
	_, err := c.run(ctx, serial, "shell", "input", "tap", strconv.Itoa(x), strconv.Itoa(y))
	return err
}

// Swipe drags from one point to another over duration.
func (c *Client) Swipe(ctx context.Context, serial string, x1, y1, x2, y2 int, duration time.Duration) error {
	if x1 < 0 || y1 < 0 || x2 < 0 || y2 < 0 {
		return errors.New("adb: swipe coordinates must not be negative")
	}
	ms := int(duration / time.Millisecond)
	if ms <= 0 {
		ms = 300
	}
	if ms > 60000 {
		return errors.New("adb: a swipe lasts at most a minute")
	}
	_, err := c.run(ctx, serial, "shell", "input", "swipe",
		strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(x2), strconv.Itoa(y2), strconv.Itoa(ms))
	return err
}

// keys are the named keys input.v1 and the tools may press.
var keys = map[string]string{
	"back":   "KEYCODE_BACK",
	"home":   "KEYCODE_HOME",
	"enter":  "KEYCODE_ENTER",
	"tab":    "KEYCODE_TAB",
	"escape": "KEYCODE_ESCAPE",
	"up":     "KEYCODE_DPAD_UP",
	"down":   "KEYCODE_DPAD_DOWN",
	"left":   "KEYCODE_DPAD_LEFT",
	"right":  "KEYCODE_DPAD_RIGHT",
}

// Keys lists the named keys.
func Keys() []string {
	out := make([]string, 0, len(keys))
	for k := range keys {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Key presses a named key.
func (c *Client) Key(ctx context.Context, serial, name string) error {
	code, ok := keys[strings.ToLower(name)]
	if !ok {
		return fmt.Errorf("adb: unknown key %q", name)
	}
	_, err := c.run(ctx, serial, "shell", "input", "keyevent", code)
	return err
}

// ErrUnsupportedText says that `adb shell input text` cannot type the text
// unchanged. It is a refusal, not a partial entry: nothing is sent.
var ErrUnsupportedText = errors.New("adb: text that adb shell input cannot type")

// safeText reports whether text can be typed through `adb shell input text`
// without the device shell reading any of it as syntax. Only ASCII is safe:
// `input text` turns characters into key events, and a character outside the
// device keyboard's map would be dropped or typed as something else, which is
// worse than an honest refusal.
func safeText(r rune) bool {
	if r < 0x20 || r > 0x7e {
		return false
	}
	if unicode.IsLetter(r) || unicode.IsDigit(r) {
		return true
	}
	return strings.ContainsRune(" .,:@_+=/-", r)
}

// Text types text into the focused field. Spaces become %s, the escape
// `input text` uses; anything the device shell could interpret, and anything
// outside ASCII, is refused with ErrUnsupportedText. For Cyrillic or other
// Unicode on a phone, the accessibility service sets the field text directly.
func (c *Client) Text(ctx context.Context, serial, text string) error {
	if text == "" {
		return errors.New("adb: empty text")
	}
	if strings.HasPrefix(text, "-") {
		return errors.New("adb: text must not start with a dash, the input command would read it as an option")
	}
	var b strings.Builder
	for _, r := range text {
		if !safeText(r) {
			return fmt.Errorf("%w: %q; use the accessibility service or the clipboard", ErrUnsupportedText, r)
		}
		if r == ' ' {
			b.WriteString("%s")
			continue
		}
		b.WriteRune(r)
	}
	_, err := c.run(ctx, serial, "shell", "input", "text", b.String())
	return err
}

// uiDumpPath returns a fresh path for one uiautomator dump. A fixed path
// would let two calls on one device, or two devices sharing a mount, overwrite
// each other's tree between the dump and the read.
func uiDumpPath() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("/sdcard/perekat-window-%d.xml", time.Now().UnixNano())
	}
	return "/sdcard/perekat-window-" + hex.EncodeToString(raw[:]) + ".xml"
}

// UITree returns the accessibility tree of the current screen as the XML
// uiautomator dumps.
func (c *Client) UITree(ctx context.Context, serial string) ([]byte, error) {
	path := uiDumpPath()
	if _, err := c.run(ctx, serial, "shell", "uiautomator", "dump", path); err != nil {
		return nil, err
	}
	out, err := c.run(ctx, serial, "exec-out", "cat", path)
	if err != nil {
		return nil, err
	}
	// The dump is a temporary file on the device; a failure to remove it must
	// not hide the tree that was read.
	_, _ = c.run(ctx, serial, "shell", "rm", "-f", path)
	return out, nil
}
