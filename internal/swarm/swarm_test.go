package swarm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/adb"
)

// updatePeak raises peak to n if n is larger, without a lock.
func updatePeak(peak *int32, n int32) {
	for {
		p := atomic.LoadInt32(peak)
		if n <= p || atomic.CompareAndSwapInt32(peak, p, n) {
			return
		}
	}
}

func TestRunLimitsParallelismAndKeepsOrder(t *testing.T) {
	jobs := make([]Job, 9)
	for i := range jobs {
		jobs[i] = Job{Serial: fmt.Sprintf("S%d", i)}
	}
	var running, peak int32
	results := Run(context.Background(), jobs, Options{Limit: 3}, func(ctx context.Context, job Job) (Result, error) {
		n := atomic.AddInt32(&running, 1)
		updatePeak(&peak, n)
		time.Sleep(15 * time.Millisecond)
		atomic.AddInt32(&running, -1)
		return Result{Summary: job.Serial}, nil
	})
	if got := atomic.LoadInt32(&peak); got != 3 {
		t.Fatalf("peak parallelism = %d, want 3", got)
	}
	if len(results) != len(jobs) {
		t.Fatalf("%d results for %d jobs", len(results), len(jobs))
	}
	for i, r := range results {
		if r.Serial != jobs[i].Serial {
			t.Fatalf("result %d is %q, want %q: order was not kept", i, r.Serial, jobs[i].Serial)
		}
		if !r.OK {
			t.Fatalf("result %d failed: %s", i, r.Error)
		}
	}
}

func TestRunOneFailureDoesNotStopOthers(t *testing.T) {
	jobs := []Job{{Serial: "A"}, {Serial: "B"}, {Serial: "C"}}
	results := Run(context.Background(), jobs, Options{Limit: 2}, func(ctx context.Context, job Job) (Result, error) {
		if job.Serial == "B" {
			return Result{}, errors.New("boom")
		}
		return Result{}, nil
	})
	if !results[0].OK || !results[2].OK {
		t.Fatalf("a failed device stopped the others: %+v", results)
	}
	if results[1].OK || !strings.Contains(results[1].Error, "boom") {
		t.Fatalf("device B = %+v, want a failure", results[1])
	}
}

func TestRunTimeoutIsPerDevice(t *testing.T) {
	start := time.Now()
	results := Run(context.Background(), []Job{{Serial: "slow"}, {Serial: "fast"}}, Options{Timeout: 40 * time.Millisecond}, func(ctx context.Context, job Job) (Result, error) {
		if job.Serial == "slow" {
			<-ctx.Done()
			return Result{}, ctx.Err()
		}
		return Result{Summary: "done"}, nil
	})
	elapsed := time.Since(start)
	if !results[0].TimedOut || !strings.Contains(results[0].Error, "timeout after") {
		t.Fatalf("slow device = %+v, want a timeout", results[0])
	}
	if !results[1].OK {
		t.Fatalf("fast device was affected by the slow one: %+v", results[1])
	}
	if elapsed > time.Second {
		t.Fatalf("the run took %s: the timeout was not enforced", elapsed)
	}
}

func TestRunParentCancelStopsEveryDevice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	jobs := []Job{{Serial: "A"}, {Serial: "B"}, {Serial: "C"}}
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	results := Run(ctx, jobs, Options{}, func(ctx context.Context, job Job) (Result, error) {
		<-ctx.Done()
		return Result{}, ctx.Err()
	})
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("cancellation took %s", elapsed)
	}
	for _, r := range results {
		if r.OK {
			t.Fatalf("device %s succeeded after cancellation", r.Serial)
		}
	}
}

// fakeADB installs a shell script as adb and returns its path.
func fakeADB(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "adb")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRegistryPersistsAliasesAndTags(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	reg, err := OpenRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.SetAlias("Home", "R58M123456B"); err != nil {
		t.Fatal(err)
	}
	if err := reg.SetTag("Lab", []string{"home", "emulator-5554"}); err != nil {
		t.Fatal(err)
	}

	reopened, err := OpenRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	aliases, err := reopened.Aliases()
	if err != nil {
		t.Fatal(err)
	}
	if aliases["home"] != "R58M123456B" {
		t.Fatalf("aliases = %v, want home lowercased and kept", aliases)
	}
	tags, err := reopened.Tags()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tags["lab"], []string{"home", "emulator-5554"}) {
		t.Fatalf("tags = %v", tags)
	}
	if got := reopened.AliasFor("R58M123456B"); got != "home" {
		t.Fatalf("AliasFor = %q", got)
	}
	if got := reopened.TagsFor("R58M123456B"); !reflect.DeepEqual(got, []string{"lab"}) {
		t.Fatalf("TagsFor = %v", got)
	}

	if err := reopened.RemoveAlias("HOME"); err != nil {
		t.Fatal(err)
	}
	if err := reopened.RemoveTag("lab"); err != nil {
		t.Fatal(err)
	}
	aliases, _ = reopened.Aliases()
	tags, _ = reopened.Tags()
	if len(aliases) != 0 || len(tags) != 0 {
		t.Fatalf("after removal: aliases %v, tags %v", aliases, tags)
	}
	for _, bad := range []string{"", "-s", "a b", "a;b"} {
		if err := reg.SetAlias(bad, "R58M123456B"); err == nil {
			t.Fatalf("alias %q was accepted", bad)
		}
	}
	if err := reg.SetAlias("x", "-s"); err == nil {
		t.Fatal("a serial that looks like an option was accepted")
	}
}

