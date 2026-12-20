package vfs

import (
	"context"
	"fmt"
	"strconv"
	"testing"
)

// BenchmarkCollectPasteTree measures walking a folder tree described by the
// other device before a paste: 3000 files in 300 folders. Each item keeps its
// relative path, which is the allocation this path spends most on.
func BenchmarkCollectPasteTree(b *testing.B) {
	const folders, filesPerFolder = 300, 10
	listing := map[string][]Entry{}
	var build func(path string, depth int) []Entry
	build = func(path string, depth int) []Entry {
		var out []Entry
		for i := 0; i < filesPerFolder; i++ {
			out = append(out, Entry{Name: "file-" + strconv.Itoa(i) + ".txt", Path: path + "/file-" + strconv.Itoa(i) + ".txt"})
		}
		if depth < folders/10 {
			child := path + "/dir-" + strconv.Itoa(depth)
			out = append(out, Entry{Name: "dir-" + strconv.Itoa(depth), Path: child, Dir: true})
			listing[child] = build(child, depth+1)
		}
		return out
	}
	root := Entry{Name: "root", Path: "/root", Dir: true}
	listing["/root"] = build("/root", 0)
	list := func(path string) ([]Entry, error) {
		e, ok := listing[path]
		if !ok {
			return nil, fmt.Errorf("unexpected path %q", path)
		}
		return e, nil
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		items, _, err := CollectPasteTree(context.Background(), root, list)
		if err != nil {
			b.Fatal(err)
		}
		if len(items) == 0 {
			b.Fatal("empty tree")
		}
	}
}
