package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/swarm"
)

// fakeDeviceADB is a shell script standing in for adb. Every call is logged in
// $FAKE_DIR/args.log before the script looks at the arguments.
type fakeDeviceADB struct {
	dir  string
	path string
}

func newFakeDeviceADB(t *testing.T, script string) *fakeDeviceADB {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "adb")
	body := "#!/bin/sh\nFAKE_DIR='" + dir + "'\nprintf '%s\\n' \"$*\" >> \"$FAKE_DIR/args.log\"\n" + script
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return &fakeDeviceADB{dir: dir, path: path}
}

// calls returns the logged adb invocations.
func (f *fakeDeviceADB) calls(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, "args.log"))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f *fakeDeviceADB) touched(name string) bool {
	_, err := os.Stat(filepath.Join(f.dir, name))
	return err == nil
}

func newBatchTest(t *testing.T, script string) (batchConfig, *fakeDeviceADB, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	fake := newFakeDeviceADB(t, script)
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	return batchConfig{
		ADBPath:      fake.path,
		SettingsPath: filepath.Join(t.TempDir(), "devices.json"),
		Stdout:       stdout,
		Stderr:       stderr,
	}, fake, stdout, stderr
}

func decodeBatchReport(t *testing.T, out *bytes.Buffer) batchReport {
	t.Helper()
	var report batchReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("the --json report is not JSON: %v\n%s", err, out.String())
	}
	return report
}

func findDevice(t *testing.T, report batchReport, serial string) swarm.Result {
	t.Helper()
	for _, r := range report.Devices {
		if r.Serial == serial {
			return r
		}
	}
	t.Fatalf("device %s is not in the report: %+v", serial, report.Devices)
	return swarm.Result{}
}

// twoDevices answers `adb devices -l` and dispatches the rest by serial.
const twoDevices = `serial=""
if [ "$1" = "-s" ]; then serial=$2; shift 2; fi
case "$*" in
"devices -l")
	cat <<'EOF'
List of devices attached
AAA	device product:panther model:Pixel_7 device:panther
BBB	device product:gts9 model:Galaxy_Tab_S9 device:gts9
EOF
	;;
`

func TestBatchStatusRunsDevicesInParallel(t *testing.T) {
	cfg, fake, stdout, stderr := newBatchTest(t, twoDevices+`
"shell dumpsys battery")
	touch "$FAKE_DIR/run-$serial"
	i=0
	while [ $i -lt 200 ]; do
		n=$(ls "$FAKE_DIR"/run-* 2>/dev/null | wc -l)
		[ "$n" -ge 2 ] && break
		sleep 0.01
		i=$((i+1))
	done
	n=$(ls "$FAKE_DIR"/run-* 2>/dev/null | wc -l)
	[ "$n" -ge 2 ] && touch "$FAKE_DIR/parallel"
	printf 'level: 87\nscale: 100\nstatus: 2\nhealth: 2\npresent: true\nUSB powered: true\ntemperature: 300\n'
	;;
"shell getprop ro.product.model") printf '%s\n' "$serial" ;;
"shell wm size") printf 'Physical size: 1080x2400\n' ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
`)
	if err := runBatch(context.Background(), cfg, []string{"status", "--json"}); err != nil {
		t.Fatalf("status: %v\n%s", err, stderr.String())
	}
	if !fake.touched("parallel") {
		t.Fatal("the devices did not run at the same time")
	}
	report := decodeBatchReport(t, stdout)
	if report.OK != 2 || report.Failed != 0 {
		t.Fatalf("report = %+v", report)
	}
	for _, serial := range []string{"AAA", "BBB"} {
		r := findDevice(t, report, serial)
		if !r.OK || r.Summary == "" {
			t.Fatalf("%s = %+v", serial, r)
		}
	}
}

