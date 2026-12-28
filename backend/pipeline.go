package main

import (
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"

	"net/http"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/robfig/cron/v3"
)

const (
	embedBatch = 4
	embedDims  = 1024 // must match vector(1024) in the schema
)

// Item is the subset of a JSON Feed 1.1 item the pipeline reads; the raw item is stored as is.
type Item struct {
	skipPageFetch bool   // Feed supplied full text or identified a photo gallery.
	ID            string `json:"id"`
	URL           string `json:"url"`
	Title         string `json:"title"`
	ContentHTML   string `json:"content_html"`
	ContentText   string `json:"content_text"`
	DatePublished string `json:"date_published"`
	Authors       []struct {
		Name string `json:"name"`
	} `json:"authors"`
}

func (it Item) Text() string { return cmp.Or(it.ContentText, stripHTML(it.ContentHTML)) }

func (it Item) Published() time.Time {
	if t, err := time.Parse(time.RFC3339, it.DatePublished); err == nil {
		return t
	}
	return time.Now()
}

func (it Item) Author() string {
	if len(it.Authors) > 0 {
		return it.Authors[0].Name
	}
	return ""
}

type Pipeline struct {
	db        *pgxpool.Pool
	st        *Store
	running   atomic.Bool
	pulling   atomic.Bool
	jobError  atomic.Value // string: failures outside the run history
	pullError atomic.Value // string: last model download error
	pullMsg   atomic.Value // string: result of the last model pull

	work, downloadState atomic.Value
	queue, processing   sync.Mutex
	full, geometry      bool
	pending             atomic.Bool
	schedMu             sync.Mutex
	sched               *cron.Cron
	entry               cron.EntryID
}

var (
	client     = &http.Client{Timeout: 3 * time.Minute}
	pullClient = &http.Client{} // model downloads can take long
)

// schedule replaces the cron entry; called at start and when settings change.
func (p *Pipeline) schedule(spec string) error {
	p.schedMu.Lock()
	defer p.schedMu.Unlock()
	id, err := p.sched.AddFunc(spec, func() { p.Run(context.Background()) })
	if err != nil {
		return err
	}
	p.sched.Remove(p.entry)
	p.entry = id
	return nil
}

func (p *Pipeline) nextRun() time.Time {
	p.schedMu.Lock()
	defer p.schedMu.Unlock()
	return p.sched.Entry(p.entry).Next
}

// Pull downloads the embedding model into Ollama; only triggered from the UI.
func (p *Pipeline) Pull(cfg Config) {
	if !p.pulling.CompareAndSwap(false, true) {
		return
	}
	defer p.pulling.Store(false)
	p.pullError.Store("")
	p.pullMsg.Store("")
	p.downloadState.Store(progress{Stage: "Запрос манифеста"})
	if err := p.download(cfg); err != nil {
		p.pullError.Store(err.Error())
		return
	}
	p.pullMsg.Store(cfg.EmbedModel + ": загружена")
	p.Run(context.Background())
}

func (p *Pipeline) runOnce(ctx context.Context) {
	p.stage("Подготовка", 0, 0, "")
	cfg, err := loadConfig(ctx, p.db)
	if err != nil {
		p.jobError.Store(err.Error())
		log.Print("pipeline: ", err)
		return
	}
	var id int
	if err := p.db.QueryRow(ctx, `INSERT INTO runs DEFAULT VALUES RETURNING id`).Scan(&id); err != nil {
		p.jobError.Store(err.Error())
		log.Print("pipeline: ", err)
		return
	}
	fetched := p.fetchAll(ctx, cfg)
	embedded, errE := p.embedNew(ctx, cfg) // on failure keep scoring what is already embedded
	scored, errS := p.score(ctx, cfg, true)
	msg := ""
	if err := errors.Join(errE, errS); err != nil {
		msg = err.Error()
		log.Print("pipeline: ", msg)
	}
	if _, err := p.db.Exec(ctx, `UPDATE runs SET finished_at = now(), fetched = $2, embedded = $3, scored = $4, error = $5 WHERE id = $1`,
		id, fetched, embedded, scored, msg); err != nil {
		p.jobError.Store(err.Error())
	}
}

