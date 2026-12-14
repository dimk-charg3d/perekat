package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shareOnly puts the core into the state of a paired device with full file
// access switched off but one network folder offered.
func shareOnly(t *testing.T, c *Core, share string) {
	t.Helper()
	c.settingsMu.Lock()
	c.stored.FileAccessOff = true
	c.stored.Shares = []Share{{Name: "shared", Path: share}}
	c.settingsMu.Unlock()
}

func TestResolvePathRejectsBadInput(t *testing.T) {
	cases := []string{"relative/path", "a", "a\x00b"}
	for _, in := range cases {
		if got, err := resolvePath(in); err == nil {
			t.Errorf("resolvePath(%q) = %q, want an error", in, got)
		}
	}
}

func TestResolvePathFollowsSymlink(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	got, err := resolvePath(filepath.Join(link, "child", "file.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(real, "child", "file.txt")
	if got != want {
		t.Fatalf("resolvePath = %q, want %q", got, want)
	}
}

func TestServeFSDeniesSymlinkEscape(t *testing.T) {
	c := newTestCore(t)
	share, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(share, "ok.txt"), []byte("inside"), 0o644); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(share, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	shareOnly(t, c, share)

	// Positive control: a plain file inside the share is readable.
	res, err := c.serveFS(nil, FSRequest{Op: "read", Path: filepath.Join(share, "ok.txt")}, false)
	if err != nil {
		t.Fatalf("read inside share: %v", err)
	}
	if string(res.Data) != "inside" {
		t.Fatalf("read inside share = %q", res.Data)
	}

	// A symlink inside the share must not reach outside it.
	res, err = c.serveFS(nil, FSRequest{Op: "read", Path: filepath.Join(share, "link", "secret.txt")}, false)
	if err == nil {
		t.Fatalf("read through symlink succeeded: %q", res.Data)
	}
	if strings.Contains(string(res.Data), "top secret") {
		t.Fatal("secret leaked through symlink")
	}
}

func TestServeFSDeniesDestructiveThroughSymlink(t *testing.T) {
	c := newTestCore(t)
	share, outside := t.TempDir(), t.TempDir()
	victim := filepath.Join(outside, "victim")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victim, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(share, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	shareOnly(t, c, share)

	if _, err := c.serveFS(nil, FSRequest{Op: "purge", Path: filepath.Join(share, "link", "victim")}, false); err == nil {
		t.Error("purge through symlink succeeded, want an error")
	}
	if _, err := os.Stat(filepath.Join(victim, "keep.txt")); err != nil {
		t.Fatalf("victim was deleted through the symlink: %v", err)
	}
}

func TestServeFSShareCreateRequiresFileAccess(t *testing.T) {
	c := newTestCore(t)
	shareOnly(t, c, t.TempDir())
	if _, err := c.serveFS(nil, FSRequest{Op: "share.create", To: "from-a-peer"}, false); err == nil {
		t.Error("a peer with file access off created a share, want an error")
	}
}
