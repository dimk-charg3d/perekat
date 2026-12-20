package macros

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeDevice records calls and lets each test replace one method.
type fakeDevice struct {
	calls []string
	tapFn func(ctx context.Context, x, y int) error
	swipe func(ctx context.Context, x1, y1, x2, y2 int, d time.Duration) error
	typ   func(ctx context.Context, text string) error
	tree  func(ctx context.Context) ([]byte, error)
	shell func(ctx context.Context, command string) (string, error)
	shot  func(ctx context.Context) ([]byte, error)
}

func (d *fakeDevice) Tap(ctx context.Context, x, y int) error {
	d.calls = append(d.calls, fmt.Sprintf("tap:%d,%d", x, y))
	if d.tapFn != nil {
		return d.tapFn(ctx, x, y)
	}
	return nil
}

func (d *fakeDevice) Swipe(ctx context.Context, x1, y1, x2, y2 int, dur time.Duration) error {
	d.calls = append(d.calls, fmt.Sprintf("swipe:%d,%d,%d,%d,%s", x1, y1, x2, y2, dur))
	if d.swipe != nil {
		return d.swipe(ctx, x1, y1, x2, y2, dur)
	}
	return nil
}

func (d *fakeDevice) Type(ctx context.Context, text string) error {
	d.calls = append(d.calls, "type:"+text)
	if d.typ != nil {
		return d.typ(ctx, text)
	}
	return nil
}

func (d *fakeDevice) UITree(ctx context.Context) ([]byte, error) {
	d.calls = append(d.calls, "tree")
	if d.tree != nil {
		return d.tree(ctx)
	}
	return []byte(`{"text":"Home"}`), nil
}

func (d *fakeDevice) Shell(ctx context.Context, command string) (string, error) {
	d.calls = append(d.calls, "shell:"+command)
	if d.shell != nil {
		return d.shell(ctx, command)
	}
	return "", nil
}

func (d *fakeDevice) Screenshot(ctx context.Context) ([]byte, error) {
	d.calls = append(d.calls, "shot")
	if d.shot != nil {
		return d.shot(ctx)
	}
	return []byte("PNGDATA"), nil
}

// runMacro is a shortcut with test-friendly options.
func runMacro(t *testing.T, d Device, m Macro, opts Options) (Result, error) {
	t.Helper()
	if opts.PollInterval == 0 {
		opts.PollInterval = time.Millisecond
	}
	opts.NoScreenshot = true
	opts.ScreenshotDir = t.TempDir()
	return NewRunner(d, opts).Run(context.Background(), m)
}

func TestRunOrderAndOutputs(t *testing.T) {
	d := &fakeDevice{
		shell: func(ctx context.Context, command string) (string, error) { return "Pixel 8", nil },
	}
	m := Macro{Name: "order", Steps: []Step{
		{Op: OpTap, X: 1, Y: 2},
		{Op: OpType, Text: "hi"},
		{Op: OpShell, Command: "getprop ro.product.model"},
	}}
	res, err := runMacro(t, d, m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"tap:1,2", "type:hi", "shell:getprop ro.product.model"}
	if strings.Join(d.calls, " ") != strings.Join(want, " ") {
		t.Fatalf("calls = %v, want %v", d.calls, want)
	}
	if res.Steps != 3 || len(res.Outputs) != 1 || res.Outputs[0].Output != "Pixel 8" {
		t.Fatalf("result = %+v", res)
	}
}

func TestSwipeDuration(t *testing.T) {
	d := &fakeDevice{}
	m := Macro{Name: "swipe", Steps: []Step{{Op: OpSwipe, X: 1, Y: 2, X2: 3, Y2: 4, DurationMs: 250}}}
	if _, err := runMacro(t, d, m, Options{}); err != nil {
		t.Fatal(err)
	}
	if len(d.calls) != 1 || d.calls[0] != "swipe:1,2,3,4,250ms" {
		t.Fatalf("calls = %v", d.calls)
	}
}

