package adb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBackoffGrowsAndCaps(t *testing.T) {
	b := Backoff{Min: 10 * time.Millisecond, Max: 80 * time.Millisecond, Factor: 2}
	want := []time.Duration{10, 20, 40, 80, 80}
	for i, w := range want {
		if got := b.Delay(i + 1); got != w*time.Millisecond {
			t.Fatalf("Delay(%d) = %s, want %s", i+1, got, w*time.Millisecond)
		}
	}
	// A zero Backoff still grows instead of returning zero.
	if d := (Backoff{}).Delay(1); d <= 0 || d > 30*time.Second {
		t.Fatalf("zero Backoff delay = %s", d)
	}
}

func TestAliasesResolveAndPersist(t *testing.T) {
	m := NewManager(&Client{})
	if err := m.SetAlias("tablet", "R58M123456B"); err != nil {
		t.Fatal(err)
	}
	if serial, err := m.Resolve("TABLET"); err != nil || serial != "R58M123456B" {
		t.Fatalf("Resolve = %q, %v", serial, err)
	}
	if serial, err := m.Resolve("emulator-5554"); err != nil || serial != "emulator-5554" {
		t.Fatalf("a serial must resolve to itself: %q, %v", serial, err)
	}
	if _, err := m.Resolve("no such device"); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("Resolve of an unknown name = %v", err)
	}
	for _, bad := range []string{"", "-s", "a b", "a;b"} {
		if err := m.SetAlias(bad, "R58M123456B"); err == nil {
			t.Fatalf("alias %q was accepted", bad)
		}
	}
	if err := m.SetAlias("x", "-s"); err == nil {
		t.Fatal("a serial that looks like an option was accepted")
	}

	path := filepath.Join(t.TempDir(), "aliases.json")
	if err := m.SaveAliases(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("aliases file mode = %v", info.Mode().Perm())
	}
	other := NewManager(&Client{})
	if err := other.LoadAliases(path); err != nil {
		t.Fatal(err)
	}
	if serial, err := other.Resolve("tablet"); err != nil || serial != "R58M123456B" {
		t.Fatalf("loaded alias = %q, %v", serial, err)
	}
}

// twoDevices answers `adb devices -l` with a fixed list.
func twoDevices(t *testing.T, lines string) *Manager {
	t.Helper()
	c := fakeADB(t, "cat <<'EOF'\nList of devices attached\n"+lines+"EOF\n")
	return NewManager(c)
}

func TestChooseRefusesAmbiguity(t *testing.T) {
	m := twoDevices(t, "AAA\tdevice product:panther model:Pixel_7 device:panther\n"+
		"BBB\tdevice product:panther model:Pixel_7 device:panther\n")
	_, err := m.Choose(context.Background(), "pixel_7")
	if !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("Choose of a shared model = %v", err)
	}
	var ambiguous *AmbiguousError
	if !errors.As(err, &ambiguous) || len(ambiguous.Devices) != 2 {
		t.Fatalf("ambiguity does not list both devices: %v", err)
	}
	if d, err := m.Choose(context.Background(), "AAA"); err != nil || d.Serial != "AAA" {
		t.Fatalf("Choose by serial = %+v, %v", d, err)
	}
	// With two usable devices and no query, guessing would be wrong.
	if _, err := m.Choose(context.Background(), ""); !errors.Is(err, ErrAmbiguous) {
		t.Fatalf("Choose without a name = %v", err)
	}
	if err := m.Use("BBB"); err != nil {
		t.Fatal(err)
	}
	if d, err := m.Choose(context.Background(), ""); err != nil || d.Serial != "BBB" {
		t.Fatalf("Choose of the current device = %+v, %v", d, err)
	}
}

func TestChooseByModelAndState(t *testing.T) {
	m := twoDevices(t, "AAA\tdevice product:gts9 model:Galaxy_Tab_S9 device:gts9\n"+
		"BBB\tunauthorized\n"+
		"CCC\toffline\n")
	if d, err := m.Choose(context.Background(), "galaxy_tab_s9"); err != nil || d.Serial != "AAA" {
		t.Fatalf("Choose by model = %+v, %v", d, err)
	}
	if _, err := m.Choose(context.Background(), "BBB"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Choose of an unauthorized device = %v", err)
	}
	if _, err := m.Choose(context.Background(), "CCC"); !errors.Is(err, ErrOffline) {
		t.Fatalf("Choose of an offline device = %v", err)
	}
	if _, err := m.Choose(context.Background(), "nope"); !errors.Is(err, ErrUnknownDevice) {
		t.Fatalf("Choose of an unknown device = %v", err)
	}
}

