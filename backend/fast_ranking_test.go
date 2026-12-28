package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/robfig/cron/v3"
)

func TestRankingModeKeepsBaseVersion(t *testing.T) {
	cfg := defaultConfig()
	if cfg.RankingMode != "classic" {
		t.Fatal("old installations must retain classical ranking")
	}
	old := cfg
	old.RankingMode = ""
	cfg.RankingMode = "fast"
	if err := cfg.normalize(); err != nil || cfg.version() != old.version() {
		t.Fatal("mode toggle changed classical scoring version", err)
	}
	cfg.RankingMode = "invalid"
	if cfg.normalize() == nil {
		t.Fatal("invalid ranking mode accepted")
	}
}

// Uses actual PostgreSQL and pgvector in an isolated schema. No network feeds or
// Ollama, and no scoring pipeline needed to observe immediate feedback.
func TestFastRankingIntegration(t *testing.T) {
	url := os.Getenv("HYPETRAIN_TEST_DB")
	if url == "" {
		t.Skip("set HYPETRAIN_TEST_DB to a disposable PostgreSQL with pgvector")
	}
	ctx := context.Background()
	cc, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cc.MaxConns = 1
	db, err := pgxpool.NewWithConfig(ctx, cc)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	name := fmt.Sprintf("live_rank_%d", time.Now().UnixNano())
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE EXTENSION IF NOT EXISTS vector")
	exec("CREATE SCHEMA " + name)
	defer db.Exec(ctx, "DROP SCHEMA "+name+" CASCADE")
	exec("SET search_path TO " + name + ",public")
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO settings VALUES(1,'{}'); INSERT INTO feeds(route) VALUES('/fixture/a'),('/fixture/b')`)
	exec(`UPDATE feeds SET folder='Technology' WHERE id=1`)
	exec(`UPDATE feeds SET folder='Other' WHERE id=2`)
	vecA, vecB := make([]float32, 1024), make([]float32, 1024)
	vecA[0], vecB[1] = 1, 1
	// Feedback is from a different feed than the related article, to prove
	// semantic transfer rather than merely source affinity.
	exec(`INSERT INTO articles(guid,title,feed_id,published_at,embedding,final_score)
 VALUES ('a','alpha',1,now()-interval '2 days',$1::text::vector,3),
 ('b','beta',2,now()-interval '2 days',$2::text::vector,2.8),
 ('rated','feedback',1,now()-interval '8 days',$2::text::vector,3),
 ('old','old high score',1,now()-interval '20 days',NULL,5),
 ('fresh','fresh unembedded',2,now()-interval '1 minute',NULL,NULL),
 ('seed','seed data',NULL,now(),NULL,5)`, vecLiteral(vecA), vecLiteral(vecB))
	p := &Pipeline{db: db, sched: cron.New()}
	mux := routes(db, nil, p)
	call := func(method, path, body string, status int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	get := func(path string) []Article {
		t.Helper()
		var result []Article
		if err := json.Unmarshal(call(http.MethodGet, path, "", 200), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	index := func(list []Article, title string) int {
		for i, a := range list {
			if a.Title == title {
				return i
			}
		}
		return -1
	}
	cfg, err := loadConfig(ctx, db)
	if err != nil || cfg.RankingMode != "classic" {
		t.Fatal(cfg, err)
	}
	base := get("/api/articles")
	if base[0].Title != "old high score" {
		t.Fatal("old default rank changed", base)
	}
	var id int64
	if err := db.QueryRow(ctx, "SELECT id FROM articles WHERE guid='rated'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/articles/%d/engagement", id)
	var engaged *time.Time
	readTime := func() *time.Time {
		t.Helper()
		if err := db.QueryRow(ctx, "SELECT last_engaged_at FROM articles WHERE id=$1", id).Scan(&engaged); err != nil {
			t.Fatal(err)
		}
		return engaged
	}
	call(http.MethodPost, path, "", 204)
	if readTime() != nil {
		t.Fatal("classic mode recorded engagement")
	}
	cfg.RankingMode = "fast"
	raw, _ := json.Marshal(cfg)
	call(http.MethodPut, "/api/settings", string(raw), 200)
	if p.running.Load() {
		t.Fatal("mode-only switch queued rebuild")
	}
	first := get("/api/articles?session=live")
	if first[0].Title != "fresh unembedded" || first[0].Embedded || index(first, "seed data") >= 0 {
		t.Fatal("new unembedded publication not promoted or seed leaked", first)
	}
	call(http.MethodPost, path, "", 204)
	if readTime() == nil {
		t.Fatal("intentional read missing")
	}
	recorded := *engaged
	call(http.MethodPost, path, "", 204)
	if readTime() == nil || !engaged.Equal(recorded) {
		t.Fatal("repeated read changed timestamp")
	}
	reading := get("/api/articles?session=live")
	if index(first, "beta") <= index(first, "alpha") || index(reading, "beta") >= index(reading, "alpha") {
		t.Fatal("weak reading feedback failed to reverse relative rank", index(first, "alpha"), index(first, "beta"), index(reading, "alpha"), index(reading, "beta"))
	}
	if err := rate(ctx, db, id, 5, ""); err != nil {
		t.Fatal(err)
	}
	liked := get("/api/articles?session=live")
	if index(liked, "beta") >= index(liked, "alpha") {
		t.Fatal("recent positive semantic feedback did not promote similar post")
	}
	if err := rate(ctx, db, id, 1, ""); err != nil {
		t.Fatal(err)
	}
	call(http.MethodPost, path, "", 204)
	if readTime() == nil || !engaged.Equal(recorded) {
		t.Fatal("explicit rating must override reading")
	}
	disliked := get("/api/articles?session=live")
	if index(disliked, "beta") <= index(disliked, "alpha") {
		t.Fatal("changed rating did not immediately demote similar post")
	}
	if err := db.QueryRow(ctx, "SELECT count(*) FROM recommendations").Scan(&id); err != nil || id != 0 {
		t.Fatal("live mode must not pollute classic session metrics", id, err)
	}
	if got := get("/api/articles?folder=Other"); len(got) != 2 || index(got, "alpha") >= 0 {
		t.Fatal("scope", got)
	}
	if got := get("/api/articles?q=alpha"); len(got) != 1 || got[0].Title != "alpha" {
		t.Fatal("search", got)
	}
	if got := get("/api/articles?sort=date&seed=true"); len(got) != 5 || index(got, "seed data") >= 0 {
		t.Fatal("date/seed sort changed", got)
	}
	exec(`INSERT INTO articles(guid,title,feed_id,published_at) VALUES('new','newest',2,now())`)
	fresh := get("/api/articles?session=live")
	if fresh[0].Title != "newest" {
		t.Fatal("fresh arrival hidden until next session or score", fresh)
	}
	cfg.RankingMode = "classic"
	raw, _ = json.Marshal(cfg)
	call(http.MethodPut, "/api/settings", string(raw), 200)
	if p.running.Load() || get("/api/articles")[0].Title != "old high score" {
		t.Fatal("classic mode not restored")
	}
	// More rows than the candidate budget; use the same real pgvector type,
	// with 48 recent reactions, on a synthetic 10k-article archive.
	exec(`INSERT INTO articles(guid,title,feed_id,published_at,final_score,embedding)
 SELECT 'bulk-'||i,'bulk '||i,1+(i%2),now()-make_interval(hours=>i%720+24),3+(i%3)*.6,
 CASE WHEN i<=600 THEN $1::text::vector ELSE NULL END
 FROM generate_series(1,10000) i`, vecLiteral(vecA))
	exec(`UPDATE articles SET user_rating=CASE WHEN id%2=0 THEN 5 ELSE 1 END,rated_at=now()
 WHERE guid IN (SELECT 'bulk-'||i FROM generate_series(1,48) i)`)
	cfg.RankingMode = "fast"
	raw, _ = json.Marshal(cfg)
	call(http.MethodPut, "/api/settings", string(raw), 200)
	start := time.Now()
	result := get("/api/articles?session=live")
	t.Logf("synthetic 10,007 articles, %d returned in %s", len(result), time.Since(start))
	if len(result) != 300 || index(result, "newest") < 0 {
		t.Fatal("candidate budget or fresh candidate failed", len(result))
	}
	seen := map[int64]bool{}
	for _, item := range result {
		if seen[item.ID] {
			t.Fatal("duplicate ID", item.ID)
		}
		seen[item.ID] = true
	}
}
