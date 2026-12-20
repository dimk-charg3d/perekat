package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/identity"
	"github.com/charg3d/perekat/internal/llm"
	"github.com/charg3d/perekat/internal/mcp"
)

// testEnv is a fake machine: real temporary directories, but every external
// command, dial and probe is under the test's control.
func testEnv(t *testing.T) *Env {
	t.Helper()
	home := t.TempDir()
	cfg := filepath.Join(home, ".config", "perekat")
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	return &Env{
		ConfigDir:  cfg,
		HomeDir:    home,
		RuntimeDir: filepath.Join(home, "run"),
		Version:    "1.2.3",
		Getenv:     func(string) string { return "" },
		LookPath:   func(string) (string, error) { return "", exec.ErrNotFound },
		Run: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return nil, fmt.Errorf("unexpected command: %s %v", name, args)
		},
		FreeSpace:    func(string) (uint64, error) { return 10 << 30, nil },
		Dial:         func(context.Context, string, string) (net.Conn, error) { return nil, syscall.ECONNREFUSED },
		CheckUDPPort: func(int) error { return nil },
		LocalIPs:     func() []net.IP { return []net.IP{net.ParseIP("192.168.1.10")} },
		Now:          func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) },
		Executable:   func() (string, error) { return "/usr/bin/perekat", nil },
		DiscoverLLM:  func(context.Context) []llm.Endpoint { return nil },
		MCPConfigPath: func(client string) (string, error) {
			return filepath.Join(home, "mcp", client+".json"), nil
		},
		InstallMCP: func(client, exe string, dry bool) (mcp.InstallResult, error) {
			return mcp.InstallResult{}, fmt.Errorf("unexpected install of %s", client)
		},
	}
}

// only runs one check and returns its entry.
func only(t *testing.T, id string, env *Env, fix bool) Check {
	t.Helper()
	report := Run(context.Background(), env, Options{Check: []string{id}, Fix: fix})
	if len(report.Checks) != 1 {
		t.Fatalf("check %s returned %d entries", id, len(report.Checks))
	}
	return report.Checks[0]
}

func wantStatus(t *testing.T, got Check, want Status) {
	t.Helper()
	if got.Status != want {
		t.Fatalf("%s: status %s, want %s (message %q, details %v)", got.ID, got.Status, want, got.Message, got.Details)
	}
}

func TestCheckADB(t *testing.T) {
	env := testEnv(t)
	env.LookPath = func(name string) (string, error) {
		if name == "adb" {
			return "/usr/bin/adb", nil
		}
		return "", exec.ErrNotFound
	}
	devices := func(out string) {
		env.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if name == "/usr/bin/adb" && strings.Join(args, " ") == "devices -l" {
				return []byte(out), nil
			}
			return nil, fmt.Errorf("unexpected command: %s %v", name, args)
		}
	}

	devices("List of devices attached\nemu1\tdevice product:sdk\n")
	wantStatus(t, only(t, "adb", env, false), StatusOK)

	devices("List of devices attached\nemu1\tunauthorized\n")
	got := only(t, "adb", env, false)
	wantStatus(t, got, StatusWarn)
	if got.Fix == "" {
		t.Fatal("unauthorized device has no fix command")
	}

	devices("List of devices attached\n")
	wantStatus(t, only(t, "adb", env, false), StatusWarn)

	env.LookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	got = only(t, "adb", env, false)
	wantStatus(t, got, StatusFail)
	if got.Fix == "" {
		t.Fatal("missing adb has no fix command")
	}
}

func TestCheckADBRepairsServer(t *testing.T) {
	env := testEnv(t)
	env.LookPath = func(string) (string, error) { return "/usr/bin/adb", nil }
	calls := 0
	env.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "devices -l":
			calls++
			if calls == 1 {
				return []byte("cannot connect to daemon"), errors.New("daemon not running")
			}
			return []byte("List of devices attached\nemu1\tdevice\n"), nil
		case "start-server":
			return nil, nil
		}
		return nil, fmt.Errorf("unexpected command: %s %v", name, args)
	}
	wantStatus(t, only(t, "adb", env, true), StatusFixed)
	wantStatus(t, only(t, "adb", env, true), StatusOK)
}

func TestCheckAndroidPermissions(t *testing.T) {
	env := testEnv(t)
	env.LookPath = func(string) (string, error) { return "/usr/bin/adb", nil }
	accessibility := "io.github.charg3d.perekat/.Accessibility"
	env.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		line := strings.Join(args, " ")
		switch {
		case line == "devices":
			return []byte("List of devices attached\nserial1\tdevice\n"), nil
		case strings.Contains(line, "pm list packages"):
			return []byte("package:io.github.charg3d.perekat\n"), nil
		case strings.Contains(line, "enabled_accessibility_services"):
			return []byte(accessibility + "\n"), nil
		case strings.Contains(line, "appops get"):
			return []byte("PROJECT_MEDIA: allow\n"), nil
		}
		return nil, fmt.Errorf("unexpected command: %s %v", name, args)
	}
	wantStatus(t, only(t, "android-permissions", env, false), StatusOK)

	accessibility = "null"
	wantStatus(t, only(t, "android-permissions", env, false), StatusWarn)
}

