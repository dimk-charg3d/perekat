package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isolateHome points the config lookups at a throwaway home.
func isolateHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("APPDATA", filepath.Join(home, "appdata"))
	return home
}

func TestInstallJSONClient(t *testing.T) {
	isolateHome(t)
	res, err := Install("opencode", "/usr/bin/perekat", false)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Written || res.Path == "" {
		t.Fatalf("res = %+v", res)
	}
	data, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "/usr/bin/perekat") {
		t.Fatalf("config = %s", data)
	}
	var doc any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, data)
	}
	info, _ := os.Stat(res.Path)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}

	// Installing again with a different binary updates in place and keeps a
	// backup of the old file.
	res2, err := Install("opencode", "/opt/other/perekat", false)
	if err != nil {
		t.Fatal(err)
	}
	if !res2.Written || res2.Backup == "" {
		t.Fatalf("second install = %+v", res2)
	}
	backup, err := os.ReadFile(res2.Backup)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(backup), "/usr/bin/perekat") {
		t.Fatalf("backup = %s", backup)
	}
	updated, _ := os.ReadFile(res2.Path)
	if !strings.Contains(string(updated), "/opt/other/perekat") || strings.Contains(string(updated), "/usr/bin/perekat") {
		t.Fatalf("updated = %s", updated)
	}

	// The same content again is a no-op.
	res3, err := Install("opencode", "/opt/other/perekat", false)
	if err != nil {
		t.Fatal(err)
	}
	if res3.Written {
		t.Fatal("an unchanged config was rewritten")
	}
}

func TestInstallDryRunWritesNothing(t *testing.T) {
	isolateHome(t)
	res, err := Install("cursor", "/usr/bin/perekat", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Written {
		t.Fatal("dry run wrote")
	}
	if !strings.Contains(res.Content, "/usr/bin/perekat") {
		t.Fatalf("content = %s", res.Content)
	}
	if _, err := os.Stat(res.Path); !os.IsNotExist(err) {
		t.Fatalf("dry run created %s", res.Path)
	}
}

func TestInstallMergesExistingJSON(t *testing.T) {
	isolateHome(t)
	path, err := ConfigPath("claude-desktop")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"mcpServers":{"other":{"command":"/bin/other"}},"theme":"dark"}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install("claude-desktop", "/usr/bin/perekat", false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	servers := doc["mcpServers"].(map[string]any)
	if _, ok := servers["other"]; !ok {
		t.Fatalf("the existing server was lost: %s", data)
	}
	if _, ok := servers["perekat"]; !ok {
		t.Fatalf("perekat was not added: %s", data)
	}
	if doc["theme"] != "dark" {
		t.Fatalf("other settings were lost: %s", data)
	}
}

func TestInstallRejectsBrokenJSON(t *testing.T) {
	isolateHome(t)
	path, _ := ConfigPath("zed")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte("{not json"), 0o600)
	if _, err := Install("zed", "/usr/bin/perekat", false); err == nil {
		t.Fatal("a broken config was overwritten")
	}
}

func TestInstallCodexTOML(t *testing.T) {
	isolateHome(t)
	path, _ := ConfigPath("codex")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte("[other]\nkey = 1\n\n[mcp_servers.perekat]\ncommand = \"/old\"\n\n[after]\nx = 2\n"), 0o600)
	if _, err := Install("codex", "/usr/bin/perekat", false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	s := string(data)
	if strings.Contains(s, "/old") || !strings.Contains(s, "/usr/bin/perekat") {
		t.Fatalf("toml = %s", s)
	}
	if !strings.Contains(s, "[other]") || !strings.Contains(s, "[after]") {
		t.Fatalf("other tables were lost: %s", s)
	}
	if strings.Count(s, "[mcp_servers.perekat]") != 1 {
		t.Fatalf("duplicate table: %s", s)
	}
}

func TestInstallJetBrainsHasNoFile(t *testing.T) {
	isolateHome(t)
	if _, err := Install("jetbrains", "/usr/bin/perekat", false); err == nil {
		t.Fatal("JetBrains install succeeded without a config path")
	}
}

func TestInstallUnknownClient(t *testing.T) {
	isolateHome(t)
	if _, err := Install("nope", "/usr/bin/perekat", false); err == nil {
		t.Fatal("an unknown client was accepted")
	}
}

func TestConfigPathForEveryClient(t *testing.T) {
	isolateHome(t)
	for _, client := range Clients() {
		path, err := ConfigPath(client)
		if client == "jetbrains" {
			if err == nil {
				t.Error("jetbrains should have no path")
			}
			continue
		}
		if err != nil || path == "" {
			t.Errorf("%s: path %q, err %v", client, path, err)
		}
	}
}
