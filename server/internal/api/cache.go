package api

import (
	"sync"
	"time"
)

// ttlCache is a small in-memory cache with a size cap: one process serves every request, so this does what
// Redis did for answers like place searches. When full, expired entries go first, then the oldest.
type ttlCache[V any] struct {
	mu  sync.Mutex
	max int
	m   map[string]cached[V]
}

type cached[V any] struct {
	v     V
	until time.Time
}

func newCache[V any](max int) *ttlCache[V] { return &ttlCache[V]{max: max, m: map[string]cached[V]{}} }

func (c *ttlCache[V]) get(k string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if !ok || time.Now().After(e.until) {
		var zero V
		return zero, false
	}
	return e.v, true
}

func (c *ttlCache[V]) set(k string, v V, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= c.max {
		now := time.Now()
		oldest, at := "", now.Add(100*365*24*time.Hour)
		for key, e := range c.m {
			if now.After(e.until) {
				delete(c.m, key)
			} else if e.until.Before(at) {
				oldest, at = key, e.until
			}
		}
		if len(c.m) >= c.max {
			delete(c.m, oldest)
		}
	}
	c.m[k] = cached[V]{v, time.Now().Add(ttl)}
}

func (c *ttlCache[V]) del(k string) {
	c.mu.Lock()
	delete(c.m, k)
	c.mu.Unlock()
}

func (c *ttlCache[V]) clear() {
	c.mu.Lock()
	clear(c.m)
	c.mu.Unlock()
}