func (p *Pipeline) fetchAll(ctx context.Context, cfg Config) (total int) {
	type feed struct {
		ID          int
		Route       string
		Source      *Source
		Revision    string
		RefreshIcon bool
	}
	rows, _ := p.db.Query(ctx, `SELECT id, route, source, xmin::text,
		icon_checked_at IS NULL OR icon_checked_at < now() - interval '1 day' FROM feeds`)
	feeds, err := pgx.CollectRows(rows, pgx.RowToStructByPos[feed])
	if err != nil {
		p.jobError.Store(err.Error())
		log.Print("feeds: ", err)
		return 0
	}
	// Bound optional icon downloads without serializing them with article ingestion.
	var icons sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, f := range feeds {
		p.stage("Получение фидов", i, len(feeds), "фидов")
		result, raw, err := readFeed(ctx, cfg.RSSHubURL, f.Route, f.Source)
		if err == nil && len(result.Items) == 0 {
			err = problem("empty", "Источник не вернул публикаций.", nil)
		}
		// A Reddit API source must never discover icons from a post's public URL.
		refresh := f.RefreshIcon && err == nil && (f.Source == nil || f.Source.Kind != "reddit")
		if err == nil {
			var n int
			n, err = p.storeFeed(ctx, f.ID, f.Source, result.Items, raw)
			total += n
		}
		msg, code := "", ""
		if err != nil {
			msg, code = safeSourceMessage(err), diagnoseSource(err).category
		}
		feedJournal.record("refresh", f.Source, f.Route, f.ID, err, result.Warning != "")
		// Don't overwrite concurrent edits or discard a cached icon on a temporary failure.
		title := result.Title
		update := func(icon []byte) {
			_, err := p.db.Exec(ctx, `UPDATE feeds SET last_fetched = now(), last_error = $2, last_error_code = $7, title = coalesce(nullif($3, ''), title),
				icon = coalesce($5, icon), icon_checked_at = CASE WHEN $6 THEN now() ELSE icon_checked_at END
				WHERE id = $1 AND xmin::text=$4`, f.ID, msg, title, f.Revision, icon, refresh, code)
			if err != nil {
				p.jobError.Store(err.Error())
			}
		}
		if !refresh {
			update(nil)
			continue
		}
		proxy := ""
		if f.Source != nil {
			proxy = f.Source.Proxy
		}
		hints := result.iconHints()
		slots <- struct{}{}
		icons.Add(1)
		go func() {
			defer icons.Done()
			defer func() { <-slots }()
			update(hints.download(ctx, proxy))
		}()
	}
	icons.Wait()
	return total
}

func readFeed(ctx context.Context, rsshub, route string, source *Source) (sourceResult, []json.RawMessage, error) {
	if source != nil {
		if err := source.validate(); err != nil {
			return sourceResult{}, nil, invalidSource(err)
		}
		fetchCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		result, err := source.read(fetchCtx, rsshub)
		if err != nil {
			return sourceResult{}, nil, err
		}
		if len(result.Items) == 0 {
			err = problem("empty", "Нет публикаций на странице.", nil)
		}
		return result, nil, err
	}
	// Keep RSSHub's original JSON for legacy subscriptions. New sources
	// produce normalized items, serialized only once after enrichment.
	var feed struct {
		feedIcons
		Title string            `json:"title"`
		Items []json.RawMessage `json:"items"`
	}
	legacy := Source{Kind: "hub", URL: route}
	if err := legacy.validate(); err != nil {
		return sourceResult{}, nil, err
	}
	address, c, err := legacy.endpoint(rsshub)
	if err != nil {
		return sourceResult{}, nil, err
	}
	payload, err := legacy.fetchFeed(ctx, c, address)
	if err != nil {
		return sourceResult{}, nil, err
	}
	if json.Unmarshal(payload.data, &feed) != nil || feed.Items == nil {
		return sourceResult{}, nil, problem("parse", "RSSHub не вернул JSON Feed", nil)
	}
	items := make([]Item, len(feed.Items))
	for i, raw := range feed.Items {
		if json.Unmarshal(raw, &items[i]) != nil {
			items[i] = Item{}
		}
	}
	return sourceResult{Title: feed.Title, Items: items, icons: feed.feedIcons}, feed.Items, nil
}

