package vfs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveRejectsBadInput(t *testing.T) {
	for _, in := range []string{"", "relative/path", "a", "a\x00b"} {
		if got, err := Resolve(in); err == nil {
			t.Errorf("Resolve(%q) = %q, want an error", in, got)
		}
	}
}

func TestResolveFollowsSymlinkToNearestAncestor(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	got, err := Resolve(filepath.Join(link, "child", "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(real, "child", "file.txt")
	if got != want {
		t.Fatalf("Resolve = %q, want %q", got, want)
	}
}

func TestWithin(t *testing.T) {
	cases := []struct {
		path, dir string
		want      bool
	}{
		{"/a/b", "/a", true},
		{"/a", "/a", true},
		{"/ab", "/a", false},
		{"/a/../b", "/a", false},
		{"/x", "/a", false},
	}
	for _, c := range cases {
		if got := Within(c.path, c.dir); got != c.want {
			t.Errorf("Within(%q, %q) = %v, want %v", c.path, c.dir, got, c.want)
		}
	}
}

func TestContainedDoesNotFollowSymlinkOutOfRoot(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if Contained(filepath.Join(link, "secret.txt"), root) {
		t.Fatal("a symlink inside the root reached outside it")
	}
	inside := filepath.Join(root, "inside.txt")
	if err := os.WriteFile(inside, []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !Contained(inside, root) {
		t.Fatal("a plain file inside the root was refused")
	}
}

func TestSamePathResolvesBothSides(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if !SamePath(link, real) {
		t.Fatal("a link and its target are the same path")
	}
	if SamePath(real, filepath.Join(base, "other")) {
		t.Fatal("different paths compare equal")
	}
}
