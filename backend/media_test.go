package main

import (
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
		cache := newMediaCache(dir)
		cache.client = origin.Client()
		req := httptest.NewRequest("GET", "/api/media?url="+url.QueryEscape(origin.URL+path), nil)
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
