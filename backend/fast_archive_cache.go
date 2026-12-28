package main

import (
	"sync"
	"time"
)

// Cache only the IDs from the relatively costly archival retrieval, not
// rankings, user scores, article content or vectors. Every response still
// recomputes relevance and rechecks eligibility. A committed explicit rating
// immediately invalidates the cache; otherwise it expires on demand.
// No background polling or database reads are added.
type fastArchiveKey struct {
	session, folder    string
	feed               int64
	hasFolder, hasFeed bool
}

func archiveKey(session string, folder *string, feedID *int64) fastArchiveKey {
	key := fastArchiveKey{session: session}
	if folder != nil {
		key.folder = *folder
		key.hasFolder = true
	}
	if feedID != nil {
		key.feed = *feedID
		key.hasFeed = true
	}
	return key
}

type fastArchiveEntry struct {
	ids     []int64
	created time.Time
}
type fastArchiveCache struct {
	mu         sync.Mutex
	generation uint64
	entries    map[fastArchiveKey]fastArchiveEntry
}

func (c *fastArchiveCache) lookup(key fastArchiveKey, now time.Time) ([]int64, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || now.Sub(e.created) >= 45*time.Second {
		return nil, c.generation
	}
	// The nonnil empty slice is a cached empty retrieval, not a cache miss.
	return append(make([]int64, 0, len(e.ids)), e.ids...), c.generation
}
func (c *fastArchiveCache) store(key fastArchiveKey, now time.Time, ids []int64, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation != c.generation {
		return
	} // rating committed while query was in flight
	if c.entries == nil {
		c.entries = make(map[fastArchiveKey]fastArchiveEntry)
	}
	if _, ok := c.entries[key]; !ok && len(c.entries) >= 128 {
		var oldest fastArchiveKey
		var oldestTime time.Time
		for k, v := range c.entries {
			if oldestTime.IsZero() || v.created.Before(oldestTime) {
				oldest, oldestTime = k, v.created
			}
		}
		delete(c.entries, oldest)
	}
	c.entries[key] = fastArchiveEntry{append(make([]int64, 0, min(24, len(ids))), ids[:min(24, len(ids))]...), now}
}
func (c *fastArchiveCache) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	clear(c.entries)
}
