package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
)

func TestStoreArticleDoesNotPublishUntilObjectStored(t *testing.T) {
	dsn := os.Getenv("HYPETRAIN_TEST_DB")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL + pgvector")
	}
	ctx := t.Context()
	ctl, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer ctl.Close()
	schema := fmt.Sprintf("store_atomic_%d", time.Now().UnixNano())
	if _, err = ctl.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS vector; CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer ctl.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 4
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var feedID int
	if err := db.QueryRow(ctx, "INSERT INTO feeds(route) VALUES('/atomic') RETURNING id").Scan(&feedID); err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var stalled atomic.Bool
	stalled.Store(true)
	var puts atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PUT" {
			t.Errorf("unexpected store method: %s", r.Method)
			w.WriteHeader(405)
			return
		}
		puts.Add(1)
		io.Copy(io.Discard, r.Body)
		if stalled.Load() {
			select {
			case entered <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		w.Header().Set("ETag", "\"stored\"")
	}))
	defer func() { close(release); peer.Close() }()
	c, err := minio.New(strings.TrimPrefix(peer.URL, "http://"), &minio.Options{Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	p := Pipeline{db: db, st: &Store{c: c, bucket: "articles"}}
	item := []Item{{ID: "stable-guid", URL: "https://fixture.invalid/article", Title: "Hello", ContentText: "Body"}}
	source := &Source{Kind: "feed"}
	type outcome struct {
		n   int
		err error
	}
	first := make(chan outcome, 1)
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { n, err := p.storeFeed(canceled, feedID, source, item, nil); first <- outcome{n, err} }()
	select {
	case <-entered:
	case early := <-first:
		t.Fatal("no object write", early)
	case <-time.After(8 * time.Second):
		t.Fatal("store stalled before object write")
	}
	count := func() int {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM articles WHERE feed_id=$1", feedID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 0 {
		t.Errorf("published before storage finished: %d", n)
	}
	cancel()
	select {
	case done := <-first:
		if done.n != 0 || !errors.Is(done.err, context.Canceled) {
			t.Fatalf("unexpected canceled write outcome: %+v", done)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("canceled write did not return")
	}
	if n := count(); n != 0 {
		t.Errorf("canceled storage left phantom row: %d", n)
	}
	stalled.Store(false)
	if n, err := p.storeFeed(ctx, feedID, source, item, nil); err != nil || n != 1 {
		t.Fatalf("retry did not restore article: %d %v", n, err)
	}
	if n, err := p.storeFeed(ctx, feedID, source, item, nil); err != nil || n != 0 || count() != 1 || puts.Load() != 2 {
		t.Fatalf("duplicate write: %d %v; rows=%d, puts=%d", n, err, count(), puts.Load())
	}
}

func TestRedditQueuedRequestRespectsCancellation(t *testing.T) {
	var state redditAPIState
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	c := &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		switch r.URL.Path {
		case "/api/v1/access_token":
			return fixtureResponse(r, 200, `{"access_token":"fixture","token_type":"bearer","expires_in":3600}`), nil
		case "/r/First/new":
			close(entered)
			<-release
			return fixtureResponse(r, 200, `{"kind":"Listing","data":{"children":[{"kind":"t3","data":{"id":"abc1","subreddit":"First","title":"Post","created_utc":1700000000}}]}}`), nil
		default:
			t.Error("canceled queued request attempted I/O")
			return nil, errors.New("unexpected request")
		}
	})}
	cfg := redditAPIConfig{"test", "fixture", "fixture"}
	first := make(chan error, 1)
	go func() { _, err := state.fetch(t.Context(), cfg, c, "First", 1); first <- err }()
	defer func() {
		close(release)
		if err := <-first; err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first request never entered")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	second := make(chan error, 1)
	go func() { _, err := state.fetch(ctx, cfg, c, "Queued", 1); second <- err }()
	select {
	case err := <-second:
		if !errors.Is(err, context.DeadlineExceeded) || calls.Load() != 2 {
			t.Fatalf("queued request: %v, calls=%d", err, calls.Load())
		}
	case <-time.After(time.Second):
		t.Fatal("queued request ignored its deadline")
	}
}

func TestRedditAuthCooldownIsNotAQuotaError(t *testing.T) {
	for _, status := range []int{401, 403, 429} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var state redditAPIState
			calls := 0
			c := &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				return fixtureResponse(r, status, "private fixture"), nil
			})}
			cfg := redditAPIConfig{"test", "fixture", "fixture"}
			want := "auth"
			if status == 429 {
				want = "rate_limit"
			}
			for _, sub := range []string{"First", "Second"} {
				_, err := state.fetch(t.Context(), cfg, c, sub, 1)
				if err == nil || diagnoseSource(err).category != want {
					t.Fatal("wrong classification", diagnoseSource(err), err)
				}
			}
			if calls != 1 {
				t.Fatal("app denial should still pause requests", calls)
			}
		})
	}
}

