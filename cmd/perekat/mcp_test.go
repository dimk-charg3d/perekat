package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/mcp"
)

// isolateMCPHome points the client config lookups at a throwaway home.
func isolateMCPHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APPDATA", filepath.Join(home, "appdata"))
	return home
}

func clientPath(t *testing.T, name string) string {
	t.Helper()
	spec, ok := lookupMCPClient(name)
	if !ok {
		t.Fatalf("unknown client %q", name)
	}
	path, err := spec.path()
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func writeConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readDoc(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s is not JSON: %v\n%s", path, err, data)
	}
	return doc
}

func TestInstallDryRunWritesNothing(t *testing.T) {
	isolateMCPHome(t)
	for _, name := range mcpClientNames {
		res, err := installMCPClient(name, "/usr/bin/perekat", true)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.Status != "dry-run" || res.Content == "" {
			t.Fatalf("%s: %+v", name, res)
		}
		if _, err := os.Stat(res.Path); !os.IsNotExist(err) {
			t.Fatalf("%s: dry run created %s", name, res.Path)
		}
	}
}

func TestInstallCursorMergesBacksUpAndIsIdempotent(t *testing.T) {
	isolateMCPHome(t)
	path := clientPath(t, "cursor")
	old := `{"mcpServers":{"other":{"command":"/bin/other"}},"theme":"dark"}`
	writeConfig(t, path, old)

	res, err := installMCPClient("cursor", "/usr/bin/perekat", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "written" || res.Backup != path+".bak" {
		t.Fatalf("res = %+v", res)
	}
	backup, err := os.ReadFile(res.Backup)
	if err != nil {
		t.Fatal(err)
	}
	if string(backup) != old {
		t.Fatalf("backup = %s", backup)
	}
	doc := readDoc(t, path)
	servers := doc["mcpServers"].(map[string]any)
	if _, ok := servers["other"]; !ok {
		t.Fatalf("the existing server was lost: %v", doc)
	}
	perekat := servers["perekat"].(map[string]any)
	if perekat["command"] != "/usr/bin/perekat" || perekat["type"] != "stdio" {
		t.Fatalf("perekat entry = %v", perekat)
	}
	if doc["theme"] != "dark" {
		t.Fatalf("other settings were lost: %v", doc)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}

	before, _ := os.ReadFile(path)
	res2, err := installMCPClient("cursor", "/usr/bin/perekat", false)
	if err != nil {
		t.Fatal(err)
	}
	if res2.Status != "unchanged" || res2.Backup != "" {
		t.Fatalf("second install = %+v", res2)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("an unchanged config was rewritten")
	}
}

func TestInstallUpdatesTheCommand(t *testing.T) {
	isolateMCPHome(t)
	if _, err := installMCPClient("claude-code", "/usr/bin/perekat", false); err != nil {
		t.Fatal(err)
	}
	res, err := installMCPClient("claude-code", "/opt/other/perekat", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "written" || res.Backup == "" {
		t.Fatalf("res = %+v", res)
	}
	doc := readDoc(t, res.Path)
	entry := doc["mcpServers"].(map[string]any)["perekat"].(map[string]any)
	if entry["command"] != "/opt/other/perekat" {
		t.Fatalf("entry = %v", entry)
	}
}

func TestInstallShapes(t *testing.T) {
	isolateMCPHome(t)

	// OpenCode: one command array under mcp.servers.
	res, err := installMCPClient("opencode", "/usr/bin/perekat", false)
	if err != nil {
		t.Fatal(err)
	}
	doc := readDoc(t, res.Path)
	entry := doc["mcp"].(map[string]any)["servers"].(map[string]any)["perekat"].(map[string]any)
	if entry["type"] != "local" {
		t.Fatalf("opencode entry = %v", entry)
	}
	command, ok := entry["command"].([]any)
	if !ok || len(command) != 2 || command[0] != "/usr/bin/perekat" || command[1] != "mcp" {
		t.Fatalf("opencode command = %v", entry["command"])
	}

	// VS Code: top-level servers with an explicit stdio type.
	res, err = installMCPClient("vscode", "/usr/bin/perekat", false)
	if err != nil {
		t.Fatal(err)
	}
	doc = readDoc(t, res.Path)
	entry = doc["servers"].(map[string]any)["perekat"].(map[string]any)
	if entry["type"] != "stdio" || entry["command"] != "/usr/bin/perekat" {
		t.Fatalf("vscode entry = %v", entry)
	}

	// Antigravity: mcpServers in ~/.gemini/config/mcp_config.json.
	home := os.Getenv("HOME")
	res, err = installMCPClient("antigravity", "/usr/bin/perekat", false)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".gemini", "config", "mcp_config.json"); res.Path != want {
		t.Fatalf("antigravity path = %s, want %s", res.Path, want)
	}
	doc = readDoc(t, res.Path)
	if _, ok := doc["mcpServers"].(map[string]any)["perekat"]; !ok {
		t.Fatalf("antigravity config = %v", doc)
	}
}

func TestInstallAliases(t *testing.T) {
	isolateMCPHome(t)
	for alias, want := range map[string]string{
		"claude": "claude-code", "vs-code": "vscode", "code": "vscode", "antigravity-ide": "antigravity",
	} {
		spec, ok := lookupMCPClient(alias)
		if !ok || spec.name != want {
			t.Errorf("%q = %q, %v; want %q", alias, spec.name, ok, want)
		}
	}
}

func TestInstallUnknownClient(t *testing.T) {
	isolateMCPHome(t)
	_, err := installMCPClient("zed", "/usr/bin/perekat", true)
	if err == nil {
		t.Fatal("an unknown client was accepted")
	}
	for _, part := range []string{"unknown client", "antigravity", "mcp config"} {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("error %q does not mention %q", err, part)
		}
	}
}

