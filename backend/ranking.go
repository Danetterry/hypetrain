package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5"
	"math"
	"math/rand/v2"
	"sort"
	"time"
)

const horizon = 30
const dim = 10
const algorithm = "linear-v2"

func recommendationSession(s string) string {
	if s == "" {
		return ""
	}
	return algorithm + ":" + s
}

func (c Config) version() string {
	// Do not record endpoints, credentials or schedules.
	c.Cron, c.OllamaURL, c.RSSHubURL = "", "", ""
	// Request-time ranking mode does not change stored classical predictions or their version.
	c.RankingMode = ""
	c.SeedUntil = 0 // ignore retired setting, including when persisted in older installations
	b, _ := json.Marshal(c)
	return fmt.Sprintf("%s-%x", algorithm, sha256.Sum256(b))[:len(algorithm)+9]
}

type Decision struct {
	Position    int     `json:"position"`
	Priority    float64 `json:"ranking_score"`
	Reason      string  `json:"selection_reason"`
	Probability float64 `json:"probability"`
}
type ranked struct {
	Article
	*Decision
}
type candidate struct {
	id                    int64
	vec, x                []float64
	relevance, redundancy float64
	diversity             *float64
	Decision
}

// Four fixed, transferable topic buckets from two signs of the embedding.
func features(a Article, v []float64, days float64, length int, feedScore float64) []float64 {
	x := metadata(a.BaseScore, days, length)
	x = append(x, a.Confidence, 0, feedScore, 0, 0, 0, 0)
	if a.NNDist != nil {
		x[4] = *a.NNDist
	}
	var u, w float64
	for i, z := range v {
		u += z * math.Sin(float64(i+1))
		w += z * math.Cos(float64(3*i+1))
	}
	k := 0
	if u > 0 {
		k++
	}
	if w > 0 {
		k += 2
	}
	x[6+k] = 1
	return x
}
func contextVector(x []float64) []float64 {
	return []float64{1, (x[0] - 3) / 2, clip(x[1]/6, 0, 1), clip(x[2]/10, 0, 1), x[3], x[4] / 2, (x[5] - 3) / 2, x[6], x[7], x[8]}
}

type posterior struct {
	mean [dim]float64
	cov  [dim][dim]float64
}

func learn(hist []sample, cfg Config) posterior {
	// Bayesian linear model of the residual relative to the uncorrected prediction.
	var p posterior
	for i := range dim {
		p.cov[i][i] = 1
	}
	for _, r := range hist {
		x := contextVector(r.X)
		weight := decay(r.Days, cfg.HalfLife)
		if weight < 1e-8 {
			continue
		}
		var v [dim]float64
		for i := range dim {
			v[i] = dot(p.cov[i][:], x)
		}
		denom := 1/weight + dot(x, v[:])
		residual := (r.Rating-r.Base)/2 - dot(x, p.mean[:])
		for i := range dim {
			p.mean[i] += v[i] * residual / denom
			for j := range dim {
				p.cov[i][j] -= v[i] * v[j] / denom
			}
		}
	}
	return p
}

// One common parameter draw across all actions preserves correlations.
func (p posterior) draw(scale float64) []float64 {
	var L [dim][dim]float64
	out := p.mean
	for i := range dim {
		for j := 0; j <= i; j++ {
			v := p.cov[i][j] - dot(L[i][:j], L[j][:j])
			if i == j {
				L[i][j] = math.Sqrt(max(v, 1e-12))
			} else {
				L[i][j] = v / L[j][j]
			}
		}
	}
	for j := range dim {
		z := rand.NormFloat64() * scale
		for i := j; i < dim; i++ {
			out[i] += L[i][j] * z
		}
	}
	return out[:]
}

