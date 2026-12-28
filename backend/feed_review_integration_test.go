package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
	"github.com/robfig/cron/v3"
)

// End-to-end through the serving routes, real PostgreSQL and MinIO Go SDK.
// The external HTTP services are fixtures; no Reddit, Ollama or S3 account.
func TestSourceReviewRefreshIntegration(t *testing.T) {
	url := os.Getenv("HYPETRAIN_TEST_DB")
	if url == "" {
		t.Skip("requires disposable PostgreSQL + pgvector")
	}
	ctx := t.Context()
	control, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	schema := fmt.Sprintf("source_review_%d", time.Now().UnixNano())
	if _, err = control.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS vector; CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer control.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for i := 0; i < 2; i++ {
		if err = migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	if err = initConfig(ctx, db); err != nil {
		t.Fatal(err)
	}
	setOfficialReddit(t)
	t.Setenv("MEDIA_CACHE_DIR", t.TempDir())
	const marker = "PRIVATE-SYNTHETIC-CANARY"
	services := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/radar/rules":
			http.Error(w, marker, 503)
		case "/api/tags":
			io.WriteString(w, `{"models":[{"name":"qwen3-embedding:4b"}]}`)
		case "/api/embed":
			v := make([]float32, embedDims)
			v[0] = 1
			json.NewEncoder(w).Encode(map[string]any{"embeddings": [][]float32{v}})
		default:
			w.WriteHeader(200)
		}
	}))
	defer services.Close()
	cfg := defaultConfig()
	cfg.RSSHubURL, cfg.OllamaURL = services.URL, services.URL
	if _, err = db.Exec(ctx, "UPDATE settings SET data=$1 WHERE id=1", cfg); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, `DELETE FROM feeds; INSERT INTO feeds(route,title,source) VALUES('Reddit API/r/fixture','Fixture','{"kind":"reddit","url":"Fixture","proxy":"direct"}')`); err != nil {
		t.Fatal(err)
	}

	redirectOld := publicClient
	stateOld := activeProxy.Load()
	defer func() { publicClient = redirectOld; activeProxy.Store(stateOld); officialReddit = redditAPIState{} }()
	officialReddit = redditAPIState{}
	var tokens, listings, forbidden atomic.Int32
	publicClient = &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == "POST" && r.URL.Host == "www.reddit.com" && r.URL.Path == "/api/v1/access_token":
			tokens.Add(1)
			return fixtureResponse(r, 200, `{"access_token":"TEST_ONLY","token_type":"bearer","expires_in":3600}`), nil
		case r.Method == "GET" && r.URL.Host == "oauth.reddit.com" && r.URL.Path == "/r/Fixture/new" && r.Header.Get("Authorization") == "Bearer TEST_ONLY":
			listings.Add(1)
			return fixtureResponse(r, 200, `{"kind":"Listing","data":{"children":[{"kind":"t3","data":{"id":"a100","subreddit":"Fixture","title":"Fixture post","selftext":"Body","created_utc":1700000000,"permalink":"/r/Fixture/comments/a100/test/"}}]}}`), nil
		default:
			forbidden.Add(1)
			return nil, fmt.Errorf("unexpected Reddit destination %s", r.URL.Host)
		}
	})}
	// Isolate auto previews too; the form never sends traffic to an outside site.
	activeProxy.Store(&proxyState{config: proxyConfig{Mode: "direct"}, client: &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "review-fixture.invalid" {
			return nil, fmt.Errorf("unexpected preview host")
		}
		return fixtureResponse(r, 200, twitterFixture), nil
	})}})

	var full atomic.Bool
	full.Store(true)
	var writes atomic.Int32
	var objects sync.Map
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PUT":
			writes.Add(1)
			if full.Load() {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(507)
				fmt.Fprintf(w, "<Error><Code>XMinioStorageFull</Code><Message>%s</Message><RequestId>fake</RequestId></Error>", marker)
				return
			}
			var body io.Reader = r.Body
			if r.Header.Get("X-Amz-Decoded-Content-Length") != "" {
				body = httputil.NewChunkedReader(body)
			}
			raw, err := io.ReadAll(body)
			if err != nil || !json.Valid(raw) {
				http.Error(w, "bad fixture payload", 400)
				return
			}
			objects.Store(r.URL.Path, raw)
			w.Header().Set("ETag", `"fixture"`)
		case "GET", "HEAD":
			raw, ok := objects.Load(r.URL.Path)
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("ETag", `"fixture"`)
			w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, "%s", raw.([]byte))
		default:
			http.Error(w, "unexpected fixture method", 400)
		}
	}))
	defer s3.Close()
	objectClient, err := minio.New(strings.TrimPrefix(s3.URL, "http://"), &minio.Options{Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	p := &Pipeline{db: db, st: &Store{c: objectClient, bucket: "articles"}, sched: cron.New()}
	handler := routes(db, p.st, p)
	api := func(path string, status int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != status || strings.Contains(w.Body.String(), marker) {
			t.Fatalf("status=%d or redaction failed: %s", w.Code, path)
		}
		return w.Body.Bytes()
	}
	feed := func() Feed {
		t.Helper()
		var feeds []Feed
		if err := json.Unmarshal(api("/api/feeds", 200), &feeds); err != nil || len(feeds) != 1 {
			t.Fatal("missing feed", err, len(feeds))
		}
		return feeds[0]
	}

	if n := p.fetchAll(ctx, cfg); n != 0 {
		t.Fatal("stored article on failed write")
	}
	broken := feed()
	if broken.LastErrorCode != "storage_full" || broken.LastError == "" || broken.Articles != 0 {
		t.Fatal(broken)
	}
	e := feedJournal.snapshot()[0]
	if e.Operation != "refresh" || e.Source != "reddit-api" || e.HTTPStatus != 507 || e.Category != "storage_full" || e.FeedID != broken.ID || e.Outcome != "error" {
		t.Fatal(e)
	}
	if listings.Load() != 1 || tokens.Load() != 1 || forbidden.Load() != 0 || writes.Load() != 1 {
		t.Fatal("first refresh traffic", listings.Load(), tokens.Load(), forbidden.Load(), writes.Load())
	}
	if out := api("/api/resolve?url="+marker, 502); strings.Contains(string(out), services.URL) {
		t.Fatal("adapter location leaked")
	}
	if e := feedJournal.snapshot()[0]; e.Operation != "resolve" || e.HTTPStatus != 503 || e.Category != "http" {
		t.Fatal(e)
	}
	api("/api/source-journal", 200)

	full.Store(false) // free disk space; keep the failed database row until retry
	if os.Getenv("HYPETRAIN_TEST_BROWSER") == "1" {
		server := httptest.NewServer(handler)
		cmd := exec.CommandContext(ctx, "node", "../frontend/tests/feed-review.mjs", server.URL)
		out, err := cmd.CombinedOutput()
		server.Close()
		deadline := time.Now().Add(15 * time.Second)
		for p.running.Load() && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if err != nil {
			t.Fatalf("browser: %s: %v", out, err)
		}
		t.Log(strings.TrimSpace(string(out)))
	} else if n := p.fetchAll(ctx, cfg); n != 1 {
		t.Fatal("retry did not ingest post", n)
	}
	ok := feed()
	if ok.LastErrorCode != "" || ok.LastError != "" || ok.Articles != 1 || ok.ID != broken.ID {
		t.Fatal("stale capacity error or post missing", ok)
	}
	if listings.Load() != 2 || tokens.Load() != 1 || forbidden.Load() != 0 || writes.Load() != 2 {
		t.Fatal("recovery traffic", listings.Load(), tokens.Load(), forbidden.Load(), writes.Load())
	}
}

func TestObjectStoreDoesNotTrustCapacityProse(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(403)
		io.WriteString(w, "<Error><Code>AccessDenied</Code><Message>Storage backend has reached its minimum free drive threshold.</Message></Error>")
	}))
	defer s.Close()
	c, err := minio.New(strings.TrimPrefix(s.URL, "http://"), &minio.Options{Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	err = (&Store{c: c, bucket: "articles"}).Put(t.Context(), "key", []byte("{}"))
	if err == nil || diagnoseSource(err).category == "storage_full" || strings.Contains(safeSourceMessage(err), "Storage backend") {
		t.Fatal("misclassified non-capacity error")
	}
}
