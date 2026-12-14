package core

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
)

// errNotFullPath rejects path syntax that no file operation may accept.
var errNotFullPath = errors.New("not a full path")

// resolvePath returns the absolute, cleaned form of path with every symlink
// resolved up to the nearest existing ancestor. Missing trailing components
// are appended unchanged, so the result is usable for creating new files.
//
// Relative paths and paths containing NUL are rejected: the first is a
// matter of the caller's working directory, the second is never a file name.
func resolvePath(path string) (string, error) {
	if path == "" || !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return "", errNotFullPath
	}
	path = filepath.Clean(path)
	rest := ""
	for cur := path; ; {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			if rest != "" {
				resolved = filepath.Join(resolved, rest)
			}
			return resolved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// contained reports whether path lies in root after both are resolved, so a
// symlink inside root cannot point out of it.
func contained(path, root string) bool {
	resolvedPath, err := resolvePath(path)
	if err != nil {
		return false
	}
	resolvedRoot, err := resolvePath(root)
	if err != nil {
		return false
	}
	return within(resolvedPath, resolvedRoot)
}

// samePath compares two paths after resolving them.
func samePath(a, b string) bool {
	resolvedA, err := resolvePath(a)
	if err != nil {
		resolvedA = filepath.Clean(a)
	}
	resolvedB, err := resolvePath(b)
	if err != nil {
		resolvedB = filepath.Clean(b)
	}
	return resolvedA == resolvedB
}
