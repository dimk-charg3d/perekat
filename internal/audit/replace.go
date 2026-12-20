package audit

import (
	"errors"
	"os"
	"runtime"
)

// replaceFile renames tmp over dst. On Windows a rename cannot replace an
// existing file, so the old one is removed first; elsewhere a failed rename is
// returned as is and nothing is deleted.
func replaceFile(tmp, dst string) error {
	err := os.Rename(tmp, dst)
	if err == nil || runtime.GOOS != "windows" {
		return err
	}
	if rmErr := os.Remove(dst); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		return err
	}
	return os.Rename(tmp, dst)
}