func choose(pool []*candidate, cfg Config, post posterior, pos int, control bool) int {
	explore := !control && cfg.Explore > 0 && ((pos%10+1)*cfg.Explore/10 != (pos%10)*cfg.Explore/10)
	// Reserve the penultimate slot in each interval, e.g. 4 and 9 for two per ten.
	count := 1
	if explore {
		count = 32
	}
	type vote struct {
		index int
		score float64
	}
	votes := make([]vote, count)
	for i := range votes {
		var theta []float64
		if explore {
			theta = post.draw(cfg.ThompsonScale)
		}
		best := vote{0, math.Inf(-1)}
		for j, c := range pool {
			score := c.relevance
			if explore {
				score = (c.x[0]-1)/4 + dot(theta, contextVector(c.x))/2
			}
			if !control {
				score = cfg.MMR*score - (1-cfg.MMR)*c.redundancy
			}
			if score > best.score {
				best = vote{j, score}
			}
		}
		votes[i] = best
	}
	pick := votes[rand.IntN(count)]
	reason := "rank"
	if control {
		reason = "control"
	} else if explore {
		reason = "thompson"
	} else if pick.index != 0 {
		reason = "diversity"
	}
	// Exact selection probability conditional on this finite posterior ensemble.
	n := 0
	for _, v := range votes {
		if v.index == pick.index {
			n++
		}
	}
	pool[pick.index].Decision = Decision{pos, pick.score, reason, float64(n) / float64(count)}
	return pick.index
}
func arrange(pool []*candidate, cfg Config, hist []sample, control bool) []*candidate {
	sort.SliceStable(pool, func(i, j int) bool { return pool[i].relevance > pool[j].relevance })
	post := learn(hist, cfg)
	var result []*candidate
	for len(pool) > 0 && len(result) < horizon {
		i := choose(pool, cfg, post, len(result)+1, control)
		c := pool[i]
		if len(result) > 0 {
			d := 0.
			for _, prev := range result {
				d += 1 - clip(dot(prev.vec, c.vec), -1, 1)
			}
			d /= float64(len(result))
			c.diversity = &d
		}
		result = append(result, c)
		pool = append(pool[:i], pool[i+1:]...)
		for _, other := range pool {
			other.redundancy = max(other.redundancy, clip(dot(c.vec, other.vec), 0, 1))
		}
	}
	return result
}

func history(ctx context.Context, tx pgx.Tx, cfg Config) ([]sample, error) {
	rows, err := tx.Query(ctx, `SELECT r.features,r.baseline,e.rating,(extract(epoch from now()-e.rated_at)/86400)::float8
 FROM rating_events e JOIN recommendations r USING(session_id,article_id)
 WHERE e.previous IS NULL AND r.model=$1 AND r.version=$2 AND r.shown_at<=e.rated_at ORDER BY e.rated_at,e.id`, cfg.EmbedModel, cfg.version())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hist []sample
	for rows.Next() {
		var r sample
		if err := rows.Scan(&r.X, &r.Base, &r.Rating, &r.Days); err != nil {
			return nil, err
		}
		if len(r.X) == 10 {
			hist = append(hist, r)
		}
	}
	return hist, rows.Err()
}

func warmSlate(ctx context.Context, tx pgx.Tx, list []Article, cfg Config) ([]*candidate, map[int64]Article, error) {
	hist, err := history(ctx, tx, cfg)
	if err != nil {
		return nil, nil, err
	}
	byID := map[int64]Article{}
	ids := []int64{}
	for _, a := range list {
		if a.UserRating == nil && a.FinalScore != nil && a.Embedded {
			byID[a.ID] = a
			ids = append(ids, a.ID)
		}
	}
	rows, err := tx.Query(ctx, `SELECT id,embedding::text,text_len,feed_score FROM articles WHERE id=ANY($1) AND feed_id IS NOT NULL AND embedding IS NOT NULL AND feed_score IS NOT NULL AND score_version=$2 AND user_rating IS NULL ORDER BY published_at DESC,id DESC`, ids, cfg.version())
	if err != nil {
		return nil, nil, err
	}
	var pool []*candidate
	now := time.Now()
	for rows.Next() {
		c := &candidate{}
		var raw string
		var length int
		var source float64
		if err = rows.Scan(&c.id, &raw, &length, &source); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if err = json.Unmarshal([]byte(raw), &c.vec); err != nil {
			rows.Close()
			return nil, nil, err
		}
		norm := math.Sqrt(dot(c.vec, c.vec))
		if norm == 0 {
			continue
		}
		for j := range c.vec {
			c.vec[j] /= norm
		}
		a := byID[c.id]
		c.relevance = (*a.FinalScore - 1) / 4
		c.x = features(a, c.vec, now.Sub(a.PublishedAt).Hours()/24, length, source)
		pool = append(pool, c)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, err
	}
	control := rand.IntN(100) < cfg.ControlPercent
	return arrange(pool, cfg, hist, control), byID, nil
}

