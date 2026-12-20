package screen

import (
	"sync"
	"testing"
	"time"
)

func TestCacheLatestAndLRU(t *testing.T) {
	now := time.Unix(1000, 0)
	c := NewCache(2, time.Minute)
	c.now = func() time.Time { return now }

	c.Put("a", Frame{ID: "fa"})
	c.Put("b", Frame{ID: "fb"})
	if f, ok := c.Latest("a"); !ok || f.ID != "fa" {
		t.Fatalf("a = %+v, %v", f, ok)
	}
	c.Put("c", Frame{ID: "fc"}) // evicts b, the least recently used
	if _, ok := c.Latest("b"); ok {
		t.Fatal("b survived eviction")
	}
	if f, ok := c.Latest("a"); !ok || f.ID != "fa" {
		t.Fatalf("a was evicted: %+v, %v", f, ok)
	}
	if c.Len() != 2 {
		t.Fatalf("cache length = %d", c.Len())
	}
}

func TestCacheTTL(t *testing.T) {
	now := time.Unix(1000, 0)
	c := NewCache(4, 30*time.Second)
	c.now = func() time.Time { return now }
	c.Put("a", Frame{ID: "fa"})
	now = now.Add(31 * time.Second)
	if _, ok := c.Latest("a"); ok {
		t.Fatal("an expired frame was returned")
	}
	if c.Len() != 0 {
		t.Fatalf("the expired frame was not removed: %d", c.Len())
	}

	c.Put("b", Frame{ID: "fb"})
	now = now.Add(10 * time.Second)
	c.Sweep()
	if _, ok := c.Latest("b"); !ok {
		t.Fatal("Sweep dropped a live frame")
	}
	now = now.Add(31 * time.Second)
	c.Sweep()
	if c.Len() != 0 {
		t.Fatal("Sweep kept an expired frame")
	}
}

func TestCacheConcurrent(t *testing.T) {
	c := NewCache(8, time.Minute)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			scope := string(rune('a' + i%8))
			c.Put(scope, Frame{ID: scope})
			c.Latest(scope)
			c.Sweep()
			c.Len()
		}(i)
	}
	wg.Wait()
}
