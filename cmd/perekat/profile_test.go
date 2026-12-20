package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func profileEnvFor(t *testing.T) (profileEnv, string) {
	t.Helper()
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	return profileEnv{Dir: dir, Stdout: &out, Stderr: &errOut}, dir
}

func TestProfileListAndShow(t *testing.T) {
	env, _ := profileEnvFor(t)
	if err := runProfile(env, []string{"list"}); err != nil {
		t.Fatal(err)
	}
	list := env.Stdout.(*bytes.Buffer).String()
	for _, name := range []string{"read-only", "interactive", "trusted-home", "ci-headless"} {
		if !strings.Contains(list, name) {
			t.Fatalf("list %q does not contain %q", list, name)
		}
	}

	env.Stdout.(*bytes.Buffer).Reset()
	if err := runProfile(env, []string{"show", "trusted-home"}); err != nil {
		t.Fatal(err)
	}
	shown := env.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(shown, "${HOME}") || !strings.Contains(shown, "agent_policy.json") || !strings.Contains(shown, "modules.json") {
		t.Fatalf("show = %s", shown)
	}

	env.Stdout.(*bytes.Buffer).Reset()
	if err := runProfile(env, []string{"show", "nope"}); err == nil {
		t.Fatal("an unknown profile was shown")
	}
}

func TestProfileApplyCommand(t *testing.T) {
	env, dir := profileEnvFor(t)
	if err := runProfile(env, []string{"apply", "--dir", dir, "--home", "/h", "--cwd", "/w", "trusted-home"}); err != nil {
		t.Fatal(err)
	}
	out := env.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(out, "written") {
		t.Fatalf("apply output = %q", out)
	}
	for _, name := range []string{"modules.json", "agent_policy.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s was not written: %v", name, err)
		}
	}

	env.Stdout.(*bytes.Buffer).Reset()
	if err := runProfile(env, []string{"apply", "--dir", dir, "--home", "/h", "--cwd", "/w", "trusted-home"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(env.Stdout.(*bytes.Buffer).String(), "unchanged") {
		t.Fatalf("second apply = %q", env.Stdout.(*bytes.Buffer).String())
	}

	env.Stdout.(*bytes.Buffer).Reset()
	if err := runProfile(env, []string{"apply", "--dir", filepath.Join(dir, "new"), "--dry-run", "read-only"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new", "modules.json")); !os.IsNotExist(err) {
		t.Fatal("a dry run wrote a file")
	}
}

func TestProfileApplyJSON(t *testing.T) {
	env, dir := profileEnvFor(t)
	if err := runProfile(env, []string{"apply", "--dir", dir, "--json", "read-only"}); err != nil {
		t.Fatal(err)
	}
	out := env.Stdout.(*bytes.Buffer).String()
	if !strings.Contains(out, `"Profile": "read-only"`) && !strings.Contains(out, `"profile": "read-only"`) {
		t.Fatalf("json output = %s", out)
	}
}
