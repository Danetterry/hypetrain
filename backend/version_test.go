package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestVersionValidation(t *testing.T) {
	for value, want := range map[string]string{
		"c360879ca348079f9bcd5b23450f402bfb8f2483": "c360879",
		"942e5a8": "942e5a8", "": "unknown", "unknown": "unknown", "1234": "unknown",
		"abc1234 -X secret": "unknown", "ABCDEF1": "unknown",
	} {
		if got := shortVersion(value); got != want {
			t.Fatal(value, got, want)
		}
	}
	old := buildVersion
	defer func() { buildVersion = old }()
	buildVersion = "c360879ca348079f9bcd5b23450f402bfb8f2483"
	w := httptest.NewRecorder()
	t.Setenv("MEDIA_CACHE_DIR", t.TempDir())
	routes(nil, nil, nil).ServeHTTP(w, httptest.NewRequest("GET", "/api/version", nil))
	var result struct {
		Version string `json:"version"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Version != "c360879" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Body)
	}
}

func TestVersionBuildStamp(t *testing.T) {
	if want := os.Getenv("HYPETRAIN_EXPECT_VERSION"); want != "" && shortVersion(buildVersion) != want {
		t.Fatal("compiled version", shortVersion(buildVersion), "want", want)
	}
}

func TestLiveSourceJournalAndVersion(t *testing.T) {
	t.Setenv("MEDIA_CACHE_DIR", t.TempDir())
	srv := httptest.NewServer(routes(nil, nil, nil))
	defer srv.Close()
	client := srv.Client()
	r, err := client.Post(srv.URL+"/api/feeds", "application/json", strings.NewReader(`{"source":{"kind":"unknown","url":"private-input"}}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 400 {
		t.Fatal(r.StatusCode)
	}
	r, err = client.Get(srv.URL + "/api/source-journal")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	var entries []sourceJournalEntry
	if r.StatusCode != 200 || r.Header.Get("Cache-Control") != "no-store" || json.NewDecoder(r.Body).Decode(&entries) != nil || len(entries) == 0 || entries[0].Category != "invalid" {
		t.Fatal("journal", r.StatusCode, entries)
	}
	raw, _ := json.Marshal(entries)
	if strings.Contains(string(raw), "private-input") {
		t.Fatal("private input leaked")
	}
	r2, err := client.Get(srv.URL + "/api/version")
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Body.Close()
	var version struct {
		Version string `json:"version"`
	}
	if r2.StatusCode != 200 || r2.Header.Get("Cache-Control") != "no-store" || json.NewDecoder(r2.Body).Decode(&version) != nil || version.Version != shortVersion(buildVersion) {
		t.Fatal("version", r2.StatusCode, version)
	}
	if want := os.Getenv("HYPETRAIN_EXPECT_VERSION"); want != "" && version.Version != want {
		t.Fatal("compiled version endpoint", version.Version, want)
	}
}