func TestChooseNoDevices(t *testing.T) {
	c := fakeADB(t, "echo 'List of devices attached'\n")
	m := NewManager(c)
	if _, err := m.Choose(context.Background(), ""); !errors.Is(err, ErrNoDevices) {
		t.Fatalf("Choose without devices = %v", err)
	}
}

// reconnectScript lists a device offline for the first two polls and then
// usable, saving every reconnect it was asked for.
const reconnectScript = `case "$*" in
  devices*)
    n=$(cat "$FAKE_DIR/n" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$FAKE_DIR/n"
    echo 'List of devices attached'
    if [ "$n" -lt 3 ]; then echo 'AAA	offline'; else echo 'AAA	device product:x model:Phone'; fi ;;
  reconnect*) printf '%s\n' "$*" >> "$FAKE_DIR/reconnect.log"; echo ok ;;
esac
`

func TestEnsureReconnectsOfflineDevice(t *testing.T) {
	m := NewManager(fakeADB(t, reconnectScript))
	m.Backoff = Backoff{Min: time.Millisecond, Max: 5 * time.Millisecond, Factor: 2}
	d, err := m.Ensure(context.Background(), "AAA")
	if err != nil {
		t.Fatal(err)
	}
	if d.Serial != "AAA" || !d.Usable() {
		t.Fatalf("Ensure = %+v", d)
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(m.Client.Path), "reconnect.log"))
	if err != nil {
		t.Fatalf("the device was never reconnected: %v", err)
	}
	if !strings.Contains(string(data), "reconnect offline") {
		t.Fatalf("reconnect log = %q", data)
	}
}

func TestEnsureStopsOnUnauthorized(t *testing.T) {
	m := NewManager(fakeADB(t, recordArgs+`cat <<'EOF'
List of devices attached
AAA	unauthorized
EOF
`))
	start := time.Now()
	_, err := m.Ensure(context.Background(), "AAA")
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Ensure = %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Ensure waited %s on a device only the person can fix", elapsed)
	}
	if args := readArgs(t, m.Client); strings.Contains(args, "reconnect") {
		t.Fatalf("an unauthorized device was reconnected: %q", args)
	}
}

// watchScript stays offline for two polls, answering a forward afterwards.
const watchScript = `case "$*" in
  devices*)
    n=$(cat "$FAKE_DIR/n" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$FAKE_DIR/n"
    echo 'List of devices attached'
    if [ "$n" -lt 3 ]; then echo 'AAA	offline'; else echo 'AAA	device product:x model:Phone'; fi ;;
  "forward --list") if [ -f "$FAKE_DIR/forwarded" ]; then echo 'AAA tcp:1234 tcp:5678'; fi ;;
  *"forward tcp:1234 tcp:5678"*) echo ok > "$FAKE_DIR/forwarded" ;;
  reconnect*) printf '%s\n' "$*" >> "$FAKE_DIR/reconnect.log"; echo ok ;;
esac
`

func TestWatchReconnectsAndRestoresForward(t *testing.T) {
	m := NewManager(fakeADB(t, watchScript))
	m.Backoff = Backoff{Min: time.Millisecond, Max: 5 * time.Millisecond, Factor: 2}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	events := m.Watch(ctx, time.Millisecond, Target{Name: "AAA", Local: "tcp:1234", Remote: "tcp:5678"})
	var forwarded bool
	for e := range events {
		if e.Forwarded {
			forwarded = true
			cancel()
			break
		}
	}
	if !forwarded {
		t.Fatal("the forward was never restored")
	}
	// The channel must close once the context ends; a leaked goroutine
	// would keep the test's process alive under -race.
	for range events {
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(m.Client.Path), "reconnect.log")); err != nil {
		t.Fatalf("the watchdog never reconnected: %v", err)
	}
}

