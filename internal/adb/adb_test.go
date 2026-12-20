package adb

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeADB installs a shell script as adb. script is the body after the shebang;
// it sees the real arguments and may use $FAKE_DIR.
func fakeADB(t *testing.T, script string) *Client {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "adb")
	body := "#!/bin/sh\nFAKE_DIR='" + dir + "'\n" + script
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return &Client{Path: path, Timeout: 5 * time.Second}
}

// recordArgs makes the script save its arguments for the test to inspect.
const recordArgs = `printf '%s\n' "$*" >> "$FAKE_DIR/args.log"` + "\n"

func readArgs(t *testing.T, c *Client) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(c.Path), "args.log"))
	if err != nil {
		t.Fatalf("adb was not called: %v", err)
	}
	return string(data)
}

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLocatePrefersEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "adb")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvPath, path)
	got, err := Locate()
	if err != nil || got != path {
		t.Fatalf("Locate = %q, %v; want %q", got, err, path)
	}
}

func TestLocateRejectsMissingEnvPath(t *testing.T) {
	t.Setenv(EnvPath, filepath.Join(t.TempDir(), "nope"))
	if _, err := Locate(); err == nil {
		t.Fatal("a missing adb was accepted")
	}
}

func TestLocateRejectsDirectory(t *testing.T) {
	t.Setenv(EnvPath, t.TempDir())
	if _, err := Locate(); err == nil {
		t.Fatal("a directory was accepted as adb")
	}
}

// isolateAdb clears every place Locate looks except the one a test sets, so a
// developer's own adb cannot decide the result.
func isolateAdb(t *testing.T) string {
	t.Helper()
	empty := t.TempDir()
	home := t.TempDir()
	t.Setenv(EnvPath, "")
	t.Setenv("PATH", empty)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // Windows reads this one
	t.Setenv("ANDROID_HOME", "")
	t.Setenv("ANDROID_SDK_ROOT", "")
	return home
}

// writeADB puts an executable adb under dir and returns its path.
func writeADB(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "adb")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLocateFindsAdbInAndroidHome(t *testing.T) {
	isolateAdb(t)
	sdk := t.TempDir()
	want := writeADB(t, filepath.Join(sdk, "platform-tools"))
	t.Setenv("ANDROID_HOME", sdk)
	got, err := Locate()
	if err != nil || got != want {
		t.Fatalf("Locate = %q, %v; want %q", got, err, want)
	}
}

func TestLocateFindsAdbInAndroidSdkRoot(t *testing.T) {
	isolateAdb(t)
	sdk := t.TempDir()
	want := writeADB(t, filepath.Join(sdk, "platform-tools"))
	t.Setenv("ANDROID_SDK_ROOT", sdk)
	got, err := Locate()
	if err != nil || got != want {
		t.Fatalf("Locate = %q, %v; want %q", got, err, want)
	}
}

func TestLocateFindsAdbInHomeAndroidSdk(t *testing.T) {
	home := isolateAdb(t)
	want := writeADB(t, filepath.Join(home, "Android", "Sdk", "platform-tools"))
	got, err := Locate()
	if err != nil || got != want {
		t.Fatalf("Locate = %q, %v; want %q", got, err, want)
	}
}

func TestLocatePrefersAndroidHomeOverSdkRoot(t *testing.T) {
	isolateAdb(t)
	home := t.TempDir()
	sdkRoot := t.TempDir()
	want := writeADB(t, filepath.Join(home, "platform-tools"))
	writeADB(t, filepath.Join(sdkRoot, "platform-tools"))
	t.Setenv("ANDROID_HOME", home)
	t.Setenv("ANDROID_SDK_ROOT", sdkRoot)
	got, err := Locate()
	if err != nil || got != want {
		t.Fatalf("Locate = %q, %v; want %q", got, err, want)
	}
}

func TestLocateSkipsNonExecutableSdkAdb(t *testing.T) {
	isolateAdb(t)
	sdk := t.TempDir()
	path := filepath.Join(sdk, "platform-tools", "adb")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not a program"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANDROID_HOME", sdk)
	if got, err := Locate(); err == nil {
		t.Fatalf("a non-executable file was accepted: %q", got)
	}
}

