package settings

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProfilesAreComplete(t *testing.T) {
	want := []string{"ci-headless", "interactive", "read-only", "trusted-home"}
	got := Profiles()
	if len(got) != len(want) {
		t.Fatalf("profiles = %d, want %d", len(got), len(want))
	}
	seen := map[string]bool{}
	for _, p := range got {
		seen[p.Name] = true
		if p.Description == "" || len(p.Files) == 0 {
			t.Fatalf("profile %q is incomplete: %+v", p.Name, p)
		}
		if err := ValidateProfileName(p.Name); err != nil {
			t.Fatalf("built-in profile %q is not valid: %v", p.Name, err)
		}
	}
	for _, name := range want {
		if !seen[name] {
			t.Fatalf("profile %q is missing", name)
		}
	}
	if _, ok := LookupProfile("nope"); ok {
		t.Fatal("LookupProfile found an unknown profile")
	}
	for _, bad := range []string{"", "Read-Only", "../evil", "two words"} {
		if err := ValidateProfileName(bad); err == nil {
			t.Fatalf("ValidateProfileName(%q) = nil", bad)
		}
	}
}

func TestApplyProfileKeepsOtherSettings(t *testing.T) {
	dir := t.TempDir()
	modules := filepath.Join(dir, "modules.json")
	if err := os.WriteFile(modules, []byte(`{
		"version": 2,
		"modules": {
			"battery": {"intervalSeconds": 15},
			"agent": {"profile": "read-only", "mine": true}
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(dir, "agent_policy.json")
	if err := os.WriteFile(policy, []byte(`{"profile":"read-only","roots":["/old"],"custom":"keep me"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	report, err := ApplyProfile("trusted-home", ApplyOptions{
		Dir: dir, Home: "/home/tester", CWD: "/work",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !report.Changed() {
		t.Fatal("the first apply reported no change")
	}

	cfg, err := LoadConfig(modules)
	if err != nil {
		t.Fatal(err)
	}
	modulesMap := cfg["modules"].(map[string]any)
	if canonical(cfg["version"]) != "2" {
		t.Fatalf("version = %#v", cfg["version"])
	}
	if canonical(modulesMap["battery"].(map[string]any)["intervalSeconds"]) != "15" {
		t.Fatalf("another namespace was lost: %#v", modulesMap)
	}
	agent := modulesMap["agent"].(map[string]any)
	if agent["profile"] != "workspace" || agent["mine"] != true {
		t.Fatalf("agent namespace = %#v", agent)
	}
	if canonical(agent["roots"]) != `["/home/tester"]` {
		t.Fatalf("roots = %#v", agent["roots"])
	}

	policyCfg, err := LoadConfig(policy)
	if err != nil {
		t.Fatal(err)
	}
	if policyCfg["profile"] != "workspace" || policyCfg["custom"] != "keep me" {
		t.Fatalf("policy = %#v", policyCfg)
	}

	before, _ := os.ReadFile(modules)
	again, err := ApplyProfile("trusted-home", ApplyOptions{Dir: dir, Home: "/home/tester", CWD: "/work"})
	if err != nil {
		t.Fatal(err)
	}
	if again.Changed() {
		t.Fatalf("a second apply changed something: %+v", again.Files)
	}
	after, _ := os.ReadFile(modules)
	if string(before) != string(after) {
		t.Fatal("a second apply rewrote the file")
	}
}

func TestApplyProfileDryRunCreatesNothing(t *testing.T) {
	dir := t.TempDir()
	report, err := ApplyProfile("ci-headless", ApplyOptions{Dir: dir, Home: "/h", CWD: "/w", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !report.Changed() {
		t.Fatal("dry run of a new profile reported no change")
	}
	for _, name := range []string{"modules.json", "agent_policy.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s was written during a dry run", name)
		}
	}
}

func TestApplyProfileMigratesLegacySettings(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "modules.json")
	if err := os.WriteFile(path, []byte(`{"battery":{"intervalSeconds":9}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyProfile("read-only", ApplyOptions{Dir: dir, Home: "/h"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if canonical(cfg["version"]) != "2" {
		t.Fatalf("legacy file was not migrated: %#v", cfg)
	}
	core := cfg["modules"].(map[string]any)["core"].(map[string]any)
	if canonical(core["battery"].(map[string]any)["intervalSeconds"]) != "9" {
		t.Fatalf("legacy values were lost: %#v", cfg)
	}
	if _, err := os.Stat(filepath.Join(dir, "settings.v1.json")); err != nil {
		t.Fatalf("no backup of the legacy file: %v", err)
	}
}

func TestApplyProfileErrors(t *testing.T) {
	dir := t.TempDir()
	if _, err := ApplyProfile("", ApplyOptions{Dir: dir}); err == nil {
		t.Fatal("an empty profile name was accepted")
	}
	if _, err := ApplyProfile("nope", ApplyOptions{Dir: dir}); err == nil {
		t.Fatal("an unknown profile was accepted")
	}
	if _, err := ApplyProfile("read-only", ApplyOptions{}); err == nil {
		t.Fatal("a missing directory was accepted")
	}
}
