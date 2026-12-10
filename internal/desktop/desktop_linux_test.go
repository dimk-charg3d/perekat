//go:build linux && !phone

package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShell(t *testing.T) {
	cmd := Shell("echo hello")
	if got := strings.Join(cmd.Args, " "); got != "sh -c echo hello" {
		t.Fatalf("Args = %q", got)
	}
}

func TestRoots(t *testing.T) {
	if got := Roots(); got != nil {
		t.Fatalf("Roots() = %v, want nil on Linux", got)
	}
}

func TestDownloadsDir(t *testing.T) {
	if got := DownloadsDir(); got == "" {
		t.Fatal("DownloadsDir() is empty")
	}
}

func TestFileExists(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !fileExists(file) {
		t.Fatal("fileExists() = false for an existing file")
	}
	if fileExists(filepath.Join(dir, "missing")) {
		t.Fatal("fileExists() = true for a missing file")
	}
}

func TestStartCommand(t *testing.T) {
	if got := startCommand(); got == "" {
		t.Fatal("startCommand() is empty")
	}
}

func TestAutostart(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	if Autostart() {
		t.Fatal("Autostart() = true before anything was written")
	}
	if !CanAutostart {
		t.Fatal("CanAutostart = false on Linux")
	}
	if err := SetAutostart(true); err != nil {
		t.Fatalf("SetAutostart(true): %v", err)
	}
	if !Autostart() {
		t.Fatal("Autostart() = false after SetAutostart(true)")
	}
	data, err := os.ReadFile(autostartFile())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[Desktop Entry]") || !strings.Contains(string(data), "Exec=") {
		t.Fatalf("autostart entry = %q", data)
	}
	if err := SetAutostart(false); err != nil {
		t.Fatalf("SetAutostart(false): %v", err)
	}
	if Autostart() {
		t.Fatal("Autostart() = true after SetAutostart(false)")
	}
	// Removing an entry that is already gone is not an error.
	if err := SetAutostart(false); err != nil {
		t.Fatalf("second SetAutostart(false): %v", err)
	}
}

func TestSetSendMenuWithoutTargets(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)

	file := filepath.Join(data, "kio", "servicemenus", "perekat.desktop")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("[Desktop Entry]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	SetSendMenu(nil)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("service menu still exists: %v", err)
	}
}

func TestBattery(t *testing.T) {
	charge, _, ok := Battery()
	if ok && (charge < 0 || charge > 100) {
		t.Fatalf("Battery() charge = %d, out of range", charge)
	}
}
