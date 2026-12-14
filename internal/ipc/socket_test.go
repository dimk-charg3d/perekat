package ipc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckSocketPath(t *testing.T) {
	if err := checkSocketPath(strings.Repeat("a", maxSocketPath)); err != nil {
		t.Fatalf("path at the limit rejected: %v", err)
	}
	if err := checkSocketPath(strings.Repeat("a", maxSocketPath+1)); err == nil {
		t.Fatal("an over-long socket path was accepted")
	}
}

func TestRemoveSocketRemovesOwn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "perekat.sock")
	if err := os.WriteFile(path, []byte("own"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	removeSocket(path, created)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("own socket was not removed")
	}
}

func TestRemoveSocketKeepsSuccessor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "perekat.sock")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	created, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	// Another daemon took the path over while this one was shutting down.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	removeSocket(path, created)
	if _, err := os.Stat(path); err != nil {
		t.Fatal("the successor's socket was removed")
	}
}
