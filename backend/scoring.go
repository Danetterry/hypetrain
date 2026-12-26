package main

import (
	"context"
	"math"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

func clip(x, lo, hi float64) float64 { return min(hi, max(lo, x)) }
func finite(x float64) bool          { return !math.IsNaN(x) && !math.IsInf(x, 0) }
func decay(days, half float64) float64 {
	if half == 0 {
		return 1
	}
	return math.Exp2(-max(days, 0) / half)
}

type neighbor struct{ r, d, weight float64 }
type estimate struct {
	knn                    *float64
	confidence, base, feed float64
}
type aggregate struct{ sum, weight float64 }

func (a aggregate) mean(prior, n float64) float64 { return (a.sum + prior*n) / (a.weight + n) }

// Each pool supplies its own neighbours so a fading seed cannot displace personal examples.
func predict(ns []neighbor, prior float64, source aggregate, cfg Config) estimate {
	out := estimate{feed: source.mean(prior, cfg.FeedPrior)}
	var w, w2, y, y2, dist, power float64
	for _, n := range ns {
		if n.weight <= 0 || !finite(n.d) {
			continue
		}
		v := n.weight / (.05 + n.d)
		w += v
		w2 += v * v
		y += v * n.r
		y2 += v * n.r * n.r
		dist += v * n.d
		power += v * n.weight
	}
	pred := prior
	if w > 0 && w2 > 0 {
		mean := y / w
		out.knn = &mean
		variance := max(0, y2/w-mean*mean)
		support := min(1, w*w/w2/float64(cfg.KNNK))
		out.confidence = clip(math.Sqrt(support)*math.Exp(-.6*dist/w)*power/w/math.Sqrt(1+variance), 0, 1)
		pred += out.confidence * (mean - prior)
	}
	out.base = clip(pred+cfg.FeedWeight*(out.feed-prior), 1, 5)
	return out
}

type sample struct {
	X            []float64
	Base, Rating float64
	Days         float64
}
type correction struct {
	mean, sd, coef []float64
	limit          float64
}

func (c *correction) apply(x []float64, base float64) float64 {
	if c == nil {
		return base
	}
	delta := c.coef[0]
	for i, v := range x {
		delta += c.coef[i+1] * clip((v-c.mean[i])/c.sd[i], -3, 3)
	}
	if !finite(delta) {
		return base
	}
	return clip(base+clip(delta, -c.limit, c.limit), 1, 5)
}

// Standardize only on the training prefix. The intercept is not penalized.
func fit(rows []sample, cfg Config) *correction {
	const d = 3 // Base prediction, log age and log length. Other features belong to Thompson sampling.
	c := &correction{mean: make([]float64, d), sd: make([]float64, d), limit: cfg.RidgeLimit}
	n := float64(len(rows))
	for _, r := range rows {
		for i, v := range r.X[:d] {
			c.mean[i] += v / n
		}
	}
	for _, r := range rows {
		for i, v := range r.X[:d] {
			c.sd[i] += math.Pow(v-c.mean[i], 2) / n
		}
	}
	for i, v := range c.sd {
		c.sd[i] = math.Sqrt(v)
		if c.sd[i] < 1e-6 {
			c.sd[i] = 1
		}
	}
	var X [][]float64
	var y []float64
	for _, r := range rows {
		row := []float64{1}
		for i, v := range r.X[:d] {
			row = append(row, clip((v-c.mean[i])/c.sd[i], -3, 3))
		}
		X = append(X, row)
		y = append(y, r.Rating-r.Base)
	}
	c.coef = ridge(X, y, max(cfg.RidgeLambda, 1e-6))
	if len(c.coef) != d+1 {
		return nil
	}
	return c
}

// Evaluate against frozen predictions from before each first rating, never in-sample KNN.
func validated(rows []sample, cfg Config) *correction {
	hold := max(3, len(rows)/5)
	cut := len(rows) - hold
	if cfg.RidgeLimit == 0 || cut < cfg.MinTrain {
		return nil
	}
	model := fit(rows[:cut], cfg)
	var base, adjusted float64
	for _, r := range rows[cut:] {
		base += math.Abs(r.Rating - r.Base)
		adjusted += math.Abs(r.Rating - model.apply(r.X[:3], r.Base))
	}
	if adjusted >= base {
		return nil
	}
	return fit(rows, cfg)
}

func metadata(base, age float64, length int) []float64 {
	return []float64{base, math.Log1p(max(0, age)), math.Log1p(float64(length))}
}

const neighborsSQL = `
SELECT a.id,coalesce(a.feed_id,0),a.published_at,a.text_len,a.user_rating,
 coalesce(n.r,'{}'),coalesce(n.d,'{}'),coalesce(n.ids,'{}')
FROM articles a
LEFT JOIN LATERAL (
 SELECT array_agg(r) r,array_agg(d) d,array_agg(id) ids FROM (
  (SELECT b.id,b.user_rating r,b.embedding <-> a.embedding d FROM articles b
   WHERE b.user_rating IS NOT NULL AND b.embedding IS NOT NULL AND b.feed_id IS NOT NULL AND b.id<>a.id
   ORDER BY b.embedding <-> a.embedding LIMIT $1)
  UNION ALL
  (SELECT b.id,b.user_rating,b.embedding <-> a.embedding FROM articles b
   WHERE b.user_rating IS NOT NULL AND b.embedding IS NOT NULL AND b.feed_id IS NULL AND b.id<>a.id
   ORDER BY b.embedding <-> a.embedding LIMIT $2)
 ) candidates
) n ON true WHERE a.embedding IS NOT NULL`

func seedPower(count, until int) float64 {
	if count >= until {
		return 0
	}
	return math.Pow(1-float64(count)/float64(until), 3)
}

func (p *Pipeline) score(ctx context.Context, cfg Config, geometry bool) (int, error) {
	tx, err := p.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if geometry {
		p.stage("Поиск ближайших статей", 0, 0, "")
		if _, err = tx.Exec(ctx, nnSQL); err != nil {
			return 0, err
		}
		p.stage("Определение выбросов", 0, 0, "")
		if _, err = tx.Exec(ctx, outlierSQL, cfg.OutlierSigma); err != nil {
			return 0, err
		}
	}
	p.stage("Проверка регрессии", 0, 0, "")
	hist, err := history(ctx, tx, cfg)
	if err != nil {
		return 0, err
	}
	model := validated(hist, cfg)
	rows, err := tx.Query(ctx, `SELECT id,feed_id,user_rating,coalesce(extract(epoch from now()-rated_at)/86400,0)::float8
 FROM articles WHERE user_rating IS NOT NULL AND feed_id IS NOT NULL`)
	if err != nil {
		return 0, err
	}
	weights := map[int64]float64{}
	feeds := map[int]aggregate{}
	var global aggregate
	for rows.Next() {
		var id int64
		var feed int
		var r, days float64
		if err = rows.Scan(&id, &feed, &r, &days); err != nil {
			rows.Close()
			return 0, err
		}
		w := decay(days, cfg.HalfLife)
		weights[id] = w
		global.sum += r * w
		global.weight += w
		f := feeds[feed]
		f.sum += r * w
		f.weight += w
		feeds[feed] = f
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	seedWeight, seedK := 0., 0
	if len(weights) < cfg.SeedUntil {
		seedWeight = seedPower(len(weights), cfg.SeedUntil)
		seedK = cfg.KNNK
	}
	var total int
	if err = tx.QueryRow(ctx, "SELECT count(*) FROM articles WHERE embedding IS NOT NULL").Scan(&total); err != nil {
		return 0, err
	}
	p.stage("Расчёт рекомендаций", 0, total, "статей")
	rows, err = tx.Query(ctx, neighborsSQL, cfg.KNNK, seedK)
	if err != nil {
		return 0, err
	}
	var ids []int64
	var knns []*float64
	var confidence, base, feedScore, final []float64
	now := time.Now()
	for rows.Next() {
		var id int64
		var feed, length int
		var published time.Time
		var rating *float64
		var ratings, distances []float64
		var neighbors []int64
		if err = rows.Scan(&id, &feed, &published, &length, &rating, &ratings, &distances, &neighbors); err != nil {
			rows.Close()
			return 0, err
		}
		f, g := feeds[feed], global
		if rating != nil && feed != 0 {
			w := weights[id]
			f.sum -= *rating * w
			f.weight -= w
			g.sum -= *rating * w
			g.weight -= w
		}
		var ns []neighbor
		for i, j := range neighbors {
			w, personal := weights[j]
			if !personal {
				w = seedWeight
			}
			ns = append(ns, neighbor{ratings[i], distances[i], w})
		}
		sort.SliceStable(ns, func(i, j int) bool { return ns[i].weight/(ns[i].d+.05) > ns[j].weight/(ns[j].d+.05) })
		e := predict(ns[:min(len(ns), cfg.KNNK)], g.mean(3, 2), f, cfg)
		ids = append(ids, id)
		knns = append(knns, e.knn)
		base = append(base, e.base)
		feedScore = append(feedScore, e.feed)
		confidence = append(confidence, e.confidence)
		final = append(final, model.apply(metadata(e.base, now.Sub(published).Hours()/24, length), e.base))
		p.stage("Расчёт рекомендаций", len(ids), total, "статей")
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	p.stage("Сохранение прогнозов", 0, 0, "")
	_, err = tx.Exec(ctx, `UPDATE articles a SET knn_score=u.k,confidence=u.c,base_score=u.b,feed_score=u.f,final_score=u.s,ridge_used=$7,score_version=$8
 FROM unnest($1::bigint[],$2::float8[],$3::float8[],$4::float8[],$5::float8[],$6::float8[]) u(id,k,c,b,f,s)
 WHERE a.id=u.id`, ids, knns, confidence, base, feedScore, final, model != nil, cfg.version())
	if err != nil {
		return 0, err
	}
	return len(ids), tx.Commit(ctx)
}
