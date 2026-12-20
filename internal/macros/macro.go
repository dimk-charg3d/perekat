// Package macros records, stores and replays device automation scenarios.
//
// A macro is a named list of steps (tap, swipe, type, wait_for_text, shell,
// screenshot) in a portable JSON or YAML document. Replaying is guarded
// against runaway loops, every step has its own timeout, and a failed step
// saves a screenshot for debugging.
package macros

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Step operations.
const (
	OpTap         = "tap"
	OpSwipe       = "swipe"
	OpType        = "type"
	OpWaitForText = "wait_for_text"
	OpShell       = "shell"
	OpScreenshot  = "screenshot"
)

// Ops lists every step operation.
func Ops() []string {
	return []string{OpTap, OpSwipe, OpType, OpWaitForText, OpShell, OpScreenshot}
}

// MaxRepeat bounds a macro's repeat count, so a mistyped number cannot run
// forever even before the runner's step limit is reached.
const MaxRepeat = 1000

// Step is one action of a macro. Which fields matter depends on Op:
//
//	tap            x, y
//	swipe          x, y, x2, y2, duration_ms
//	type           text
//	wait_for_text  text, interval_ms
//	shell          command
//	screenshot     path (optional; a name is made when empty)
//
// timeout_ms bounds this step; zero uses the runner's default. For
// wait_for_text it is the whole wait, not one poll.
type Step struct {
	Op         string `json:"op"`
	X          int    `json:"x,omitempty"`
	Y          int    `json:"y,omitempty"`
	X2         int    `json:"x2,omitempty"`
	Y2         int    `json:"y2,omitempty"`
	DurationMs int    `json:"duration_ms,omitempty"`
	Text       string `json:"text,omitempty"`
	Command    string `json:"command,omitempty"`
	Path       string `json:"path,omitempty"`
	TimeoutMs  int    `json:"timeout_ms,omitempty"`
	IntervalMs int    `json:"interval_ms,omitempty"`
}

// Timeout is the step's own timeout, or zero when it leaves the choice to the
// runner.
func (s Step) Timeout() time.Duration {
	if s.TimeoutMs <= 0 {
		return 0
	}
	return time.Duration(s.TimeoutMs) * time.Millisecond
}

// Interval is how often wait_for_text reads the tree, or zero for the
// runner's default.
func (s Step) Interval() time.Duration {
	if s.IntervalMs <= 0 {
		return 0
	}
	return time.Duration(s.IntervalMs) * time.Millisecond
}

// Describe renders a step in one line, without its text payload.
func (s Step) Describe() string {
	switch s.Op {
	case OpTap:
		return fmt.Sprintf("tap %d %d", s.X, s.Y)
	case OpSwipe:
		return fmt.Sprintf("swipe %d %d %d %d %dms", s.X, s.Y, s.X2, s.Y2, s.DurationMs)
	case OpType:
		return fmt.Sprintf("type %d character(s)", len([]rune(s.Text)))
	case OpWaitForText:
		return fmt.Sprintf("wait_for_text %q", s.Text)
	case OpShell:
		return "shell " + s.Command
	case OpScreenshot:
		if s.Path != "" {
			return "screenshot " + s.Path
		}
		return "screenshot"
	default:
		return s.Op
	}
}

// Validate checks that a step is complete and its numbers make sense.
func (s Step) Validate() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("step %s: %s", s.Op, fmt.Sprintf(format, args...))
	}
	if s.X < 0 || s.Y < 0 || s.X2 < 0 || s.Y2 < 0 {
		return bad("coordinates must not be negative")
	}
	if s.DurationMs < 0 {
		return bad("duration_ms must not be negative")
	}
	if s.TimeoutMs < 0 {
		return bad("timeout_ms must not be negative")
	}
	if s.IntervalMs < 0 {
		return bad("interval_ms must not be negative")
	}
	switch s.Op {
	case OpTap:
		// A tap at 0,0 is valid, so there is nothing else to require.
	case OpSwipe:
		if s.DurationMs > 60000 {
			return bad("a swipe lasts at most a minute")
		}
	case OpType:
		if s.Text == "" {
			return bad("text is required")
		}
	case OpWaitForText:
		if s.Text == "" {
			return bad("text is required")
		}
	case OpShell:
		if strings.TrimSpace(s.Command) == "" {
			return bad("command is required")
		}
	case OpScreenshot:
		if strings.ContainsAny(s.Path, "\x00") {
			return bad("path contains a NUL byte")
		}
	case "":
		return errors.New("step has no op")
	default:
		return fmt.Errorf("unknown step op %q (want %s)", s.Op, strings.Join(Ops(), ", "))
	}
	return nil
}

// Macro is a named, repeatable scenario.
type Macro struct {
	Name        string    `json:"name"`
	Description string    `json:"description,omitempty"`
	Device      string    `json:"device,omitempty"`
	Repeat      int       `json:"repeat,omitempty"`
	CreatedAt   time.Time `json:"created_at,omitzero"`
	Steps       []Step    `json:"steps"`
}

// Validate checks the macro as a whole, including every step.
func (m Macro) Validate() error {
	if err := ValidateName(m.Name); err != nil {
		return err
	}
	if m.Repeat < 0 {
		return fmt.Errorf("macro %s: repeat must not be negative", m.Name)
	}
	if m.Repeat > MaxRepeat {
		return fmt.Errorf("macro %s: repeat %d is more than the limit of %d", m.Name, m.Repeat, MaxRepeat)
	}
	if len(m.Steps) == 0 {
		return fmt.Errorf("macro %s: it has no steps", m.Name)
	}
	for i, s := range m.Steps {
		if err := s.Validate(); err != nil {
			return fmt.Errorf("macro %s: step %d: %w", m.Name, i+1, err)
		}
	}
	return nil
}