func TestCheckNetwork(t *testing.T) {
	env := testEnv(t)
	env.LocalIPs = func() []net.IP { return nil }
	wantStatus(t, only(t, "network", env, false), StatusFail)

	env = testEnv(t)
	env.CheckUDPPort = func(int) error { return errors.New("address already in use") }
	wantStatus(t, only(t, "network", env, false), StatusWarn)

	env.Dial = func(context.Context, string, string) (net.Conn, error) {
		a, b := net.Pipe()
		b.Close()
		return a, nil
	}
	wantStatus(t, only(t, "network", env, false), StatusOK)

	env = testEnv(t)
	wantStatus(t, only(t, "network", env, false), StatusOK)
}

func TestCheckFirewall(t *testing.T) {
	env := testEnv(t)
	env.LookPath = func(name string) (string, error) {
		if name == "ufw" {
			return "/usr/bin/ufw", nil
		}
		return "", exec.ErrNotFound
	}
	env.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return []byte("Status: active\n"), nil
	}
	got := only(t, "firewall", env, false)
	wantStatus(t, got, StatusWarn)
	if got.Fix == "" {
		t.Fatal("active firewall without a rule has no fix command")
	}
	// --fix must not run anything for a dangerous change.
	env.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if strings.Join(args, " ") != "status" {
			t.Fatalf("--fix ran %s %v", name, args)
		}
		return []byte("Status: active\n"), nil
	}
	wantStatus(t, only(t, "firewall", env, true), StatusWarn)

	env.Run = func(context.Context, string, ...string) ([]byte, error) {
		return []byte("Status: active\n1716/udp ALLOW Anywhere\n"), nil
	}
	wantStatus(t, only(t, "firewall", env, false), StatusOK)

	env.LookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	wantStatus(t, only(t, "firewall", env, false), StatusSkipped)
}

func TestCheckMDNS(t *testing.T) {
	env := testEnv(t)
	wantStatus(t, only(t, "mdns", env, false), StatusSkipped)

	env.LookPath = func(name string) (string, error) {
		switch name {
		case "avahi-daemon":
			return "/usr/bin/avahi-daemon", nil
		case "systemctl":
			return "/usr/bin/systemctl", nil
		}
		return "", exec.ErrNotFound
	}
	env.Run = func(context.Context, string, ...string) ([]byte, error) {
		return []byte("active\n"), nil
	}
	wantStatus(t, only(t, "mdns", env, false), StatusOK)

	env.Run = func(context.Context, string, ...string) ([]byte, error) {
		return []byte("inactive\n"), errors.New("exit 3")
	}
	got := only(t, "mdns", env, false)
	wantStatus(t, got, StatusWarn)
	if got.Fix == "" {
		t.Fatal("inactive avahi has no fix command")
	}
}

func TestCheckLLMPorts(t *testing.T) {
	env := testEnv(t)
	wantStatus(t, only(t, "llm-ports", env, false), StatusWarn)

	env.DiscoverLLM = func(context.Context) []llm.Endpoint {
		return []llm.Endpoint{{Kind: llm.KindOllama, BaseURL: "http://127.0.0.1:11434", Models: []string{"qwen"}}}
	}
	wantStatus(t, only(t, "llm-ports", env, false), StatusOK)
}

func TestCheckCertificates(t *testing.T) {
	env := testEnv(t)
	wantStatus(t, only(t, "certificates", env, false), StatusWarn)

	if _, err := identity.LoadOrCreateCert(env.ConfigDir, "device-1"); err != nil {
		t.Fatal(err)
	}
	env.Now = time.Now
	wantStatus(t, only(t, "certificates", env, false), StatusOK)

	if err := os.WriteFile(filepath.Join(env.ConfigDir, "key.pem"), []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := only(t, "certificates", env, false)
	wantStatus(t, got, StatusFail)
	if got.Fix == "" {
		t.Fatal("broken certificate has no fix command")
	}
}

func TestCheckShares(t *testing.T) {
	env := testEnv(t)
	wantStatus(t, only(t, "shares", env, false), StatusWarn)
	wantStatus(t, only(t, "shares", env, true), StatusFixed)
	wantStatus(t, only(t, "shares", env, true), StatusOK)

	root := filepath.Join(env.HomeDir, "Перекат")
	if err := os.Chmod(root, 0o500); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, only(t, "shares", env, false), StatusWarn)
	wantStatus(t, only(t, "shares", env, true), StatusFixed)
	wantStatus(t, only(t, "shares", env, true), StatusOK)
}

