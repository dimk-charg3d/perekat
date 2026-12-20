package llm

import (
	"context"
	"strings"
	"sync"
	"testing"
)

func TestPromptCacheSystemHit(t *testing.T) {
	cache := NewPromptCache()
	tools := []Tool{{Name: "t", Description: "d", Schema: `{"type":"object"}`}}
	first := cache.System("be brief", tools)
	if !strings.Contains(first, "be brief") || !strings.Contains(first, "<tool_call>") {
		t.Errorf("prompt = %q", first)
	}
	second := cache.System("be brief", tools)
	if second != first {
		t.Errorf("a cached prompt changed: %q != %q", second, first)
	}
	hits, misses := cache.Stats()
	if hits != 1 || misses != 1 {
		t.Errorf("hits=%d misses=%d", hits, misses)
	}
	// Different tools are a different prefix.
	cache.System("be brief", []Tool{{Name: "other"}})
	if hits, misses := cache.Stats(); hits != 1 || misses != 2 {
		t.Errorf("after new tools: hits=%d misses=%d", hits, misses)
	}
}

func TestPromptCacheWithoutTools(t *testing.T) {
	cache := NewPromptCache()
	if got := cache.System("plain", nil); got != "plain" {
		t.Errorf("prompt = %q", got)
	}
}

func TestPromptCacheToolsLoadOnce(t *testing.T) {
	cache := NewPromptCache()
	loads := 0
	load := func(context.Context) ([]Tool, error) {
		loads++
		return []Tool{{Name: "t"}}, nil
	}
	first, err := cache.Tools(context.Background(), "runner", load)
	if err != nil {
		t.Fatal(err)
	}
	// A caller may edit its copy without poisoning the cache.
	first[0].Name = "changed"
	second, err := cache.Tools(context.Background(), "runner", load)
	if err != nil {
		t.Fatal(err)
	}
	if loads != 1 {
		t.Errorf("the loader ran %d times", loads)
	}
	if second[0].Name != "t" {
		t.Errorf("cached tools = %+v", second)
	}
	if hits, misses := cache.Stats(); hits != 1 || misses != 1 {
		t.Errorf("hits=%d misses=%d", hits, misses)
	}
}

func TestPromptCacheToolsWithoutKey(t *testing.T) {
	cache := NewPromptCache()
	loads := 0
	load := func(context.Context) ([]Tool, error) {
		loads++
		return nil, nil
	}
	for i := 0; i < 2; i++ {
		if _, err := cache.Tools(context.Background(), "", load); err != nil {
			t.Fatal(err)
		}
	}
	if loads != 2 {
		t.Errorf("an empty key was cached: %d loads", loads)
	}
}

func TestPromptCacheNil(t *testing.T) {
	var cache *PromptCache
	if got := cache.System("base", []Tool{{Name: "t"}}); !strings.Contains(got, "<tool_call>") {
		t.Errorf("prompt = %q", got)
	}
	if _, err := cache.Tools(context.Background(), "k", func(context.Context) ([]Tool, error) {
		return []Tool{{Name: "t"}}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPromptCacheConcurrent(t *testing.T) {
	cache := NewPromptCache()
	tools := []Tool{{Name: "t"}}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := cache.System("shared", tools); !strings.Contains(got, "shared") {
				t.Errorf("prompt = %q", got)
			}
		}()
	}
	wg.Wait()
	if hits, misses := cache.Stats(); misses != 1 || hits != 31 {
		t.Errorf("hits=%d misses=%d", hits, misses)
	}
}
