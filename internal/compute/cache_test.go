package compute

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func cacheEntry(key, data string) CacheEntry {
	return CacheEntry{Key: key, ExitCode: 0, Log: []byte(data)}
}

func TestCacheGetPutEvict(t *testing.T) {
	c := NewResultCache(2, 0)
	c.Put(cacheEntry("a", "a"))
	c.Put(cacheEntry("b", "b"))
	if _, ok := c.Get("a"); !ok {
		t.Fatal("a was not cached")
	}
	// a was just used, so b is the oldest.
	c.Put(cacheEntry("c", "c"))
	if _, ok := c.Get("b"); ok {
		t.Fatal("b survived eviction")
	}
	if _, ok := c.Get("a"); !ok {
		t.Fatal("a was evicted although it was used last")
	}
	if _, ok := c.Get("c"); !ok {
		t.Fatal("c was not cached")
	}
	hits, misses, entries, _ := c.Stats()
	if hits != 3 || misses != 1 || entries != 2 {
		t.Fatalf("stats = %d hits, %d misses, %d entries", hits, misses, entries)
	}
}

func TestCacheByteBudget(t *testing.T) {
	c := NewResultCache(0, 40)
	if c.Put(cacheEntry("huge", string(make([]byte, 100)))) {
		t.Fatal("an entry above the byte budget was stored")
	}
	c.Put(cacheEntry("a", "1234567890123456"))
	c.Put(cacheEntry("b", "1234567890123456"))
	_, _, entries, bytes := c.Stats()
	if entries != 2 || bytes <= 0 {
		t.Fatalf("entries = %d, bytes = %d", entries, bytes)
	}
	// The budget forces the oldest out.
	c.Put(cacheEntry("c", "1234567890123456"))
	if _, ok := c.Get("a"); ok {
		t.Fatal("a survived the byte budget")
	}
	if _, _, entries, bytes := c.Stats(); entries != 2 || bytes > 40 {
		t.Fatalf("entries = %d, bytes = %d, want at most 2 and 40", entries, bytes)
	}
}

func TestCacheReplace(t *testing.T) {
	c := NewResultCache(4, 0)
	c.Put(cacheEntry("a", "old"))
	c.Put(cacheEntry("a", "new"))
	if _, _, entries, _ := c.Stats(); entries != 1 {
		t.Fatalf("entries = %d after replacing", entries)
	}
	if e, _ := c.Get("a"); string(e.Log) != "new" {
		t.Fatalf("entry = %q", e.Log)
	}
}

func TestCacheKey(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input.txt")
	if err := os.WriteFile(input, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := map[string]string{"input": input, "mode": "fast"}
	argv := []string{"tool", "--mode", "fast", input}
	k1, err := CacheKey("r", argv, args)
	if err != nil {
		t.Fatal(err)
	}
	// Map order must not matter.
	args2 := map[string]string{"mode": "fast", "input": input}
	k2, err := CacheKey("r", argv, args2)
	if err != nil {
		t.Fatal(err)
	}
	if k1 != k2 {
		t.Fatal("the same job got two keys")
	}
	if k3, _ := CacheKey("r", argv, map[string]string{"input": input, "mode": "slow"}); k3 == k1 {
		t.Fatal("a different argument got the same key")
	}
	if k3, _ := CacheKey("other", argv, args); k3 == k1 {
		t.Fatal("a different recipe got the same key")
	}
	if k3, _ := CacheKey("r", []string{"tool", "x"}, args); k3 == k1 {
		t.Fatal("a different command got the same key")
	}
	// The content of a file input is part of the key.
	if err := os.WriteFile(input, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if k3, _ := CacheKey("r", argv, args); k3 == k1 {
		t.Fatal("new file content got the same key")
	}
}

func TestCacheConcurrent(t *testing.T) {
	c := NewResultCache(32, 1<<20)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				key := fmt.Sprintf("k%d", (i+j)%16)
				c.Put(cacheEntry(key, key))
				c.Get(key)
				c.Stats()
			}
		}(i)
	}
	wg.Wait()
	if c.Len() > 32 {
		t.Fatalf("cache grew to %d entries", c.Len())
	}
}
