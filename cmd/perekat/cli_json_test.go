package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestVersionJSON(t *testing.T) {
	out := captureStdout(t, func() {
		if err := versionCommand([]string{"--json"}); err != nil {
			t.Fatal(err)
		}
	})
	doc := decodeEnvelope(t, []byte(out))
	if doc["command"] != "version" {
		t.Fatalf("command = %v", doc["command"])
	}
	data := doc["data"].(map[string]any)
	if data["name"] != "perekat" || data["version"] == "" {
		t.Fatalf("data = %v", data)
	}
}

func TestConfigJSON(t *testing.T) {
	env, dir := configEnvFor(t)
	path := filepath.Join(dir, "modules.json")
	writeFile(t, path, `{"version":2,"modules":{"agent":{"token":"s3cret","intervalSeconds":30}}}`)
	out := env.Stdout.(*bytes.Buffer)

	if err := runConfig(env, []string{"export", "--json"}); err != nil {
		t.Fatal(err)
	}
	doc := decodeEnvelope(t, out.Bytes())
	if doc["command"] != "config export" {
		t.Fatalf("command = %v", doc["command"])
	}
	if bytes.Contains(out.Bytes(), []byte("s3cret")) {
		t.Fatal("the JSON export leaked a secret")
	}

	out.Reset()
	if err := runConfig(env, []string{"validate", "--json"}); err != nil {
		t.Fatal(err)
	}
	doc = decodeEnvelope(t, out.Bytes())
	if data := doc["data"].(map[string]any); data["valid"] != true {
		t.Fatalf("validate data = %v", data)
	}

	out.Reset()
	if err := runConfig(env, []string{"diff", "--json", path, path}); err != nil {
		t.Fatal(err)
	}
	doc = decodeEnvelope(t, out.Bytes())
	if data := doc["data"].(map[string]any); data["same"] != true {
		t.Fatalf("diff data = %v", data)
	}
}

func TestConfigValidateJSONError(t *testing.T) {
	env, dir := configEnvFor(t)
	writeFile(t, filepath.Join(dir, "modules.json"), `{not json`)
	out := env.Stdout.(*bytes.Buffer)
	if err := runConfig(env, []string{"validate", "--json"}); err == nil {
		t.Fatal("invalid JSON was accepted")
	}
	doc := decodeEnvelope(t, out.Bytes())
	if doc["error"] == nil {
		t.Fatalf("no error in the document: %v", doc)
	}
	if data := doc["data"].(map[string]any); data["valid"] != false {
		t.Fatalf("data = %v", data)
	}
}

func TestProfileListJSON(t *testing.T) {
	var out bytes.Buffer
	env := profileEnv{Dir: t.TempDir(), Stdout: &out}
	if err := runProfile(env, []string{"list", "--json"}); err != nil {
		t.Fatal(err)
	}
	doc := decodeEnvelope(t, out.Bytes())
	if doc["command"] != "profile list" {
		t.Fatalf("command = %v", doc["command"])
	}
	list, ok := doc["data"].([]any)
	if !ok || len(list) == 0 {
		t.Fatalf("data = %v", doc["data"])
	}
}

func TestDoctorListJSON(t *testing.T) {
	out := captureStdout(t, func() {
		if err := doctorCommand([]string{"--list", "--json"}); err != nil {
			t.Fatal(err)
		}
	})
	doc := decodeEnvelope(t, []byte(out))
	if doc["command"] != "doctor list" {
		t.Fatalf("command = %v", doc["command"])
	}
	if ids, ok := doc["data"].([]any); !ok || len(ids) == 0 {
		t.Fatalf("data = %v", doc["data"])
	}
}

func TestMacroRecordJSON(t *testing.T) {
	dir := t.TempDir()
	steps := filepath.Join(dir, "steps.txt")
	if err := os.WriteFile(steps, []byte("tap 1 2\ntype hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		if err := macroRecord([]string{"demo", "--dir", dir, "--from", steps, "--json"}); err != nil {
			t.Fatal(err)
		}
	})
	doc := decodeEnvelope(t, []byte(out))
	if doc["command"] != "macro record" {
		t.Fatalf("command = %v", doc["command"])
	}
	data := doc["data"].(map[string]any)
	if data["name"] != "demo" || len(data["steps"].([]any)) != 2 {
		t.Fatalf("data = %v", data)
	}
}

func TestGestureJSONErrorIsInTheDocument(t *testing.T) {
	out := captureStdout(t, func() {
		if err := gestureJSONCommand([]string{"phone", "nope", "--json"}); err == nil {
			t.Fatal("an unknown gesture succeeded")
		}
	})
	doc := decodeEnvelope(t, []byte(out))
	if doc["command"] != "gesture" || doc["error"] == nil {
		t.Fatalf("doc = %v", doc)
	}
}
