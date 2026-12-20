package macros

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Defaults for a runner whose options leave a value out.
const (
	DefaultStepTimeout       = 30 * time.Second
	DefaultMaxSteps          = 1000
	DefaultMaxDuration       = 10 * time.Minute
	DefaultPollInterval      = 250 * time.Millisecond
	DefaultScreenshotTimeout = 5 * time.Second
)

// ErrStepLimit and ErrDurationLimit stop a runaway macro.
var (
	ErrStepLimit     = errors.New("macro step limit reached")
	ErrDurationLimit = errors.New("macro time limit reached")
)

// Device is what a macro drives. It is deliberately small: one method per
// step operation, every call taking the step's context so its timeout works.
type Device interface {
	Tap(ctx context.Context, x, y int) error
	Swipe(ctx context.Context, x1, y1, x2, y2 int, duration time.Duration) error
	Type(ctx context.Context, text string) error
	// UITree is the current accessibility tree, JSON or XML.
	UITree(ctx context.Context) ([]byte, error)
	// Shell runs a command on the device and returns its output.
	Shell(ctx context.Context, command string) (string, error)
	// Screenshot is the device's screen as an image file's bytes.
	Screenshot(ctx context.Context) ([]byte, error)
}

// Options tune replay. The zero value is safe: defaults fill in.
type Options struct {
	// StepTimeout bounds one step that sets no timeout_ms.
	StepTimeout time.Duration
	// MaxSteps is the total number of steps across repeats; a negative
	// value removes the limit.
	MaxSteps int
	// MaxDuration bounds the whole run; a negative value removes the limit.
	MaxDuration time.Duration
	// PollInterval is how often wait_for_text reads the tree by default.
	PollInterval time.Duration
	// ScreenshotDir is where failure screenshots and unnamed screenshot
	// steps are written; empty means the current directory.
	ScreenshotDir string
	// NoScreenshot turns off the automatic screenshot on a failed step.
	NoScreenshot bool
	// ScreenshotTimeout bounds that screenshot: the step's own context is
	// already done when it is taken.
	ScreenshotTimeout time.Duration
	// Sleep waits between polls; tests replace it.
	Sleep func(ctx context.Context, d time.Duration) error
	// Now stamps names and measures the run; tests replace it.
	Now func() time.Time
}

