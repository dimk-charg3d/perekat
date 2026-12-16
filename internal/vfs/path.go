// Package vfs is the one place that decides which paths the daemon may touch
// and how it touches them.
//
// Every file operation of the daemon, whether it comes from the local API, a
// network folder or an MCP tool, resolves its paths here. The policy is the
// same for all of them: a path must be absolute and free of NUL, every symlink
// up to the nearest existing ancestor is resolved, the result must stay inside
// the roots the caller allows, and the final open never follows a link.
package vfs

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
)

// ErrNotFullPath rejects path syntax that no file operation may accept.
var ErrNotFullPath = errors.New("not a full path")

// Resolve returns the absolute, cleaned form of path with every symlink
// resolved up to the nearest existing ancestor. Missing trailing components
// are appended unchanged, so the result is usable for creating new files.
//
// Relative paths and paths containing NUL are rejected: the first is a
// matter of the caller's working directory, the second is never a file name.
func Resolve(path string) (string, error) {
	if path == "" || !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return "", ErrNotFullPath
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

// Within reports whether path is dir or lies inside it. Both are compared as
// given; callers that need symlinks resolved use Contained.
func Within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Contained reports whether path lies in root after both are resolved, so a
// symlink inside root cannot point out of it.
func Contained(path, root string) bool {
	resolvedPath, err := Resolve(path)
	if err != nil {
		return false
	}
	resolvedRoot, err := Resolve(root)
	if err != nil {
		return false
	}
	return Within(resolvedPath, resolvedRoot)
}

// SamePath compares two paths after resolving them.
func SamePath(a, b string) bool {
	resolvedA, err := Resolve(a)
	if err != nil {
		resolvedA = filepath.Clean(a)
	}
	resolvedB, err := Resolve(b)
	if err != nil {
		resolvedB = filepath.Clean(b)
	}
	return resolvedA == resolvedB
}
