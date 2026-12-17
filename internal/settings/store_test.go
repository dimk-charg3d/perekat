package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestRegisterGetSetSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "modules.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Register("battery", map[string]any{"enabled": true, "interval": 60}); err != nil {
		t.Fatal(err)
	}
	if err := s.Register("battery", nil); err == nil {
		t.Fatal("a namespace registered twice was accepted")
	}

	var enabled bool
	if ok, err := s.Get("battery", "enabled", &enabled); err != nil || !ok || !enabled {
		t.Fatalf("default get = %v, %v, %v", enabled, ok, err)
	}
	if err := s.Set("battery", "interval", 30); err != nil {
		t.Fatal(err)
	}
	var interval int
	if _, err := s.Get("battery", "interval", &interval); err != nil || interval != 30 {
		t.Fatalf("interval = %d, %v", interval, err)
	}
	snap := s.Snapshot("battery")
	if snap["interval"] != float64(30) && snap["interval"] != 30 {
		t.Fatalf("snapshot = %#v", snap)
	}

	if err := s.Set("nope", "x", 1); err == nil {
		t.Fatal("an unregistered namespace was accepted")
	}
	if err := s.Set("battery", "nope", 1); err == nil {
		t.Fatal("an unregistered key was accepted")
	}
}

func TestPersistsAcrossOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "modules.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Register("clipboard", map[string]any{"history": 0}); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("clipboard", "history", 42); err != nil {
		t.Fatal(err)
	}

	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := again.Register("clipboard", map[string]any{"history": 0}); err != nil {
		t.Fatal(err)
	}
	var history int
	if _, err := again.Get("clipboard", "history", &history); err != nil || history != 42 {
		t.Fatalf("history after reopen = %d, %v", history, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestMigratesFlatFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	old := []byte(`{"downloadDir":"/tmp/x","language":"en"}`)
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Register("core", map[string]any{"downloadDir": "", "language": ""}); err != nil {
		t.Fatal(err)
	}
	var language string
	if _, err := s.Get("core", "language", &language); err != nil || language != "en" {
		t.Fatalf("language = %q, %v", language, err)
	}

	backup, err := os.ReadFile(filepath.Join(dir, "settings.v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(backup) != string(old) {
		t.Fatalf("backup = %q, want %q", backup, old)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc document
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Version != Version || doc.Modules["core"]["language"] != "en" {
		t.Fatalf("migrated document = %#v", doc)
	}
}

func TestConcurrentSet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "modules.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Register("n", map[string]any{"a": 0, "b": 0}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				_ = s.Set("n", "a", i)
			} else {
				_ = s.Set("n", "b", i)
			}
		}(i)
	}
	wg.Wait()
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := again.Register("n", map[string]any{"a": 0, "b": 0}); err != nil {
		t.Fatal(err)
	}
	if got := again.Snapshot("n"); got["a"] == nil || got["b"] == nil {
		t.Fatalf("snapshot after concurrent writes = %#v", got)
	}
}

func TestRejectsNewerVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "modules.json")
	if err := os.WriteFile(path, []byte(`{"version":99,"modules":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("a newer file version was accepted")
	}
}
