package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The systemd unit is a packaging file, not code, but a broken one is only
// found when someone tries to start it. These checks keep the essentials.
func TestSystemdUnitTemplate(t *testing.T) {
	path := filepath.Join("..", "..", "packaging", "perekat.service")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	unit := string(data)
	for _, want := range []string{
		"[Unit]",
		"[Service]",
		"[Install]",
		"ExecStart=@BINDIR@/perekat daemon",
		"Restart=on-failure",
		"WantedBy=default.target",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("%s is missing %q", path, want)
		}
	}
	if strings.Contains(unit, "User=") {
		t.Error("a user unit must not set User=")
	}
}

func TestSystemdInstructionsExist(t *testing.T) {
	path := filepath.Join("..", "..", "docs", "systemd-user-service.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"systemctl --user enable", "perekat.service", "packaging/perekat.service"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("%s is missing %q", path, want)
		}
	}
}
