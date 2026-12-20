package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
)

// PromptCache memoizes the rendered system prompt and the tool list of an
// agent. The loop sends the same prefix on every step, and repeated runs with
// the same model reuse it too; a stable prefix also lets a model server reuse
// its KV cache instead of re-reading the instructions each turn.
//
// A PromptCache is safe for concurrent use. The zero value is not usable: call
// NewPromptCache.
type PromptCache struct {
	mu      sync.Mutex
	prompts map[string]string
	tools   map[string][]Tool
	hits    int
	misses  int
}

// NewPromptCache builds an empty cache.
func NewPromptCache() *PromptCache {
	return &PromptCache{prompts: map[string]string{}, tools: map[string][]Tool{}}
}

// System returns base plus the tool-call instructions when tools are offered,
// cached by the exact inputs. The same base and tools always give the same
// string, so the model sees a stable prefix.
func (c *PromptCache) System(base string, tools []Tool) string {
	if c == nil {
		if len(tools) > 0 {
			return base + "\n\n" + toolCallInstructions
		}
		return base
	}
	key := base + "\x00" + toolDigest(tools)
	c.mu.Lock()
	if prompt, ok := c.prompts[key]; ok {
		c.hits++
		c.mu.Unlock()
		return prompt
	}
	c.mu.Unlock()

	prompt := base
	if len(tools) > 0 {
		prompt += "\n\n" + toolCallInstructions
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if cached, ok := c.prompts[key]; ok {
		c.hits++
		return cached
	}
	c.prompts[key] = prompt
	c.misses++
	return prompt
}

// Tools returns the tool list for key, loading it once. A key of "" disables
// caching and always calls load. The returned slice is a copy: a caller may
// reorder or edit it without touching the cache.
func (c *PromptCache) Tools(ctx context.Context, key string, load func(context.Context) ([]Tool, error)) ([]Tool, error) {
	if c == nil || key == "" {
		return load(ctx)
	}
	c.mu.Lock()
	if cached, ok := c.tools[key]; ok {
		c.hits++
		c.mu.Unlock()
		return append([]Tool(nil), cached...), nil
	}
	c.mu.Unlock()

	tools, err := load(ctx)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if cached, ok := c.tools[key]; ok {
		// Another caller loaded it while this one was waiting.
		c.hits++
		return append([]Tool(nil), cached...), nil
	}
	c.tools[key] = append([]Tool(nil), tools...)
	c.misses++
	return tools, nil
}

// Stats reports cache hits and misses, for tests and diagnostics.
func (c *PromptCache) Stats() (hits, misses int) {
	if c == nil {
		return 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.misses
}

// toolDigest fingerprints a tool list so a changed description or schema is a
// different cache entry.
func toolDigest(tools []Tool) string {
	h := sha256.New()
	for _, t := range tools {
		for _, field := range []string{t.Name, t.Description, t.Schema} {
			h.Write([]byte(field))
			h.Write([]byte{0})
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}