func TestAdapterCatalogAndHealthUseSafeDiagnostics(t *testing.T) {
	const private = "PRIVATE_FIXTURE_MARKER"
	for _, endpoint := range []string{"hub", "bridge", "health"} {
		t.Run(endpoint, func(t *testing.T) {
			for _, status := range []int{302, 403, 503} {
				t.Run(fmt.Sprint(status), func(t *testing.T) {
					calls := 0
					mockAdapter(t, func(r *http.Request) (*http.Response, error) {
						calls++
						resp := fixtureResponse(r, status, private)
						if calls > 1 {
							t.Error("unexpected redirect in adapter request")
							return fixtureResponse(r, 503, ""), nil
						}
						if status == 302 {
							resp.Header.Set("Location", "https://other.invalid/"+private)
						}
						return resp, nil
					})
					base := "http://adapter.invalid"
					t.Setenv("RSSBRIDGE_URL", base)
					w := httptest.NewRecorder()
					r := httptest.NewRequest("GET", "/", nil)
					switch endpoint {
					case "hub":
						hubCatalog(w, r, base)
					case "bridge":
						bridgeCatalog(w, r)
					case "health":
						err := ping(t.Context(), base+"/healthz")
						if err == nil || diagnoseSource(err).status != status || strings.Contains(safeSourceMessage(err), private) || calls != 1 {
							t.Fatal("health diagnosis", err, calls)
						}
						return
					}
					entry := feedJournal.snapshot()[0]
					if calls != 1 || w.Code != 502 || entry.Operation != "catalog" || entry.HTTPStatus != status ||
						entry.Outcome != "error" || strings.Contains(w.Body.String()+entry.Message, private) {
						t.Fatal("catalog diagnosis", calls, w.Code, entry)
					}
				})
			}
		})
	}
}

func TestRadarOptionalRouteParams(t *testing.T) {
	const data = `{"fixture.invalid":{"_name":"Fixture",".":[{"title":"Optional","source":["/project/:user/:repo?/files"],"target":"/fixture/:user/:repo?"},{"title":"Both","source":["/watch/:id??v=:tab"],"target":"/fixture/video/:tab/:id?"},{"title":"Alternatives","source":["/:other","/:user"],"target":"/fixture/user/:user"}]}}`
	var rules map[string]map[string]json.RawMessage
	if err := json.Unmarshal([]byte(data), &rules); err != nil {
		t.Fatal(err)
	}
	for link, want := range map[string]string{
		"fixture.invalid/project/name/files":      "/fixture/name",
		"fixture.invalid/project/name/repo/files": "/fixture/name/repo",
		"fixture.invalid/watch?v=details":         "/fixture/video/details",
		"fixture.invalid/watch/xyz?v=details":     "/fixture/video/details/xyz",
		"fixture.invalid/someone":                 "/fixture/user/someone",
	} {
		got := resolve(rules, link)
		if len(got) == 0 || got[0].Route != want {
			t.Errorf("%s: got %+v, want %s", link, got, want)
		}
	}
}

type fixtureFailedBody struct{ err error }

func (b fixtureFailedBody) Read([]byte) (int, error) { return 0, b.err }

func TestRedditResponseReadDiagnostics(t *testing.T) {
	const marker = "PRIVATE_BODY_READ_FIXTURE"
	for _, tc := range []struct {
		name, category string
		reader         io.Reader
	}{
		{"deadline reading body", "timeout", fixtureFailedBody{fmt.Errorf("%s: %w", marker, context.DeadlineExceeded)}},
		{"oversized reply", "parse", strings.NewReader(strings.Repeat(marker, (6<<20)/len(marker)+1))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := redditAPIState{}
			c := &http.Client{Transport: archiveTransport(func(r *http.Request) (*http.Response, error) {
				resp := fixtureResponse(r, 200, "")
				resp.Body = io.NopCloser(tc.reader)
				return resp, nil
			})}
			_, err := state.fetch(t.Context(), redditAPIConfig{"test", "fixture", "fixture"}, c, "Example", 1)
			if err == nil || diagnoseSource(err).category != tc.category || strings.Contains(safeSourceMessage(err), marker) {
				t.Fatal("response-body diagnostic", diagnoseSource(err), err)
			}
		})
	}
}

// A same-origin redirect is still allowed. Restricting adapters to their own
// route must not break a legitimate trailing-slash redirect.
func TestAdapterSameOriginRedirectStillAllowed(t *testing.T) {
	for _, kind := range []string{"hub", "bridge", "health"} {
		t.Run(kind, func(t *testing.T) {
			calls := 0
			mockAdapter(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					resp := fixtureResponse(r, 301, "")
					resp.Header.Set("Location", "/final")
					return resp, nil
				}
				if r.URL.Host != "adapter.invalid" || r.URL.Path != "/final" {
					t.Fatal("wrong redirect")
				}
				body := "{}"
				if kind == "hub" {
					body = `{"fixture":{"name":"Fixture","routes":{}}}`
				}
				if kind == "bridge" {
					body = `{"bridges":{"FixtureBridge":{"name":"Fixture"}}}`
				}
				return fixtureResponse(r, 200, body), nil
			})
			base := "http://adapter.invalid"
			t.Setenv("RSSBRIDGE_URL", base)
			r := httptest.NewRequest("GET", "/", nil)
			w := httptest.NewRecorder()
			switch kind {
			case "hub":
				hubCatalog(w, r, base)
			case "bridge":
				bridgeCatalog(w, r)
			case "health":
				if err := ping(t.Context(), base+"/healthz"); err != nil {
					t.Fatal(err)
				}
			}
			if w.Code != 200 || calls != 2 {
				t.Fatal("legitimate redirect failed", kind, w.Code, calls)
			}
		})
	}
}
