package main

import (
	"sync"
	"time"
)

// A session's passive-observation cutoff: explicit ratings, new articles and
// background scoring remain live; the current visible slate does not chase
// its own seen/read signals every three seconds. No DB access or durable
// session identifiers. Bound the in-memory cache even with many tabs.
type fastSessionAnchor struct{ start, last time.Time }
type fastSessions struct {
	mu      sync.Mutex
	anchors map[string]fastSessionAnchor
}

func (s *fastSessions) cutoff(key string, now time.Time) *time.Time {
	if key == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.anchors == nil {
		s.anchors = make(map[string]fastSessionAnchor)
	}
	entry, ok := s.anchors[key]
	if ok && now.Sub(entry.start) < time.Hour {
		entry.last = now
		s.anchors[key] = entry
		return &entry.start
	}
	// An hour-long live session can incorporate old observations without
	// indefinite suppression; normal foreground refreshes share one cutoff.
	if len(s.anchors) >= 256 && !ok {
		var oldest string
		var age time.Time
		for k, v := range s.anchors {
			if oldest == "" || v.last.Before(age) {
				oldest, age = k, v.last
			}
		}
		delete(s.anchors, oldest)
	}
	s.anchors[key] = fastSessionAnchor{now, now}
	return &now
}
