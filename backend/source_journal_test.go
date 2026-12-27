package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestJournalPreviewErrorsRedacted(t *testing.T) {
	const hidden = "supersecret-token-PERSON-42"
	for _, tc := range []struct {
		name       string
		status     int
		body       string
		failure    error
		category   string
		wantStatus int
	}{
		{"503", 503, "upstream body " + hidden, nil, "http", 503},
		{"503 auth", 503, "ConfigNotFoundError invalid credentials " + hidden, nil, "auth", 503},
		{"401", 401, hidden, nil, "auth", 401},
		{"403", 403, hidden, nil, "auth", 403},
		{"429", 429, hidden, nil, "rate_limit", 429},
		{"DNS", 0, "", &net.DNSError{Err: "no such host", Name: hidden, IsNotFound: true}, "dns", 0},
		{"deadline", 0, "", context.DeadlineExceeded, "timeout", 0},
		{"parse", 200, "not a feed " + hidden, nil, "parse", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockAdapter(t, func(r *http.Request) (*http.Response, error) {
				if tc.failure != nil {
					return nil, tc.failure
				}
				return fixtureResponse(r, tc.status, tc.body), nil
			})
			w := httptest.NewRecorder()
			previewSource(w, httptest.NewRequest("POST", "/api/feeds/preview", strings.NewReader(`{"kind":"hub","url":"/twitter/user/OpenAI?token=`+hidden+`","name":"`+hidden+`","proxy":"xray"}`)), "")
			if w.Code != 422 || strings.Contains(w.Body.String(), hidden) {
				t.Fatal(w.Code, w.Body)
			}
			entry := feedJournal.snapshot()[0]
			if entry.Operation != "preview" || entry.Source != "rsshub/twitter" || entry.Transport != "xray" || entry.Outcome != "error" || entry.Category != tc.category || entry.HTTPStatus != tc.wantStatus || entry.Message == "" || entry.Action == "" {
				t.Fatal(entry)
			}
			data, _ := json.Marshal(entry)
			if strings.Contains(string(data), hidden) || strings.Contains(string(data), "OpenAI") || strings.Contains(string(data), "token=") {
				t.Fatal(string(data))
			}
		})
	}
	w := httptest.NewRecorder()
	sourceJournalHandler(w, httptest.NewRequest("GET", "/api/source-journal", nil))
	var entries []sourceJournalEntry
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &entries) != nil || len(entries) == 0 || strings.Contains(w.Body.String(), hidden) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestJournalRingAndOperationRedaction(t *testing.T) {
	j := sourceJournal{}
	secret := "credentials@example.invalid:private"
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 23; k++ {
				j.record("refresh", &Source{Kind: "bridge", Bridge: "arbitrary-" + secret, Name: secret, URL: "https://" + secret, Proxy: "fixed:" + secret}, "", 42, errors.New(secret), false)
			}
		}()
	}
	wg.Wait()
	entries := j.snapshot()
	if len(entries) != sourceJournalCapacity || entries[0].ID != 230 || entries[len(entries)-1].ID != 51 {
		t.Fatal(len(entries), entries[0].ID)
	}
	for i, e := range entries {
		if e.Operation != "refresh" || e.FeedID != 42 || e.Source != "rss-bridge" || e.Transport != "fixed" || e.ID != 230-uint64(i) || e.Category != "internal" {
			t.Fatal(e)
		}
	}
	raw, _ := json.Marshal(entries)
	if strings.Contains(string(raw), secret) {
		t.Fatal("private token in journal")
	}
	j.record("add", &Source{Kind: "feed", Proxy: "direct"}, "", 7, nil, false)
	e := j.snapshot()[0]
	if e.Operation != "add" || e.Outcome != "ok" || e.FeedID != 7 || e.Category != "" {
		t.Fatal(e)
	}
}

func TestJournalAddInvalidRequest(t *testing.T) {
	t.Setenv("MEDIA_CACHE_DIR", t.TempDir())
	mux := routes(nil, nil, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/feeds", strings.NewReader(`{"source":{"kind":"unknown","url":"secret-input"}}`)))
	if w.Code != 400 || strings.Contains(w.Body.String(), "secret-input") {
		t.Fatal(w.Code, w.Body)
	}
	e := feedJournal.snapshot()[0]
	if e.Operation != "add" || e.Outcome != "error" || e.Category != "invalid" {
		t.Fatal(e)
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/source-journal", nil))
	if w.Code != 200 || strings.Contains(w.Body.String(), "secret-input") {
		t.Fatal(w.Code, w.Body)
	}
}
