package main

import (
	"context"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Ratings are the only preference labels. Views and reading never teach
// positive/negative preferences, update classic scores, or modify cold-start
// confidence. They provide a small, decaying repetition cost, independently
// of the relevance model. Candidate pools and vector work have fixed budgets.
const fastRankingSQL = `
WITH eligible AS NOT MATERIALIZED (
 SELECT a.id,a.feed_id,least(a.published_at,a.fetched_at) AS published_at,a.final_score,
        coalesce(a.user_rating<=2,false) AS disliked
 FROM articles a LEFT JOIN feeds f ON f.id=a.feed_id
 WHERE ($1='' OR strpos(lower(a.title),lower($1))>0) AND a.feed_id IS NOT NULL
 AND ($2::text IS NULL OR f.folder=$2 OR ($2<>'' AND starts_with(f.folder,$2 || '/')))
 AND ($3::int IS NULL OR a.feed_id=$3)
), per_source AS (
 SELECT s.id,s.published_at,s.disliked,row_number() OVER(
   PARTITION BY f.id ORDER BY s.disliked,s.published_at DESC,s.id DESC) AS slot
 FROM feeds f CROSS JOIN LATERAL (
   SELECT e.id,e.published_at,e.disliked FROM eligible e WHERE e.feed_id=f.id
   ORDER BY e.disliked,e.published_at DESC,e.id DESC LIMIT 40
 ) s
), explicit_feedback AS MATERIALIZED (
 SELECT id,feed_id,embedding + array_fill(0::real,ARRAY[1024])::vector AS embedding,(user_rating::float8-3)/2 AS signal,
 exp(-ln(2.0)*greatest(0,extract(epoch FROM date_trunc('minute',now())-rated_at)::float8/3600)/36) AS weight
 FROM articles WHERE feed_id IS NOT NULL AND user_rating IS NOT NULL
 AND rated_at >= now()-interval '14 days' AND rated_at<=now()
 ORDER BY rated_at DESC,id DESC LIMIT 48
), learning AS MATERIALIZED (
 SELECT exp(-least(32,coalesce((SELECT sum(weight) FROM explicit_feedback),0))/8.0) AS cold
), interests AS MATERIALIZED (
 SELECT embedding,signal*weight AS strength FROM explicit_feedback
 WHERE signal>0 AND embedding IS NOT NULL ORDER BY signal*weight DESC,id DESC LIMIT 4
), semantic_pool AS MATERIALIZED (
 SELECT id FROM (
   SELECT id FROM eligible WHERE NOT disliked AND published_at>=now()-interval '7 days'
   ORDER BY published_at DESC,id DESC LIMIT 500
 ) fresh UNION SELECT id FROM (
   SELECT id FROM per_source WHERE NOT disliked AND published_at>=now()-interval '7 days'
   ORDER BY slot,published_at DESC,id DESC LIMIT 320
 ) balanced
), semantic_vectors AS MATERIALIZED (
 SELECT a.id,a.embedding + array_fill(0::real,ARRAY[1024])::vector AS embedding
 FROM semantic_pool p JOIN articles a ON a.id=p.id WHERE a.embedding IS NOT NULL
), thematic AS MATERIALIZED (
 SELECT a.id FROM interests i CROSS JOIN semantic_vectors a
 GROUP BY a.id
 HAVING max(i.strength * greatest(0,least(1,(.8-coalesce(nullif(a.embedding <=> i.embedding,'NaN'::float8),.8))/.8)))>0
 ORDER BY max(i.strength * greatest(0,least(1,(.8-coalesce(nullif(a.embedding <=> i.embedding,'NaN'::float8),.8))/.8))) DESC,a.id DESC LIMIT 60
), archive_neighbors AS MATERIALIZED (
 -- Keep the nearest-neighbor scan directly on the existing L2 HNSW index.
 -- Joining exposure/source tables inside the ordered scan makes PostgreSQL
 -- sort the entire archive for each interest. Recheck cosine and state on
 -- the bounded candidate set; no assumption of unit-length embeddings.
 SELECT n.id, i.strength*(1-coalesce(nullif(n.embedding <=> i.embedding,'NaN'::float8),1)) AS affinity
 FROM (SELECT * FROM interests WHERE $5::bigint[] IS NULL) i CROSS JOIN LATERAL (
  SELECT a.id,a.embedding FROM articles a
  WHERE a.feed_id IS NOT NULL AND a.embedding IS NOT NULL AND a.user_rating IS NULL
   AND least(a.published_at,a.fetched_at)<now()-interval '7 days'
   AND ($1='' OR strpos(lower(a.title),lower($1))>0)
   AND ($2::text IS NULL OR a.feed_id IN (SELECT f.id FROM feeds f WHERE f.folder=$2 OR ($2<>'' AND starts_with(f.folder,$2 || '/'))))
   AND ($3::int IS NULL OR a.feed_id=$3)
   AND (a.last_engaged_at IS NULL OR a.last_engaged_at>coalesce($4::timestamptz,now()))
  ORDER BY a.embedding <-> i.embedding LIMIT 32
 ) n LEFT JOIN fast_engagement o ON o.article_id=n.id
 WHERE (o.seen_at IS NULL OR o.seen_at>coalesce($4::timestamptz,now()))
 AND coalesce(nullif(n.embedding <=> i.embedding,'NaN'::float8),1)<=.35
), archive_fresh AS MATERIALIZED (
 SELECT id FROM archive_neighbors GROUP BY id ORDER BY max(affinity) DESC,id DESC LIMIT 24
), archive AS MATERIALIZED (
 SELECT id FROM archive_fresh
 UNION
 SELECT e.id FROM unnest($5::bigint[]) cached(id) JOIN eligible e ON e.id=cached.id
 JOIN articles a ON a.id=e.id LEFT JOIN fast_engagement o ON o.article_id=e.id
 WHERE a.user_rating IS NULL AND a.embedding IS NOT NULL AND e.published_at<now()-interval '7 days'
 AND (o.seen_at IS NULL OR o.seen_at>coalesce($4::timestamptz,now()))
 AND (a.last_engaged_at IS NULL OR a.last_engaged_at>coalesce($4::timestamptz,now()))
), exposure AS MATERIALIZED (
 SELECT a.feed_id,count(*) AS n FROM fast_engagement o JOIN articles a ON a.id=o.article_id
 WHERE o.seen_at>=now()-interval '7 days' AND o.seen_at<=coalesce($4::timestamptz,now()) GROUP BY a.feed_id
), exploration AS MATERIALIZED (
 SELECT p.id FROM per_source p JOIN eligible e ON e.id=p.id
 LEFT JOIN exposure x ON x.feed_id=e.feed_id LEFT JOIN fast_engagement o ON o.article_id=p.id
 JOIN articles a ON a.id=p.id
 WHERE p.slot<=3 AND coalesce(x.n,0)<3 AND NOT p.disliked
 AND p.published_at>=now()-interval '7 days' AND (o.seen_at IS NULL OR o.seen_at>coalesce($4::timestamptz,now())) AND a.user_rating IS NULL
 ORDER BY p.slot,p.published_at DESC,p.id DESC LIMIT 30
), candidates AS MATERIALIZED (
 SELECT id FROM (SELECT id FROM eligible ORDER BY disliked,published_at DESC,id DESC LIMIT 300) newest
 UNION SELECT id FROM (SELECT id FROM eligible ORDER BY disliked,final_score DESC NULLS LAST,published_at DESC,id DESC LIMIT 90) best
 UNION SELECT id FROM (SELECT id FROM per_source ORDER BY disliked,slot,published_at DESC,id DESC LIMIT 180) balanced
 UNION SELECT id FROM thematic UNION SELECT id FROM archive UNION SELECT id FROM exploration
), candidate_vectors AS MATERIALIZED (
 SELECT a.id,a.feed_id,a.published_at,a.fetched_at,a.user_rating,a.final_score,a.last_engaged_at,
        a.embedding + array_fill(0::real,ARRAY[1024])::vector AS embedding
 FROM candidates c JOIN articles a ON a.id=c.id
), components AS (
 SELECT a.id,a.feed_id,least(a.published_at,a.fetched_at) AS published_at,
   coalesce(a.user_rating<=2,false) AS disliked,
   .85*(coalesce(a.user_rating,a.final_score,3)::float8-3)/2 AS base,
   1.05*exp(-ln(2.0)*greatest(0,extract(epoch FROM date_trunc('minute',now())-least(a.published_at,a.fetched_at))::float8/3600)/24) AS fresh,
   CASE WHEN a.user_rating IS NULL THEN .18 ELSE 0 END::float8 AS unrated,
   (2.5+1.25*cold)*coalesce(feedback.delta,0) AS explicit,
   CASE WHEN a.user_rating IS NULL THEN 1 ELSE .5 END *
   greatest(
    coalesce(CASE WHEN o.seen_at<=coalesce($4::timestamptz,now()) THEN .07*exp(-ln(2.0)*greatest(0,extract(epoch FROM date_trunc('minute',now())-o.seen_at)::float8/3600)/12) END,0),
    coalesce(CASE WHEN o.read_at<=coalesce($4::timestamptz,now()) THEN
        .12*exp(-ln(2.0)*greatest(0,extract(epoch FROM date_trunc('minute',now())-o.read_at)::float8/3600)/24)
      WHEN a.last_engaged_at<=coalesce($4::timestamptz,now()) THEN
       .10*exp(-ln(2.0)*greatest(0,extract(epoch FROM date_trunc('minute',now())-a.last_engaged_at)::float8/3600)/24) END,0),
    coalesce(CASE WHEN o.done_at<=coalesce($4::timestamptz,now()) THEN .2*exp(-ln(2.0)*greatest(0,extract(epoch FROM date_trunc('minute',now())-o.done_at)::float8/3600)/72) END,0)
   ) AS repeat_cost,
   a.id IN (SELECT id FROM archive) AS archive_candidate,
   a.id IN (SELECT id FROM exploration) AS new_source,
   cold
 FROM candidate_vectors a CROSS JOIN learning
 LEFT JOIN fast_engagement o ON o.article_id=a.id
 LEFT JOIN LATERAL (
  SELECT sum(r.signal*r.weight*affinity.value)/(.6+sum(r.weight*affinity.value)) AS delta
  FROM explicit_feedback r
  CROSS JOIN LATERAL (
   SELECT greatest(
    CASE WHEN a.feed_id=r.feed_id THEN .25 ELSE 0 END,
    CASE WHEN a.embedding IS NULL OR r.embedding IS NULL THEN 0
    ELSE greatest(0,least(1,(.8-coalesce(nullif(a.embedding <=> r.embedding,'NaN'::float8),.8))/.8)) END
   ) AS value OFFSET 0
  ) affinity WHERE r.id<>a.id
 ) feedback ON true
), priorities AS (
 SELECT *,base+fresh+unrated+explicit-repeat_cost AS value FROM components
), diversified AS (
 SELECT *,(.10+.25*cold)*ln(row_number() OVER(PARTITION BY feed_id ORDER BY disliked,value DESC,published_at DESC,id DESC)::float8) AS source_cost
 FROM priorities
), ranked AS (
 SELECT *,value-source_cost AS priority,row_number() OVER(ORDER BY disliked,value-source_cost DESC,published_at DESC,id DESC) AS rank
 FROM diversified
)
`

type FastReason struct {
	Version       string  `json:"version"`
	Kind          string  `json:"kind"`
	Rating        float64 `json:"rating"`
	Baseline      float64 `json:"baseline"`
	Freshness     float64 `json:"freshness"`
	Unrated       float64 `json:"unrated"`
	RepeatCost    float64 `json:"repeat_cost"`
	SourceCost    float64 `json:"source_cost"`
	DiversityCost float64 `json:"diversity_cost"`
	Priority      float64 `json:"priority"`
}

type FastArticle struct {
	Article
	Reason FastReason `json:"fast_reason"`
}

type fastRankRow struct {
	Article
	Disliked                                                         bool
	Base, Fresh, Unrated, Explicit, RepeatCost, SourceCost, Priority float64
	ArchiveCandidate, NewSource                                      bool
	RawVector                                                        []float32
}

type fastCandidate struct {
	fastRankRow
	vector    []float32
	canonical string
	titleKey  string
	reason    string
	diversity float64
}

func fastRank(ctx context.Context, db *pgxpool.Pool, query string, folder *string, feedID *int64, before ...*time.Time) ([]FastArticle, error) {
	var cutoff *time.Time
	if len(before) > 0 {
		cutoff = before[0]
	}
	items, _, err := fastRankWithArchive(ctx, db, query, folder, feedID, cutoff, nil)
	return items, err
}

func fastRankWithArchive(ctx context.Context, db *pgxpool.Pool, query string, folder *string, feedID *int64, cutoff *time.Time, cached []int64) ([]FastArticle, []int64, error) {
	// Read only the bounded reranking window's vectors in binary, not text.
	selectSQL := "SELECT " + articleColumns + `,
 p.disliked,p.base,p.fresh,p.unrated,p.explicit,p.repeat_cost,p.source_cost,p.priority,
 p.archive_candidate,p.new_source,CASE WHEN p.rank<=100 OR p.archive_candidate OR p.new_source THEN a.embedding::real[] END
 ` + articleFrom
	rows, err := db.Query(ctx, fastRankingSQL+selectSQL+` JOIN ranked p ON p.id=a.id
 WHERE p.rank<=300 OR p.archive_candidate OR p.new_source ORDER BY p.rank`, query, folder, feedID, cutoff, cached)
	if err != nil {
		return nil, nil, err
	}
	ranked, err := pgx.CollectRows(rows, pgx.RowToStructByPos[fastRankRow])
	if err != nil {
		return nil, nil, err
	}
	ids := make([]int64, 0, 24)
	for _, x := range ranked {
		if x.ArchiveCandidate {
			ids = append(ids, x.ID)
		}
	}
	return diversifyFast(ranked), ids, nil
}

// Conservative canonicalization: drop only unambiguous campaign parameters,
// keep semantic query parameters and never fetch external URLs.
func fastCanonical(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	u.Host = strings.ToLower(u.Host)
	if !strings.HasPrefix(u.Fragment, "/") && !strings.HasPrefix(u.Fragment, "!") {
		u.Fragment = ""
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return ""
	}
	for k := range q {
		key := strings.ToLower(k)
		if strings.HasPrefix(key, "utm_") || key == "fbclid" || key == "gclid" {
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func normalizeFastVector(raw []float32) []float32 {
	if len(raw) != 1024 {
		return nil
	}
	var norm float64
	for _, v := range raw {
		norm += float64(v) * float64(v)
	}
	if norm <= 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
		return nil
	}
	inv := 1 / math.Sqrt(norm)
	out := make([]float32, len(raw))
	for i, v := range raw {
		out[i] = float32(float64(v) * inv)
	}
	return out
}

func fastSimilarity(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var result float64
	for i, v := range a {
		result += float64(v) * float64(b[i])
	}
	return max(0, min(1, result))
}

func fastReason(c fastCandidate) string {
	switch {
	case c.reason != "":
		return c.reason
	case c.Disliked:
		return "explicit_low"
	case c.Explicit > max(.12, c.Fresh, c.Base):
		return "rated_interest"
	case c.UserRating != nil:
		return "rated"
	case c.Fresh >= max(.12, c.Base):
		return "fresh"
	default:
		return "baseline"
	}
}

// Windowed greedy diversity inspired by DPP: independent relevance is
// unchanged; only the first 30 slots are contextually adjusted from 100
// candidates plus a bounded archive/source opportunity pool. A reserved slot
// never crosses the explicit dislike tier or leaps a large relevance gap. Archived copies remain intact.
func diversifyFast(rows []fastRankRow) []FastArticle {
	pool := make([]fastCandidate, 0, min(154, len(rows)))
	rowIndexes := make([]int, 0, cap(pool))
	for i, r := range rows {
		if i >= 100 && !r.ArchiveCandidate && !r.NewSource {
			continue
		}
		v := normalizeFastVector(r.RawVector)
		pool = append(pool, fastCandidate{fastRankRow: r, vector: v, canonical: fastCanonical(r.URL), titleKey: strings.ToLower(strings.Join(strings.Fields(r.Title), " "))})
		rowIndexes = append(rowIndexes, i)
	}
	size := len(pool)
	out := make([]FastArticle, 0, min(300, len(rows)))
	chosen := make([]fastCandidate, 0, 30)
	used := make(map[int]bool)
	usedRows := make(map[int]bool)
	pairs := make([][]float64, size)
	for i := range pairs {
		pairs[i] = make([]float64, 0, 30)
	}
	explored := make(map[int]bool)
	archiveUsed, newUsed := 0, 0
	emit := func(c fastCandidate) {
		out = append(out, FastArticle{Article: c.Article, Reason: FastReason{
			Version: "fast-v2", Kind: fastReason(c), Rating: c.Explicit, Baseline: c.Base, Freshness: c.Fresh, Unrated: c.Unrated,
			RepeatCost: c.RepeatCost, SourceCost: c.SourceCost, DiversityCost: c.diversity, Priority: c.Priority - c.diversity,
		}})
	}
	for slot := 0; slot < min(30, size); slot++ {
		best := -1
		bestScore := math.Inf(-1)
		for i := range pool {
			if used[i] {
				continue
			}
			c := &pool[i]
			c.diversity = 0
			for j := max(0, len(chosen)-8); j < len(chosen); j++ {
				other := chosen[j]
				sim := pairs[i][j]
				decay := math.Pow(.5, float64(len(chosen)-1-j)/4)
				cost := .28 * sim * sim * decay
				if c.titleKey != "" && c.titleKey == other.titleKey && sim >= .97 {
					cost = max(cost, .46*decay)
				}
				c.diversity = max(c.diversity, cost)
			}
			if c.canonical != "" {
				for _, other := range chosen {
					if c.canonical == other.canonical {
						c.diversity = max(c.diversity, .46)
						break
					}
				}
			}
			score := c.Priority - c.diversity
			if best < 0 || (!c.Disliked && pool[best].Disliked) || (c.Disliked == pool[best].Disliked && score > bestScore) {
				best, bestScore = i, score
			}
		}
		// Reserved opportunities at two deterministic slots, only for sufficiently
		// relevant unread content. One archive and max two distinct underexposed feeds.
		// The first result remains the independent highest-priority item.
		if slot == 8 || slot == 17 {
			pick := -1
			kind := ""
			for i, c := range pool {
				if used[i] || c.Disliked || pool[best].Disliked || c.UserRating != nil ||
					c.Explicit < -.1 || c.diversity > .32 || c.Explicit < pool[best].Explicit-.30 {
					continue
				}
				// Archive relevance is assessed against the best item's
				// explicit + base relevance, not its age or source backlog.
				// Otherwise a relevant old item can never pass the fresh
				// ranking gap in a high-volume feed. At most one such slot.
				wantArchive := slot == 17 && archiveUsed == 0 && c.ArchiveCandidate &&
					c.Explicit >= .40 && c.Explicit+c.Base >= pool[best].Explicit+pool[best].Base-.35
				wantNew := newUsed < 2 && c.NewSource && c.FeedID != nil && !explored[*c.FeedID] &&
					c.Priority-c.diversity >= bestScore-.55
				if wantArchive {
					if kind != "archive" || c.Explicit+c.Base-c.diversity > pool[pick].Explicit+pool[pick].Base-pool[pick].diversity {
						pick, kind = i, "archive"
					}
				} else if wantNew && kind != "archive" {
					if pick < 0 || c.Priority-c.diversity > pool[pick].Priority-pool[pick].diversity {
						pick, kind = i, "new_source"
					}
				}
			}
			if pick >= 0 && pick != best {
				best = pick
				pool[best].reason = kind
			}
		}
		c := pool[best]
		if c.reason == "" {
			if c.ArchiveCandidate && c.Explicit >= .20 {
				c.reason = "archive"
			}
			if c.diversity == 0 && slot > 0 && c.Explicit <= c.Fresh {
				// Label diversity only if this item actually beat an earlier higher
				// independent-priority candidate because of the context penalty.
				for i, other := range pool {
					if i != best && !used[i] && other.Disliked == c.Disliked && other.Priority > c.Priority && other.Priority-other.diversity < c.Priority {
						c.reason = "diversity"
						break
					}
				}
			}
		}
		if c.ArchiveCandidate {
			archiveUsed++
		}
		if c.NewSource && c.FeedID != nil && !explored[*c.FeedID] {
			explored[*c.FeedID] = true
			newUsed++
		}
		used[best] = true
		usedRows[rowIndexes[best]] = true
		for i := range pool {
			// Compute each selected/unselected vector comparison only once.
			sim := 0.0
			if !used[i] {
				sim = fastSimilarity(pool[i].vector, c.vector)
			}
			pairs[i] = append(pairs[i], sim)
		}
		chosen = append(chosen, c)
		emit(c)
	}
	// The tail remains the stable independent ordering; no global hard removal.
	for i, r := range rows {
		if len(out) >= 300 {
			break
		}
		if !usedRows[i] {
			emit(fastCandidate{fastRankRow: r})
		}
	}
	return out
}

// Legacy clients can still submit the old intentional-read message. This is
// retained only as a small repeat cost, never as a training label.
func recordReading(ctx context.Context, db *pgxpool.Pool, id int64) error {
	_, err := db.Exec(ctx, `UPDATE articles SET last_engaged_at=clock_timestamp()
 WHERE id=$1 AND feed_id IS NOT NULL AND user_rating IS NULL
 AND (last_engaged_at IS NULL OR last_engaged_at<now()-interval '1 hour')
 AND EXISTS(SELECT 1 FROM settings WHERE id=1 AND data->>'ranking_mode'='fast')`, id)
	return err
}