func TestBatchPartialFailureKeepsOtherDevices(t *testing.T) {
	cfg, fake, stdout, stderr := newBatchTest(t, twoDevices+`
"shell dumpsys battery")
	if [ "$serial" = "BBB" ]; then echo "error: closed" >&2; exit 1; fi
	printf 'level: 42\nstatus: 3\n'
	;;
"shell getprop ro.product.model") printf '%s\n' "$serial" ;;
"shell wm size") printf 'Physical size: 1080x2400\n' ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
`)
	err := runBatch(context.Background(), cfg, []string{"status", "--json"})
	if err == nil {
		t.Fatal("a failed device did not make the command fail")
	}
	if !strings.Contains(err.Error(), "1 of 2") {
		t.Fatalf("error = %v", err)
	}
	report := decodeBatchReport(t, stdout)
	if report.OK != 1 || report.Failed != 1 {
		t.Fatalf("report = %+v\n%s", report, stderr.String())
	}
	if r := findDevice(t, report, "AAA"); !r.OK {
		t.Fatalf("AAA = %+v, want success", r)
	}
	if r := findDevice(t, report, "BBB"); r.OK || !strings.Contains(r.Error, "closed") {
		t.Fatalf("BBB = %+v, want a failure with adb's message", r)
	}
	// The other probes of the failed device still ran.
	calls := fake.calls(t)
	for _, want := range []string{"-s BBB shell wm size", "-s AAA shell wm size"} {
		if !strings.Contains(calls, want) {
			t.Fatalf("missing %q in:\n%s", want, calls)
		}
	}
}

func TestBatchSelectsByTagAndAlias(t *testing.T) {
	cfg, _, stdout, stderr := newBatchTest(t, twoDevices+`
"shell getprop ro.product.model") printf '%s\n' "$serial" ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
`)
	reg, err := swarm.OpenRegistry(cfg.SettingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.SetTag("home", []string{"AAA"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.SetAlias("work", "BBB"); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"tag through -d", []string{"run", "-d", "home", "--json", "getprop", "ro.product.model"}, "AAA"},
		{"tag through -t", []string{"run", "-t", "home", "--json", "getprop", "ro.product.model"}, "AAA"},
		{"alias", []string{"run", "-d", "work", "--json", "getprop", "ro.product.model"}, "BBB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout.Reset()
			if err := runBatch(context.Background(), cfg, tc.args); err != nil {
				t.Fatalf("%v: %v\n%s", tc.args, err, stderr.String())
			}
			report := decodeBatchReport(t, stdout)
			if len(report.Devices) != 1 || report.Devices[0].Serial != tc.want {
				t.Fatalf("%v selected %+v, want only %s", tc.args, report.Devices, tc.want)
			}
		})
	}
}

func TestBatchTimeoutMarksOnlyTheSlowDevice(t *testing.T) {
	cfg, _, stdout, stderr := newBatchTest(t, twoDevices+`
"shell dumpsys battery")
	if [ "$serial" = "BBB" ]; then exec sleep 5; fi
	printf 'level: 42\nstatus: 3\n'
	;;
"shell getprop ro.product.model") printf '%s\n' "$serial" ;;
"shell wm size") printf 'Physical size: 1080x2400\n' ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
`)
	start := time.Now()
	err := runBatch(context.Background(), cfg, []string{"status", "--timeout", "150ms", "--json"})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("the slow device did not make the command fail")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("the run took %s with a 150ms timeout", elapsed)
	}
	report := decodeBatchReport(t, stdout)
	slow := findDevice(t, report, "BBB")
	if !slow.TimedOut || !strings.Contains(slow.Error, "timeout") {
		t.Fatalf("BBB = %+v, want a timeout", slow)
	}
	if fast := findDevice(t, report, "AAA"); !fast.OK {
		t.Fatalf("AAA = %+v, want success\n%s", fast, stderr.String())
	}
}