func (p *Pipeline) storeFeed(ctx context.Context, feedID int, source *Source, items []Item, originals []json.RawMessage) (int, error) {
	var partial error
	enrichCtx, stop := context.WithTimeout(ctx, 90*time.Second)
	defer stop()
	n := 0
	for i, it := range items {
		guid, text := cmp.Or(it.ID, it.URL), it.Text()
		if guid == "" || text == "" {
			continue // not parsed: no id or no full text
		}
		var raw []byte
		if source == nil {
			raw = originals[i]
		} else {
			if source.Full {
				// Skip repeated downloads, and never expose an article in PostgreSQL
				// while the remote site is still serving its text.
				var exists bool
				if err := p.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM articles WHERE guid=$1)", guid).Scan(&exists); err != nil {
					return n, err
				}
				if exists {
					continue
				}
				if e := source.enrich(enrichCtx, &it); e != nil {
					if partial == nil {
						partial = fmt.Errorf("для части статей сохранено содержимое из фида. Первая ошибка в статье «%s» — %w", truncate(it.Title, 90), e)
					}
				} else {
					text = it.Text()
				}
			}
			var err error
			raw, err = json.Marshal(it)
			if err != nil {
				return n, err
			}
		}
		created, err := p.storeArticle(ctx, feedID, guid, text, it, raw)
		if err != nil {
			return n, err
		}
		if created {
			n++
		}
	}
	return n, partial
}

