package macros

import (
	"strings"
	"testing"
)

func TestParseScript(t *testing.T) {
	script := `
# a comment
tap 120 340
swipe 10 900 10 200 300
type hello world
wait_for_text "Ready" # timeout 2s interval 50ms
shell settings get global airplane_mode_on
screenshot after-tap.png
`
	steps, err := ParseScript(script)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 6 {
		t.Fatalf("got %d steps: %+v", len(steps), steps)
	}
	if s := steps[0]; s.Op != OpTap || s.X != 120 || s.Y != 340 {
		t.Errorf("tap = %+v", s)
	}
	if s := steps[1]; s.Op != OpSwipe || s.X != 10 || s.Y != 900 || s.X2 != 10 || s.Y2 != 200 || s.DurationMs != 300 {
		t.Errorf("swipe = %+v", s)
	}
	if s := steps[2]; s.Op != OpType || s.Text != "hello world" {
		t.Errorf("type = %+v", s)
	}
	if s := steps[3]; s.Op != OpWaitForText || s.Text != "Ready" || s.TimeoutMs != 2000 || s.IntervalMs != 50 {
		t.Errorf("wait_for_text = %+v", s)
	}
	if s := steps[4]; s.Op != OpShell || s.Command != "settings get global airplane_mode_on" {
		t.Errorf("shell = %+v", s)
	}
	if s := steps[5]; s.Op != OpScreenshot || s.Path != "after-tap.png" {
		t.Errorf("screenshot = %+v", s)
	}
}

func TestParseScriptErrors(t *testing.T) {
	cases := []string{
		"tap 1",
		"tap 1 x",
		"tap -1 2",
		"swipe 1 2 3",
		"type",
		"wait_for_text",
		"shell",
		"dance 1 2",
		"tap 1 2 # timeout soon",
		"tap 1 2 # wobble 5s",
	}
	for _, line := range cases {
		if _, err := ParseScript(line); err == nil {
			t.Errorf("%q: want an error", line)
		}
	}
}

func TestStepValidate(t *testing.T) {
	valid := []Step{
		{Op: OpTap, X: 0, Y: 0},
		{Op: OpSwipe, X: 1, Y: 2, X2: 3, Y2: 4, DurationMs: 100},
		{Op: OpType, Text: "hi"},
		{Op: OpWaitForText, Text: "OK"},
		{Op: OpShell, Command: "true"},
		{Op: OpScreenshot},
		{Op: OpScreenshot, Path: "/tmp/x.png"},
	}
	for _, s := range valid {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
	invalid := []Step{
		{},
		{Op: "jump"},
		{Op: OpTap, X: -1},
		{Op: OpSwipe, DurationMs: 60001},
		{Op: OpType},
		{Op: OpWaitForText},
		{Op: OpShell, Command: "  "},
		{Op: OpTap, TimeoutMs: -5},
	}
	for _, s := range invalid {
		if err := s.Validate(); err == nil {
			t.Errorf("%+v: want an error", s)
		}
	}
}

func TestValidateName(t *testing.T) {
	for _, name := range []string{"login", "Login flow", "a.b_c-1", strings.Repeat("a", 64)} {
		if err := ValidateName(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"", " lead", "trail ", ".hidden", "..", "a/b", `a\b`, "a:b", strings.Repeat("a", 65), "nul\x00"} {
		if err := ValidateName(name); err == nil {
			t.Errorf("%q: want an error", name)
		}
	}
}

func TestMacroValidate(t *testing.T) {
	good := Macro{Name: "ok", Steps: []Step{{Op: OpTap, X: 1, Y: 2}}}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []Macro{
		{Name: "", Steps: good.Steps},
		{Name: "none"},
		{Name: "neg", Repeat: -1, Steps: good.Steps},
		{Name: "many", Repeat: MaxRepeat + 1, Steps: good.Steps},
		{Name: "broken", Steps: []Step{{Op: "jump"}}},
	}
	for _, m := range bad {
		if err := m.Validate(); err == nil {
			t.Errorf("%+v: want an error", m)
		}
	}
	if got := (Macro{}).Repeats(); got != 1 {
		t.Errorf("Repeats of zero = %d, want 1", got)
	}
}
