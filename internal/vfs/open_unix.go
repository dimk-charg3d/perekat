//go:build !windows

package vfs

import (
	"os"
	"syscall"
)

// OpenNoFollow opens path without following a symlink as its last component.
// It closes the window in which a resolved path is swapped for a link before
// the open.
func OpenNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag|syscall.O_NOFOLLOW, perm)
}
