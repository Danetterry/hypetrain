package main

import (
	"encoding/json"
	"testing"
)

// a slice of RSSHub's /api/radar/rules, in its real shape
const radarFixture = `{
	"t.me": {"_name": "Telegram", ".": [{"title": "Channel", "source": ["/s/:username"], "target": "/telegram/channel/:username"}]},
	"github.com": {"_name": "GitHub", ".": [
		{"title": "Repo Issues", "source": ["/:user/:repo/issues", "/:user/:repo/issues/:id"], "target": "/github/issue/:user/:repo"},
		{"title": "User Activities", "source": ["/:user"], "target": "/github/activity/:user"}]},
	"youtube.com": {"_name": "YouTube", "www": [
		{"title": "Video", "source": ["/watch?v=:id"], "target": "/youtube/video/:id"},
		{"title": "Handle", "source": ["/@:handle"], "target": "/youtube/user/@:handle/:embed?"}]},
	"habr.com": {"_name": "Habr", ".": [{"title": "Hub", "source": ["/ru/hubs/:hub/*"], "target": "/habr/hub/:hub"}]}
}`

func TestResolve(t *testing.T) {
	var rules map[string]map[string]json.RawMessage
	if err := json.Unmarshal([]byte(radarFixture), &rules); err != nil {
		t.Fatal(err)
	}
	for link, want := range map[string]string{
		"https://t.me/medvedev_telegram":            "/telegram/channel/medvedev_telegram",
		"t.me/s/durov":                              "/telegram/channel/durov",
		"https://github.com/golang/go/issues/42":    "/github/issue/golang/go",
		"https://github.com/torvalds/":              "/github/activity/torvalds",
		"https://www.youtube.com/watch?v=abc&t=10s": "/youtube/video/abc",
		"youtube.com/@veritasium":                   "/youtube/user/@veritasium",
		"https://m.youtube.com/@veritasium":         "/youtube/user/@veritasium",
		"https://habr.com/ru/hubs/go/articles/":     "/habr/hub/go",
	} {
		got := resolve(rules, link)
		if len(got) == 0 || got[0].Route != want {
			t.Errorf("%s: got %+v, want %s", link, got, want)
		}
	}
	if got := resolve(rules, "https://example.com/feed"); len(got) != 0 {
		t.Errorf("unknown site matched: %+v", got)
	}
	if got := resolve(rules, "https://www.youtube.com/watch"); len(got) != 0 {
		t.Errorf("missing query param matched: %+v", got)
	}
}
