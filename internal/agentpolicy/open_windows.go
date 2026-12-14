//go:build windows

package agentpolicy

import "os"

// openNoFollow opens path. Windows has no O_NOFOLLOW; Resolve has already
// followed the path through EvalSymlinks, which also covers reparse points.
func openNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag, perm)
}
