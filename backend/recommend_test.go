package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/robfig/cron/v3"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestEstimator(t *testing.T) {
	cfg := defaultConfig()
	if decay(90, 90) != .5 || decay(100, 0) != 1 {
		t.Fatal("decay")
	}
	a := predict([]neighbor{{5, .1, 1}, {5, .1, 1}}, 3, aggregate{}, cfg)
	b := predict([]neighbor{{5, 1.8, 1}, {5, 1.8, 1}}, 3, aggregate{}, cfg)
	if a.base <= b.base || a.confidence <= b.confidence || a.base >= 5 {
		t.Fatal(a, b)
	}
	if s := predict(nil, 3, aggregate{5, 1}, cfg); s.base <= 3 || s.base > 3.1 {
		t.Fatal(s)
	}
	if w := ridge([][]float64{{1, 4}, {1, 4}}, []float64{2, 4}, 0); w != nil {
		t.Fatal(w)
	}
	var samples []sample
	for range 20 {
		samples = append(samples, sample{metadata(3, 1, 100), 3, 4, 0})
	}
	c := validated(samples, cfg)
	if c == nil || math.Abs(c.apply(metadata(3, 1, 10000), 3)-3.5) > 1e-6 {
		t.Fatal(c)
	}
	samples[19].Rating = 1
	samples[18].Rating = 1
	if validated(samples, cfg) != nil {
		t.Fatal("holdout degradation accepted")
	}
}
func TestPolicy(t *testing.T) {
	cfg := defaultConfig()
	pool := func() []*candidate {
		var out []*candidate
		for i := range 12 {
			v := []float64{1, 0}
			if i >= 2 {
				v = []float64{0, 1}
			}
			x := features(Article{BaseScore: 3}, v, 1, 100, 3)
			out = append(out, &candidate{id: int64(i), vec: v, x: x, relevance: 1 - float64(i)*.02})
		}
		return out
	}
	ranked := arrange(pool(), cfg, nil, false)
	if ranked[1].id != 2 || ranked[3].Reason != "thompson" || ranked[8].Reason != "thompson" {
		t.Fatal("policy order")
	}
	for _, c := range ranked {
		if c.Probability <= 0 || c.Probability > 1 {
			t.Fatal(c)
		}
	}
	if arrange(pool(), cfg, nil, true)[1].id != 1 {
		t.Fatal("control changed")
	}
	x := pool()[0].x
	post := learn([]sample{{x, 3, 5, 0}}, cfg)
	if post.cov[0][0] >= 1 || post.mean[0] <= 0 {
		t.Fatal(post)
	}
}

func TestDownloadProgress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `{"status":"pulling layer","total":100,"completed":75}`)
		fmt.Fprintln(w, `{"status":"success"}`)
	}))
	defer server.Close()
	p := new(Pipeline)
	if err := p.download(Config{OllamaURL: server.URL}); err != nil {
		t.Fatal(err)
	}
	if x := p.downloadState.Load().(progress); x.Done != 75 || x.Total != 100 {
		t.Fatal(x)
	}
}