func TestInstallRejectsBrokenJSON(t *testing.T) {
	isolateMCPHome(t)
	path := clientPath(t, "cursor")
	writeConfig(t, path, "{not json")
	_, err := installMCPClient("cursor", "/usr/bin/perekat", false)
	if err == nil || !strings.Contains(err.Error(), "not valid JSON") {
		t.Fatalf("err = %v", err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "{not json" {
		t.Fatalf("a broken config was overwritten: %s", data)
	}
}

func TestInstallRefusesNonObjectSection(t *testing.T) {
	isolateMCPHome(t)
	path := clientPath(t, "cursor")
	writeConfig(t, path, `{"mcpServers":"oops"}`)
	_, err := installMCPClient("cursor", "/usr/bin/perekat", false)
	if err == nil || !strings.Contains(err.Error(), "not an object") {
		t.Fatalf("err = %v", err)
	}
	doc := readDoc(t, path)
	if doc["mcpServers"] != "oops" {
		t.Fatalf("the config changed: %v", doc)
	}
}

func TestInstallJSONOutput(t *testing.T) {
	isolateMCPHome(t)
	var out, errOut bytes.Buffer
	if err := mcpInstallTo([]string{"cursor", "--dry-run", "--json"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	var res mcpInstallResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out.String())
	}
	if res.Client != "cursor" || res.Status != "dry-run" || res.Content == "" {
		t.Fatalf("res = %+v", res)
	}
}

func TestInstallPositionalAndFlagClient(t *testing.T) {
	isolateMCPHome(t)
	var out, errOut bytes.Buffer
	if err := mcpInstallTo([]string{"--dry-run", "--client", "cursor"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "mcpServers") {
		t.Fatalf("out = %s", out.String())
	}
	if err := mcpInstallTo([]string{"cursor", "--client", "vscode"}, &out, &errOut); err == nil {
		t.Fatal("two different clients were accepted")
	}
}

// stubDaemon satisfies mcp.Daemon through the embedded interface; the
// handshake used here never calls a daemon method.
type stubDaemon struct{ mcp.Daemon }

// TestMCPStdioHelper is not a normal test: the self-check starts this same
// test binary as the MCP server, and this test then serves stdio.
func TestMCPStdioHelper(t *testing.T) {
	if os.Getenv("PEREKAT_TEST_MCP_HELPER") != "1" {
		t.Skip("helper process for the mcp self-check")
	}
	if err := mcp.New(stubDaemon{}).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// writeHelperConfig points a client at this test binary, which then speaks
// MCP over stdio in TestMCPStdioHelper.
func writeHelperConfig(t *testing.T, client string, extraArgs ...string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	spec, ok := lookupMCPClient(client)
	if !ok {
		t.Fatalf("unknown client %q", client)
	}
	path, err := spec.path()
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{"-test.run=^TestMCPStdioHelper$"}, extraArgs...)
	doc := map[string]any{}
	if err := setEntry(doc, spec.entryPath(), map[string]any{"command": exe, "args": args}); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeConfig(t, path, string(data)+"\n")
}

func TestMCPCheckPasses(t *testing.T) {
	isolateMCPHome(t)
	t.Setenv("PEREKAT_TEST_MCP_HELPER", "1")
	writeHelperConfig(t, "cursor")

	res := runMCPCheck(mcpCheckOptions{Client: "cursor", Timeout: 30 * time.Second})
	if !res.OK {
		t.Fatalf("checks = %+v, error = %s", res.Checks, res.Error)
	}
	if res.Server != "perekat" || res.Protocol == "" || res.Tools == 0 {
		t.Fatalf("res = %+v", res)
	}
}

func TestMCPCheckFindsAnyClient(t *testing.T) {
	isolateMCPHome(t)
	t.Setenv("PEREKAT_TEST_MCP_HELPER", "1")
	writeHelperConfig(t, "opencode")

	res := runMCPCheck(mcpCheckOptions{Timeout: 30 * time.Second})
	if !res.OK || res.Client != "opencode" {
		t.Fatalf("res = %+v", res)
	}
}

func TestMCPCheckJSONOutput(t *testing.T) {
	isolateMCPHome(t)
	t.Setenv("PEREKAT_TEST_MCP_HELPER", "1")
	writeHelperConfig(t, "cursor")

	var out, errOut bytes.Buffer
	if err := mcpSelfTestTo([]string{"cursor", "--json", "--timeout", "30s"}, &out, &errOut); err != nil {
		t.Fatalf("%v; output %s", err, out.String())
	}
	var res mcpCheckResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out.String())
	}
	if !res.OK || res.Tools == 0 || len(res.Checks) == 0 {
		t.Fatalf("res = %+v", res)
	}
}

func TestMCPCheckCatchesInvalidJSON(t *testing.T) {
	isolateMCPHome(t)
	writeConfig(t, clientPath(t, "cursor"), "{not json")

	res := runMCPCheck(mcpCheckOptions{Client: "cursor", Timeout: time.Second})
	if res.OK || !strings.Contains(res.Error, "not valid JSON") {
		t.Fatalf("res = %+v", res)
	}
}

func TestMCPCheckCatchesMissingBinary(t *testing.T) {
	isolateMCPHome(t)
	missing := filepath.Join(t.TempDir(), "no-perekat-here")
	doc := map[string]any{"mcpServers": map[string]any{"perekat": map[string]any{
		"command": missing, "args": []string{"mcp"},
	}}}
	data, _ := json.Marshal(doc)
	writeConfig(t, clientPath(t, "cursor"), string(data))

	res := runMCPCheck(mcpCheckOptions{Client: "cursor", Timeout: time.Second})
	if res.OK || !strings.Contains(res.Error, "binary") {
		t.Fatalf("res = %+v", res)
	}
}

func TestMCPCheckCatchesDeadServer(t *testing.T) {
	isolateMCPHome(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{"mcpServers": map[string]any{"perekat": map[string]any{
		"command": exe, "args": []string{"-test.run=^TestNoSuchTestExists$"},
	}}}
	data, _ := json.Marshal(doc)
	writeConfig(t, clientPath(t, "cursor"), string(data))

	res := runMCPCheck(mcpCheckOptions{Client: "cursor", Timeout: 30 * time.Second})
	if res.OK || !strings.Contains(res.Error, "initialize") {
		t.Fatalf("res = %+v", res)
	}
}

func TestMCPCheckWithoutConfig(t *testing.T) {
	isolateMCPHome(t)
	res := runMCPCheck(mcpCheckOptions{Timeout: time.Second})
	if res.OK || !strings.Contains(res.Error, "install") {
		t.Fatalf("res = %+v", res)
	}
}

func TestMCPCheckUnknownClient(t *testing.T) {
	isolateMCPHome(t)
	res := runMCPCheck(mcpCheckOptions{Client: "nope", Timeout: time.Second})
	if res.OK || !strings.Contains(res.Error, "unknown client") {
		t.Fatalf("res = %+v", res)
	}
}

func TestCommandFromMCPEntry(t *testing.T) {
	tests := []struct {
		name    string
		entry   any
		want    []string
		wantErr string
	}{
		{"command and args", map[string]any{"command": "/bin/p", "args": []any{"mcp"}}, []string{"/bin/p", "mcp"}, ""},
		{"command array", map[string]any{"command": []any{"/bin/p", "mcp"}}, []string{"/bin/p", "mcp"}, ""},
		{"remote", map[string]any{"url": "http://localhost:1/mcp"}, nil, "remote"},
		{"no command", map[string]any{}, nil, "no command"},
		{"bad args", map[string]any{"command": "/bin/p", "args": "mcp"}, nil, "not a list"},
		{"bad command", map[string]any{"command": 42}, nil, "not a string or a list"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := commandFromMCPEntry(tc.entry)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, "\x00") != strings.Join(tc.want, "\x00") {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
