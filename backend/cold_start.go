package main

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
)

// The cold policy uses only real choices: subscriptions, publication times,
// and current *explicit* user ratings. Metadata is useful even before Ollama
// embeds a single article. No synthetic documents, labels or training data.
const coldEvidenceTarget = 8.0

type queryRower interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func coldEvidence(ctx context.Context, tx queryRower, cfg Config) (float64, error) {
	var n float64
	err := tx.QueryRow(ctx, `SELECT coalesce(sum(CASE WHEN $1::float8=0 OR rated_at IS NULL THEN 1.0
	 ELSE exp(greatest(-100.0,-ln(2.0)*greatest(0,extract(epoch FROM now()-rated_at)::float8/86400)/$1)) END),0)::float8
	 FROM articles WHERE feed_id IS NOT NULL AND user_rating IS NOT NULL`, cfg.HalfLife).Scan(&n)
	return n, err
}

func coldWeight(evidence float64) float64 {
	return clip(1-evidence/coldEvidenceTarget, 0, 1)
}

type coldSignal struct {
	feed   int
	vec    []float64
	rating float64
	weight float64
}

func unitVector(raw *string) ([]float64, error) {
	if raw == nil {
		return nil, nil
	}
	var v []float64
	if err := json.Unmarshal([]byte(*raw), &v); err != nil {
		return nil, err
	}
	n := math.Sqrt(dot(v, v))
	if n == 0 || !finite(n) {
		return nil, nil
	}
	for i := range v {
		v[i] /= n
	}
	return v, nil
}

func similarity(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	return clip(dot(a, b), -1, 1)
}

func coldSignals(ctx context.Context, tx pgx.Tx, cfg Config) ([]coldSignal, error) {
	// Cap vector comparisons. Current ratings override earlier edits by
	// construction, and passive impressions are not positive feedback.
	rows, err := tx.Query(ctx, `SELECT feed_id,embedding::text,user_rating,
	 coalesce(extract(epoch FROM now()-rated_at)/86400,0)::float8
	 FROM articles WHERE feed_id IS NOT NULL AND user_rating IS NOT NULL
	 ORDER BY rated_at DESC NULLS LAST,id DESC LIMIT 32`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var signals []coldSignal
	for rows.Next() {
		var s coldSignal
		var raw *string
		var age float64
		if err := rows.Scan(&s.feed, &raw, &s.rating, &age); err != nil {
			return nil, err
		}
		s.vec, err = unitVector(raw)
		if err != nil {
			return nil, err
		}
		s.weight = decay(age, cfg.HalfLife)
		signals = append(signals, s)
	}
	return signals, rows.Err()
}

// A same-feed signal works without an embedding; a matching topic can
// transfer preferences to another feed. Shrink to neutral with one unit of
// uncertainty instead of inventing a rating for a synthetic article.
func coldAffinity(feed int, vec []float64, signals []coldSignal) float64 {
	numerator, mass := 0.0, 0.0
	for _, s := range signals {
		affinity := clip((similarity(vec, s.vec)-.2)/.8, 0, 1)
		if s.feed == feed {
			affinity = max(affinity, .35)
		}
		w := affinity * s.weight
		numerator += w * clip((s.rating-3)/2, -1, 1)
		mass += w
	}
	return numerator / (1 + mass)
}

type coldOption struct {
	candidate
	feed     int
	strength float64
}

// Greedy bounded diversification. A very noisy source gets progressively
// less priority within the first slate, but stale low-priority sources
// are not forced in merely to satisfy round-robin.
func coldArrange(pool []*coldOption) []*candidate {
	used := map[int]int{}
	var selected []*candidate
	for len(pool) > 0 && len(selected) < horizon {
		best, priority := 0, math.Inf(-1)
		for i, c := range pool {
			score := c.relevance - c.strength*(.28*math.Log2(1+float64(used[c.feed]))+.12*c.redundancy)
			if score > priority || score == priority && c.id > pool[best].id {
				best, priority = i, score
			}
		}
		c := pool[best]
		c.Decision = Decision{len(selected) + 1, priority, "cold", 1}
		// An unavailable vector must not be reported as measured diversity.
		if len(c.vec) > 0 && len(selected) > 0 {
			d, measured := 0.0, true
			for _, prev := range selected {
				if len(prev.vec) == 0 || len(prev.vec) != len(c.vec) {
					measured = false
					break
				}
				d += 1 - similarity(prev.vec, c.vec)
			}
			if measured {
				d /= float64(len(selected))
				c.diversity = &d
			}
		}
		used[c.feed]++
		selected = append(selected, &c.candidate)
		pool = append(pool[:best], pool[best+1:]...)
		for _, other := range pool {
			other.redundancy = max(other.redundancy, similarity(other.vec, c.vec))
		}
	}
	return selected
}

func coldSlate(ctx context.Context, tx pgx.Tx, list []Article, cfg Config, weight float64) ([]*candidate, map[int64]Article, error) {
	signals, err := coldSignals(ctx, tx, cfg)
	if err != nil {
		return nil, nil, err
	}
	byID := map[int64]Article{}
	ids := make([]int64, 0, len(list))
	for _, a := range list {
		if a.FeedID != nil && a.UserRating == nil {
			byID[a.ID] = a
			ids = append(ids, a.ID)
		}
	}
	if len(ids) == 0 {
		return nil, byID, nil
	}
	rows, err := tx.Query(ctx, `SELECT id,feed_id,least(published_at,fetched_at),embedding::text,score_version
	 FROM articles WHERE id=ANY($1) AND feed_id IS NOT NULL AND user_rating IS NULL`, ids)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var pool []*coldOption
	version, now := cfg.version(), time.Now()
	for rows.Next() {
		c := &coldOption{}
		var stamp time.Time
		var raw, scored *string
		if err = rows.Scan(&c.id, &c.feed, &stamp, &raw, &scored); err != nil {
			return nil, nil, err
		}
		c.vec, err = unitVector(raw)
		if err != nil {
			return nil, nil, err
		}
		a := byID[c.id]
		aff := coldAffinity(c.feed, c.vec, signals)
		fresh := decay(now.Sub(stamp).Hours(), 72)
		// Freshness is a selection priority, not a fabricated user rating.
		prior := clip(3+2*aff, 1, 5)
		coldPriority := .55*fresh + .45*(aff+1)/2
		strength := weight
		pred := prior
		modelPriority := .5
		if scored == nil || *scored != version || a.FinalScore == nil || len(c.vec) == 0 {
			// Newly ingested articles can still enter the first slate.
			strength = 1
			a.KNNScore = nil
			a.Confidence = 0
			a.BaseScore = prior
		} else {
			modelPriority = (*a.FinalScore - 1) / 4
			pred = (1-strength)*(*a.FinalScore) + strength*prior
			a.BaseScore = (1-strength)*a.BaseScore + strength*prior
			a.Confidence *= 1 - strength
		}
		c.relevance = (1-strength)*modelPriority + strength*coldPriority
		c.strength = strength
		a.FinalScore = &pred
		byID[c.id] = a
		// Do not train the established semantic/Ridge/Thompson models on
		// provisional cold forecasts or missing embeddings.
		c.x = []float64{}
		pool = append(pool, c)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	return coldArrange(pool), byID, nil
}
