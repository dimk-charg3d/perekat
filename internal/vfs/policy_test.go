package vfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// rootService allows one folder and protects one path inside it.
func rootService(root, protected string) *Service {
	return &Service{
		Allow:     func(path string) bool { return Contained(path, root) },
		Protected: func(path string) bool { return protected != "" && SamePath(path, protected) },
	}
}

func TestServiceDeniesPathOutsideRoot(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := rootService(root, "")
	if _, err := s.Read(context.Background(), secret, 0, 0); !errors.Is(err, ErrDenied) {
		t.Fatalf("Read outside the root = %v, want ErrDenied", err)
	}
	if _, err := s.List(context.Background(), outside); !errors.Is(err, ErrDenied) {
		t.Fatalf("List outside the root = %v, want ErrDenied", err)
	}
}

func TestServiceResolvesSymlinkBeforePolicy(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	s := rootService(root, "")
	if _, err := s.Read(context.Background(), filepath.Join(root, "link", "secret.txt"), 0, 0); !errors.Is(err, ErrDenied) {
		t.Fatalf("Read through an escaping symlink = %v, want ErrDenied", err)
	}
}

func TestServiceHonoursContextCancellation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := rootService(dir, "")
	if _, err := s.List(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("List = %v, want context.Canceled", err)
	}
	if _, err := s.Read(ctx, filepath.Join(dir, "f.txt"), 0, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("Read = %v, want context.Canceled", err)
	}
	if err := s.Write(ctx, filepath.Join(dir, "f.txt"), []byte("y"), 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("Write = %v, want context.Canceled", err)
	}
}

func TestServiceProtectsChanges(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "keep")
	if err := os.Mkdir(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	s := rootService(dir, victim)
	if err := s.Remove(context.Background(), victim); !errors.Is(err, ErrProtected) {
		t.Fatalf("Remove = %v, want ErrProtected", err)
	}
	if err := s.Purge(context.Background(), victim); !errors.Is(err, ErrProtected) {
		t.Fatalf("Purge = %v, want ErrProtected", err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("protected folder was touched: %v", err)
	}
}
