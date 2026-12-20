package vfs

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
)

// Limits on a folder tree that another device described. The listing is
// untrusted input: without caps a malicious peer can make the daemon recurse
// forever or allocate without bound.
const (
	PasteMaxDepth = 64
	PasteMaxItems = 100000
)

// SafeEntryName reports whether name is a plain file name that can be joined
// under a folder without changing it.
func SafeEntryName(name string) bool {
	if name == "" || name == "." || name == ".." || len(name) > 255 {
		return false
	}
	return !strings.ContainsAny(name, "/\\\x00")
}

// PasteItem is one entry of a tree being copied, with its path relative to
// the copied folder.
type PasteItem struct {
	Entry Entry
	Rel   []string
}

// CollectPasteTree walks a folder as the other device listed it. Every name
// must be a plain name, and the tree must not repeat, get too deep or hold
// too many items.
func CollectPasteTree(ctx context.Context, root Entry, list func(path string) ([]Entry, error)) ([]PasteItem, int64, error) {
	var items []PasteItem
	var total int64
	seen := map[string]bool{}
	var walk func(e Entry, rel []string, depth int) error
	walk = func(e Entry, rel []string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if depth > PasteMaxDepth {
			return errors.New("the folder is too deep")
		}
		if len(items) >= PasteMaxItems {
			return errors.New("the folder holds too many files")
		}
		if e.Size > 0 {
			if total > math.MaxInt64-e.Size {
				total = math.MaxInt64
			} else {
				total += e.Size
			}
		}
		items = append(items, PasteItem{Entry: e, Rel: rel})
		if !e.Dir {
			return nil
		}
		if seen[e.Path] {
			return errors.New("the folder listing repeats itself")
		}
		seen[e.Path] = true
		entries, err := list(e.Path)
		if err != nil {
			return err
		}
		for _, child := range entries {
			if !SafeEntryName(child.Name) {
				return fmt.Errorf("the device sent an unsafe file name %q", child.Name)
			}
			// One exact-size copy per item: the stored path must not share
			// its backing array with the walk, and appending to a copy would
			// allocate twice (the copy, then the growth past its length).
			childRel := make([]string, len(rel)+1)
			copy(childRel, rel)
			childRel[len(rel)] = child.Name
			if err := walk(child, childRel, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(root, nil, 0); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// Join joins a folder and a name the way the device that owns the folder
// writes its paths.
func Join(dir, name string) string {
	sep := "/"
	if strings.Contains(dir, `\`) && !strings.Contains(dir, "/") {
		sep = `\`
	}
	return strings.TrimRight(dir, sep) + sep + name
}