func TestBatchScreenshotSavesEveryDevice(t *testing.T) {
	cfg, fake, stdout, stderr := newBatchTest(t, twoDevices+`
"exec-out screencap -p") cat "$FAKE_DIR/shot.png" ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
`)
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	var picture bytes.Buffer
	if err := png.Encode(&picture, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fake.dir, "shot.png"), picture.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := runBatch(context.Background(), cfg, []string{"screen", "-o", dir, "--json"}); err != nil {
		t.Fatalf("screen: %v\n%s", err, stderr.String())
	}
	report := decodeBatchReport(t, stdout)
	if report.OK != 2 {
		t.Fatalf("report = %+v", report)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("%d screenshots for 2 devices: %v", len(entries), entries)
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || info.Size() == 0 {
			t.Fatalf("screenshot %s is empty: %v", entry.Name(), err)
		}
	}
}

func TestBatchSyncPushesToEveryDevice(t *testing.T) {
	cfg, fake, stdout, stderr := newBatchTest(t, twoDevices+`
"push"*) echo "1 file pushed"; exit 0 ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
`)
	local := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(local, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runBatch(context.Background(), cfg, []string{"sync", "--json", local, "/sdcard/note.txt"}); err != nil {
		t.Fatalf("sync: %v\n%s", err, stderr.String())
	}
	report := decodeBatchReport(t, stdout)
	if report.OK != 2 {
		t.Fatalf("report = %+v", report)
	}
	calls := fake.calls(t)
	for _, serial := range []string{"AAA", "BBB"} {
		if !strings.Contains(calls, "-s "+serial+" push") {
			t.Fatalf("device %s was not pushed to:\n%s", serial, calls)
		}
	}
	// A relative device path is refused before adb runs.
	if err := runBatch(context.Background(), cfg, []string{"sync", local, "note.txt"}); err == nil {
		t.Fatal("a relative device path was accepted")
	}
}

func TestBatchRefusesUnsafeCommand(t *testing.T) {
	cfg, fake, _, _ := newBatchTest(t, twoDevices+`*) exit 0 ;; esac
`)
	err := runBatch(context.Background(), cfg, []string{"run", "id"})
	if !errors.Is(err, swarm.ErrUnsafeCommand) {
		t.Fatalf("run id = %v, want a refusal", err)
	}
	if calls := fake.calls(t); calls != "" {
		t.Fatalf("adb was called for a refused command:\n%s", calls)
	}
}

func TestBatchAliasAndTagCommands(t *testing.T) {
	cfg, _, stdout, stderr := newBatchTest(t, twoDevices+`*) exit 0 ;; esac
`)
	ctx := context.Background()
	if err := runBatch(ctx, cfg, []string{"alias", "home", "AAA"}); err != nil {
		t.Fatal(err)
	}
	if err := runBatch(ctx, cfg, []string{"tag", "lab", "home", "BBB"}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := runBatch(ctx, cfg, []string{"devices", "--json"}); err != nil {
		t.Fatalf("devices: %v\n%s", err, stderr.String())
	}
	var report batchDevicesReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Aliases["home"] != "AAA" {
		t.Fatalf("aliases = %v", report.Aliases)
	}
	if len(report.Tags["lab"]) != 2 {
		t.Fatalf("tags = %v", report.Tags)
	}
	var tagged bool
	for _, row := range report.Devices {
		if row.Serial == "BBB" && len(row.Tags) == 1 && row.Tags[0] == "lab" {
			tagged = true
		}
	}
	if !tagged {
		t.Fatalf("BBB does not show the lab tag: %+v", report.Devices)
	}

	stdout.Reset()
	if err := runBatch(ctx, cfg, []string{"alias", "--json", "home", "-"}); err != nil {
		t.Fatal(err)
	}
	if err := runBatch(ctx, cfg, []string{"tag", "--json", "lab", "-"}); err != nil {
		t.Fatal(err)
	}
	reg, err := swarm.OpenRegistry(cfg.SettingsPath)
	if err != nil {
		t.Fatal(err)
	}
	aliases, _ := reg.Aliases()
	tags, _ := reg.Tags()
	if len(aliases) != 0 || len(tags) != 0 {
		t.Fatalf("after removal: aliases %v, tags %v", aliases, tags)
	}
}
