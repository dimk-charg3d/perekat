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