func TestRepeat(t *testing.T) {
	d := &fakeDevice{}
	m := Macro{Name: "repeat", Repeat: 3, Steps: []Step{{Op: OpTap, X: 1, Y: 2}}}
	res, err := runMacro(t, d, m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.calls) != 3 || res.Steps != 3 || res.Repeats != 3 {
		t.Fatalf("calls = %v, result = %+v", d.calls, res)
	}
}

func TestWaitForTextAppears(t *testing.T) {
	calls := 0
	d := &fakeDevice{tree: func(ctx context.Context) ([]byte, error) {
		calls++
		if calls < 3 {
			return []byte(`{"text":"Loading"}`), nil
		}
		return []byte(`{"text":"Welcome"}`), nil
	}}
	m := Macro{Name: "wait", Steps: []Step{{Op: OpWaitForText, Text: "welcome", TimeoutMs: 5000, IntervalMs: 1}}}
	if _, err := runMacro(t, d, m, Options{}); err != nil {
		t.Fatal(err)
	}
	if calls < 3 {
		t.Fatalf("tree read %d times, want at least 3", calls)
	}
}

func TestWaitForTextTimeout(t *testing.T) {
	d := &fakeDevice{tree: func(ctx context.Context) ([]byte, error) {
		return []byte(`{"text":"Loading"}`), nil
	}}
	m := Macro{Name: "wait", Steps: []Step{{Op: OpWaitForText, Text: "Ready", TimeoutMs: 20, IntervalMs: 1}}}
	_, err := runMacro(t, d, m, Options{})
	if err == nil {
		t.Fatal("want a timeout")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error does not wrap the deadline: %v", err)
	}
	var se *StepError
	if !errors.As(err, &se) || se.Op != OpWaitForText || se.Index != 1 {
		t.Errorf("error = %v", err)
	}
	if !strings.Contains(err.Error(), "did not appear") {
		t.Errorf("error does not explain the wait: %v", err)
	}
}

func TestWaitForTextRetriesTreeErrors(t *testing.T) {
	calls := 0
	d := &fakeDevice{tree: func(ctx context.Context) ([]byte, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("device busy")
		}
		return []byte(`{"text":"Done"}`), nil
	}}
	m := Macro{Name: "wait", Steps: []Step{{Op: OpWaitForText, Text: "Done", TimeoutMs: 5000, IntervalMs: 1}}}
	if _, err := runMacro(t, d, m, Options{}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("tree read %d times, want 2", calls)
	}
}

func TestStepLimit(t *testing.T) {
	d := &fakeDevice{}
	m := Macro{Name: "loop", Repeat: 100, Steps: []Step{{Op: OpTap, X: 1, Y: 1}}}
	res, err := runMacro(t, d, m, Options{MaxSteps: 5})
	if !errors.Is(err, ErrStepLimit) {
		t.Fatalf("err = %v, want the step limit", err)
	}
	if res.Steps != 5 || len(d.calls) != 5 {
		t.Fatalf("result = %+v, calls = %d", res, len(d.calls))
	}
}

func TestDurationLimit(t *testing.T) {
	d := &fakeDevice{}
	m := Macro{Name: "long", Repeat: 10, Steps: []Step{{Op: OpTap, X: 1, Y: 1}}}
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	ticks := 0
	now := func() time.Time {
		ticks++
		return base.Add(time.Duration(ticks) * time.Second)
	}
	res, err := runMacro(t, d, m, Options{MaxDuration: 2 * time.Second, Now: now})
	if !errors.Is(err, ErrDurationLimit) {
		t.Fatalf("err = %v, want the time limit", err)
	}
	if res.Steps != 1 {
		t.Fatalf("steps = %d, want 1", res.Steps)
	}
}

