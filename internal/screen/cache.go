package screen

import (
	"container/list"
	"sync"
	"time"
)

// Defaults of the frame cache: a handful of devices, and a frame that is old
// enough to be misleading is forgotten.
const (
	DefaultCacheSize = 8
	DefaultCacheTTL  = 30 * time.Second
)

// Cache remembers the last frame of each device. It is small on purpose: it
// exists to answer "nothing changed" and to give a gesture a frame to bind to,
// not to keep a history.
//
// It is safe for concurrent use, and it is an LRU over devices with a TTL.
type Cache struct {
	mu    sync.Mutex
	ttl   time.Duration
	max   int
	order *list.List
	items map[string]*list.Element
	now   func() time.Time
}

type cacheEntry struct {
	scope string
	frame Frame
	at    time.Time
}

// NewCache returns a cache of at most max devices whose frames live for ttl.
// Zero or negative values use the defaults.
func NewCache(max int, ttl time.Duration) *Cache {
	if max <= 0 {
		max = DefaultCacheSize
	}
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	return &Cache{
		ttl:   ttl,
		max:   max,
		order: list.New(),
		items: make(map[string]*list.Element),
		now:   time.Now,
	}
}

// Put records the newest frame of a device, replacing the previous one.
func (c *Cache) Put(scope string, f Frame) {
	c.mu.Lock()
	defer c.mu.Unlock()
	at := c.now()
	if f.At.IsZero() {
		f.At = at
	}
	if el, ok := c.items[scope]; ok {
		el.Value.(*cacheEntry).frame = f
		el.Value.(*cacheEntry).at = at
		c.order.MoveToFront(el)
		return
	}
	el := c.order.PushFront(&cacheEntry{scope: scope, frame: f, at: at})
	c.items[scope] = el
	for c.order.Len() > c.max {
		oldest := c.order.Back()
		if oldest == nil {
			break
		}
		c.order.Remove(oldest)
		delete(c.items, oldest.Value.(*cacheEntry).scope)
	}
}

// Latest returns the newest frame of a device. An expired frame is removed
// and reported as absent: a gesture bound to it would be a guess.
func (c *Cache) Latest(scope string) (Frame, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[scope]
	if !ok {
		return Frame{}, false
	}
	entry := el.Value.(*cacheEntry)
	if c.now().Sub(entry.at) > c.ttl {
		c.order.Remove(el)
		delete(c.items, scope)
		return Frame{}, false
	}
	c.order.MoveToFront(el)
	return entry.frame, true
}

// Sweep drops every expired frame. It is called on access of a device, and it
// is here for a daemon that wants to clean up while idle.
func (c *Cache) Sweep() {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	for el := c.order.Back(); el != nil; {
		prev := el.Prev()
		entry := el.Value.(*cacheEntry)
		if now.Sub(entry.at) > c.ttl {
			c.order.Remove(el)
			delete(c.items, entry.scope)
		}
		el = prev
	}
}

// Len is the number of remembered devices.
func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}
