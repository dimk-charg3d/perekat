//go:build windows

package vfs

import "os"

// OpenNoFollow on Windows falls back to a plain open; reparse points are
// handled by Resolve.
func OpenNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag, perm)
}
