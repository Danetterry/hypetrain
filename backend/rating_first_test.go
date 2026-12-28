package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/robfig/cron/v3"
)

func TestFastObservationStages(t *testing.T) {
	db := coldTestDB(t)
	ctx := t.Context()
	feed := coldFeed(t, db, "actual")
	id := insertColdArticle(t, db, &feed, "article", nil, 0)
	legacy := insertColdArticle(t, db, nil, "legacy", nil, 0)
	mux := routes(db, nil, &Pipeline{db: db, sched: cron.New()})
	call := func(path, body string, status int) {
		t.Helper()
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", path, body, w.Code, w.Body)
		}
	}
	post := func(body string, status int) { call("/api/fast-engagement", body, status) }
	event := func(stage string, frac int) string {
		return fmt.Sprintf(`{"events":[{"id":%d,"stage":%q,"fraction":%d}]}`, id, stage, frac)
	}
	count := func() int {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM fast_engagement").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	post(event("seen", 0), 204)
	if count() != 0 {
		t.Fatal("classic mode wrote observations")
	}
	execCold(t, db, `UPDATE settings SET data=jsonb_set(data,'{ranking_mode}','"fast"')`)
	for _, body := range []string{`{}`, `{"events":[]}`, event("disliked", 0), event("done", 49), event("seen", 1), event("reading", -1), event("reading", 101), `{"events":[{"id":-1,"stage":"served"}]}`, event("seen", 0) + "{}", `{"events":[{"id":1,"stage":"seen","extra":1}]}`} {
		post(body, 400)
	}
	post(strings.Repeat(" ", 9000)+event("seen", 0), 400)
	post(fmt.Sprintf(`{"events":[{"id":%d,"stage":"seen"},{"id":999999,"stage":"seen"}]}`, legacy), 204)
	if count() != 0 {
		t.Fatal("legacy/missing articles may not record events")
	}
	// Serving is not seeing, reading or completing.
	post(event("served", 0), 204)
	type state struct {
		Served, Seen, Read, Done *time.Time
		Fraction                 int
		Xmin                     string
	}
	read := func() state {
		t.Helper()
		var s state
		if err := db.QueryRow(ctx, "SELECT served_at,seen_at,read_at,done_at,read_fraction,xmin::text FROM fast_engagement WHERE article_id=$1", id).Scan(&s.Served, &s.Seen, &s.Read, &s.Done, &s.Fraction, &s.Xmin); err != nil {
			t.Fatal(err)
		}
		return s
	}
	served := read()
	if served.Served == nil || served.Seen != nil || served.Read != nil || served.Done != nil || served.Fraction != 0 {
		t.Fatal(served)
	}
	post(event("seen", 0), 204)
	seen := read()
	if seen.Seen == nil || seen.Read != nil || seen.Done != nil {
		t.Fatal(seen)
	}
	path := fmt.Sprintf("/api/articles/%d/engagement", id)
	call(path, `{"stage":"reading","fraction":12}`, 204)
	reading := read()
	if reading.Read == nil || reading.Done != nil || reading.Fraction != 12 {
		t.Fatal(reading)
	}
	call(path, `{"stage":"done","fraction":72}`, 204)
	completed := read()
	if completed.Done == nil || completed.Fraction != 72 {
		t.Fatal(completed)
	}
	// Retry and out-of-order delivery must neither rewrite nor downgrade rows.
	post(event("served", 0), 204)
	post(event("seen", 0), 204)
	call(path, `{"stage":"reading","fraction":20}`, 204)
	call(path, `{"stage":"done","fraction":72}`, 204)
	if got := read(); !reflect.DeepEqual(got, completed) {
		t.Fatalf("retry rewrote row: %#v -> %#v", completed, got)
	}
	// Duplicate IDs within one request merge; rate remains entirely independent.
	post(fmt.Sprintf(`{"events":[{"id":%d,"stage":"done","fraction":81},{"id":%d,"stage":"seen"}]}`, id, id), 204)
	if got := read(); got.Fraction != 81 || got.Done == nil {
		t.Fatal(got)
	}
	var rating *float64
	if err := db.QueryRow(ctx, "SELECT user_rating FROM articles WHERE id=$1", id).Scan(&rating); err != nil || rating != nil {
		t.Fatal("implicit became explicit", rating, err)
	}
	if err := rate(ctx, db, id, 1, ""); err != nil {
		t.Fatal(err)
	}
	call(path, `{"stage":"done","fraction":90}`, 204)
	if err := db.QueryRow(ctx, "SELECT user_rating FROM articles WHERE id=$1", id).Scan(&rating); err != nil || rating == nil || *rating != 1 {
		t.Fatal("read replaced rating", rating, err)
	}
	if count() != 1 {
		t.Fatal("one aggregate per article")
	}
	execCold(t, db, "DELETE FROM feeds WHERE id=$1", feed)
	if count() != 0 {
		t.Fatal("aggregate not cascade-deleted")
	}
}

