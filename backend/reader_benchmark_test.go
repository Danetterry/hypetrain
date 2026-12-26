//go:build readerbench

package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
)

// Opt-in measurement, independent of normal test timing and external services.
// Build the UI first so the embedded files correspond to the code under test.
func TestReaderLatency(t *testing.T) {
	ctx := t.Context()
	url := os.Getenv("HYPETRAIN_READER_TEST_DB")
	if url == "" {
		t.Fatal("set HYPETRAIN_READER_TEST_DB to a disposable PostgreSQL database")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["search_path"] = "pg_temp"
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// The reader only checks whether an embedding exists. No vector operations.
	_, err = db.Exec(ctx, `CREATE TEMP TABLE feeds(id integer PRIMARY KEY, title text, route text);
 CREATE TEMP TABLE articles(id bigint PRIMARY KEY,guid text,title text,url text,author text,feed_id integer,
 published_at timestamptz,knn_score real,final_score real,nn_dist real,is_outlier boolean,
 user_rating real,embedding bytea,confidence real,base_score real,ridge_used boolean);
 INSERT INTO feeds VALUES(1,'Synthetic','/fixture');
 INSERT INTO articles SELECT i,i::text,'Test '||i,'','',1,now(),NULL,NULL,NULL,false,NULL,NULL,0,NULL,false
 FROM generate_series(1,100000) i;
 ANALYZE articles; ANALYZE feeds;`)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(ctx, "EXPLAIN ANALYZE "+articleSelect+"WHERE a.id=$1", 2)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		t.Log(line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	keys := map[string]int{}
	for i := 1; i <= 8; i++ {
		keys["/articles/"+objectKey(fmt.Sprint(i))] = i
	}
	var calls atomic.Int64
	objects := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := keys[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		time.Sleep(120 * time.Millisecond)
		w.Header().Set("ETag", `"test"`)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Last-Modified", time.Now().UTC().Format(http.TimeFormat))
		fmt.Fprintf(w, `{"content_html":"<p>Body %d</p><img src='https://example.org/img/%d'>"}`, id, id)
	}))
	defer objects.Close()
	c, err := minio.New(strings.TrimPrefix(objects.URL, "http://"), &minio.Options{Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDIA_CACHE_DIR", t.TempDir())
	srv := httptest.NewServer(routes(db, &Store{c: c, bucket: "articles"}, &Pipeline{db: db}))
	defer srv.Close()
	cmd := exec.CommandContext(ctx, "node", "../frontend/tests/reader-latency.mjs", srv.URL)
	out, err := cmd.CombinedOutput()
	t.Logf("%sObject reads: %d", out, calls.Load())
	if err != nil {
		t.Fatal(err)
	}
}
