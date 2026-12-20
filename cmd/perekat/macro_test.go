package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadRecordSteps(t *testing.T) {
	in := strings.NewReader(`
# a comment
tap 10 20
type hello world
wait_for_text "Ready" # timeout 2s
done
tap 99 99
`)
	steps, err := readRecordSteps(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 3 {
		t.Fatalf("got %d steps: %+v", len(steps), steps)
	}
	if steps[2].TimeoutMs != 2000 {
		t.Errorf("timeout = %d", steps[2].TimeoutMs)
	}
	if _, err := readRecordSteps(strings.NewReader("tap 1\n")); err == nil {
		t.Error("want an error for a bad step")
	}
	if _, err := readRecordSteps(strings.NewReader("# nothing\n")); err == nil {
		t.Error("want an error for an empty recording")
	}
	if _, err := readRecordSteps(strings.NewReader("tap 1 # timeout soon\n")); err == nil {
		t.Error("want an error for a bad option")
	}
}

func TestMacroCommandRecordListExportImport(t *testing.T) {
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "macros")
	exportDir := filepath.Join(dir, "export")
	if err := os.MkdirAll(exportDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "script.txt")
	if err := os.WriteFile(script, []byte("tap 10 20\ntype hi\nshell getprop ro.product.model\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var err error
	captureStdout(t, func() {
		err = macroCommand([]string{"record", "demo", "--dir", storeDir, "--device", "tablet", "--from", script, "--repeat", "2"})
	})
	if err != nil {
		t.Fatal(err)
	}

	out := captureStdout(t, func() { err = macroCommand([]string{"list", "--dir", storeDir}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "demo") || !strings.Contains(out, "3 step(s)") || !strings.Contains(out, "tablet") {
		t.Errorf("list = %q", out)
	}

	// Recording again needs --force.
	if err := macroCommand([]string{"record", "demo", "--dir", storeDir, "--from", script}); err == nil {
		t.Error("want an error for an existing macro")
	}

	exported := filepath.Join(exportDir, "demo.yaml")
	captureStdout(t, func() {
		err = macroCommand([]string{"export", "demo", "--dir", storeDir, "--format", "yaml", "-o", exported})
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exported)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "op: tap") {
		t.Errorf("export = %s", data)
	}

	captureStdout(t, func() {
		err = macroCommand([]string{"import", exported, "--dir", storeDir, "--name", "copy"})
	})
	if err != nil {
		t.Fatal(err)
	}
	out = captureStdout(t, func() { err = macroCommand([]string{"list", "--dir", storeDir}) })
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"demo", "copy"} {
		if !strings.Contains(out, name) {
			t.Errorf("list %q does not hold %q", out, name)
		}
	}

	out = captureStdout(t, func() { err = macroCommand([]string{"run", "copy", "--dir", storeDir, "--dry-run"}) })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"tap 10 20", "type", "shell getprop", "repeat 2"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run %q does not hold %q", out, want)
		}
	}
}

func TestMacroRunNeedsADevice(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "s.txt")
	if err := os.WriteFile(script, []byte("tap 1 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := macroCommand([]string{"record", "nodev", "--dir", dir, "--from", script}); err != nil {
		t.Fatal(err)
	}
	if err := macroCommand([]string{"run", "nodev", "--dir", dir}); err == nil || !strings.Contains(err.Error(), "--device") {
		t.Errorf("err = %v", err)
	}
}

func TestMacroCommandUnknown(t *testing.T) {
	if err := macroCommand([]string{"wobble"}); err == nil {
		t.Error("want an error")
	}
	if err := macroCommand(nil); err == nil {
		t.Error("want an error")
	}
}