// Publish the database row only after the object is written. Otherwise readers
// and embeddings can see a missing object, and compensation with a canceled
// request context cannot delete the failed row. The short per-article
// transaction also reserves the unique GUID so concurrent runs don't race.
func (p *Pipeline) storeArticle(ctx context.Context, feedID int, guid, text string, it Item, raw []byte) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	tx, err := p.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() {
		// Rollback must still run if object storage exhausted the context.
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = tx.Rollback(cleanup)
	}()
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO articles (feed_id, guid, url, title, author, published_at, text_len)
		VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (guid) DO NOTHING RETURNING id`,
		feedID, guid, it.URL, cmp.Or(it.Title, truncate(text, 90)), it.Author(), it.Published(), len(text)).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err = p.st.Put(ctx, guid, raw); err != nil {
		return false, err
	}
	if err = tx.Commit(ctx); err != nil {
		// The object might exist; a later retry writes the same content key.
		// Don't delete it here: a lost COMMIT response may hide a successful
		// database commit.
		return false, err
	}
	return true, nil
}

func (p *Pipeline) embedNew(ctx context.Context, cfg Config) (int, error) {
	type row struct {
		ID   int64
		GUID string
	}
	n := 0
	var total int
	if err := p.db.QueryRow(ctx, "SELECT count(*) FROM articles WHERE embedding IS NULL").Scan(&total); err != nil {
		return 0, err
	}
	p.stage("Построение векторов", 0, total, "статей")
	for {
		rows, _ := p.db.Query(ctx, `SELECT id, guid FROM articles WHERE embedding IS NULL ORDER BY id LIMIT $1`, embedBatch)
		batch, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
		if err != nil || len(batch) == 0 {
			return n, err
		}
		inputs := make([]string, len(batch))
		for i, b := range batch {
			raw, err := p.st.Get(ctx, b.GUID)
			if err != nil {
				return n, err
			}
			var it Item
			if err := json.Unmarshal(raw, &it); err != nil {
				return n, err
			}
			inputs[i] = truncate(it.Title+"\n\n"+it.Text(), cfg.EmbedMaxChars)
		}
		for len(inputs) > 0 {
			vectors, err := embedPrefix(ctx, embedClient, cfg, inputs)
			if err != nil {
				return n, err
			}
			for i, vector := range vectors {
				if _, err := p.db.Exec(ctx, `UPDATE articles SET embedding = $2::text::vector WHERE id = $1`, batch[i].ID, vecLiteral(vector)); err != nil {
					return n, err
				}
				n++
				p.stage("Построение векторов", n, total, "статей")
			}
			batch, inputs = batch[len(vectors):], inputs[len(vectors):]
		}
	}
}

var embedClient = &http.Client{Timeout: 10 * time.Minute}

// Pack short posts together without truncating a long article to fit the batch.
func embedPrefix(ctx context.Context, c *http.Client, cfg Config, inputs []string) ([][]float32, error) {
	const maxBatchChars = 8000
	chars := 0
	for i, input := range inputs {
		chars += utf8.RuneCountInString(input)
		if i > 0 && chars > maxBatchChars {
			inputs = inputs[:i]
			break
		}
	}
	for {
		var res struct {
			Embeddings [][]float32 `json:"embeddings"`
		}
		req := map[string]any{"model": cfg.EmbedModel, "input": inputs, "dimensions": embedDims}
		err := doJSON(ctx, c, "POST", cfg.OllamaURL+"/api/embed", req, &res)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			if len(inputs) == 1 {
				return nil, fmt.Errorf("Ollama не обработала одну статью за %s (модель %s). Уменьшите лимит символов или выберите меньшую модель", c.Timeout, cfg.EmbedModel)
			}
			inputs = inputs[:len(inputs)/2]
			continue
		}
		if err != nil {
			return nil, err
		}
		if len(res.Embeddings) != len(inputs) {
			return nil, fmt.Errorf("Ollama вернула %d векторов для %d текстов", len(res.Embeddings), len(inputs))
		}
		for _, vector := range res.Embeddings {
			if len(vector) != embedDims {
				return nil, fmt.Errorf("Ollama: ожидалось %d измерений, получено %d", embedDims, len(vector))
			}
		}
		return res.Embeddings, nil
	}
}

// Distance to the nearest neighbour; articles farther than mean + σ·stddev are novelty outliers.
const nnSQL = `
UPDATE articles a SET nn_dist = (
	SELECT a.embedding <-> b.embedding FROM articles b
	WHERE b.id <> a.id AND b.embedding IS NOT NULL
	ORDER BY a.embedding <-> b.embedding LIMIT 1)
WHERE a.embedding IS NOT NULL`

const outlierSQL = `
UPDATE articles SET is_outlier = coalesce(nn_dist > (
	SELECT avg(nn_dist) + $1 * stddev_pop(nn_dist) FROM articles WHERE nn_dist IS NOT NULL), false)`

//go:embed seed.json
var seedJSON []byte

// seed loads a small hand-rated dataset so KNN works before the user rates anything.
func (p *Pipeline) seed(ctx context.Context) error {
	var n int
	if err := p.db.QueryRow(ctx, `SELECT count(*) FROM articles WHERE feed_id IS NULL`).Scan(&n); err != nil || n > 0 {
		return err
	}
	var items []json.RawMessage
	if err := json.Unmarshal(seedJSON, &items); err != nil {
		return err
	}
	for _, raw := range items {
		var it struct {
			Item
			Rating float64 `json:"rating"`
		}
		if err := json.Unmarshal(raw, &it); err != nil {
			return err
		}
		if err := p.st.Put(ctx, it.ID, raw); err != nil {
			return err
		}
		if _, err := p.db.Exec(ctx, `INSERT INTO articles (guid, title, published_at, text_len, user_rating)
			VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`, it.ID, it.Title, it.Published(), len(it.Text()), it.Rating); err != nil {
			return err
		}
	}
	return nil
}

func doJSON(ctx context.Context, c *http.Client, method, url string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("%s %s: %s %s", method, url, resp.Status, msg)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
