package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	doctorcheck "github.com/charg3d/perekat/internal/doctor"
	"github.com/charg3d/perekat/internal/llm"
	"github.com/charg3d/perekat/internal/mcp"
)

// fakeDoctorEnv is a quiet machine: no commands run, no devices, no network.
func fakeDoctorEnv(t *testing.T) *doctorcheck.Env {
	t.Helper()
	home := t.TempDir()
	return &doctorcheck.Env{
		ConfigDir: home,
		HomeDir:   home,
		Version:   "1.0.0",
		Getenv:    func(string) string { return "" },
		LookPath:  func(string) (string, error) { return "", exec.ErrNotFound },
		Run: func(context.Context, string, ...string) ([]byte, error) {
			return nil, errors.New("no command expected")
		},
		FreeSpace:  func(string) (uint64, error) { return 10 << 30, nil },
		Dial:       func(context.Context, string, string) (net.Conn, error) { return nil, os.ErrNotExist },
		LocalIPs:   func() []net.IP { return []net.IP{net.ParseIP("192.168.1.2")} },
		Now:        time.Now,
		Executable: func() (string, error) { return "/usr/bin/perekat", nil },
		DiscoverLLM: func(context.Context) []llm.Endpoint {
			return []llm.Endpoint{{BaseURL: "http://127.0.0.1:11434"}}
		},
		MCPConfigPath: func(string) (string, error) { return "", errors.New("not configured") },
		InstallMCP: func(string, string, bool) (mcp.InstallResult, error) {
			return mcp.InstallResult{}, errors.New("no install expected")
		},
	}
}

func TestDoctorCommandJSON(t *testing.T) {
	env := fakeDoctorEnv(t)
	old := doctorEnv
	doctorEnv = func() *doctorcheck.Env { return env }
	defer func() { doctorEnv = old }()

	out := captureStdout(t, func() {
		if err := doctorCommand([]string{"--json", "--check", "shares"}); err != nil {
			t.Error(err)
		}
	})
	var doc struct {
		Checks []struct {
			ID      string `json:"id"`
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"checks"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("--json output is not JSON: %v\n%s", err, out)
	}
	if len(doc.Checks) != 1 || doc.Checks[0].ID != "shares" || doc.Checks[0].Status != "warn" {
		t.Fatalf("--json check = %+v", doc.Checks)
	}
}

func TestDoctorCommandFix(t *testing.T) {
	env := fakeDoctorEnv(t)
	old := doctorEnv
	doctorEnv = func() *doctorcheck.Env { return env }
	defer func() { doctorEnv = old }()

	captureStdout(t, func() {
		if err := doctorCommand([]string{"--fix", "--check", "shares"}); err != nil {
			t.Error(err)
		}
	})
	if _, err := os.Stat(env.HomeDir + "/Перекат"); err != nil {
		t.Fatalf("--fix did not create the share root: %v", err)
	}
}

func TestDoctorCommandListAndUnknown(t *testing.T) {
	out := captureStdout(t, func() {
		if err := doctorCommand([]string{"--list"}); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(out, "adb") || !strings.Contains(out, "mcp-config") {
		t.Fatalf("--list output = %q", out)
	}
	if err := doctorCommand([]string{"--check", "nope"}); err == nil {
		t.Fatal("unknown check did not fail")
	}
}