func TestCheckMCPConfig(t *testing.T) {
	env := testEnv(t)
	// Only one client is configured; the others have no file.
	env.MCPConfigPath = func(client string) (string, error) {
		if client != "opencode" {
			return "", errors.New("not configured")
		}
		return filepath.Join(env.HomeDir, "opencode.json"), nil
	}
	path := filepath.Join(env.HomeDir, "opencode.json")
	writeDoc := func(command []any) {
		doc := map[string]any{"mcp": map[string]any{"servers": map[string]any{
			"perekat": map[string]any{"type": "local", "command": command},
		}}}
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	writeDoc([]any{"/usr/bin/perekat", "mcp"})
	wantStatus(t, only(t, "mcp-config", env, false), StatusOK)

	env.InstallMCP = func(client, exe string, dry bool) (mcp.InstallResult, error) {
		writeDoc([]any{exe, "mcp"})
		return mcp.InstallResult{Client: client, Path: path, Written: !dry}, nil
	}
	writeDoc([]any{"/old/perekat", "mcp"})
	wantStatus(t, only(t, "mcp-config", env, false), StatusWarn)
	wantStatus(t, only(t, "mcp-config", env, true), StatusFixed)
	wantStatus(t, only(t, "mcp-config", env, true), StatusOK)

	env.InstallMCP = func(string, string, bool) (mcp.InstallResult, error) {
		t.Fatal("--fix must not rewrite an invalid JSON file")
		return mcp.InstallResult{}, nil
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, only(t, "mcp-config", env, true), StatusFail)
}

func TestCheckDiskSpace(t *testing.T) {
	env := testEnv(t)
	env.FreeSpace = func(string) (uint64, error) { return 50 << 20, nil }
	wantStatus(t, only(t, "disk-space", env, false), StatusFail)

	env.FreeSpace = func(string) (uint64, error) { return 500 << 20, nil }
	wantStatus(t, only(t, "disk-space", env, false), StatusWarn)

	env.FreeSpace = func(string) (uint64, error) { return 10 << 30, nil }
	wantStatus(t, only(t, "disk-space", env, false), StatusOK)
}

func TestCheckVersions(t *testing.T) {
	env := testEnv(t)
	wantStatus(t, only(t, "versions", env, false), StatusOK)

	env.Version = "dev"
	wantStatus(t, only(t, "versions", env, false), StatusWarn)

	env.Version = "1.2.3"
	env.LookPath = func(string) (string, error) { return "/usr/bin/adb", nil }
	env.Run = func(context.Context, string, ...string) ([]byte, error) {
		return []byte("Android Debug Bridge version 1.0.39\n"), nil
	}
	wantStatus(t, only(t, "versions", env, false), StatusWarn)
}

// fakeInfo is a FileInfo for the socket test, where a real socket file would
// be removed when its listener closes.
type fakeInfo struct {
	mode os.FileMode
	size int64
}

func (f fakeInfo) Name() string       { return "perekat.sock" }
func (f fakeInfo) Size() int64        { return f.size }
func (f fakeInfo) Mode() os.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeInfo) Sys() any           { return nil }

func TestCheckSocket(t *testing.T) {
	env := testEnv(t)
	wantStatus(t, only(t, "socket", env, false), StatusOK)

	removed := false
	env.Stat = func(string) (os.FileInfo, error) {
		if removed {
			return nil, os.ErrNotExist
		}
		return fakeInfo{mode: os.ModeSocket | 0o600}, nil
	}
	env.Dial = func(context.Context, string, string) (net.Conn, error) {
		return nil, syscall.ECONNREFUSED
	}
	env.Remove = func(string) error { removed = true; return nil }
	wantStatus(t, only(t, "socket", env, false), StatusWarn)
	wantStatus(t, only(t, "socket", env, true), StatusFixed)
	wantStatus(t, only(t, "socket", env, true), StatusOK)

	env = testEnv(t)
	env.Stat = func(string) (os.FileInfo, error) { return fakeInfo{mode: os.ModeSocket | 0o600}, nil }
	env.Dial = func(context.Context, string, string) (net.Conn, error) { return nil, os.ErrPermission }
	wantStatus(t, only(t, "socket", env, false), StatusFail)

	env = testEnv(t)
	env.RuntimeDir = ""
	env.ConfigDir = filepath.Join(env.HomeDir, strings.Repeat("long/", 30))
	wantStatus(t, only(t, "socket", env, false), StatusFail)
}

