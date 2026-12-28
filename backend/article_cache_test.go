package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
)

func TestArticleCacheBounds(t *testing.T) {
	var c articleCache
	var calls int
	load := func() ([]byte, error) { calls++; return []byte(`{"title":"OK"}`), nil }
	read := func(key string, id int64) {
		t.Helper()
		if _, err := c.get(t.Context(), key, id, load); err != nil {
			t.Fatal(err)
		}
	}
	read("a", 1)
	read("a", 1)
	read("a", 2) // same GUID, new row
	c.entries["a"].expires = time.Now().Add(-time.Second)
	read("a", 2)
	if calls != 3 {
		t.Fatal(calls)
	}
	for i := range articleCacheEntries {
		read(fmt.Sprint(i), 1)
	}
	if len(c.entries) != articleCacheEntries || c.entries["a"] != nil {
		t.Fatal("entry limit")
	}
	for i := range 3 {
		_, err := c.get(t.Context(), "large"+fmt.Sprint(i), 2, func() ([]byte, error) {
			// Account for the retained backing array, not just the JSON length.
			data := make([]byte, 0, articleCacheBytes/2)
			return append(data, "{}"...), nil
		})
		if err != nil || c.bytes > articleCacheBytes {
			t.Fatal(err, c.bytes)
		}
	}
	if c.entries["large0"] != nil {
		t.Fatal("byte limit")
	}
}

func TestArticleCacheConcurrent(t *testing.T) {
	var c articleCache
	var calls atomic.Int32
	var group sync.WaitGroup
	started, release := make(chan struct{}), make(chan struct{})
	load := func() ([]byte, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return []byte("{}"), nil
	}
	for range 12 {
		group.Add(1)
		go func() {
			defer group.Done()
			data, err := c.get(t.Context(), "shared", 1, load)
			if err != nil || string(data) != "{}" {
				t.Error(err, string(data))
			}
		}()
	}
	<-started
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	_, err := c.get(ctx, "shared", 1, load)
	close(release)
	group.Wait()
	if !errors.Is(err, context.DeadlineExceeded) || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

func TestArticleCacheFailureAndInvalidation(t *testing.T) {
	var c articleCache
	for _, failure := range []error{context.Canceled, errors.New("storage offline"), nil} {
		_, err := c.get(t.Context(), "x", 1, func() ([]byte, error) { return []byte("invalid"), failure })
		if err == nil || len(c.entries) > 0 {
			t.Fatal("cached bad response", err)
		}
	}
	old, _ := c.claim("x", 1)
	c.invalidate("x")
	fresh, _ := c.claim("x", 1)
	c.finish("x", fresh, []byte("2"), nil)
	c.finish("x", old, []byte("1"), nil)
	got, err := c.get(t.Context(), "x", 1, func() ([]byte, error) { return nil, errors.New("unexpected load") })
	if err != nil || string(got) != "2" {
		t.Fatal(string(got), err)
	}
}

// Use temporary tables on a single connection. No vector operations needed.
func TestArticleReaderAPI(t *testing.T) {
	url := os.Getenv("HYPETRAIN_READER_TEST_DB")
	if url == "" {
		t.Skip("set HYPETRAIN_READER_TEST_DB for reader API tests")
	}
	ctx := t.Context()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(sql string) {
		t.Helper()
		if _, err := db.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TEMP TABLE feeds(id integer PRIMARY KEY, title text, route text);
 CREATE TEMP TABLE articles(id bigint PRIMARY KEY,guid text,title text,url text,author text,feed_id integer,
 published_at timestamptz,knn_score real,final_score real,nn_dist real,is_outlier boolean,
 user_rating real,embedding bytea,confidence real,base_score real,ridge_used boolean);
 INSERT INTO feeds VALUES(1,'Fixture','/fixture');
 INSERT INTO articles VALUES (1,'post','Title','','',1,now(),NULL,NULL,NULL,false,NULL,NULL,0,NULL,false)`)
	var gets atomic.Int32
	objects := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"fixture"`)
		if r.Method == "PUT" {
			return
		}
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		fmt.Fprintf(w, `{"version":%d}`, gets.Add(1))
	}))
	defer objects.Close()
	client, err := minio.New(strings.TrimPrefix(objects.URL, "http://"), &minio.Options{Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	st := &Store{c: client, bucket: "articles"}
	t.Setenv("MEDIA_CACHE_DIR", t.TempDir())
	mux := routes(db, st, nil)
	read := func(code int, version int, rating float64) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/articles/1", nil))
		if w.Code != code {
			t.Fatal(w.Code, w.Body)
		}
		if code != 200 {
			return
		}
		var body struct {
			Article Article
			Item    struct{ Version int }
		}
		if json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Item.Version != version || rating > 0 && (body.Article.UserRating == nil || *body.Article.UserRating != rating) {
			t.Fatal(w.Body)
		}
	}
	read(200, 1, 0)
	exec("UPDATE pg_temp.articles SET user_rating=4")
	read(200, 1, 4)
	if err := st.Put(ctx, "post", []byte(`{"version":2}`)); err != nil {
		t.Fatal(err)
	}
	read(200, 2, 4)
	exec("DELETE FROM pg_temp.articles")
	read(404, 0, 0)
	if gets.Load() != 2 {
		t.Fatal(gets.Load())
	}
}
