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

// OpenRegular opens path like OpenNoFollow and refuses anything that is not a
// regular file: a named pipe, a socket or a device can block the open forever
// or stream without end. O_NONBLOCK keeps a pipe from blocking before the
// check; it has no effect on regular files.
func OpenRegular(path string, flag int, perm os.FileMode) (*os.File, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, perm)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = ErrNotRegular
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
