package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5/pgxpool"
)

// One local aggregate per observed article, not an impression log. Delivery
// alone is never evidence of interest. Old readings remain in articles.
const fastEngagementSchema = `
CREATE TABLE IF NOT EXISTS fast_engagement (
 article_id bigint PRIMARY KEY REFERENCES articles(id) ON DELETE CASCADE,
 served_at timestamptz, seen_at timestamptz, read_at timestamptz, done_at timestamptz,
 read_fraction smallint NOT NULL DEFAULT 0 CHECK (read_fraction BETWEEN 0 AND 100)
);
CREATE INDEX IF NOT EXISTS fast_engagement_seen_idx ON fast_engagement(seen_at) WHERE seen_at IS NOT NULL;
`

type fastObservation struct {
	ID       int64  `json:"id"`
	Stage    string `json:"stage"`
	Fraction int16  `json:"fraction,omitempty"`
}

var fastStages = map[string]int32{"served": 1, "seen": 2, "reading": 3, "done": 4}

func validObservation(e fastObservation) bool {
	stage := fastStages[e.Stage]
	return e.ID > 0 && stage > 0 && e.Fraction >= 0 && e.Fraction <= 100 &&
		(stage >= 3 || e.Fraction == 0) && (stage != 4 || e.Fraction >= 50)
}

// Per-stage timestamps are monotonic and rate-limited. Higher stages imply
// lower ones, so a retried/out-of-order event never loses a completion.
// Timestamp-only retries within an hour do not rewrite rows. This also
// protects against a second browser tab recording the same observations.
func recordFastObservations(ctx context.Context, db *pgxpool.Pool, events []fastObservation) error {
	byID := make(map[int64]fastObservation, len(events))
	for _, e := range events {
		old := byID[e.ID]
		if fastStages[old.Stage] > fastStages[e.Stage] {
			e.Stage = old.Stage
		}
		e.Fraction = max(e.Fraction, old.Fraction)
		byID[e.ID] = e
	}
	ids := make([]int64, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	slices.Sort(ids) // consistent row lock order across concurrent clients
	stages := make([]int32, 0, len(ids))
	fractions := make([]int16, 0, len(ids))
	for _, id := range ids {
		e := byID[id]
		stages = append(stages, fastStages[e.Stage])
		fractions = append(fractions, e.Fraction)
	}
	_, err := db.Exec(ctx, `
INSERT INTO fast_engagement AS old(article_id,served_at,seen_at,read_at,done_at,read_fraction)
 SELECT a.id, now(), CASE WHEN stage>=2 THEN now() END,
 CASE WHEN stage>=3 THEN now() END, CASE WHEN stage>=4 THEN now() END, fraction
 FROM unnest($1::bigint[],$2::int[],$3::smallint[]) AS e(id,stage,fraction)
 JOIN articles a ON a.id=e.id AND a.feed_id IS NOT NULL
 WHERE EXISTS(SELECT 1 FROM settings WHERE id=1 AND data->>'ranking_mode'='fast')
 ORDER BY a.id
ON CONFLICT(article_id) DO UPDATE SET
 served_at=CASE WHEN old.served_at IS NULL OR old.served_at<=now()-interval '1 hour' THEN excluded.served_at ELSE old.served_at END,
 seen_at=CASE WHEN excluded.seen_at IS NOT NULL AND (old.seen_at IS NULL OR old.seen_at<=now()-interval '1 hour') THEN excluded.seen_at ELSE old.seen_at END,
 read_at=CASE WHEN excluded.read_at IS NOT NULL AND (old.read_at IS NULL OR old.read_at<=now()-interval '1 hour') THEN excluded.read_at ELSE old.read_at END,
 done_at=CASE WHEN excluded.done_at IS NOT NULL AND (old.done_at IS NULL OR old.done_at<=now()-interval '1 hour') THEN excluded.done_at ELSE old.done_at END,
 read_fraction=greatest(old.read_fraction,excluded.read_fraction)
WHERE old.served_at IS NULL OR old.served_at<=now()-interval '1 hour'
 OR (excluded.seen_at IS NOT NULL AND (old.seen_at IS NULL OR old.seen_at<=now()-interval '1 hour'))
 OR (excluded.read_at IS NOT NULL AND (old.read_at IS NULL OR old.read_at<=now()-interval '1 hour'))
 OR (excluded.done_at IS NOT NULL AND (old.done_at IS NULL OR old.done_at<=now()-interval '1 hour'))
 OR excluded.read_fraction>old.read_fraction`, ids, stages, fractions)
	return err
}

func decodeFastJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		http.Error(w, "invalid observation", 400)
		return false
	}
	if dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid observation", 400)
		return false
	}
	return true
}

func fastObservationsHandler(db *pgxpool.Pool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Events []fastObservation `json:"events"`
		}
		if !decodeFastJSON(w, r, &body) {
			return
		}
		if len(body.Events) == 0 || len(body.Events) > 50 {
			http.Error(w, "invalid observation batch", 400)
			return
		}
		for _, e := range body.Events {
			if !validObservation(e) {
				http.Error(w, "invalid observation", 400)
				return
			}
		}
		if err := recordFastObservations(r.Context(), db, body.Events); err != nil {
			reply(w, nil, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