func TestCheckPermissions(t *testing.T) {
	env := testEnv(t)
	wantStatus(t, only(t, "permissions", env, false), StatusOK)

	token := filepath.Join(env.ConfigDir, "mcp-token")
	if err := os.WriteFile(token, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, only(t, "permissions", env, false), StatusWarn)
	wantStatus(t, only(t, "permissions", env, true), StatusFixed)
	wantStatus(t, only(t, "permissions", env, true), StatusOK)

	env = testEnv(t)
	env.ConfigDir = filepath.Join(env.HomeDir, "missing", "perekat")
	wantStatus(t, only(t, "permissions", env, false), StatusWarn)
	wantStatus(t, only(t, "permissions", env, true), StatusFixed)
	if info, err := os.Stat(env.ConfigDir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("config dir after fix: %v %v", info, err)
	}
}

func TestCheckSettings(t *testing.T) {
	env := testEnv(t)
	wantStatus(t, only(t, "settings", env, false), StatusOK)

	modules := filepath.Join(env.ConfigDir, "modules.json")
	if err := os.WriteFile(modules, []byte(`{"version":2,"modules":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, only(t, "settings", env, false), StatusOK)

	if err := os.WriteFile(modules, []byte(`{"modules":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, only(t, "settings", env, false), StatusWarn)

	if err := os.WriteFile(modules, []byte(`{broken`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := only(t, "settings", env, true)
	wantStatus(t, got, StatusFail)
	if got.Details["fixError"] != nil {
		t.Fatalf("--fix touched an invalid settings file: %v", got.Details)
	}
}

func TestCheckAgentPolicy(t *testing.T) {
	env := testEnv(t)
	wantStatus(t, only(t, "agent-policy", env, false), StatusOK)

	policy := filepath.Join(env.ConfigDir, "agent_policy.json")
	write := func(text string) {
		if err := os.WriteFile(policy, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{broken`)
	wantStatus(t, only(t, "agent-policy", env, false), StatusFail)

	write(`{"profile":"bogus"}`)
	wantStatus(t, only(t, "agent-policy", env, false), StatusFail)

	root := filepath.Join(env.HomeDir, "work")
	write(fmt.Sprintf(`{"profile":"workspace","roots":[%q]}`, root))
	wantStatus(t, only(t, "agent-policy", env, false), StatusWarn)
	wantStatus(t, only(t, "agent-policy", env, true), StatusFixed)
	wantStatus(t, only(t, "agent-policy", env, true), StatusOK)

	write(`{"profile":"read-only"}`)
	audit := filepath.Join(env.ConfigDir, "agent_audit.jsonl")
	if err := os.WriteFile(audit, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(audit, maxAuditSize+1); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, only(t, "agent-policy", env, false), StatusWarn)
}

func TestJSONSchema(t *testing.T) {
	env := testEnv(t)
	report := Run(context.Background(), env, Options{})

	var buf bytes.Buffer
	if err := WriteJSON(&buf, report); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Checks []struct {
			ID      string         `json:"id"`
			Status  string         `json:"status"`
			Message string         `json:"message"`
			Fix     string         `json:"fix"`
			Details map[string]any `json:"details"`
		} `json:"checks"`
		Summary map[string]int `json:"summary"`
	}
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("--json is not valid JSON: %v\n%s", err, buf.String())
	}
	if len(doc.Checks) != len(definitions) {
		t.Fatalf("%d checks in JSON, want %d", len(doc.Checks), len(definitions))
	}
	for _, c := range doc.Checks {
		if c.ID == "" || c.Status == "" || c.Message == "" {
			t.Errorf("incomplete check in JSON: %+v", c)
		}
		switch Status(c.Status) {
		case StatusOK, StatusWarn, StatusFail, StatusFixed, StatusSkipped:
		default:
			t.Errorf("unknown status %q", c.Status)
		}
	}
	if doc.Summary["total"] != len(definitions) {
		t.Errorf("summary total = %d", doc.Summary["total"])
	}
}

func TestRunFiltersAndIdempotence(t *testing.T) {
	env := testEnv(t)
	report := Run(context.Background(), env, Options{Check: []string{"shares", "network"}})
	if len(report.Checks) != 2 {
		t.Fatalf("filtered run returned %d checks", len(report.Checks))
	}
	// The report keeps registry order, whatever order the filter names.
	if report.Checks[0].ID != "network" || report.Checks[1].ID != "shares" {
		t.Fatalf("filtered run order = %v", report.Checks)
	}

	first := Run(context.Background(), env, Options{Check: []string{"shares"}, Fix: true})
	second := Run(context.Background(), env, Options{Check: []string{"shares"}, Fix: true})
	if first.Checks[0].Status != StatusFixed || second.Checks[0].Status != StatusOK {
		t.Fatalf("not idempotent: %s then %s", first.Checks[0].Status, second.Checks[0].Status)
	}
}
