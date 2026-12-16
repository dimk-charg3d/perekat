//go:build !windows

package core

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/charg3d/perekat/internal/link"
)

// A named pipe is not a file to send or receive: opening it can block forever.
func TestFileTransfersRefuseNamedPipes(t *testing.T) {
	dir := t.TempDir()
	pipe := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skipf("named pipes unavailable: %v", err)
	}
	c, l := &Core{}, &link.Link{}

	runWithin := func(what string, fn func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- fn() }()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s of a named pipe succeeded", what)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s blocked on a named pipe", what)
		}
	}
	runWithin("offer", func() error {
		_, err := c.offerFile(l, pipe)
		return err
	})
	runWithin("accept", func() error {
		return c.acceptFile(l, pipe, 1, 0)
	})
}
