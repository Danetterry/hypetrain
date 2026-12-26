package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
)

func TestMediaCache(t *testing.T) {
	var calls atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/bad" {
			http.Error(w, "failed", 500)
			return
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Write([]byte("abcdefgh"))
	}))
	defer origin.Close()
	dir := t.TempDir()
	get := func(path, span string) *httptest.ResponseRecorder {
		cache := newMediaCache(dir, func(_ context.Context, id int) (*http.Client, error) {
			if id != 42 {
				t.Fatalf("feed id = %d", id)
			}
			return origin.Client(), nil
		})
		req := httptest.NewRequest("GET", "/api/media?feed_id=42&url="+url.QueryEscape(origin.URL+path), nil)
		if span != "" {
			req.Header.Set("Range", span)
		}
		w := httptest.NewRecorder()
		cache.ServeHTTP(w, req)
		return w
	}
	if w := get("/clip", "bytes=2-4"); w.Code != 206 || w.Body.String() != "cde" || w.Header().Get("Content-Range") != "bytes 2-4/8" {
		t.Fatal(w)
	}
	if w := get("/clip", ""); w.Code != 200 || w.Body.String() != "abcdefgh" || w.Header().Get("Content-Type") != "video/mp4" || calls.Load() != 1 {
		t.Fatal(w, calls.Load())
	}
	for range 2 {
		if w := get("/bad", ""); w.Code != 502 {
			t.Fatal(w)
		}
	}
	if calls.Load() != 3 {
		t.Fatal("cached error")
	}
}

func TestMediaDefaultRoute(t *testing.T) {
	t.Setenv("MEDIA_CACHE_DIR", t.TempDir())
	handler := routes(nil, nil, nil)
	// A changed global route must apply to old links without a feed ID.
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write([]byte("image"))
	}))
	defer origin.Close()
	previous := activeProxy.Swap(&proxyState{client: origin.Client()})
	defer activeProxy.Store(previous)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/media?url="+url.QueryEscape(origin.URL+"/photo.jpg"), nil))
	if w.Code != 200 || w.Body.String() != "image" {
		t.Fatal(w)
	}
}

func TestMediaCacheIsolatedByFeed(t *testing.T) {
	cache := newMediaCache(t.TempDir(), func(ctx context.Context, id int) (*http.Client, error) {
		if id == 3 {
			return nil, context.Canceled
		}
		return &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
			resp := fixtureResponse(r, 200, fmt.Sprint(id))
			resp.Header.Set("Content-Type", "image/png")
			return resp, nil
		})}, nil
	})
	for _, tc := range []struct{ id, status int }{{1, 200}, {2, 200}, {3, 502}, {1, 200}} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", fmt.Sprintf("/api/media?url=https://example.org/photo&feed_id=%d", tc.id), nil)
		cache.ServeHTTP(w, req)
		if w.Code != tc.status || tc.status == 200 && w.Body.String() != fmt.Sprint(tc.id) {
			t.Errorf("feed %d: got %d %q", tc.id, w.Code, w.Body.String())
		}
	}
}
