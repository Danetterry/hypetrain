package main

import (
	"context"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/robfig/cron/v3"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Browser checks deliberately replace only article body storage and external
// service health. The actual reader, configuration, archive and feedback routes
// run against PostgreSQL. Set HYPETRAIN_RANK_BROWSER=1 with UI already built.
func TestFastRankingBrowser(t *testing.T) {
	if os.Getenv("HYPETRAIN_RANK_BROWSER") != "1" {
		t.Skip("requires local Chromium and built frontend")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(os.Getenv("HYPETRAIN_TEST_DB"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ex := func(q string) {
		t.Helper()
		if _, e := db.Exec(ctx, q); e != nil {
			t.Fatal(e)
		}
	}
	name := fmt.Sprintf("rank_browser_%d", time.Now().UnixNano())
	ex("CREATE EXTENSION IF NOT EXISTS vector")
	ex("CREATE SCHEMA " + name)
	defer db.Exec(ctx, "DROP SCHEMA "+name+" CASCADE")
	ex("SET search_path TO " + name + ",public")
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	ex("INSERT INTO settings VALUES(1,'{\"ranking_mode\":\"fast\"}'); INSERT INTO feeds(route) VALUES('/fixture/a'),('/fixture/b')")
	ex("UPDATE feeds SET title=CASE WHEN id=1 THEN 'Source One' ELSE 'Source Two' END")
	ex(`INSERT INTO articles(guid,title,feed_id,published_at,final_score) SELECT 'bulk'||i,'Loud news '||i,1,now()-i*interval '1 minute',3 FROM generate_series(1,350) i;
 INSERT INTO articles(guid,title,feed_id,published_at,final_score,user_rating,rated_at) VALUES('archive','Old needle in archive',2,now()-interval '30 days',1.5,1,now()-interval '25 days')`)
	mux := routes(db, nil, &Pipeline{db: db, sched: cron.New()})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/articles/") {
			id, e := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/api/articles/"), 10, 64)
			if e == nil {
				rs, e := db.Query(r.Context(), articleSelect+" WHERE a.id=$1", id)
				if e != nil {
					reply(w, nil, e)
					return
				}
				a, e := pgx.CollectOneRow(rs, pgx.RowToStructByPos[Article])
				body := "Locally generated article body."
				if a.Title == "Loud news 4" {
					body = strings.Repeat("Long locally generated test article with many meaningful words.\n\n", 500)
				} else if a.Title == "Loud news 5" {
					body = strings.Repeat("A moderately sized local article for normalized partial reading. ", 12)
				}
				reply(w, map[string]any{"article": a, "item": map[string]string{"content_text": body}}, e)
				return
			}
		}
		if r.URL.Path == "/api/health" || r.URL.Path == "/api/proxy" {
			reply(w, map[string]any{}, nil)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	defer server.Close()
	cmd := exec.Command("node", "tests/ranking-live.mjs", server.URL)
	cmd.Dir = "../frontend"
	cmd.Env = os.Environ()
	b, e := cmd.CombinedOutput()
	t.Log(string(b))
	if e != nil {
		t.Fatal(e)
	}
}
