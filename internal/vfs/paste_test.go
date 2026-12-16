package vfs

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeEntryName(t *testing.T) {
	good := []string{"file.txt", "a b", ".hidden", "имя", strings.Repeat("x", 255)}
	for _, name := range good {
		if !SafeEntryName(name) {
			t.Errorf("SafeEntryName(%q) = false, want true", name)
		}
	}
	bad := []string{"", ".", "..", "a/b", `a\b`, "a\x00b", strings.Repeat("x", 256)}
	for _, name := range bad {
		if SafeEntryName(name) {
			t.Errorf("SafeEntryName(%q) = true, want false", name)
		}
	}
}

func TestCollectPasteTree(t *testing.T) {
	listing := map[string][]Entry{
		"/r":     {{Name: "a.txt", Path: "/r/a.txt", Size: 10}, {Name: "sub", Path: "/r/sub", Dir: true}},
		"/r/sub": {{Name: "b.txt", Path: "/r/sub/b.txt", Size: 5}},
	}
	list := func(path string) ([]Entry, error) { return listing[path], nil }

	items, total, err := CollectPasteTree(context.Background(), Entry{Name: "r", Path: "/r", Dir: true}, list)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("got %d items, want 4", len(items))
	}
	if total != 15 {
		t.Fatalf("total = %d, want 15", total)
	}
	if got := strings.Join(items[3].Rel, "/"); got != "sub/b.txt" {
		t.Fatalf("last item rel = %q", got)
	}
}

func TestCollectPasteTreeRejectsEscape(t *testing.T) {
	list := func(path string) ([]Entry, error) {
		return []Entry{{Name: "../evil", Path: "/r/../evil"}}, nil
	}
	if _, _, err := CollectPasteTree(context.Background(), Entry{Name: "r", Path: "/r", Dir: true}, list); err == nil {
		t.Fatal("a name climbing out of the folder was accepted")
	}
}

func TestCollectPasteTreeRejectsCycle(t *testing.T) {
	list := func(path string) ([]Entry, error) {
		// A folder that claims to contain itself.
		return []Entry{{Name: "loop", Path: path, Dir: true}}, nil
	}
	if _, _, err := CollectPasteTree(context.Background(), Entry{Name: "r", Path: "/r", Dir: true}, list); err == nil {
		t.Fatal("a self-containing listing was accepted")
	}
}

func TestCollectPasteTreeDepthLimit(t *testing.T) {
	list := func(path string) ([]Entry, error) {
		return []Entry{{Name: "d", Path: filepath.Join(path, "d"), Dir: true}}, nil
	}
	if _, _, err := CollectPasteTree(context.Background(), Entry{Name: "r", Path: "/r", Dir: true}, list); err == nil {
		t.Fatal("an endlessly deep listing was accepted")
	}
}

func TestCollectPasteTreePropagatesListError(t *testing.T) {
	boom := errors.New("boom")
	list := func(path string) ([]Entry, error) { return nil, boom }
	if _, _, err := CollectPasteTree(context.Background(), Entry{Name: "r", Path: "/r", Dir: true}, list); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}
