// Package cache is a bounded in-memory cache.
package cache

import (
	"container/list"
	"sync"
)

// Cache keeps results that depend only on commit IDs and so never go stale.
// Keys start with the repo ID, and callers check access before they ask, so
// nothing leaks from one repo to another.
type Cache struct {
	mu   sync.Mutex
	max  int
	size int
	m    map[string]*list.Element
	lru  *list.List // most recent first
}

type cached struct {
	key  string
	v    any
	size int
}

// New returns a cache that holds about max bytes.
func New(max int) *Cache {
	return &Cache{max: max, m: map[string]*list.Element{}, lru: list.New()}
}

func (c *Cache) get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok {
		return nil, false
	}
	c.lru.MoveToFront(e)
	return e.Value.(cached).v, true
}

func (c *Cache) put(key string, v any, size int) {
	size += len(key) + 200
	if size > c.max/4 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[key]; ok {
		return
	}
	c.m[key] = c.lru.PushFront(cached{key, v, size})
	for c.size += size; c.size > c.max; {
		e := c.lru.Back()
		old := c.lru.Remove(e).(cached)
		delete(c.m, old.key)
		c.size -= old.size
	}
}

// Through returns the cached value or computes it. f also returns its size.
func Through[T any](c *Cache, key string, f func() (T, int, error)) (T, error) {
	if v, ok := c.get(key); ok {
		return v.(T), nil
	}
	v, size, err := f()
	if err == nil {
		c.put(key, v, size)
	}
	return v, err
}