func TestListParsesUSBAndWiFi(t *testing.T) {
	c := fakeADB(t, recordArgs+`cat <<'EOF'
List of devices attached
R58M123456B	device product:beyond1 model:SM_G973F device:beyond1 transport_id:1
192.168.1.42:5555	device product:panther model:Pixel_7 device:panther transport_id:7
0123456789ABCDEF	unauthorized
EOF
`)
	devices, err := c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 3 {
		t.Fatalf("got %d devices: %+v", len(devices), devices)
	}
	if devices[0].Serial != "R58M123456B" || !devices[0].USB || devices[0].Model != "SM_G973F" || !devices[0].Usable() {
		t.Fatalf("usb device = %+v", devices[0])
	}
	if devices[1].Serial != "192.168.1.42:5555" || devices[1].USB || devices[1].Transport != "7" {
		t.Fatalf("wifi device = %+v", devices[1])
	}
	if devices[2].Usable() {
		t.Fatalf("an unauthorized device is usable: %+v", devices[2])
	}
	if args := readArgs(t, c); !strings.Contains(args, "devices -l") {
		t.Fatalf("adb args = %q", args)
	}
}

func TestCaptureResizesAndEncodesPNG(t *testing.T) {
	pngPath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(pngPath, testPNG(t, 100, 50), 0o644); err != nil {
		t.Fatal(err)
	}
	c := fakeADB(t, recordArgs+`cat '`+pngPath+`'
`)
	data, err := c.Capture(context.Background(), "abc", CaptureOptions{MaxWidth: 20, Format: "png"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if format != "png" || cfg.Width != 20 || cfg.Height != 10 {
		t.Fatalf("capture = %s %dx%d", format, cfg.Width, cfg.Height)
	}
	if args := readArgs(t, c); !strings.Contains(args, "-s abc exec-out screencap -p") {
		t.Fatalf("adb args = %q", args)
	}
}

func TestCaptureDefaultsToJPEG(t *testing.T) {
	pngPath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(pngPath, testPNG(t, 64, 32), 0o644); err != nil {
		t.Fatal(err)
	}
	c := fakeADB(t, `cat '`+pngPath+`'
`)
	data, err := c.Capture(context.Background(), "abc", CaptureOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if format != "jpeg" {
		t.Fatalf("default format = %q, want jpeg", format)
	}
}

// hugePNGHeader is a valid PNG header that claims w x h pixels without
// carrying them.
func hugePNGHeader(w, h uint32) []byte {
	var ihdr []byte
	ihdr = binary.BigEndian.AppendUint32(ihdr, w)
	ihdr = binary.BigEndian.AppendUint32(ihdr, h)
	ihdr = append(ihdr, 8, 2, 0, 0, 0) // 8-bit RGB, no interlace
	chunk := func(typ string, data []byte) []byte {
		var b []byte
		b = binary.BigEndian.AppendUint32(b, uint32(len(data)))
		b = append(b, typ...)
		b = append(b, data...)
		return binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	}
	out := []byte("\x89PNG\r\n\x1a\n")
	out = append(out, chunk("IHDR", ihdr)...)
	return append(out, chunk("IEND", nil)...)
}

func TestCaptureRefusesHugeImage(t *testing.T) {
	if _, err := Process(hugePNGHeader(20000, 20000), CaptureOptions{}); err == nil {
		t.Fatal("a 400-megapixel header was accepted")
	}
}

func TestInvalidSerialIsRejected(t *testing.T) {
	c := fakeADB(t, "exit 0\n")
	for _, serial := range []string{"", "-s", "--help", "a b", "a;rm", "$(x)"} {
		if _, err := c.Capture(context.Background(), serial, CaptureOptions{}); err == nil {
			t.Fatalf("serial %q was accepted", serial)
		}
	}
}

func TestTimeoutStopsCommand(t *testing.T) {
	c := fakeADB(t, "sleep 5\n")
	c.Timeout = 50 * time.Millisecond
	start := time.Now()
	if _, err := c.Capture(context.Background(), "abc", CaptureOptions{}); err == nil {
		t.Fatal("a hanging adb succeeded")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the command ran %s after its timeout", elapsed)
	}
}

// A timeout the client set is reported as a deadline, not as a killed
// process, which would look like the device crashing.
func TestTimeoutIsReportedAsDeadline(t *testing.T) {
	c := fakeADB(t, "sleep 5\n")
	c.Timeout = 50 * time.Millisecond
	_, err := c.Capture(context.Background(), "abc", CaptureOptions{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want a deadline", err)
	}
}

func TestCallerCancelIsReported(t *testing.T) {
	c := fakeADB(t, "sleep 5\n")
	c.Timeout = -1 // the caller's context is the only bound
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	defer cancel()
	start := time.Now()
	_, err := c.Capture(ctx, "abc", CaptureOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want a cancellation", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the command ran %s after it was cancelled", elapsed)
	}
}

// A child of a killed adb that holds the pipe must not hold the call.
func TestWaitDelayReleasesPipe(t *testing.T) {
	c := fakeADB(t, "sleep 5 &\nwait\n")
	c.Timeout = 50 * time.Millisecond
	start := time.Now()
	if _, err := c.Capture(context.Background(), "abc", CaptureOptions{}); err == nil {
		t.Fatal("a hanging adb succeeded")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("the pipe of a killed adb was held for %s", elapsed)
	}
}

// The cable is pulled while a command runs: the device's reason is kept.
func TestDeviceGoneMidCommand(t *testing.T) {
	c := fakeADB(t, `printf '\x89PNG'
echo 'error: device offline' >&2
exit 1
`)
	_, err := c.Capture(context.Background(), "abc", CaptureOptions{})
	if err == nil || !strings.Contains(err.Error(), "device offline") {
		t.Fatalf("error = %v", err)
	}
}

// An unauthorized device answers with a permission error, which must reach
// the person instead of being swallowed.
func TestPermissionDeniedIsReported(t *testing.T) {
	c := fakeADB(t, `echo 'error: insufficient permissions for device: user in plugdev group' >&2
exit 1
`)
	err := c.Tap(context.Background(), "abc", 1, 2)
	if err == nil || !strings.Contains(err.Error(), "insufficient permissions") {
		t.Fatalf("error = %v", err)
	}
}

func TestListNoDevices(t *testing.T) {
	c := fakeADB(t, "echo 'List of devices attached'\n")
	devices, err := c.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 0 {
		t.Fatalf("devices = %+v", devices)
	}
}

// A client keeps nothing between calls: after the server was unreachable it
// works again once it answers.
func TestListRecoversAfterFailure(t *testing.T) {
	c := fakeADB(t, `n=$(cat "$FAKE_DIR/n" 2>/dev/null || echo 0)
n=$((n+1))
echo $n > "$FAKE_DIR/n"
if [ "$n" -eq 1 ]; then
  echo 'error: could not install *smartsocket* listener' >&2
  exit 1
fi
cat <<'EOF'
List of devices attached
R58M123456B	device product:beyond1 model:SM_G973F device:beyond1 transport_id:1
EOF
`)
	if _, err := c.List(context.Background()); err == nil {
		t.Fatal("a failing adb was accepted")
	}
	devices, err := c.List(context.Background())
	if err != nil || len(devices) != 1 || devices[0].Serial != "R58M123456B" {
		t.Fatalf("devices = %+v, %v", devices, err)
	}
}

// What a device prints is bounded, so a broken one cannot exhaust memory.
func TestOutputIsBounded(t *testing.T) {
	c := fakeADB(t, "head -c 100000 /dev/zero\n")
	c.OutputLimit = 1024
	_, err := c.Capture(context.Background(), "abc", CaptureOptions{})
	if err == nil || !strings.Contains(err.Error(), "larger than 1024") {
		t.Fatalf("error = %v", err)
	}
}

func TestTapSwipeAndKey(t *testing.T) {
	c := fakeADB(t, recordArgs)
	ctx := context.Background()
	if err := c.Tap(ctx, "abc", 10, 20); err != nil {
		t.Fatal(err)
	}
	if err := c.Swipe(ctx, "abc", 1, 2, 3, 4, 250*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := c.Key(ctx, "abc", "back"); err != nil {
		t.Fatal(err)
	}
	args := readArgs(t, c)
	for _, want := range []string{
		"-s abc shell input tap 10 20",
		"-s abc shell input swipe 1 2 3 4 250",
		"-s abc shell input keyevent KEYCODE_BACK",
	} {
		if !strings.Contains(args, want) {
			t.Fatalf("adb args %q do not contain %q", args, want)
		}
	}
}

func TestTextEncodesSpacesAndRefusesShellSyntax(t *testing.T) {
	c := fakeADB(t, recordArgs)
	if err := c.Text(context.Background(), "abc", "hello world 42"); err != nil {
		t.Fatal(err)
	}
	if args := readArgs(t, c); !strings.Contains(args, "shell input text hello%sworld%s42") {
		t.Fatalf("adb args = %q", args)
	}
	for _, bad := range []string{"a;b", "a$(id)", "a`id`", "a|b", "a\nb", "a'b", "a\"b", "a*b"} {
		if err := c.Text(context.Background(), "abc", bad); err == nil {
			t.Fatalf("text %q was accepted", bad)
		}
	}
	if err := c.Text(context.Background(), "abc", ""); err == nil {
		t.Fatal("empty text was accepted")
	}
}

// `input text` cannot type Unicode faithfully: a Cyrillic or emoji rune would
// be dropped or turned into another character. An honest refusal is better
// than mojibake, and nothing reaches the device.
func TestTextRefusesUnicodeInsteadOfMojibake(t *testing.T) {
	c := fakeADB(t, recordArgs)
	for _, text := range []string{"привет", "日本語", "😀", "café"} {
		err := c.Text(context.Background(), "abc", text)
		if !errors.Is(err, ErrUnsupportedText) {
			t.Fatalf("Text(%q) = %v, want ErrUnsupportedText", text, err)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(c.Path), "args.log")); err == nil {
		t.Fatal("a refused text was still sent to adb")
	}
}

// A capture can address a secondary display, which a helper may create.
func TestCaptureFromDisplay(t *testing.T) {
	pngPath := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(pngPath, testPNG(t, 40, 20), 0o644); err != nil {
		t.Fatal(err)
	}
	c := fakeADB(t, recordArgs+`cat '`+pngPath+`'
`)
	data, err := c.Capture(context.Background(), "abc", CaptureOptions{MaxWidth: 10, Format: "png", Display: 2})
	if err != nil {
		t.Fatal(err)
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width != 10 {
		t.Fatalf("capture = %+v, %v", cfg, err)
	}
	if args := readArgs(t, c); !strings.Contains(args, "-s abc exec-out screencap -d 2 -p") {
		t.Fatalf("adb args = %q", args)
	}
}

func TestUITreeDumpsAndReads(t *testing.T) {
	c := fakeADB(t, `case "$*" in
  *uiautomator*) echo "UI hierarchy dumped" ;;
  *"cat /sdcard/perekat-window-"*) echo '<hierarchy><node text="ok"/></hierarchy>' ;;
  *"rm -f"*) echo removed ;;
esac
`)
	tree, err := c.UITree(context.Background(), "abc")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tree), `<node text="ok"/>`) {
		t.Fatalf("tree = %q", tree)
	}
}

// Two dumps on one device must not share a file: the second would overwrite
// the first between its dump and its read.
func TestUITreeUsesAFreshPath(t *testing.T) {
	c := fakeADB(t, recordArgs+`case "$*" in
  *uiautomator*) echo dumped ;;
  *) echo '<hierarchy/>' ;;
esac
`)
	for i := 0; i < 2; i++ {
		if _, err := c.UITree(context.Background(), "abc"); err != nil {
			t.Fatal(err)
		}
	}
	seen := make(map[string]bool)
	for _, line := range strings.Split(readArgs(t, c), "\n") {
		fields := strings.Fields(line)
		for i, f := range fields {
			if f == "dump" && i+1 < len(fields) {
				seen[fields[i+1]] = true
			}
		}
	}
	if len(seen) != 2 {
		t.Fatalf("dump paths = %v, want two different ones", seen)
	}
}

func TestCommandErrorCarriesStderr(t *testing.T) {
	c := fakeADB(t, `echo 'error: device offline' >&2
exit 1
`)
	_, err := c.List(context.Background())
	if err == nil || !strings.Contains(err.Error(), "device offline") {
		t.Fatalf("error = %v", err)
	}
}

func TestUnsupportedFormat(t *testing.T) {
	if _, err := Process(testPNG(t, 8, 8), CaptureOptions{Format: "webp"}); err == nil {
		t.Fatal("webp was accepted")
	}
	if _, err := Process([]byte("not an image"), CaptureOptions{}); err == nil {
		t.Fatal("garbage was accepted")
	}
}