func TestSelectByTagAliasAndAll(t *testing.T) {
	path := fakeADB(t, `cat <<'EOF'
List of devices attached
AAA	device product:panther model:Pixel_7 device:panther
BBB	device product:gts9 model:Galaxy_Tab_S9 device:gts9
EOF
`)
	manager := adb.NewManager(&adb.Client{Path: path})
	reg, err := OpenRegistry(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.SetAlias("work", "BBB"); err != nil {
		t.Fatal(err)
	}
	if err := reg.SetTag("home", []string{"AAA"}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	serials := func(devices []adb.Device) []string {
		var out []string
		for _, d := range devices {
			out = append(out, d.Serial)
		}
		return out
	}

	devices, err := reg.Select(ctx, manager, Selection{Tags: []string{"home"}})
	if err != nil || !reflect.DeepEqual(serials(devices), []string{"AAA"}) {
		t.Fatalf("-t home = %v, %v", serials(devices), err)
	}
	// -d also expands a tag, as long as no device answers to the name.
	devices, err = reg.Select(ctx, manager, Selection{Devices: []string{"home"}})
	if err != nil || !reflect.DeepEqual(serials(devices), []string{"AAA"}) {
		t.Fatalf("-d home = %v, %v", serials(devices), err)
	}
	devices, err = reg.Select(ctx, manager, Selection{Devices: []string{"work"}})
	if err != nil || !reflect.DeepEqual(serials(devices), []string{"BBB"}) {
		t.Fatalf("-d work = %v, %v", serials(devices), err)
	}
	devices, err = reg.Select(ctx, manager, Selection{})
	if err != nil || !reflect.DeepEqual(serials(devices), []string{"AAA", "BBB"}) {
		t.Fatalf("no selection = %v, %v", serials(devices), err)
	}
	if _, err := reg.Select(ctx, manager, Selection{Tags: []string{"nope"}}); err == nil {
		t.Fatal("an unknown tag was accepted")
	}
}

func TestSafeShell(t *testing.T) {
	allowed := [][]string{
		{"getprop"},
		{"getprop", "ro.product.model"},
		{"dumpsys", "battery"},
		{"dumpsys", "input"},
		{"wm", "size"},
		{"wm", "density"},
		{"df"},
		{"df", "/data"},
		{"uptime"},
	}
	for _, argv := range allowed {
		if err := SafeShell(argv); err != nil {
			t.Errorf("SafeShell(%q) = %v, want allowed", argv, err)
		}
	}
	refused := [][]string{
		{},
		{"rm", "-rf", "/"},
		{"shell", "id"},
		{"getprop", "a;id"},
		{"getprop", "a b"},
		{"dumpsys", "battery", "extra"},
		{"dumpsys", "activity"},
		{"wm", "size", "1080x2400"},
		{"input", "tap", "1", "2"},
		{"getprop", "x\ny"},
	}
	for _, argv := range refused {
		if err := SafeShell(argv); !errors.Is(err, ErrUnsafeCommand) {
			t.Errorf("SafeShell(%q) = %v, want a refusal", argv, err)
		}
	}
}

func TestRunnerRejectsBadSerial(t *testing.T) {
	r := &Runner{Path: fakeADB(t, "exit 0\n")}
	if _, err := r.Run(context.Background(), "-s", "shell", "getprop"); err == nil {
		t.Fatal("a serial that looks like an option was accepted")
	}
}

func TestRunnerTimeout(t *testing.T) {
	r := &Runner{Path: fakeADB(t, "exec sleep 2\n"), Timeout: 50 * time.Millisecond}
	start := time.Now()
	_, err := r.Run(context.Background(), "AAA", "shell", "getprop")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run = %v, want a deadline", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("the command ran %s after a 50ms timeout", elapsed)
	}
}

func TestRunnerOutputLimit(t *testing.T) {
	r := &Runner{Path: fakeADB(t, "head -c 4096 /dev/zero\n"), OutputLimit: 64}
	_, err := r.Run(context.Background(), "AAA", "shell", "getprop")
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("Run = %v, want an output limit error", err)
	}
}
