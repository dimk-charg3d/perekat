//go:build windows

package core

import "os"

// openNoFollow on Windows falls back to a plain open; reparse points are
// handled by resolvePath.
func openNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag, perm)
}