func TestStepTimeout(t *testing.T) {
	d := &fakeDevice{tapFn: func(ctx context.Context, x, y int) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	m := Macro{Name: "slow", Steps: []Step{{Op: OpTap, X: 1, Y: 1, TimeoutMs: 20}}}
	start := time.Now()
	_, err := runMacro(t, d, m, Options{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the step took %s, its timeout was 20ms", elapsed)
	}
}

func TestScreenshotOnFailure(t *testing.T) {
	dir := t.TempDir()
	d := &fakeDevice{
		tapFn: func(ctx context.Context, x, y int) error { return errors.New("no such view") },
		shot:  func(ctx context.Context) ([]byte, error) { return []byte("PNGDATA"), nil },
	}
	m := Macro{Name: "broken", Steps: []Step{{Op: OpTap, X: 1, Y: 1}}}
	res, err := NewRunner(d, Options{ScreenshotDir: dir}).Run(context.Background(), m)
	if err == nil {
		t.Fatal("want an error")
	}
	if res.Screenshot == "" {
		t.Fatalf("no screenshot in the result: %v", err)
	}
	if !strings.Contains(err.Error(), res.Screenshot) {
		t.Errorf("the error does not name the screenshot: %v", err)
	}
	data, readErr := os.ReadFile(res.Screenshot)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(data) != "PNGDATA" {
		t.Errorf("screenshot = %q", data)
	}
	if filepath.Dir(res.Screenshot) != dir {
		t.Errorf("screenshot %q is not in %q", res.Screenshot, dir)
	}
}

func TestScreenshotFailureDoesNotHideTheError(t *testing.T) {
	d := &fakeDevice{
		tapFn: func(ctx context.Context, x, y int) error { return errors.New("the real problem") },
		shot:  func(ctx context.Context) ([]byte, error) { return nil, errors.New("no screen") },
	}
	m := Macro{Name: "broken", Steps: []Step{{Op: OpTap, X: 1, Y: 1}}}
	res, err := NewRunner(d, Options{ScreenshotDir: t.TempDir()}).Run(context.Background(), m)
	if err == nil || !strings.Contains(err.Error(), "the real problem") {
		t.Fatalf("err = %v", err)
	}
	if res.Screenshot != "" {
		t.Errorf("screenshot = %q", res.Screenshot)
	}
}

func TestNoScreenshotOption(t *testing.T) {
	d := &fakeDevice{tapFn: func(ctx context.Context, x, y int) error { return errors.New("boom") }}
	m := Macro{Name: "broken", Steps: []Step{{Op: OpTap, X: 1, Y: 1}}}
	res, _ := NewRunner(d, Options{NoScreenshot: true}).Run(context.Background(), m)
	if res.Screenshot != "" {
		t.Errorf("screenshot = %q, want none", res.Screenshot)
	}
	for _, call := range d.calls {
		if call == "shot" {
			t.Error("the screen was captured although NoScreenshot is set")
		}
	}
}

func TestScreenshotStep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shots", "here.png")
	d := &fakeDevice{}
	m := Macro{Name: "shot", Steps: []Step{{Op: OpScreenshot, Path: path}}}
	res, err := runMacro(t, d, m, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Outputs) != 1 || res.Outputs[0].Output != path {
		t.Fatalf("outputs = %+v", res.Outputs)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "PNGDATA" {
		t.Fatalf("file = %q, %v", data, err)
	}
}

func TestCancelStopsRun(t *testing.T) {
	d := &fakeDevice{}
	m := Macro{Name: "stop", Steps: []Step{{Op: OpTap, X: 1, Y: 1}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := NewRunner(d, Options{}).Run(ctx, m)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if res.Steps != 0 || len(d.calls) != 0 {
		t.Fatalf("result = %+v, calls = %v", res, d.calls)
	}
}

func TestRunRejectsBadMacroAndNoDevice(t *testing.T) {
	if _, err := NewRunner(nil, Options{}).Run(context.Background(), Macro{Name: "x", Steps: []Step{{Op: OpTap}}}); err == nil {
		t.Error("want an error without a device")
	}
	if _, err := NewRunner(&fakeDevice{}, Options{}).Run(context.Background(), Macro{}); err == nil {
		t.Error("want an error for an empty macro")
	}
}

func TestSafeFileName(t *testing.T) {
	cases := map[string]string{
		"":                 "macro",
		"login flow":       "login-flow",
		"../../etc/passwd": "etc-passwd",
		"ok.name_1":        "ok.name_1",
	}
	for in, want := range cases {
		if got := safeFileName(in); got != want {
			t.Errorf("safeFileName(%q) = %q, want %q", in, got, want)
		}
	}
}
