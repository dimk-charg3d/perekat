//go:build windows

package vfs

import "os"

// OpenNoFollow on Windows falls back to a plain open; reparse points are
// handled by Resolve.
func OpenNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag, perm)
}

// OpenRegular opens path and refuses anything that is not a regular file.
// Windows has no named pipe in the file system, so the check after the open
// is enough.
func OpenRegular(path string, flag int, perm os.FileMode) (*os.File, error) {
	f, err := OpenNoFollow(path, flag, perm)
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