func TestFastRatedPreferenceDominatesObservation(t *testing.T) {
	db := coldTestDB(t)
	ctx := t.Context()
	a, b, c := coldFeed(t, db, "A"), coldFeed(t, db, "B"), coldFeed(t, db, "C")
	va, vb, vc := vectorAt(0), vectorAt(1), vectorAt(2)
	execCold(t, db, `UPDATE settings SET data=jsonb_set(data,'{ranking_mode}','"fast"')`)
	liked := insertColdArticle(t, db, &a, "label-like", &va, 10)
	disliked := insertColdArticle(t, db, &b, "label-dislike", &vb, 10)
	if err := rate(ctx, db, liked, 5, ""); err != nil {
		t.Fatal(err)
	}
	if err := rate(ctx, db, disliked, 1, ""); err != nil {
		t.Fatal(err)
	}
	// Many long fully-read articles on a topic with a clear low rating.
	execCold(t, db, `INSERT INTO articles(guid,title,feed_id,published_at,embedding,final_score)
 SELECT 'a'||i,'A '||i,$1,now()-make_interval(mins=>i),$2::text::vector,3 FROM generate_series(1,60) i`, a, va)
	execCold(t, db, `INSERT INTO articles(guid,title,feed_id,published_at,embedding,final_score)
 SELECT 'b'||i,'B '||i,$1,now()-make_interval(mins=>i),$2::text::vector,3 FROM generate_series(1,60) i`, b, vb)
	insertColdArticle(t, db, &c, "neutral", &vc, 1)
	mux := routes(db, nil, &Pipeline{db: db, sched: cron.New()})
	get := func() []FastArticle {
		t.Helper()
		var out []FastArticle
		if err := json.Unmarshal(coldAPI(t, mux, "GET", "/api/articles?session=v2", ""), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	ids := func(list []FastArticle, n int) []int64 {
		result := make([]int64, 0, n)
		for _, x := range list[:min(n, len(list))] {
			result = append(result, x.ID)
		}
		return result
	}
	byID := func(list []FastArticle) map[int64]FastArticle {
		m := map[int64]FastArticle{}
		for _, x := range list {
			m[x.ID] = x
		}
		return m
	}
	first := get()
	batch := make([]fastObservation, 0, 60)
	for _, x := range first {
		if x.FeedID != nil && *x.FeedID == b && x.UserRating == nil {
			batch = append(batch, fastObservation{ID: x.ID, Stage: "served"})
		}
	}
	if err := recordFastObservations(ctx, db, batch); err != nil {
		t.Fatal(err)
	}
	if got := get(); !reflect.DeepEqual(ids(first, 30), ids(got, 30)) {
		t.Fatal("served-only changed ordering")
	}
	for i := range batch {
		batch[i].Stage = "done"
		batch[i].Fraction = 100
	}
	if err := recordFastObservations(ctx, db, batch); err != nil {
		t.Fatal(err)
	}
	after := get()
	if !reflect.DeepEqual(ids(first, 30), ids(after, 30)) {
		t.Fatal("active session chased its own passive observations")
	}
	var nextSession []FastArticle
	if err := json.Unmarshal(coldAPI(t, mux, "GET", "/api/articles?session=v2-next", ""), &nextSession); err != nil {
		t.Fatal(err)
	}
	penalized := 0
	for _, x := range nextSession {
		if x.FeedID != nil && *x.FeedID == b && x.UserRating == nil && x.Reason.RepeatCost > .19 {
			penalized++
		}
	}
	if penalized != 60 {
		t.Fatal("new session did not apply weak repeat suppression", penalized)
	}
	beforeMap := byID(first)
	top := 0
	for _, x := range after {
		if math.Abs(x.Reason.Rating-beforeMap[x.ID].Reason.Rating) > 1e-7 {
			t.Fatal("reading changed explicit relevance", x.ID)
		}
		if x.Reason.RepeatCost > .200001 || x.Reason.RepeatCost < 0 {
			t.Fatal("implicit penalty escaped cap", x.Reason)
		}
		sum := x.Reason.Baseline + x.Reason.Freshness + x.Reason.Unrated + x.Reason.Rating - x.Reason.RepeatCost - x.Reason.SourceCost - x.Reason.DiversityCost
		if math.Abs(x.Reason.Priority-sum) > 1e-7 {
			t.Fatal("untruthful score explanation", x.Reason)
		}
	}
	for _, x := range after[:10] {
		if x.FeedID != nil && *x.FeedID == a {
			top++
		}
	}
	if top < 9 {
		t.Fatal("reading of disliked topic displaced explicit likes", top)
	}
	for i := 0; i < 8; i++ {
		if got := get(); !reflect.DeepEqual(ids(after, 10), ids(got, 10)) {
			t.Fatal("unstable rank without new data")
		}
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM fast_engagement").Scan(&n); err != nil || n != 60 {
		t.Fatal("GET writes or unbounded observation rows", n, err)
	}
	fresh := insertColdArticle(t, db, &a, "new arrival", &va, 0)
	got := get()
	overlap := 0
	prior := map[int64]bool{}
	for _, id := range ids(after, 10) {
		prior[id] = true
	}
	for _, x := range got[:10] {
		if prior[x.ID] {
			overlap++
		}
	}
	if !containsFastID(got[:10], fresh) || overlap < 8 {
		t.Fatalf("new arrival/churn: fresh=%v overlap=%d", containsFastID(got[:10], fresh), overlap)
	}
	t.Logf("60 completed low-rated-topic posts changed no explicit relevance; current session unchanged, next session applied bounded repeat suppression; top10 positive topic=%d; unchanged requests 8/8; new post in top10, overlap=%d/10; %d aggregate rows", top, overlap, n)
}

func containsFastID(items []FastArticle, id int64) bool {
	for _, x := range items {
		if x.ID == id {
			return true
		}
	}
	return false
}

func TestFastArchiveRetrievalAndReservedOpportunity(t *testing.T) {
	db := coldTestDB(t)
	ctx := t.Context()
	a, b, c := coldFeed(t, db, "A"), coldFeed(t, db, "B"), coldFeed(t, db, "C")
	v := vectorAt(0)
	other := vectorAt(1)
	midVec := make([]float32, 1024)
	midVec[0], midVec[1] = .68, .733212
	mid := vecLiteral(midVec)
	label := insertColdArticle(t, db, &b, "positive-label", &v, 300)
	if err := rate(ctx, db, label, 5, ""); err != nil {
		t.Fatal(err)
	}
	execCold(t, db, `UPDATE settings SET data=jsonb_set(data,'{ranking_mode}','"fast"')`)
	execCold(t, db, `INSERT INTO articles(guid,title,feed_id,published_at,embedding,final_score)
 SELECT 'fresh'||i,'fresh '||i,$1,now()-make_interval(mins=>i),$2::text::vector,3 FROM generate_series(1,350) i`, a, mid)
	execCold(t, db, `INSERT INTO articles(guid,title,feed_id,published_at,embedding,final_score)
 SELECT 'old'||i,'old '||i,$1,now()-make_interval(days=>30+i),$2::text::vector,2 FROM generate_series(1,100) i`, a, other)
	needle := insertColdArticle(t, db, &a, "relevant old needle", &v, 24*180)
	execCold(t, db, "UPDATE articles SET final_score=1.9 WHERE id=$1", needle)
	quiet := insertColdArticle(t, db, &c, "underexposed relevant", &mid, 1)
	// A hundred recent visible items from A; C remains underexposed.
	execCold(t, db, `INSERT INTO fast_engagement(article_id,served_at,seen_at)
 SELECT id,now(),now() FROM articles WHERE feed_id=$1 AND guid LIKE 'fresh%' LIMIT 100`, a)
	got, err := fastRank(ctx, db, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	index := func(id int64) int {
		for i, x := range got {
			if x.ID == id {
				return i
			}
		}
		return -1
	}
	n, q := index(needle), index(quiet)
	if n < 0 || got[n].Reason.Kind != "archive" || q < 0 || q >= 30 {
		var rank int64
		var exp, priority, source float64
		var arch bool
		err := db.QueryRow(ctx, fastRankingSQL+"SELECT rank,explicit,priority,source_cost,archive_candidate FROM ranked WHERE id=$6", "", nil, nil, nil, nil, needle).Scan(&rank, &exp, &priority, &source, &arch)
		t.Logf("needle raw: rank %d explicit %.3f priority %.3f source %.3f arch %v err %v; #18 priority %.3f explicit %.3f", rank, exp, priority, source, arch, err, got[17].Reason.Priority, got[17].Reason.Rating)

		t.Fatalf("archive or underexposed failed: archive %d, quiet %d", n, q)
	}
	if n >= 30 {
		t.Fatalf("archive did not receive a top-30 opportunity: %d (reason %+v)", n, got[n].Reason)
	}
	scoped, err := fastRank(ctx, db, "", nil, func() *int64 { x := int64(a); return &x }())
	if err != nil {
		t.Fatal(err)
	}
	if containsFastID(scoped, quiet) {
		t.Fatal("scope leakage")
	}
	t.Logf("relevant 180-day unread item retrieved at #%d; underexposed selected source #%d", n+1, q+1)
	// Cache must not hold an empty archive result after a committed new
	// positive rating; the actual HTTP route invalidates it immediately.
	if err := rate(ctx, db, label, 1, ""); err != nil {
		t.Fatal(err)
	}
	p := &Pipeline{db: db, sched: cron.New()}
	p.running.Store(true)
	mux := routes(db, nil, p)
	get := func() []FastArticle {
		var items []FastArticle
		if err := json.Unmarshal(coldAPI(t, mux, "GET", "/api/articles?session=archive-cache", ""), &items); err != nil {
			t.Fatal(err)
		}
		return items
	}
	if items := get(); containsFastID(items[:30], needle) {
		t.Fatal("negative rating unexpectedly recalled archive")
	}
	coldAPI(t, mux, "POST", fmt.Sprintf("/api/articles/%d/rating", label), `{"rating":5}`)
	if items := get(); !containsFastID(items[:30], needle) {
		t.Fatal("committed rating did not invalidate archive candidate cache")
	}
	// Stale cached IDs must not escape scope/eligibility checks.
	cached, _, err := fastRankWithArchive(ctx, db, "", nil, nil, nil, []int64{needle, 99999999})
	if err != nil || !containsFastID(cached[:30], needle) {
		t.Fatal("cached archive path", err)
	}
	execCold(t, db, "DELETE FROM articles WHERE id=$1", needle)
	cached, _, err = fastRankWithArchive(ctx, db, "", nil, nil, nil, []int64{needle})
	if err != nil || containsFastID(cached, needle) {
		t.Fatal("deleted article resurfaced from cache", err)
	}

}

func TestFastDiversityAndCanonicalURLs(t *testing.T) {
	if fastCanonical("https://EXAMPLE.org/story?id=8&utm_source=abc#s") != fastCanonical("https://example.org/story?id=8") {
		t.Fatal("tracking canonicalization")
	}
	if fastCanonical("https://example.org/story?id=9") == fastCanonical("https://example.org/story?id=8") {
		t.Fatal("meaningful query lost")
	}
	if fastCanonical("javascript:alert(1)") != "" || fastCanonical("https://user:secret@example.org/story") != "" {
		t.Fatal("unsafe URL canonicalized")
	}
	vectors := make([][]float32, 3)
	for i := range vectors {
		vectors[i] = make([]float32, 1024)
		vectors[i][i] = 1
	}
	rows := make([]fastRankRow, 0, 30)
	for i := 0; i < 30; i++ {
		topic := i / 10
		v := vectors[topic]
		id := int64(i + 1)
		feed := i%3 + 1
		url := fmt.Sprintf("https://example.org/%d", i)
		if i == 1 {
			url = "https://example.org/0?utm_medium=rss"
		}
		rows = append(rows, fastRankRow{Article: Article{ID: id, FeedID: &feed, URL: url, Title: fmt.Sprint(i)}, Priority: 1 - .005*float64(i), RawVector: v})
	}
	ranked := diversifyFast(rows)
	if len(ranked) != 30 || ranked[0].ID != 1 || ranked[1].ID == 2 {
		t.Fatal("duplicates not demoted; first priority changed")
	}
	calc := func(seq []int64) float64 {
		same := 0.
		for i := 1; i < len(seq); i++ {
			if (seq[i-1]-1)/10 == (seq[i]-1)/10 {
				same++
			}
		}
		return same / float64(len(seq)-1)
	}
	before, after := make([]int64, 0, 10), make([]int64, 0, 10)
	for i := 0; i < 10; i++ {
		before = append(before, rows[i].ID)
		after = append(after, ranked[i].ID)
	}
	if calc(after) >= calc(before) {
		t.Fatal("diversity did not decrease adjacent similarity", after)
	}
	if !reflect.DeepEqual(ranked, diversifyFast(rows)) {
		t.Fatal("non-deterministic rerank")
	}
	seen := map[int64]bool{}
	for _, x := range ranked {
		if seen[x.ID] {
			t.Fatal("duplicate ID")
		}
		seen[x.ID] = true
	}
	if !seen[2] {
		t.Fatal("canonical duplicate was deleted rather than reordered")
	}
	t.Logf("synthetic adjacent-topic cosine top10: %.3f -> %.3f", calc(before), calc(after))
}

func TestFastSessionLimit(t *testing.T) {
	var sessions fastSessions
	now := time.Now()
	if sessions.cutoff("", now) != nil {
		t.Fatal("anonymous should have no session state")
	}
	if got := sessions.cutoff("same", now); got == nil || !got.Equal(now) {
		t.Fatal(got)
	}
	if got := sessions.cutoff("same", now.Add(time.Minute)); !got.Equal(now) {
		t.Fatal("changed cutoff")
	}
	for i := 0; i < 600; i++ {
		sessions.cutoff(fmt.Sprint(i), now.Add(time.Duration(i)*time.Second))
	}
	if len(sessions.anchors) > 256 {
		t.Fatal("unbounded session memory")
	}
	if got := sessions.cutoff("same", now.Add(2*time.Hour)); !got.Equal(now.Add(2 * time.Hour)) {
		t.Fatal("expired cutoff not replaced")
	}
}

func TestFastArchiveCacheLimitAndInvalidation(t *testing.T) {
	var c fastArchiveCache
	now := time.Now()
	key := archiveKey("session", nil, nil)
	miss, g := c.lookup(key, now)
	if miss != nil {
		t.Fatal("initial cache hit")
	}
	c.store(key, now, []int64{}, g)
	hit, g := c.lookup(key, now.Add(time.Second))
	if hit == nil || len(hit) != 0 {
		t.Fatal("empty result must be cached")
	}
	if ids, _ := c.lookup(key, now.Add(46*time.Second)); ids != nil {
		t.Fatal("expired result not refreshed")
	}
	c.invalidate()
	c.store(key, now, []int64{1}, g)
	if ids, _ := c.lookup(key, now); ids != nil {
		t.Fatal("in-flight stale result overwrote invalidation")
	}
	_, g = c.lookup(key, now)
	for i := 0; i < 300; i++ {
		c.store(archiveKey(fmt.Sprint(i), nil, nil), now.Add(time.Duration(i)*time.Millisecond), []int64{int64(i)}, g)
	}
	if len(c.entries) != 128 {
		t.Fatal("cache not bounded", len(c.entries))
	}
}
