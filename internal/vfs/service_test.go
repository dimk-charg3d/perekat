package vfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUniquePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.txt")
	if got := UniquePath(path); got != path {
		t.Fatalf("uniquePath of a free name = %q", got)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	first := UniquePath(path)
	if first != filepath.Join(dir, "x (1).txt") {
		t.Fatalf("first duplicate = %q", first)
	}
	if err := os.WriteFile(first, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if second := UniquePath(path); second != filepath.Join(dir, "x (2).txt") {
		t.Fatalf("second duplicate = %q", second)
	}
}

func TestJoinPath(t *testing.T) {
	cases := []struct{ dir, name, want string }{
		{"/home/u", "f", "/home/u/f"},
		{"/home/u/", "f", "/home/u/f"},
		{`C:\Users\u`, "f", `C:\Users\u\f`},
		{`C:\Users\u\`, "f", `C:\Users\u\f`},
	}
	for _, c := range cases {
		if got := Join(c.dir, c.name); got != c.want {
			t.Errorf("Join(%q, %q) = %q, want %q", c.dir, c.name, got, c.want)
		}
	}
}

func TestPlain(t *testing.T) {
	missing := &os.PathError{Op: "open", Path: "/x", Err: os.ErrNotExist}
	if got := Plain(missing); !errors.Is(got, os.ErrNotExist) {
		t.Fatalf("Plain(path error) = %v", got)
	}
	if got := Plain(&os.LinkError{Op: "rename", Old: "a", New: "b", Err: os.ErrPermission}); !errors.Is(got, os.ErrPermission) {
		t.Fatalf("Plain(link error) = %v", got)
	}
	other := errors.New("other")
	if got := Plain(other); got != other {
		t.Fatalf("Plain(other) = %v", got)
	}
}

func TestMoveToAndCopyTree(t *testing.T) {
	dir := t.TempDir()
	from := filepath.Join(dir, "from.txt")
	if err := os.WriteFile(from, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := moveTo(context.Background(), from, from); err != nil {
		t.Fatalf("moving a path onto itself: %v", err)
	}
	if err := moveTo(context.Background(), from, filepath.Join(dir, "missing-dir", "to.txt")); err == nil {
		t.Fatal("moving into a missing folder should fail")
	}
	to := filepath.Join(dir, "to.txt")
	if err := moveTo(context.Background(), from, to); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(from); !os.IsNotExist(err) {
		t.Fatal("the source should be gone after moving")
	}
	if err := moveTo(context.Background(), to, to); err != nil {
		t.Fatalf("moving a path onto itself: %v", err)
	}

	// copyTree carries a whole folder, links included.
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(filepath.Join(src, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "inner", "f.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("inner/f.txt", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "dst")
	if err := copyTree(context.Background(), src, dst); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(dst, "inner", "f.txt")); err != nil || string(data) != "hello" {
		t.Fatalf("copied file = %q, %v", data, err)
	}
	if target, err := os.Readlink(filepath.Join(dst, "link")); err != nil || target != "inner/f.txt" {
		t.Fatalf("copied link = %q, %v", target, err)
	}
	if err := copyTree(context.Background(), filepath.Join(dir, "missing"), filepath.Join(dir, "x")); err == nil {
		t.Fatal("copying a missing path should fail")
	}
}

// TestPurgeRefusesRootAndMountPoints checks the guard that no policy can
// switch off: a whole-tree delete must never reach a file system root.
//
// The context is already canceled on purpose. If the guard ever goes away the
// test fails on context.Canceled without os.RemoveAll ever running on "/".
func TestPurgeRefusesRootAndMountPoints(t *testing.T) {
	s := &Service{} // no Allow, no Protected: everything would be permitted
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, path := range []string{"/", "/..", "/../..", "//", "/tmp/.."} {
		if err := s.Purge(ctx, path); !errors.Is(err, ErrProtected) {
			t.Errorf("Purge(%q) = %v, want ErrProtected", path, err)
		}
	}

	// A link to the root is the root once resolved.
	dir := t.TempDir()
	if err := os.Symlink("/", filepath.Join(dir, "root")); err == nil {
		if err := s.Purge(ctx, filepath.Join(dir, "root")); !errors.Is(err, ErrProtected) {
			t.Errorf("Purge(link to root) = %v, want ErrProtected", err)
		}
	}

	// An ordinary tree is still deleted.
	victim := filepath.Join(dir, "victim")
	if err := os.MkdirAll(filepath.Join(victim, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victim, "sub", "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Purge(context.Background(), victim); err != nil {
		t.Fatalf("Purge of an ordinary folder = %v", err)
	}
	if _, err := os.Stat(victim); !os.IsNotExist(err) {
		t.Fatalf("the purged folder is still there: %v", err)
	}

	// A temporary folder is not mistaken for a mount point.
	if isMountPoint(dir) {
		t.Errorf("isMountPoint(%q) = true, want false", dir)
	}
}