// Freeze a session's recommendations in PostgreSQL. Polling only reads them.
func (p *Pipeline) recommend(ctx context.Context, session string, list []Article) ([]ranked, error) {
	tx, err := p.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, session); err != nil {
		return nil, err
	}
	scores := map[int64]*Decision{}
	frozen := map[int64]Article{}
	rows, err := tx.Query(ctx, `SELECT article_id,position,priority,reason,probability,prediction,confidence,knn FROM recommendations WHERE session_id=$1`, session)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var d Decision
		var snap Article
		if err = rows.Scan(&id, &d.Position, &d.Priority, &d.Reason, &d.Probability, &snap.FinalScore, &snap.Confidence, &snap.KNNScore); err != nil {
			rows.Close()
			return nil, err
		}
		scores[id] = &d
		frozen[id] = snap
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(scores) == 0 {
		cfg, err := loadSettings(ctx, tx)
		if err != nil {
			return nil, err
		}
		evidence, err := coldEvidence(ctx, tx, cfg)
		if err != nil {
			return nil, err
		}
		weight := coldWeight(evidence)
		var arranged []*candidate
		var byID map[int64]Article
		if weight > 0 {
			arranged, byID, err = coldSlate(ctx, tx, list, cfg, weight)
		} else {
			arranged, byID, err = warmSlate(ctx, tx, list, cfg)
			// After settings changes or before initial embeddings/scoring,
			// fall back on real feedback and fresh articles, not stale models.
			if err == nil && len(arranged) == 0 {
				arranged, byID, err = coldSlate(ctx, tx, list, cfg, .35)
			}
		}
		if err != nil {
			return nil, err
		}
		for _, c := range arranged {
			a := byID[c.id]
			_, err = tx.Exec(ctx, `INSERT INTO recommendations(session_id,position,article_id,version,model,prediction,baseline,knn,confidence,priority,reason,probability,features,diversity,feed_id)
    SELECT $1,$2,id,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,feed_id FROM articles WHERE id=$14`,
				session, c.Position, cfg.version(), cfg.EmbedModel, a.FinalScore, a.BaseScore, a.KNNScore, a.Confidence, c.Priority, c.Reason, c.Probability, c.x, c.diversity, c.id)
			if err != nil {
				return nil, err
			}
			c.Priority = float64(float32(c.Priority)) // Match the persisted PostgreSQL real on the first response.
			scores[c.id] = &c.Decision
			if c.Reason == "cold" {
				// PostgreSQL real stores a rounded prediction and confidence.
				x := float64(float32(*a.FinalScore))
				a.FinalScore = &x
				a.Confidence = float64(float32(a.Confidence))
				frozen[c.id] = a
			}
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, err
	}
	out := make([]ranked, len(list))
	for i, a := range list {
		if snap, ok := frozen[a.ID]; ok && a.Embedded {
			a.FinalScore, a.Confidence, a.KNNScore = snap.FinalScore, snap.Confidence, snap.KNNScore
		}
		out[i] = ranked{a, scores[a.ID]}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Decision != nil && (out[j].Decision == nil || out[i].Position < out[j].Position)
	})
	return out, nil
}
