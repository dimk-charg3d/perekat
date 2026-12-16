//go:build !windows

package vfs

import (
	"context"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// mkfifo makes a named pipe, skipping the test where that is not possible.
func mkfifo(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("named pipes unavailable: %v", err)
	}
}

// runWithin fails when fn does not return in time: an operation on a named
// pipe must never block the daemon forever.
func runWithin(t *testing.T, what string, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatalf("%s blocked on a named pipe", what)
		return nil
	}
}

// A named pipe is not a file: opening it can block forever, and what it
// carries has no end. Every operation that opens a path must refuse it.
func TestServiceRefusesNamedPipes(t *testing.T) {
	dir := t.TempDir()
	pipe := filepath.Join(dir, "pipe")
	mkfifo(t, pipe)
	s := rootService(dir, "")
	ctx := context.Background()
	if err := runWithin(t, "Read", func() error { _, err := s.Read(ctx, pipe, 0, 0); return err }); err == nil {
		t.Error("Read of a named pipe succeeded")
	}
	if err := runWithin(t, "Write", func() error { return s.Write(ctx, pipe, []byte("x"), 0) }); err == nil {
		t.Error("Write of a named pipe succeeded")
	}
	if err := runWithin(t, "Truncate", func() error { return s.Truncate(ctx, pipe, 0) }); err == nil {
		t.Error("Truncate of a named pipe succeeded")
	}
	if err := runWithin(t, "Create", func() error { _, err := s.Create(ctx, pipe, false); return err }); err == nil {
		t.Error("Create over a named pipe succeeded")
	}
}
