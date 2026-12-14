package agentpolicy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrPath is returned for a path outside every allowed root.
var ErrPath = errors.New("path is outside the allowed roots")

// Resolve checks that path is absolute, resolves it through symlinks and
// returns the real path when it is contained in one of roots.
//
// Only the nearest existing ancestor is resolved with EvalSymlinks; the
// missing tail is appended lexically. This both accepts a file that does not
// exist yet (for a write) and rejects a symlink that points outside a root:
// the link itself is part of the resolved ancestor.
func Resolve(roots []string, path string) (string, error) {
	if path == "" {
		return "", errors.New("path is empty")
	}
	if strings.ContainsRune(path, 0) {
		return "", errors.New("path contains NUL")
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("path %q is not absolute", path)
	}
	clean := filepath.Clean(path)
	if clean == string(filepath.Separator) {
		return "", fmt.Errorf("%w: refusing the filesystem root", ErrPath)
	}

	resolved, err := resolveExisting(clean)
	if err != nil {
		return "", err
	}
	if len(roots) == 0 {
		return "", fmt.Errorf("%w: no roots are configured", ErrPath)
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		absRoot, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		realRoot := absRoot
		if r, err := filepath.EvalSymlinks(absRoot); err == nil {
			realRoot = r
		}
		if contained(realRoot, resolved) {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrPath, path)
}

// resolveExisting evaluates the longest existing prefix of p and joins the
// rest back on.
func resolveExisting(p string) (string, error) {
	rest := ""
	cur := p
	for {
		if _, err := os.Lstat(cur); err == nil {
			real, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", err
			}
			if rest == "" {
				return real, nil
			}
			return filepath.Join(real, rest), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			// Nothing exists, not even the volume root.
			return filepath.Join(cur, rest), nil
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// contained reports whether p is root or lies below it.
func contained(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Open resolves path and opens it without following a symlink in the last
// component, where the platform can. roots bounds the path exactly as Resolve
// does.
func OpenPath(roots []string, path string, flag int, perm os.FileMode) (*os.File, error) {
	resolved, err := Resolve(roots, path)
	if err != nil {
		return nil, err
	}
	return openNoFollow(resolved, flag, perm)
}

// CreatePath makes a new file with O_EXCL|O_NOFOLLOW inside a root.
func CreatePath(roots []string, path string, perm os.FileMode) (*os.File, error) {
	return OpenPath(roots, path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
}