func (o Options) withDefaults() Options {
	if o.StepTimeout <= 0 {
		o.StepTimeout = DefaultStepTimeout
	}
	if o.MaxSteps == 0 {
		o.MaxSteps = DefaultMaxSteps
	}
	if o.MaxDuration == 0 {
		o.MaxDuration = DefaultMaxDuration
	}
	if o.PollInterval <= 0 {
		o.PollInterval = DefaultPollInterval
	}
	if o.ScreenshotTimeout <= 0 {
		o.ScreenshotTimeout = DefaultScreenshotTimeout
	}
	if o.Sleep == nil {
		o.Sleep = sleepContext
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// sleepContext waits, giving up when the context does.
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// StepError is a failed step: which one, what went wrong, and where the
// debugging screenshot went.
type StepError struct {
	Index      int
	Op         string
	Err        error
	Screenshot string
}

func (e *StepError) Error() string {
	msg := fmt.Sprintf("step %d (%s): %v", e.Index, e.Op, e.Err)
	if e.Screenshot != "" {
		msg += "; screenshot: " + e.Screenshot
	}
	return msg
}

func (e *StepError) Unwrap() error { return e.Err }

// StepOutput is what a step printed: a shell command's output or where a
// screenshot was saved.
type StepOutput struct {
	Index  int
	Op     string
	Output string
}

// Result is what a run did, also when it stopped early: Steps counts the
// steps that ran.
type Result struct {
	Steps      int
	Repeats    int
	Duration   time.Duration
	Outputs    []StepOutput
	Screenshot string
}

// Runner replays macros on one device.
type Runner struct {
	device Device
	opts   Options
}

// NewRunner binds a device to replay options.
func NewRunner(device Device, opts Options) *Runner {
	return &Runner{device: device, opts: opts.withDefaults()}
}

// Options returns the effective options.
func (r *Runner) Options() Options { return r.opts }

// Run replays every step of the macro, repeating it as the macro says. It
// stops at the first failure, at the step limit, at the time limit or when
// ctx is canceled.
func (r *Runner) Run(ctx context.Context, m Macro) (res Result, err error) {
	if r.device == nil {
		return Result{}, errors.New("macros: no device")
	}
	if err := m.Validate(); err != nil {
		return Result{}, err
	}
	start := r.opts.Now()
	res.Repeats = m.Repeats()
	defer func() { res.Duration = r.opts.Now().Sub(start) }()
	index := 0
	for repeat := 0; repeat < m.Repeats(); repeat++ {
		for _, step := range m.Steps {
			if err := ctx.Err(); err != nil {
				return res, err
			}
			if r.opts.MaxSteps >= 0 && index >= r.opts.MaxSteps {
				return res, fmt.Errorf("%w: stopped before step %d of repeat %d (limit %d)",
					ErrStepLimit, index+1, repeat+1, r.opts.MaxSteps)
			}
			if r.opts.MaxDuration >= 0 && r.opts.Now().Sub(start) >= r.opts.MaxDuration {
				return res, fmt.Errorf("%w after %s (limit %s)",
					ErrDurationLimit, r.opts.Now().Sub(start).Round(time.Millisecond), r.opts.MaxDuration)
			}
			index++
			res.Steps = index
			output, stepErr := r.runStep(ctx, m.Name, index, step)
			if output != "" {
				res.Outputs = append(res.Outputs, StepOutput{Index: index, Op: step.Op, Output: output})
			}
			if stepErr != nil {
				var se *StepError
				if errors.As(stepErr, &se) {
					res.Screenshot = se.Screenshot
				}
				return res, stepErr
			}
		}
	}
	return res, nil
}

// runStep runs one step under its own timeout and turns a failure into a
// StepError with a screenshot when one can be taken.
func (r *Runner) runStep(parent context.Context, macro string, index int, step Step) (string, error) {
	timeout := step.Timeout()
	if timeout <= 0 {
		timeout = r.opts.StepTimeout
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	var output string
	var err error
	switch step.Op {
	case OpTap:
		err = r.device.Tap(ctx, step.X, step.Y)
	case OpSwipe:
		err = r.device.Swipe(ctx, step.X, step.Y, step.X2, step.Y2, time.Duration(step.DurationMs)*time.Millisecond)
	case OpType:
		err = r.device.Type(ctx, step.Text)
	case OpWaitForText:
		err = r.waitForText(ctx, step)
	case OpShell:
		output, err = r.device.Shell(ctx, step.Command)
	case OpScreenshot:
		output, err = r.screenshotStep(ctx, macro, index, step)
	default:
		err = fmt.Errorf("unknown op %q", step.Op)
	}
	if err == nil {
		return output, nil
	}
	if ctx.Err() != nil && !errors.Is(err, ctx.Err()) {
		err = fmt.Errorf("%w (after %s)", err, timeout)
	} else if ctx.Err() != nil {
		err = fmt.Errorf("%w after %s", err, timeout)
	}
	shot := ""
	if !r.opts.NoScreenshot && parent.Err() == nil {
		shot = r.captureFailure(parent, macro, index)
	}
	return output, &StepError{Index: index, Op: step.Op, Err: err, Screenshot: shot}
}

// waitForText polls the accessibility tree until the text appears or the
// step's context ends. A failing dump is retried, but remembered for the
// error: a device that never answers should say why.
func (r *Runner) waitForText(ctx context.Context, step Step) error {
	interval := step.Interval()
	if interval <= 0 {
		interval = r.opts.PollInterval
	}
	var lastErr error
	for {
		tree, err := r.device.UITree(ctx)
		if err == nil {
			if TreeContains(tree, step.Text) {
				return nil
			}
			lastErr = nil
		} else {
			lastErr = err
		}
		if err := r.opts.Sleep(ctx, interval); err != nil {
			detail := ""
			if lastErr != nil {
				detail = fmt.Sprintf(" (last tree error: %v)", lastErr)
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return fmt.Errorf("wait_for_text %q did not appear before the step timeout%s: %w", step.Text, detail, err)
			}
			return fmt.Errorf("wait_for_text %q stopped%s: %w", step.Text, detail, err)
		}
	}
}

// screenshotStep captures the screen and saves it: to the step's path, or to
// a generated name in the screenshot directory.
func (r *Runner) screenshotStep(ctx context.Context, macro string, index int, step Step) (string, error) {
	data, err := r.device.Screenshot(ctx)
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", errors.New("the screenshot is empty")
	}
	path := step.Path
	if path == "" {
		path = filepath.Join(r.screenshotDir(), r.shotName(macro, "shot", index))
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs, nil
	}
	return path, nil
}

// captureFailure saves a screenshot of the device as it is after a failed
// step. It returns "" when the device cannot produce one: debugging help must
// never replace the real error.
func (r *Runner) captureFailure(parent context.Context, macro string, index int) string {
	ctx, cancel := context.WithTimeout(parent, r.opts.ScreenshotTimeout)
	defer cancel()
	data, err := r.device.Screenshot(ctx)
	if err != nil || len(data) == 0 {
		return ""
	}
	dir := r.screenshotDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	path := filepath.Join(dir, r.shotName(macro, "failed", index))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func (r *Runner) screenshotDir() string {
	if r.opts.ScreenshotDir == "" {
		return "."
	}
	return r.opts.ScreenshotDir
}

// shotName is "<macro>-<kind>-<step>-<time>.png", with the macro name made
// safe for a file name.
func (r *Runner) shotName(macro, kind string, index int) string {
	return fmt.Sprintf("%s-%s-%d-%s.png", safeFileName(macro), kind, index, r.opts.Now().Format("20060102-150405.000"))
}

// safeFileName keeps letters, digits, dot, dash and underscore.
func safeFileName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
		if b.Len() >= 40 {
			break
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		return "macro"
	}
	return out
}
