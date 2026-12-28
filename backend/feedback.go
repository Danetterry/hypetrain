package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
)

func impressions(db *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Session string
			IDs     []int64
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&b) != nil || len(b.IDs) > horizon || b.Session == "" {
			http.Error(w, "Некорректная сессия", 400)
			return
		}
		b.Session = recommendationSession(b.Session)
		_, err := db.Exec(r.Context(), `UPDATE recommendations SET shown_at=clock_timestamp()
    WHERE session_id=$1 AND article_id=ANY($2) AND shown_at IS NULL`, b.Session, b.IDs)
		if err != nil {
			reply(w, nil, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func rate(ctx context.Context, db *pgxpool.Pool, id int64, rating float64, session string) error {
	session = recommendationSession(session)
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		var prev, pred *float64
		var personal bool
		if err := tx.QueryRow(ctx, `SELECT user_rating,final_score,feed_id IS NOT NULL FROM articles WHERE id=$1 AND feed_id IS NOT NULL FOR UPDATE`, id).Scan(&prev, &pred, &personal); err != nil {
			return err
		}
		if personal {
			var version string
			var key *string
			// A rating may arrive before the batched visibility notification.
			err := tx.QueryRow(ctx, `UPDATE recommendations SET shown_at=coalesce(shown_at,clock_timestamp())
     WHERE session_id=$1 AND article_id=$2 RETURNING session_id,version,prediction`, session, id).Scan(&key, &version, &pred)
			if errors.Is(err, pgx.ErrNoRows) {
				cfg, e := loadSettings(ctx, tx)
				if e != nil {
					return e
				}
				version = cfg.version()
			} else if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `INSERT INTO rating_events(article_id,rating,previous,prediction,session_id,version) VALUES($1,$2,$3,$4,$5,$6)`, id, rating, prev, pred, key, version); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE articles SET user_rating=$2,rated_at=clock_timestamp() WHERE id=$1`, id, rating)
		return err
	})
}

// Only first ratings of actually displayed recommendations are labels.
// Unrated positions remain missing; ranking metrics require ten explicit labels.
const qualitySQL = `
WITH shown AS (
 SELECT r.*,e.rating,coalesce(r.reason='control',false) AS control
 FROM recommendations r LEFT JOIN rating_events e ON e.session_id=r.session_id AND e.article_id=r.article_id AND e.previous IS NULL
 WHERE r.shown_at IS NOT NULL AND r.generated_at >= now()-interval '90 days'
), ranked AS (
 SELECT *,row_number() OVER(PARTITION BY session_id ORDER BY rating DESC NULLS LAST,position) ideal
 FROM shown WHERE position<=10
), lists AS (
 SELECT session_id,version,model,control,
  CASE WHEN count(rating)=10 THEN count(*) FILTER(WHERE rating>=4)/10.0 END precision10,
  CASE WHEN count(rating)=10 THEN sum((power(2,rating)-1)/ln(position+1))/nullif(sum((power(2,rating)-1)/ln(ideal+1)),0) END ndcg10,
  CASE WHEN count(*)=10 AND count(diversity)=9 THEN sum(diversity*(position-1))/45 END diversity10
 FROM ranked GROUP BY session_id,version,model,control
), groups AS (
 SELECT version,model,control,max(shown_at) last_at,count(*) shown,count(rating) rated,
 avg(abs(prediction-rating)) mae,sqrt(avg(power(prediction-rating,2))) rmse,
 avg(abs(baseline-rating)) base_mae,avg(abs(knn-rating)) knn_mae,
 count(*) FILTER(WHERE reason='thompson') explored,
 count(rating) FILTER(WHERE reason='thompson') explored_rated,
 avg((rating>=4)::int) FILTER(WHERE reason='thompson') success,
 count(DISTINCT feed_id) sources,(SELECT count(*) FROM feeds) available
 FROM shown GROUP BY version,model,control
), bins AS (
 SELECT version,model,control,least(4,floor(prediction)) bucket,count(*) n,
 avg(prediction) predicted,avg(rating) actual FROM shown WHERE rating IS NOT NULL GROUP BY 1,2,3,4
)
SELECT coalesce(jsonb_agg(to_jsonb(g)||to_jsonb(m)||jsonb_build_object('calibration',
 (SELECT jsonb_agg(to_jsonb(b) ORDER BY bucket) FROM bins b WHERE (b.version,b.control,b.model)=(g.version,g.control,g.model))) ORDER BY last_at DESC),'[]'::jsonb)
 FROM groups g CROSS JOIN LATERAL (
 SELECT avg(precision10) precision10, avg(ndcg10) ndcg10,avg(diversity10) diversity10,
 count(precision10) complete,count(diversity10) full_lists FROM lists l
 WHERE (l.version,l.control,l.model)=(g.version,g.control,g.model)
 ) m`
