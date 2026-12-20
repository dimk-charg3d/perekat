package compute

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"
)

// CacheArtifact is one result file kept in the cache.
type CacheArtifact struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// CacheEntry is the stored result of one successful job: its output and the
// artifacts it produced, keyed by the command and its inputs.
type CacheEntry struct {
	Key         string          `json:"key"`
	Recipe      string          `json:"recipe,omitempty"`
	CreatedAt   time.Time       `json:"createdAt"`
	ExitCode    int             `json:"exitCode"`
	OutputBytes int64           `json:"outputBytes"`
	Log         []byte          `json:"log,omitempty"`
	Artifacts   []CacheArtifact `json:"artifacts,omitempty"`
}

// Size is the memory the entry holds.
func (e CacheEntry) Size() int64 {
	n := int64(len(e.Key) + len(e.Recipe) + len(e.Log))
	for _, a := range e.Artifacts {
		n += int64(len(a.Name) + len(a.Data))
	}
	return n
}

type cacheRecord struct {
	entry CacheEntry
	size  int64
}

// ResultCache is a bounded LRU cache of job results. It is safe for concurrent
// use. An entry that alone is larger than the byte budget is not stored.
type ResultCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	size       int64
	entries    map[string]cacheRecord
	order      []string // least recently used first
	hits       int
	misses     int
}

// NewResultCache returns a cache that keeps at most maxEntries entries and
// maxBytes of data; a non-positive value means no limit on that dimension.
func NewResultCache(maxEntries int, maxBytes int64) *ResultCache {
	return &ResultCache{maxEntries: maxEntries, maxBytes: maxBytes, entries: map[string]cacheRecord{}}
}

// MaxEntryBytes is the byte budget, for a producer deciding what to store.
func (c *ResultCache) MaxEntryBytes() int64 { return c.maxBytes }

// Get returns an entry and marks it recently used.
func (c *ResultCache) Get(key string) (CacheEntry, bool) {
	if c == nil || key == "" {
		return CacheEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ok := c.entries[key]
	if !ok {
		c.misses++
		return CacheEntry{}, false
	}
	c.hits++
	c.touchLocked(key)
	return rec.entry, true
}

// Put stores an entry, replacing an equal key and evicting the least recently
// used entries until it fits. It reports whether the entry was kept.
func (c *ResultCache) Put(entry CacheEntry) bool {
	if c == nil || entry.Key == "" {
		return false
	}
	size := entry.Size()
	if c.maxBytes > 0 && size > c.maxBytes {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.entries[entry.Key]; ok {
		c.size -= old.size
		delete(c.entries, entry.Key)
		c.removeOrderLocked(entry.Key)
	}
	for {
		overCount := c.maxEntries > 0 && len(c.entries) >= c.maxEntries
		overBytes := c.maxBytes > 0 && c.size+size > c.maxBytes
		if (!overCount && !overBytes) || len(c.order) == 0 {
			break
		}
		oldest := c.order[0]
		c.order = c.order[1:]
		rec := c.entries[oldest]
		c.size -= rec.size
		delete(c.entries, oldest)
	}
	entry.CreatedAt = time.Now()
	c.entries[entry.Key] = cacheRecord{entry: entry, size: size}
	c.size += size
	c.order = append(c.order, entry.Key)
	return true
}

// Len is the number of stored entries.
func (c *ResultCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// Stats returns hit and miss counts, entries and stored bytes.
func (c *ResultCache) Stats() (hits, misses, entries int, bytes int64) {
	if c == nil {
		return 0, 0, 0, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.misses, len(c.entries), c.size
}

func (c *ResultCache) touchLocked(key string) {
	c.removeOrderLocked(key)
	c.order = append(c.order, key)
}

func (c *ResultCache) removeOrderLocked(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(c.order[:i], c.order[i+1:]...)
			return
		}
	}
}

// CacheKey identifies one job by its command and inputs: the recipe, the
// resolved argv, the arguments, and the contents of every argument that names
// a regular file. Two runs with the same key have the same result.
func CacheKey(recipe string, argv []string, args map[string]string) (string, error) {
	h := sha256.New()
	writeField(h, "recipe", recipe)
	for _, a := range argv {
		writeField(h, "argv", a)
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := args[k]
		writeField(h, "arg:"+k, v)
		info, err := os.Stat(v)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		sum, err := hashFile(v)
		if err != nil {
			return "", err
		}
		writeField(h, "file:"+k, sum)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// writeField feeds one length-prefixed field, so "a"+"bc" cannot collide with
// "ab"+"c".
func writeField(h hash.Hash, name, value string) {
	h.Write([]byte(name))
	h.Write([]byte{0})
	h.Write([]byte(strconv.Itoa(len(value))))
	h.Write([]byte{':'})
	h.Write([]byte(value))
}

// errCacheTooLarge means a file did not fit the cache budget.
var errCacheTooLarge = errors.New("compute: the result is too large for the cache")
