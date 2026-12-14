//go:build unix

package agentpolicy

import (
	"os"
	"syscall"
)

// openNoFollow refuses to follow a symlink in the last component.
func openNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag|syscall.O_NOFOLLOW, perm)
}