// A private schema keeps this test isolated. The DB must permit CREATE EXTENSION vector.
func TestIntegration(t *testing.T) {
	url := os.Getenv("HYPETRAIN_TEST_DB")
	if url == "" {
		t.Skip("set HYPETRAIN_TEST_DB for a pgvector test database")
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
	schema := fmt.Sprintf("audit_%d", time.Now().UnixNano())
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE EXTENSION IF NOT EXISTS vector")
	exec("CREATE SCHEMA " + schema)
	defer db.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
	exec("SET search_path TO " + schema + ",public")
	for range 2 {
		if err := migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO settings VALUES(1,'{"knn_k":4,"control_percent":0}')`)
	exec("INSERT INTO feeds(route) VALUES('/fixture')")
	cfg, err := loadConfig(ctx, db)
	if err != nil || cfg.KNNK != 4 || cfg.MMR != .8 {
		t.Fatal(err, cfg)
	}
	p := &Pipeline{db: db, sched: cron.New()}
	for i := range 20 {
		v := make([]float32, 1024)
		v[i] = 1
		exec(`INSERT INTO articles(guid,title,embedding,feed_id,user_rating,text_len) VALUES($1,'test',$2::text::vector,CASE WHEN $3::int<2 THEN NULL ELSE 1 END,CASE WHEN $3<3 THEN 4 ELSE NULL END,120)`, fmt.Sprint(i), vecLiteral(v), i)
	}
	if n, err := p.score(ctx, cfg, true); err != nil || n != 18 {
		t.Fatal(n, err)
	}
	mux := routes(db, nil, p)
	call := func(method, path, body string) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code >= 300 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	var list []ranked
	var first []byte
	for range 2 {
		data := call("GET", "/api/articles?session=test", "")
		if first != nil && string(first) != string(data) {
			t.Fatal("polling changed a recommendation")
		}
		first = data
		if err = json.Unmarshal(data, &list); err != nil || len(list) != 18 || list[3].Decision == nil || list[3].Reason != "cold" {
			t.Fatal(string(data), err)
		}
	}
	for i, a := range list[:14] {
		call("POST", "/api/impressions", fmt.Sprintf(`{"session":"test","ids":[%d]}`, a.ID))
		if err = rate(ctx, db, a.ID, 4, "test"); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err = rate(ctx, db, a.ID, 1, "test"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := p.score(ctx, cfg, false); err != nil {
		t.Fatal(err)
	}
	data := call("GET", "/api/stats", "")
	var stats struct {
		Quality []struct {
			Rated, Complete int
			Success         float64
			NDCG            float64 `json:"ndcg10"`
			P               float64 `json:"precision10"`
		}
	}
	if err = json.Unmarshal(data, &stats); err != nil || len(stats.Quality) != 1 {
		t.Fatal(err, string(data))
	}
	q := stats.Quality[0]
	if q.Rated != 14 || q.Complete != 1 || q.P != 1 || q.Success != 0 || math.Abs(q.NDCG-1) > 1e-6 {
		t.Fatal(string(data))
	}

	// Confirm an edit and recomputation do not leak into a frozen recommendation.
	again := call("GET", "/api/articles?session=test", "")
	var after []ranked
	if err := json.Unmarshal(again, &after); err != nil {
		t.Fatal(err)
	}
	for i := range 14 {
		if list[i].ID != after[i].ID || *list[i].FinalScore != *after[i].FinalScore {
			t.Fatal("changed prediction", i)
		}
	}
	wait := func() {
		t.Helper()
		end := time.Now().Add(4 * time.Second)
		for p.running.Load() && time.Now().Before(end) {
			time.Sleep(time.Millisecond * 5)
		}
		if p.running.Load() || p.pending.Load() || p.jobError.Load() != "" {
			t.Fatal(p.status())
		}
	}
	// A rating arriving while a previous pass is in flight must schedule another pass.
	p.processing.Lock()
	p.Rescore(ctx)
	deadline := time.Now().Add(time.Second)
	for p.pending.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	p.Rescore(ctx)
	p.processing.Unlock()
	wait()
	cfg.ControlPercent = 100
	raw, _ := json.Marshal(cfg)
	call("PUT", "/api/settings", string(raw))
	wait()
	data = call("GET", "/api/articles?session=second", "")
	var control []ranked
	if err := json.Unmarshal(data, &control); err != nil || len(control) == 0 || control[0].Decision == nil || control[0].Reason != "control" {
		t.Fatal(err, string(data))
	}
	call("POST", "/api/impressions", fmt.Sprintf(`{"session":"second","ids":[%d]}`, control[0].ID))
	data = call("GET", "/api/stats", "")
	if err := json.Unmarshal(data, &stats); err != nil || len(stats.Quality) != 2 || stats.Quality[0].Rated != 0 {
		t.Fatal("missing labels treated as feedback", string(data))
	}
	t.Run("source pipeline", func(t *testing.T) { exerciseSourcePipeline(t, db) })
}
