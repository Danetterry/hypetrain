package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/robfig/cron/v3"
)

func coldTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("HYPETRAIN_TEST_DB")
	if dsn == "" {
		t.Skip("set HYPETRAIN_TEST_DB to an isolated PostgreSQL + pgvector")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("coldstart_%d", time.Now().UnixNano())
	if _, err = admin.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS vector; CREATE SCHEMA "+schema); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); admin.Close() })
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err = migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err = initConfig(ctx, db); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MEDIA_CACHE_DIR", t.TempDir())
	return db
}

func execCold(t *testing.T, db *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := db.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func vectorAt(i int) string {
	v := make([]float32, embedDims)
	v[i] = 1
	return vecLiteral(v)
}

func insertColdArticle(t *testing.T, db *pgxpool.Pool, feed *int, name string, v *string, ageHours float64) int64 {
	t.Helper()
	var id int64
	err := db.QueryRow(t.Context(), `INSERT INTO articles(feed_id,guid,title,embedding,published_at,text_len)
	 VALUES($1,$2,$2,$3::text::vector,now()-$4::float8*interval '1 hour',100) RETURNING id`, feed, name, v, ageHours).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func coldFeed(t *testing.T, db *pgxpool.Pool, name string) int {
	t.Helper()
	var id int
	if err := db.QueryRow(t.Context(), "INSERT INTO feeds(route,title) VALUES($1,$2) RETURNING id", "/fixture/"+name, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func coldAPI(t *testing.T, h http.Handler, method, path, body string) []byte {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code >= 300 {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
	}
	return w.Body.Bytes()
}

func getColdSlate(t *testing.T, h http.Handler, session string) []ranked {
	t.Helper()
	var slate []ranked
	if err := json.Unmarshal(coldAPI(t, h, "GET", "/api/articles?session="+session+"&seed=true", ""), &slate); err != nil {
		t.Fatal(err)
	}
	return slate
}

func TestSeedFreeMigrationPreservesActualArticle(t *testing.T) {
	db := coldTestDB(t)
	ctx := t.Context()
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var feeds, n int
	db.QueryRow(ctx, "SELECT count(*) FROM feeds").Scan(&feeds)
	db.QueryRow(ctx, "SELECT count(*) FROM articles").Scan(&n)
	if feeds != 0 || n != 0 {
		t.Fatal("fresh install should not recreate examples or arbitrary subscriptions", feeds, n)
	}
	a, b := coldFeed(t, db, "A"), coldFeed(t, db, "B")
	v0, v1 := vectorAt(0), vectorAt(1)
	x := insertColdArticle(t, db, &a, "actual-A", &v0, 1)
	y := insertColdArticle(t, db, &b, "actual-B", &v1, 2)
	old := insertColdArticle(t, db, nil, "legacy-fixture", &v0, 3)
	unembedded := insertColdArticle(t, db, nil, "legacy-queued", nil, 4)
	execCold(t, db, "UPDATE articles SET final_score=4.9,base_score=4.9,nn_dist=0,score_version='linear-v1-retired' WHERE id=$1 OR id=$2", x, y)
	execCold(t, db, "UPDATE articles SET user_rating=5,final_score=5,nn_dist=0 WHERE id=$1 OR id=$2", old, unembedded)
	execCold(t, db, `UPDATE settings SET data=data||'{"seed_until":345,"half_life":37}'::jsonb`)
	var before string
	if err := db.QueryRow(ctx, "SELECT data::text FROM settings").Scan(&before); err != nil {
		t.Fatal(err)
	}
	// Retain a historical recommendation on the previous engine. A client
	// sending the same raw session key cannot accidentally reuse its score.
	execCold(t, db, `INSERT INTO recommendations(session_id,position,article_id,version,model,prediction,baseline,confidence,priority,reason,probability,features,feed_id)
	 VALUES('existing',1,$1,'linear-v1-retired','fixture',5,5,1,1,'rank',1,'{}',$2)`, x, a)
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(ctx, db)
	if err != nil || cfg.SeedUntil != 345 || cfg.HalfLife != 37 {
		t.Fatal("settings changed", cfg, err)
	}
	var after string
	db.QueryRow(ctx, "SELECT data::text FROM settings").Scan(&after)
	if before != after {
		t.Fatal("migration rewrote settings")
	}
	var stored string
	var stale *float64
	if err := db.QueryRow(ctx, "SELECT embedding::text, final_score FROM articles WHERE id=$1", x).Scan(&stored, &stale); err != nil || stored != v0 || stale != nil {
		t.Fatal("real vector lost or stale forecast reused", err, stale)
	}
	var preserved int
	db.QueryRow(ctx, "SELECT count(*) FROM articles WHERE feed_id IS NULL AND user_rating=5").Scan(&preserved)
	if preserved != 2 {
		t.Fatal("legacy archive modified", preserved)
	}
	p := &Pipeline{db: db, sched: cron.New()}
	if n, err := p.embedNew(ctx, cfg); err != nil || n != 0 {
		t.Fatal("legacy queued article was processed", n, err)
	}
	if n, err := p.score(ctx, cfg, true); err != nil || n != 2 {
		t.Fatal("legacy source affected scoring", n, err)
	}
	for _, id := range []int64{x, y} {
		var score, dist, confidence float64
		var knn *float64
		if err := db.QueryRow(ctx, "SELECT final_score,nn_dist,confidence,knn_score FROM articles WHERE id=$1", id).Scan(&score, &dist, &confidence, &knn); err != nil || score != 3 || knn != nil || confidence != 0 || math.Abs(dist-math.Sqrt2) > 1e-5 {
			t.Fatal("retired data affected geometry/prediction", score, dist, confidence, knn, err)
		}
	}
	h := routes(db, nil, p)
	slate := getColdSlate(t, h, "existing")
	if len(slate) != 2 || slate[0].Decision == nil || slate[0].Reason != "cold" || *slate[0].FinalScore != 3 {
		t.Fatal("old session reused", slate)
	}
	var stats struct {
		Articles, Embedded, Rated, Personal int
		Cold                                float64 `json:"cold_weight"`
	}
	if err := json.Unmarshal(coldAPI(t, h, "GET", "/api/stats", ""), &stats); err != nil || stats.Articles != 2 || stats.Embedded != 2 || stats.Rated != 0 || stats.Personal != 0 || stats.Cold != 1 {
		t.Fatal("wrong dashboard counts", stats, err)
	}
	var points []struct{ ID int64 }
	if err := json.Unmarshal(coldAPI(t, h, "GET", "/api/map", ""), &points); err != nil || len(points) != 2 {
		t.Fatal("legacy points in map", points, err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", fmt.Sprintf("/api/articles/%d", old), nil))
	if w.Code != 404 {
		t.Fatal("old sample exposed", w.Code)
	}
	var events int
	db.QueryRow(ctx, "SELECT count(*) FROM recommendations WHERE session_id='existing'").Scan(&events)
	if events != 1 {
		t.Fatal("historical evidence removed")
	}
}

func TestColdSlateRealFeedDiversityBeforeEmbedding(t *testing.T) {
	db := coldTestDB(t)
	a, b, c := coldFeed(t, db, "A"), coldFeed(t, db, "B"), coldFeed(t, db, "C")
	// One producer has 360 fresh articles and could occupy all 300 candidates.
	execCold(t, db, `INSERT INTO articles(feed_id,guid,title,published_at,text_len)
	 SELECT $1,'bulk-'||n,'Noisy '||n,now()-n*interval '1 minute',70 FROM generate_series(1,360) n`, a)
	for i := range 5 {
		insertColdArticle(t, db, &b, fmt.Sprintf("B-%d", i), nil, 20+float64(i))
		insertColdArticle(t, db, &c, fmt.Sprintf("C-%d", i), nil, 20+float64(i))
	}
	p := &Pipeline{db: db, sched: cron.New()}
	h := routes(db, nil, p)
	slate := getColdSlate(t, h, "zero")
	if len(slate) < 10 {
		t.Fatal(slate)
	}
	counts := map[int]int{}
	for i, x := range slate[:10] {
		if x.Decision == nil || x.Position != i+1 || x.Reason != "cold" || x.Probability != 1 || x.UserRating != nil || x.Embedded || x.FinalScore != nil {
			t.Fatal("not an honest cold recommendation", x)
		}
		counts[*x.FeedID]++
	}
	// Quantify before/after on the same publications: the prior 300 newest
	// SQL pool and unscored order contain only A, versus all three now.
	t.Logf("initial 10: distinct feeds=%d, counts=%v, recommendations before embeddings=%d", len(counts), counts, 10)
	if len(counts) != 3 || counts[a] > 6 {
		t.Fatal("noisy source starved the others", counts)
	}
	first := coldAPI(t, h, "GET", "/api/articles?session=zero", "")
	again := coldAPI(t, h, "GET", "/api/articles?session=zero", "")
	if string(first) != string(again) {
		t.Fatal("polling reshuffled cold slate")
	}
	var ratings int
	db.QueryRow(t.Context(), "SELECT count(*) FROM rating_events").Scan(&ratings)
	if ratings != 0 {
		t.Fatal("invented feedback", ratings)
	}
}

func TestColdStartRespondsToFirstRatingWithoutRescore(t *testing.T) {
	db := coldTestDB(t)
	a, b, c := coldFeed(t, db, "Noise"), coldFeed(t, db, "Interest"), coldFeed(t, db, "Related")
	v0, v1 := vectorAt(0), vectorAt(1)
	label := insertColdArticle(t, db, &b, "label", &v0, 1)
	similar := insertColdArticle(t, db, &c, "similar", &v0, 1)
	unrelated := insertColdArticle(t, db, &a, "unrelated", &v1, 1)
	noVector := insertColdArticle(t, db, &b, "feed-match", nil, 1)
	ctx := t.Context()
	p := &Pipeline{db: db, sched: cron.New()}
	h := routes(db, nil, p)
	getColdSlate(t, h, "before")
	if err := rate(ctx, db, label, 5, "before"); err != nil {
		t.Fatal(err)
	}
	order := func(items []ranked, id int64) int {
		for i, a := range items {
			if a.ID == id {
				return i
			}
		}
		return 1000
	}
	positive := getColdSlate(t, h, "positive")
	if order(positive, similar) >= order(positive, unrelated) || order(positive, noVector) >= order(positive, unrelated) {
		t.Fatal("first real rating didn't transfer to topic/feed", positive)
	}
	if err := rate(ctx, db, label, 1, "positive"); err != nil {
		t.Fatal(err)
	}
	negative := getColdSlate(t, h, "negative")
	if order(negative, unrelated) >= order(negative, similar) || order(negative, unrelated) >= order(negative, noVector) {
		t.Fatal("edited negative signal ignored", negative)
	}
	cfg, err := loadConfig(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := coldEvidence(ctx, db, cfg)
	if err != nil || math.Abs(evidence-1) > 1e-5 {
		t.Fatal("rating edit inflated learning evidence", evidence, err)
	}
	t.Logf("first 5-star rating: related/topic ranks %d,%d versus unrelated %d; changing to 1-star: %d,%d versus %d, effective ratings %.2f", order(positive, similar)+1, order(positive, noVector)+1, order(positive, unrelated)+1, order(negative, similar)+1, order(negative, noVector)+1, order(negative, unrelated)+1, evidence)
	// The archived setting has no influence on the model/version.
	old := cfg.version()
	cfg.SeedUntil = 9999
	if cfg.version() != old {
		t.Fatal("retired setting changed algorithm")
	}
}

func TestColdWeightAndAffinity(t *testing.T) {
	if coldWeight(0) != 1 || coldWeight(4) != .5 || coldWeight(8) != 0 || coldWeight(100) != 0 {
		t.Fatal("cold transition")
	}
	s := []coldSignal{{feed: 1, vec: []float64{1, 0}, rating: 5, weight: 1}}
	if coldAffinity(2, []float64{0, 1}, s) != 0 || coldAffinity(1, nil, s) <= 0 || coldAffinity(2, []float64{1, 0}, s) != .5 {
		t.Fatal("cold signal")
	}
	s[0].rating = 1
	if coldAffinity(2, []float64{1, 0}, s) != -.5 {
		t.Fatal("negative signal")
	}
}
