package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/robfig/cron/v3"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestFastRankingArchiveAndDiversity(t *testing.T) {
	url := os.Getenv("HYPETRAIN_TEST_DB")
	if url == "" {
		t.Skip("disposable PostgreSQL required")
	}
	ctx := context.Background()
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	name := fmt.Sprintf("rank_fix_%d", time.Now().UnixNano())
	exec("CREATE EXTENSION IF NOT EXISTS vector")
	exec("CREATE SCHEMA " + name)
	defer db.Exec(ctx, "DROP SCHEMA "+name+" CASCADE")
	exec("SET search_path TO " + name + ",public")
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO settings VALUES(1,'{\"ranking_mode\":\"fast\"}'); INSERT INTO feeds(route) VALUES('/fixture/a'),('/fixture/b')")
	a, b := make([]float32, 1024), make([]float32, 1024)
	a[0] = 1
	b[1] = 1
	exec(`INSERT INTO articles(guid,title,feed_id,published_at,final_score,embedding)
 SELECT 'bulk'||i,'Loud news '||i,1,now()-i*interval '1 minute',3,$1::text::vector FROM generate_series(1,350) i`, vecLiteral(a))
	exec(`INSERT INTO articles(guid,title,feed_id,published_at,final_score,embedding,user_rating,rated_at)
 VALUES ('quiet','Needle quiet',2,now()-interval '4 hours',2.9,$1::text::vector,NULL,NULL),
 ('theme','Thematic needle',1,now()-interval '349 minutes',2,$1::text::vector,NULL,NULL),
 ('like','Liked',2,now()-interval '1 day',3,$1::text::vector,5,now()),
 ('dislike','Disliked 1/5',1,now(),5,$2::text::vector,NULL,NULL),
 ('archive','Archive literal 100%',2,now()-interval '40 days',1,NULL,1,now()-interval '20 days')`, vecLiteral(b), vecLiteral(a))
	exec("UPDATE articles SET is_outlier=true WHERE guid='archive'")
	p := &Pipeline{db: db, sched: cron.New()}
	mux := routes(db, nil, p)
	get := func(path string) ([]Article, string) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/articles"+path, nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		var out []Article
		if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
			t.Fatal(e)
		}
		return out, w.Header().Get("X-Hypetrain-Ranking-Mode")
	}
	pos := func(ls []Article, name string) int {
		for i, p := range ls {
			if p.Title == name {
				return i
			}
		}
		return -1
	}
	before, _ := get("?session=regression")
	idx := pos(before, "Disliked 1/5")
	if idx < 0 {
		t.Fatal("expected high-score post before explicit dislike")
	}
	// Simulate scoring already in progress: the live route must react to the
	// committed rating before the background full-score pass finishes.
	p.running.Store(true)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", fmt.Sprintf("/api/articles/%d/rating", before[idx].ID), strings.NewReader(`{"rating":1}`)))
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	ls, mode := get("?session=regression")
	if mode != "fast" || len(ls) != 300 || pos(ls, "Needle quiet") < 0 || pos(ls, "Thematic needle") < 0 || pos(ls, "Disliked 1/5") >= 0 {
		t.Fatalf("diversity/thematic/negative: count %d, quiet %d, theme %d, dislike %d, mode %s", len(ls), pos(ls, "Needle quiet"), pos(ls, "Thematic needle"), pos(ls, "Disliked 1/5"), mode)
	}
	t.Logf("300 from 355, quiet position %d; theme position %d", pos(ls, "Needle quiet")+1, pos(ls, "Thematic needle")+1)
	if ls, _ := get("?filter=rated"); pos(ls, "Disliked 1/5") < 0 || pos(ls, "Archive literal 100%") < 0 {
		t.Fatal("rated archive lost", ls)
	}
	if ls, _ := get("?q=100%25"); len(ls) != 1 || ls[0].Title != "Archive literal 100%" {
		t.Fatal("literal search", ls)
	}
	if ls, _ := get("?filter=outliers"); len(ls) != 1 || ls[0].Title != "Archive literal 100%" {
		t.Fatal("archive filter", ls)
	}
	if ls, _ := get("?filter=rated&feed_id=2"); len(ls) != 2 {
		t.Fatal("scope+filter", ls)
	}
	exec("TRUNCATE articles CASCADE")
	exec(`INSERT INTO articles(guid,title,feed_id,published_at,fetched_at,final_score,user_rating) VALUES
 ('future','Bad future',1,now()+interval '365 days',now()-interval '48 hours',3,NULL),
 ('today','Today',2,now()-interval '1 minute',now(),3,NULL),
 ('rated','Own negative',1,now(),now(),5,1)`)
	ls, _ = get("")
	if ls[0].Title != "Today" || ls[len(ls)-1].Title != "Own negative" {
		t.Fatal("future/self penalty", ls)
	}
	exec(`UPDATE articles SET rated_at=now()-interval '30 days' WHERE user_rating IS NOT NULL`)
	exec(`INSERT INTO articles(guid,title,feed_id,published_at,last_engaged_at,user_rating,rated_at)
 SELECT 'stale'||i,'stale',1,now()-interval '100 days',now()-interval '20 days',CASE WHEN i<33 THEN 5 END,now()-interval '20 days' FROM generate_series(1,112) i`)
	coldSQL := strings.Split(fastRankingSQL, "), interests AS MATERIALIZED (")[0] + ") SELECT cold FROM learning"
	var cold float64
	if err := db.QueryRow(ctx, coldSQL, "", nil, nil).Scan(&cold); err != nil || cold != 1 {
		t.Fatal("old evidence", cold, err)
	}
	exec("UPDATE articles SET rated_at=now() WHERE guid='stale1'")
	if err := db.QueryRow(ctx, coldSQL, "", nil, nil).Scan(&cold); err != nil || cold >= 1 || cold < .8 {
		t.Fatal("new evidence", cold, err)
	}
	exec("UPDATE settings SET data=jsonb_set(data,'{ranking_mode}','\"classic\"')")
	ls, mode = get("?sort=date&filter=rated")
	if mode != "classic" || pos(ls, "Own negative") < 0 {
		t.Fatal("classic archive", mode)
	}
}