func TestEnsureForwardIsIdempotent(t *testing.T) {
	c := fakeADB(t, recordArgs+`case "$*" in
  "forward --list") cat "$FAKE_DIR/forwards" 2>/dev/null ;;
  *forward*) echo ok ;;
esac
`)
	m := NewManager(c)
	dir := filepath.Dir(c.Path)
	if err := os.WriteFile(filepath.Join(dir, "forwards"), []byte("AAA tcp:1234 tcp:5678\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	created, err := m.EnsureForward(context.Background(), "AAA", "tcp:1234", "tcp:5678")
	if err != nil || created {
		t.Fatalf("EnsureForward on an existing forward = %v, %v", created, err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "args.log")); err == nil && strings.Contains(string(data), "forward tcp:1234") {
		t.Fatal("an existing forward was created again")
	}
	if err := os.WriteFile(filepath.Join(dir, "forwards"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	created, err = m.EnsureForward(context.Background(), "AAA", "tcp:1234", "tcp:5678")
	if err != nil || !created {
		t.Fatalf("EnsureForward on a missing forward = %v, %v", created, err)
	}
	if args := readArgs(t, c); !strings.Contains(args, "-s AAA forward tcp:1234 tcp:5678") {
		t.Fatalf("adb args = %q", args)
	}
	if known := m.KnownForwards(); len(known) != 1 || known[0].Remote != "tcp:5678" {
		t.Fatalf("known forwards = %+v", known)
	}
	for _, bad := range []string{"-s", "tcp:1;rm", "tcp:", "tcp:1 2"} {
		if _, err := m.EnsureForward(context.Background(), "AAA", bad, "tcp:2"); err == nil {
			t.Fatalf("forward endpoint %q was accepted", bad)
		}
	}
}

func TestForwardsParsesList(t *testing.T) {
	c := fakeADB(t, `cat <<'EOF'
AAA tcp:1234 tcp:5678
192.168.1.5:5555 localabstract:perekat tcp:9999

EOF
`)
	forwards, err := NewManager(c).Forwards(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(forwards) != 2 || forwards[0].Serial != "AAA" || forwards[1].Local != "localabstract:perekat" {
		t.Fatalf("forwards = %+v", forwards)
	}
}

func TestConnectReportsADBFailureText(t *testing.T) {
	m := NewManager(fakeADB(t, `echo 'cannot connect to 10.0.0.2:5555: Connection refused'
exit 0
`))
	if err := m.Connect(context.Background(), "10.0.0.2:5555"); err == nil {
		t.Fatal("a refused connection was reported as success")
	}
	for _, bad := range []string{"AAA", "10.0.0.2", "10.0.0.2:", ":5555", "10.0.0.2:x"} {
		if err := m.Connect(context.Background(), bad); err == nil {
			t.Fatalf("connect %q was accepted", bad)
		}
		if err := m.Disconnect(context.Background(), bad); err == nil {
			t.Fatalf("disconnect %q was accepted", bad)
		}
	}
}

// A Wi-Fi device is reset by disconnecting and connecting it again.
func TestReconnectNetworkDevice(t *testing.T) {
	c := fakeADB(t, recordArgs)
	m := NewManager(c)
	if err := m.Reconnect(context.Background(), "10.0.0.2:5555"); err != nil {
		t.Fatal(err)
	}
	args := readArgs(t, c)
	for _, want := range []string{"disconnect 10.0.0.2:5555", "connect 10.0.0.2:5555"} {
		if !strings.Contains(args, want) {
			t.Fatalf("adb args %q do not contain %q", args, want)
		}
	}
}

// Commands that fight over one screen run one at a time on the same serial.
func TestWithDeviceSerializesSameSerial(t *testing.T) {
	m := NewManager(&Client{})
	var active, peak int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := m.WithDevice(context.Background(), "AAA", func(context.Context) error {
				n := atomic.AddInt32(&active, 1)
				for {
					old := atomic.LoadInt32(&peak)
					if n <= old || atomic.CompareAndSwapInt32(&peak, old, n) {
						break
					}
				}
				time.Sleep(time.Millisecond)
				atomic.AddInt32(&active, -1)
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if peak != 1 {
		t.Fatalf("%d commands ran at once on one device", peak)
	}
}

func TestStatusesShowAliasAndCurrent(t *testing.T) {
	m := twoDevices(t, "AAA\tdevice product:x model:Phone\nBBB\tdevice product:y model:Tablet\n")
	if err := m.SetAlias("tablet", "BBB"); err != nil {
		t.Fatal(err)
	}
	if err := m.Use("tablet"); err != nil {
		t.Fatal(err)
	}
	statuses, err := m.Statuses(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 2 || !statuses[0].Current || statuses[0].Serial != "BBB" || statuses[0].Alias != "tablet" {
		t.Fatalf("statuses = %+v", statuses)
	}
}
