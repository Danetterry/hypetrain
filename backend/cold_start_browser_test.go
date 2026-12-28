package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/robfig/cron/v3"
)

// Real serving routes and PostgreSQL. Only object contents, health probes
// and feed data are local fixtures; no paid model or third-party requests.
func TestColdStartBrowser(t *testing.T) {
	if os.Getenv("HYPETRAIN_TEST_BROWSER") != "1" {
		t.Skip("requires built UI and local Chromium")
	}
	db := coldTestDB(t)
	a, b := coldFeed(t, db, "Выбранный источник A"), coldFeed(t, db, "Выбранный источник B")
	for i := range 5 {
		insertColdArticle(t, db, &a, fmt.Sprintf("Реальный тестовый пост A%d", i), nil, float64(i))
		insertColdArticle(t, db, &b, fmt.Sprintf("Реальный тестовый пост B%d", i), nil, float64(i)+.1)
	}
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			io.WriteString(w, `{"models":[]}`)
		case "/healthz":
			w.WriteHeader(200)
		default:
			t.Errorf("unexpected service request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer svc.Close()
	cfg, err := loadConfig(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RSSHubURL, cfg.OllamaURL = svc.URL, svc.URL
	execCold(t, db, "UPDATE settings SET data=$1 WHERE id=1", cfg)
	objects := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"fixture"`)
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"content_text":"Local source body for cold start verification."}`)
	}))
	defer objects.Close()
	client, err := minio.New(strings.TrimPrefix(objects.URL, "http://"), &minio.Options{Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	p := &Pipeline{db: db, st: &Store{c: client, bucket: "articles"}, sched: cron.New()}
	server := httptest.NewServer(routes(db, p.st, p))
	cmd := exec.CommandContext(t.Context(), "node", "../frontend/tests/cold-start.mjs", server.URL)
	out, err := cmd.CombinedOutput()
	server.Close()
	deadline := time.Now().Add(10 * time.Second)
	for p.running.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("browser: %s: %v", out, err)
	}
	t.Log(strings.TrimSpace(string(out)))
	var ratings, fake int
	if err = db.QueryRow(t.Context(), "SELECT count(*) FILTER (WHERE feed_id IS NOT NULL AND user_rating IS NOT NULL),count(*) FILTER (WHERE feed_id IS NULL) FROM articles").Scan(&ratings, &fake); err != nil || ratings != 2 || fake != 0 {
		t.Fatal("unexpected persisted ratings/data", ratings, fake, err)
	}
}