func TestFastRankingDenseBenchmark(t *testing.T) {
	if os.Getenv("HYPETRAIN_RANK_BENCH") != "1" {
		t.Skip("set HYPETRAIN_RANK_BENCH=1 for dense fixture")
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
	name := fmt.Sprintf("rank_bench_%d", time.Now().UnixNano())
	ex("CREATE EXTENSION IF NOT EXISTS vector")
	ex("CREATE SCHEMA " + name)
	defer db.Exec(ctx, "DROP SCHEMA "+name+" CASCADE")
	ex("SET search_path TO " + name + ",public")
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	ex("INSERT INTO settings VALUES(1,'{\"ranking_mode\":\"fast\"}'); INSERT INTO feeds(route) VALUES('/fixture/a'),('/fixture/b')")
	ex(`INSERT INTO articles(guid,title,feed_id,published_at,final_score,embedding) SELECT 'b'||i,'bulk'||i,1+(i%2),now()-((i*7)%17000)*interval '1 minute',3+(i%3)*.4,ARRAY(SELECT sin(i*.237+j*0.79)::real + cos(i*.11-j*.47)::real FROM generate_series(1,1024) j)::vector FROM generate_series(1,10000) i`)
	ex("UPDATE articles SET user_rating=CASE WHEN id%2=0 THEN 5 ELSE 1 END,rated_at=now() WHERE id<=48")
	ex("UPDATE articles SET last_engaged_at=now() WHERE id BETWEEN 49 AND 72")
	ex("ANALYZE articles")
	if os.Getenv("HYPETRAIN_RANK_PLAN") == "1" {
		rows, err := db.Query(ctx, "EXPLAIN (ANALYZE,BUFFERS) "+fastRankingSQL+" SELECT id FROM ranked ORDER BY rank LIMIT 300", "", nil, nil, nil, nil)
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
		rows.Close()
	}
	mux := routes(db, nil, &Pipeline{db: db, sched: cron.New()})
	for _, q := range []string{"", "", "", "?feed_id=2", "?feed_id=2", "?feed_id=2"} {
		w := httptest.NewRecorder()
		st := time.Now()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/articles"+q, nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		t.Logf("10k x 1024, 72 feedback, %s: %s", q, time.Since(st))
	}
}
