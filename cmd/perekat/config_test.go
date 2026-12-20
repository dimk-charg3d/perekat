package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func configEnvFor(t *testing.T) (configEnv, string) {
	t.Helper()
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	return configEnv{Dir: dir, Stdout: &out, Stderr: &errOut}, dir
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestConfigExportMasksSecrets(t *testing.T) {
	env, dir := configEnvFor(t)
	writeFile(t, filepath.Join(dir, "modules.json"), `{"version":2,"modules":{"agent":{"token":"s3cret","intervalSeconds":30}}}`)

	if err := runConfig(env, []string{"export"}); err != nil {
		t.Fatal(err)
	}
	out := env.Stdout.(*bytes.Buffer).String()
	if strings.Contains(out, "s3cret") {
		t.Fatalf("export leaked a secret:\n%s", out)
	}
	if !strings.Contains(out, "[redacted]") || !strings.Contains(out, "intervalSeconds") {
		t.Fatalf("export = %s", out)
	}

	env.Stdout.(*bytes.Buffer).Reset()
	if err := runConfig(env, []string{"export", "--no-mask"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(env.Stdout.(*bytes.Buffer).String(), "s3cret") {
		t.Fatal("--no-mask did not show the secret")
	}
}

func TestConfigExportMissingFile(t *testing.T) {
	env, _ := configEnvFor(t)
	err := runConfig(env, []string{"export"})
	if err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Fatalf("error = %v", err)
	}
}

func TestConfigImportRoundTrip(t *testing.T) {
	env, dir := configEnvFor(t)
	path := filepath.Join(dir, "modules.json")
	writeFile(t, path, `{"version":2,"modules":{"agent":{"token":"s3cret","intervalSeconds":30}}}`)

	if err := runConfig(env, []string{"export", "--no-mask", "-o", filepath.Join(dir, "backup.json")}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, `{"version":2,"modules":{"agent":{"token":"changed","intervalSeconds":1}}}`)

	if err := runConfig(env, []string{"import", filepath.Join(dir, "backup.json")}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "s3cret") || !strings.Contains(string(data), "30") {
		t.Fatalf("import did not restore the file:\n%s", data)
	}
	if out := env.Stdout.(*bytes.Buffer).String(); !strings.Contains(out, "merged") {
		t.Fatalf("import output = %q", out)
	}
}

func TestConfigImportRefusesGarbage(t *testing.T) {
	env, dir := configEnvFor(t)
	writeFile(t, filepath.Join(dir, "modules.json"), `{"version":2,"modules":{}}`)
	bad := filepath.Join(dir, "bad.json")
	writeFile(t, bad, `{"version":2,"modules":{"Bad_NS":{}}}`)

	err := runConfig(env, []string{"import", bad})
	if err == nil || !strings.Contains(err.Error(), "namespace") {
		t.Fatalf("error = %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "modules.json"))
	if strings.Contains(string(data), "Bad_NS") {
		t.Fatal("garbage was written")
	}
}

func TestConfigDiffCommand(t *testing.T) {
	env, dir := configEnvFor(t)
	writeFile(t, filepath.Join(dir, "modules.json"), `{"version":2,"modules":{"a":{"x":1,"gone":true,"token":"old"}}}`)
	other := filepath.Join(dir, "other.json")
	writeFile(t, other, `{"version":2,"modules":{"a":{"x":2,"token":"new","added":"y"}}}`)

	if err := runConfig(env, []string{"diff", other}); err != nil {
		t.Fatal(err)
	}
	out := env.Stdout.(*bytes.Buffer).String()
	for _, want := range []string{"~ modules.a.x", "- modules.a.gone", "+ modules.a.added"} {
		if !strings.Contains(out, want) {
			t.Fatalf("diff output %q does not contain %q", out, want)
		}
	}
	if strings.Contains(out, "old") || strings.Contains(out, "new") {
		t.Fatalf("diff leaked a secret:\n%s", out)
	}

	env.Stdout.(*bytes.Buffer).Reset()
	if err := runConfig(env, []string{"diff", "--no-mask", other}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(env.Stdout.(*bytes.Buffer).String(), "old") {
		t.Fatal("--no-mask did not show the secret")
	}
}

func TestConfigValidateCommand(t *testing.T) {
	env, dir := configEnvFor(t)
	path := filepath.Join(dir, "modules.json")
	writeFile(t, path, `{"version":2,"modules":{"battery":{"intervalSeconds":30}}}`)
	if err := runConfig(env, []string{"validate"}); err != nil {
		t.Fatal(err)
	}
	if out := env.Stdout.(*bytes.Buffer).String(); !strings.Contains(out, "valid") {
		t.Fatalf("validate output = %q", out)
	}

	writeFile(t, path, `{"version":2,"modules":{"Bad_NS":{}}}`)
	err := runConfig(env, []string{"validate"})
	if err == nil || !strings.Contains(err.Error(), "namespace") {
		t.Fatalf("error = %v", err)
	}

	policy := filepath.Join(dir, "policy.json")
	writeFile(t, policy, `{"profile":"read-only","roots":["/tmp"]}`)
	if err := runConfig(env, []string{"validate", policy}); err != nil {
		t.Fatalf("a policy file was rejected: %v", err)
	}
}
