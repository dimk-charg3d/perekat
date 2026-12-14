package agentpolicy

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mustWrite(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestResolveAcceptsInsideRoot(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "dir", "a.txt")
	mustWrite(t, file, "hi")

	got, err := Resolve([]string{root}, file)
	if err != nil {
		t.Fatal(err)
	}
	if got != file {
		t.Fatalf("resolved = %q, want %q", got, file)
	}
}

func TestResolveAcceptsMissingTail(t *testing.T) {
	root := t.TempDir()
	got, err := Resolve([]string{root}, filepath.Join(root, "not", "yet.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, root) {
		t.Fatalf("resolved = %q, want under %q", got, root)
	}
}

func TestResolveRejectsBadPaths(t *testing.T) {
	root := t.TempDir()
	cases := []string{"", "relative/path", "/", "/tmp/a\x00b"}
	for _, p := range cases {
		if _, err := Resolve([]string{root}, p); err == nil {
			t.Errorf("Resolve(%q) was accepted", p)
		}
	}
	if _, err := Resolve(nil, filepath.Join(root, "a")); !errors.Is(err, ErrPath) {
		t.Fatalf("no roots: err = %v, want ErrPath", err)
	}
}

func TestResolveRejectsDotDotEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve([]string{root}, filepath.Join(root, "..", "outside.txt")); !errors.Is(err, ErrPath) {
		t.Fatalf("err = %v, want ErrPath", err)
	}
}

func TestResolveRejectsSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	mustWrite(t, filepath.Join(outside, "secret.txt"), "secret")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}

	if _, err := Resolve([]string{root}, filepath.Join(root, "link", "secret.txt")); !errors.Is(err, ErrPath) {
		t.Fatalf("err = %v, want ErrPath", err)
	}
	// Even when the link is the last existing component.
	if _, err := Resolve([]string{root}, filepath.Join(root, "link")); !errors.Is(err, ErrPath) {
		t.Fatalf("err = %v, want ErrPath", err)
	}
}

func TestResolveAcceptsSymlinkInsideRoot(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "real")
	mustWrite(t, filepath.Join(target, "a.txt"), "a")
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	got, err := Resolve([]string{root}, filepath.Join(link, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(target, "a.txt") {
		t.Fatalf("resolved = %q", got)
	}
}

func TestOpenRefusesSymlinkInLastComponent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no O_NOFOLLOW")
	}
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "real.txt"), "data")
	if err := os.Symlink(filepath.Join(root, "real.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	// Resolve follows the link, so the race the flag closes is between the
	// check and the open: openNoFollow is the last line of defence.
	if _, err := openNoFollow(filepath.Join(root, "link.txt"), os.O_RDONLY, 0); err == nil {
		t.Fatal("opening a symlink as the last component succeeded")
	}
	f, err := OpenPath([]string{root}, filepath.Join(root, "real.txt"), os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
}
