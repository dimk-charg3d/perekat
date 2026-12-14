//go:build !windows

package core

import (
	"os"
	"syscall"
)

// openNoFollow opens path without following a symlink as its last component.
// It closes the window in which a resolved path is swapped for a link before
// the open.
func openNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag|syscall.O_NOFOLLOW, perm)
}
