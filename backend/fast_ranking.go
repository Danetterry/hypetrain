package main

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The live feed is a request-time policy, not a new calibrated rating model.
// It leaves final_score and the classic recommendation/quality history intact.
// Limit candidate and recent-label sets before the pairwise vector calculations.
// Fresh entries have a neutral prior until their embedding and score are ready.
// The bounded recent overlay reads the most recent explicit state of each rated
// article (including edits), immediately after the rating transaction commits.
const fastRankingSQL = `
WITH eligible AS NOT MATERIALIZED (
 SELECT a.id,a.feed_id,least(a.published_at,a.fetched_at) AS published_at,a.final_score,
        coalesce(a.user_rating<=2,false) AS disliked
 FROM articles a LEFT JOIN feeds f ON f.id=a.feed_id
 WHERE ($1='' OR strpos(lower(a.title),lower($1))>0) AND a.feed_id IS NOT NULL
 AND ($2::text IS NULL OR f.folder=$2 OR ($2<>'' AND starts_with(f.folder,$2 || '/')))
 AND ($3::int IS NULL OR a.feed_id=$3)
), per_source AS (
 -- Source-balanced first pass prevents a prolific source swallowing the pool.
 SELECT s.id,s.published_at,s.disliked,row_number() OVER(
   PARTITION BY f.id ORDER BY s.disliked,s.published_at DESC,s.id DESC) AS slot
 FROM feeds f CROSS JOIN LATERAL (
   SELECT e.id,e.published_at,e.disliked FROM eligible e WHERE e.feed_id=f.id
   ORDER BY e.disliked,e.published_at DESC,e.id DESC LIMIT 40
 ) s
), explicit_feedback AS MATERIALIZED (
 SELECT id,feed_id,embedding,(user_rating::float8-3)/2 AS signal,
 exp(-ln(2.0)*greatest(0,extract(epoch FROM now()-rated_at)::float8/3600)/36) AS weight
 FROM articles WHERE feed_id IS NOT NULL AND user_rating IS NOT NULL
 AND rated_at >= now()-interval '14 days'
 ORDER BY rated_at DESC,id DESC LIMIT 48
), reading_events AS MATERIALIZED (
 SELECT id,feed_id,embedding,.45::float8 AS signal,
 exp(-ln(2.0)*greatest(0,extract(epoch FROM now()-last_engaged_at)::float8/3600)/12) AS weight
 FROM articles WHERE feed_id IS NOT NULL AND user_rating IS NULL
 AND last_engaged_at >= now()-interval '3 days'
 ORDER BY last_engaged_at DESC,id DESC LIMIT 24
), learning AS MATERIALIZED (
 -- Use effective evidence in the same time windows as live feedback.
 SELECT exp(-(least(32,coalesce((SELECT sum(weight) FROM explicit_feedback),0)) +
              .4*coalesce((SELECT sum(weight) FROM reading_events),0))/8.0) AS cold
), recent AS MATERIALIZED (
 SELECT * FROM explicit_feedback UNION ALL
 SELECT id,feed_id,embedding,signal,.5*(.65+.35*cold)*weight FROM reading_events CROSS JOIN learning
), interests AS MATERIALIZED (
 SELECT embedding,signal*weight AS strength FROM recent
 WHERE signal>0 AND embedding IS NOT NULL ORDER BY signal*weight DESC LIMIT 4
), semantic_pool AS MATERIALIZED (
 -- A small extra recent window gives matching themes a path into the rerank,
 -- even when their old base score is low or a noisy source fills the newest 300.
 SELECT id FROM (
   SELECT id FROM eligible WHERE NOT disliked AND published_at>=now()-interval '7 days'
   ORDER BY published_at DESC,id DESC LIMIT 500
 ) fresh
 UNION
 SELECT id FROM (
   SELECT id FROM per_source WHERE NOT disliked AND published_at>=now()-interval '7 days'
   ORDER BY slot,published_at DESC,id DESC LIMIT 320
 ) balanced
), thematic AS MATERIALIZED (
 SELECT a.id FROM interests i CROSS JOIN semantic_pool p JOIN articles a ON a.id=p.id
 WHERE a.embedding IS NOT NULL
 GROUP BY a.id
 HAVING max(i.strength * greatest(0,least(1,(.8-coalesce(nullif(a.embedding <=> i.embedding,'NaN'::float8),.8))/.8)))>0
 ORDER BY max(i.strength * greatest(0,least(1,(.8-coalesce(nullif(a.embedding <=> i.embedding,'NaN'::float8),.8))/.8))) DESC,a.id DESC LIMIT 60
), candidates AS MATERIALIZED (
 SELECT id FROM (SELECT id FROM eligible ORDER BY disliked,published_at DESC,id DESC LIMIT 300) newest
 UNION
 SELECT id FROM (SELECT id FROM eligible ORDER BY disliked,final_score DESC NULLS LAST,published_at DESC,id DESC LIMIT 90) best
 UNION
 SELECT id FROM (SELECT id FROM per_source ORDER BY disliked,slot,published_at DESC,id DESC LIMIT 180) balanced
 UNION
 SELECT id FROM thematic
), priorities AS (
 SELECT a.id,a.feed_id,least(a.published_at,a.fetched_at) AS published_at,
   coalesce(a.user_rating<=2,false) AS disliked,
   .65*(coalesce(a.final_score,3)::float8-3)/2 +
   1.15*exp(-ln(2.0)*greatest(0,extract(epoch FROM now()-least(a.published_at,a.fetched_at))::float8/3600)/24) +
   CASE WHEN a.user_rating IS NULL THEN .18 ELSE 0 END +
   (1.35+1.1*cold)*coalesce(feedback.delta,0) AS priority
 FROM candidates c JOIN articles a ON a.id=c.id CROSS JOIN learning
 LEFT JOIN LATERAL (
  SELECT sum(r.signal*r.weight*affinity.value)/(.6+sum(r.weight*affinity.value)) AS delta
  FROM recent r
  CROSS JOIN LATERAL (
   SELECT greatest(
    CASE WHEN a.feed_id=r.feed_id THEN .25 ELSE 0 END,
    CASE WHEN a.embedding IS NULL OR r.embedding IS NULL THEN 0
    ELSE greatest(0,least(1,(.8-coalesce(nullif(a.embedding <=> r.embedding,'NaN'::float8),.8))/.8)) END
   ) AS value
   OFFSET 0 -- evaluate the vector distance once
  ) affinity
  WHERE r.id<>a.id
 ) feedback ON true
), diversified AS (
 SELECT id,disliked,published_at, priority-(.10+.25*cold)*ln(row_number() OVER(PARTITION BY feed_id ORDER BY disliked,priority DESC,published_at DESC,id DESC)::float8) AS priority
 FROM priorities CROSS JOIN learning
)
` + articleSelect + ` JOIN diversified p ON p.id=a.id
ORDER BY p.disliked,p.priority DESC,p.published_at DESC,a.id DESC LIMIT 300`

func fastRank(ctx context.Context, db *pgxpool.Pool, query string, folder *string, feedID *int64) ([]Article, error) {
	rows, err := db.Query(ctx, fastRankingSQL, query, folder, feedID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Article])
}

// Only an intentional, foreground reading action from the live UI calls this.
// Do not turn impressions/automatic opens into feedback. An explicit rating
// always wins, and repeated reads are rate-limited in the database.
func recordReading(ctx context.Context, db *pgxpool.Pool, id int64) error {
	_, err := db.Exec(ctx, `UPDATE articles SET last_engaged_at=clock_timestamp()
 WHERE id=$1 AND feed_id IS NOT NULL AND user_rating IS NULL
 AND (last_engaged_at IS NULL OR last_engaged_at<now()-interval '1 hour')
 AND EXISTS(SELECT 1 FROM settings WHERE id=1 AND data->>'ranking_mode'='fast')`, id)
	return err
}
