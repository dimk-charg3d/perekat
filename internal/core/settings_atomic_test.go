package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

func TestWriteFileAtomicKeepsOldOnFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directory permissions do not stop writes on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can write into a read-only directory")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if err := writeFileAtomic(path, []byte("new"), 0o600); err == nil {
		t.Fatal("write into a read-only directory succeeded")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "old" {
		t.Fatalf("old file was damaged: %q", data)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("leftover files after a failed write: %d", len(entries))
	}
}

func TestWriteFileAtomicConcurrentReader(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	a := bytes.Repeat([]byte("a"), 256<<10)
	b := bytes.Repeat([]byte("b"), 256<<10)
	if err := writeFileAtomic(path, a, 0o600); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(done)
		for i := 0; i < 100; i++ {
			payload := a
			if i%2 == 0 {
				payload = b
			}
			if err := writeFileAtomic(path, payload, 0o600); err != nil {
				t.Error(err)
				return
			}
		}
	}()

	reads, torn := 0, 0
	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			reads++
			if !bytes.Equal(data, a) && !bytes.Equal(data, b) {
				torn++
			}
		}
	}
	wg.Wait()
	if torn != 0 {
		t.Fatalf("%d of %d concurrent reads saw a partial file", torn, reads)
	}
}

func TestSaveStoredRoundTrip(t *testing.T) {
	c := newTestCore(t)
	c.settingsMu.Lock()
	c.stored.Shares = []Share{{Name: "s", Path: "/tmp/s"}}
	c.stored.Main = "dev-1"
	c.stored.MainTime = 42
	c.stored.Sync = map[string]peerSync{"dev-1": {FileAccessOff: true}}
	c.settingsMu.Unlock()

	if err := c.saveStored(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(c.settingsPath())
	if err != nil {
		t.Fatal(err)
	}
	var got storedSettings
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("saved settings are not valid JSON: %v", err)
	}
	if got.Main != "dev-1" || got.MainTime != 42 || len(got.Shares) != 1 || !got.Sync["dev-1"].FileAccessOff {
		t.Fatalf("round trip lost fields: %+v", got)
	}
	info, err := os.Stat(c.settingsPath())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("settings file mode = %o, want 600", info.Mode().Perm())
	}
}
