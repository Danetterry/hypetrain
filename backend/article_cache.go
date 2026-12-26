package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

const (
	articleCacheBytes   = 16 << 20
	articleCacheEntries = 128
	articleCacheTTL     = 2 * time.Minute
)

// Cache only immutable object data, never ratings, permissions or feed
// settings. A request must resolve the current article in PostgreSQL first.
type articleCache struct {
	mu      sync.Mutex
	entries map[string]*cachedArticle
	bytes   int
}

type cachedArticle struct {
	id      int64
	ready   chan struct{}
	data    []byte
	err     error
	expires time.Time
	used    time.Time
}

func (c *articleCache) remove(key string) {
	if entry := c.entries[key]; entry != nil {
		c.bytes -= cap(entry.data)
		delete(c.entries, key)
	}
}

func (c *articleCache) invalidate(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.remove(key)
}

// Evict the least recently used completed entry. Never evict a running
// read to make room: readers waiting on it should share its result.
func (c *articleCache) evict() bool {
	var oldest *cachedArticle
	var victim string
	for key, e := range c.entries {
		if !e.expires.IsZero() && (oldest == nil || e.used.Before(oldest.used)) {
			oldest, victim = e, key
		}
	}
	if oldest == nil {
		return false
	}
	c.remove(victim)
	return true
}

// The first caller owns the read. Later callers can stop waiting without
// canceling someone else's request.
func (c *articleCache) claim(key string, id int64) (*cachedArticle, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if e := c.entries[key]; e != nil && e.id == id && (e.expires.IsZero() || now.Before(e.expires)) {
		e.used = now
		return e, false
	}
	c.remove(key)
	if c.entries == nil {
		c.entries = make(map[string]*cachedArticle)
	}
	e := &cachedArticle{id: id, ready: make(chan struct{})}
	if len(c.entries) < articleCacheEntries || c.evict() {
		c.entries[key] = e
	}
	return e, true
}

func (c *articleCache) finish(key string, e *cachedArticle, data []byte, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer close(e.ready)
	// An intervening Put or reimport invalidates even an unfinished read.
	if c.entries[key] == e {
		if err != nil || cap(data) > articleCacheBytes {
			c.remove(key)
		} else {
			for c.bytes+cap(data) > articleCacheBytes {
				c.evict()
			}
			c.bytes += cap(data)
			e.used = time.Now()
			e.expires = e.used.Add(articleCacheTTL)
		}
	}
	e.data, e.err = data, err
}

func (c *articleCache) get(ctx context.Context, key string, id int64, load func() ([]byte, error)) ([]byte, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e, owner := c.claim(key, id)
		if owner {
			data, err := load()
			if err == nil && !json.Valid(data) {
				err = errors.New("некорректный JSON статьи")
			}
			c.finish(key, e, data, err)
			return data, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-e.ready:
			// If the owner left mid-read, a still-active tab can take over.
			if errors.Is(e.err, context.Canceled) || errors.Is(e.err, context.DeadlineExceeded) {
				continue
			}
			return e.data, e.err
		}
	}
}