// Repeats is the effective number of passes: at least one.
func (m Macro) Repeats() int {
	if m.Repeat <= 0 {
		return 1
	}
	return m.Repeat
}

// ValidateName checks a macro name: it becomes a file name, so it must be
// short, non-empty and free of separators and control characters.
func ValidateName(name string) error {
	trimmed := strings.TrimSpace(name)
	switch {
	case trimmed == "":
		return errors.New("macro name must not be empty")
	case trimmed != name:
		return fmt.Errorf("macro name %q has leading or trailing spaces", name)
	case len(name) > 64:
		return fmt.Errorf("macro name is %d bytes, the limit is 64", len(name))
	case name == "." || name == "..":
		return fmt.Errorf("macro name %q is not a file name", name)
	case strings.HasPrefix(name, "."):
		return fmt.Errorf("macro name %q must not start with a dot", name)
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == ' ' || r == '-' || r == '_' || r == '.':
		default:
			return fmt.Errorf("macro name %q may only hold letters, digits, spaces, '-', '_' and '.'", name)
		}
	}
	return nil
}

// ParseScriptStep reads one line of the recording language:
//
//	tap X Y
//	swipe X1 Y1 X2 Y2 [MS]
//	type TEXT
//	wait_for_text TEXT
//	shell COMMAND
//	screenshot [PATH]
//
// A line may end in "# ..." to set a step timeout, for example
// "tap 10 20 # timeout 5s". Empty lines and lines starting with # are
// skipped by ParseScript; an empty step means exactly that.
func ParseScriptStep(line string) (Step, bool, error) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return Step{}, false, nil
	}
	var comment string
	if i := strings.Index(line, " #"); i >= 0 {
		comment = strings.TrimSpace(line[i+2:])
		line = strings.TrimSpace(line[:i])
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return Step{}, false, nil
	}
	op := strings.ToLower(fields[0])
	rest := strings.TrimSpace(line[len(fields[0]):])
	step := Step{Op: op}
	nums := func(want int) ([]int, error) {
		parts := strings.Fields(rest)
		if len(parts) != want {
			return nil, fmt.Errorf("%s wants %d number(s), got %d", op, want, len(parts))
		}
		out := make([]int, want)
		for i, p := range parts {
			n, err := parseInt(p)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", op, err)
			}
			out[i] = n
		}
		return out, nil
	}
	switch op {
	case OpTap:
		xy, err := nums(2)
		if err != nil {
			return Step{}, false, err
		}
		step.X, step.Y = xy[0], xy[1]
	case OpSwipe:
		parts := strings.Fields(rest)
		if len(parts) != 4 && len(parts) != 5 {
			return Step{}, false, fmt.Errorf("swipe wants X1 Y1 X2 Y2 [MS]")
		}
		ms := 300
		if len(parts) == 5 {
			n, err := parseInt(parts[4])
			if err != nil {
				return Step{}, false, fmt.Errorf("swipe: %w", err)
			}
			ms = n
		}
		nums := make([]int, 4)
		for i := range nums {
			n, err := parseInt(parts[i])
			if err != nil {
				return Step{}, false, fmt.Errorf("swipe: %w", err)
			}
			nums[i] = n
		}
		step.X, step.Y, step.X2, step.Y2, step.DurationMs = nums[0], nums[1], nums[2], nums[3], ms
	case OpType:
		step.Text = unquoteScript(rest)
	case OpWaitForText:
		step.Text = unquoteScript(rest)
	case OpShell:
		step.Command = rest
	case OpScreenshot:
		step.Path = unquoteScript(rest)
	default:
		return Step{}, false, fmt.Errorf("unknown op %q (want %s)", op, strings.Join(Ops(), ", "))
	}
	if err := step.Validate(); err != nil {
		return Step{}, false, err
	}
	if comment != "" {
		if err := applyScriptComment(&step, comment); err != nil {
			return Step{}, false, err
		}
	}
	return step, true, nil
}

// applyScriptComment reads the options that may follow " #" on a script line:
// "timeout 5s" and "interval 200ms".
func applyScriptComment(step *Step, comment string) error {
	fields := strings.Fields(comment)
	for i := 0; i+1 < len(fields); i += 2 {
		key, value := strings.ToLower(fields[i]), fields[i+1]
		d, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("%s: %q is not a duration", key, value)
		}
		if d < 0 {
			return fmt.Errorf("%s must not be negative", key)
		}
		switch key {
		case "timeout":
			step.TimeoutMs = int(d / time.Millisecond)
		case "interval":
			step.IntervalMs = int(d / time.Millisecond)
		default:
			return fmt.Errorf("unknown option %q (want timeout or interval)", key)
		}
	}
	if len(fields)%2 != 0 {
		return fmt.Errorf("option %q has no value", fields[len(fields)-1])
	}
	return nil
}

// unquoteScript strips one pair of matching quotes and keeps everything else.
func unquoteScript(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

// parseInt reads a plain decimal integer, refusing signs and spaces so a
// mistyped coordinate is an error, not a surprise.
func parseInt(s string) (int, error) {
	if s == "" {
		return 0, errors.New("empty number")
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("%q is not a non-negative number", s)
		}
		n = n*10 + int(r-'0')
		if n > 1<<30 {
			return 0, fmt.Errorf("%q is too large", s)
		}
	}
	return n, nil
}

// ParseScript reads the whole recording language, skipping blank lines and
// comments.
func ParseScript(text string) ([]Step, error) {
	var steps []Step
	for i, line := range strings.Split(text, "\n") {
		step, ok, err := ParseScriptStep(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		if ok {
			steps = append(steps, step)
		}
	}
	return steps, nil
}
