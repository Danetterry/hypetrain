package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Article struct {
	ID          int64     `json:"id"`
	GUID        string    `json:"-"`
	Title       string    `json:"title"`
	URL         string    `json:"url"`
	Author      string    `json:"author"`
	FeedID      *int      `json:"feed_id"`
	Feed        string    `json:"feed"`
	PublishedAt time.Time `json:"published_at"`
	KNNScore    *float64  `json:"knn_score"`
	FinalScore  *float64  `json:"final_score"`
	NNDist      *float64  `json:"nn_dist"`
	IsOutlier   bool      `json:"is_outlier"`
	UserRating  *float64  `json:"user_rating"`
	Embedded    bool      `json:"embedded"`
	Confidence  float64   `json:"confidence"`
	BaseScore   float64   `json:"base_score"`
	RidgeUsed   bool      `json:"ridge_used"`
}

const articleColumns = `a.id, a.guid, a.title, a.url, a.author, a.feed_id, coalesce(nullif(f.title, ''), f.route, 'Архив'),
	a.published_at, a.knn_score, a.final_score, a.nn_dist, a.is_outlier, a.user_rating, a.embedding IS NOT NULL,a.confidence,coalesce(a.base_score,3),a.ridge_used`
const articleFrom = ` FROM articles a LEFT JOIN feeds f ON f.id = a.feed_id `
const articleSelect = "SELECT " + articleColumns + articleFrom

// Novelty is a separate sort, never an unconditional boost.
var orders = map[string]string{
	"rank":    "a.final_score DESC NULLS LAST, a.published_at DESC",
	"novelty": "a.nn_dist DESC NULLS LAST",
	"date":    "a.published_at DESC",
}

type Feed struct {
	ID            int        `json:"id"`
	Route         string     `json:"route"`
	Title         string     `json:"title"`
	LastFetched   *time.Time `json:"last_fetched"`
	LastError     string     `json:"last_error"`
	LastErrorCode string     `json:"last_error_code,omitempty"`
	Articles      int        `json:"articles"`
	Source        *Source    `json:"source"`
	Folder        string     `json:"folder"`
	IconURL       string     `json:"icon_url,omitempty"`
}

type Run struct {
	ID         int        `json:"id"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Fetched    int        `json:"fetched"`
	Embedded   int        `json:"embedded"`
	Scored     int        `json:"scored"`
	Error      string     `json:"error"`
}

type Day struct {
	Day string `json:"day"`
	N   int    `json:"n"`
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func ping(ctx context.Context, url string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	resp, err := internalAdapterClient(client).Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &sourceHTTPError{status: resp.StatusCode}
	}
	return nil
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
	}
	return id, err == nil
}

func validFolder(w http.ResponseWriter, folder *string) bool {
	*folder = strings.TrimSpace(*folder)
	if *folder == "" {
		return true
	}
	parts := strings.Split(*folder, "/")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || utf8.RuneCountInString(part) > 80 || strings.ContainsAny(part, "\x00\r\n") {
			http.Error(w, "Разделите папки знаком /. Каждое название — от 1 до 80 символов.", 400)
			return false
		}
		parts[i] = part
	}
	*folder = strings.Join(parts, "/")
	if utf8.RuneCountInString(*folder) > 512 {
		http.Error(w, "Путь к папке длиннее 512 символов", 400)
		return false
	}
	return true
}

func routes(db *pgxpool.Pool, st *Store, p *Pipeline) http.Handler {
	mux := http.NewServeMux()
	var liveSessions fastSessions
	var liveArchive fastArchiveCache
	mux.HandleFunc("GET /api/source-journal", sourceJournalHandler)
	mux.HandleFunc("GET /api/version", versionHandler)
	mediaRoute := func(ctx context.Context, feedID int) (*http.Client, error) {
		var mode string
		if feedID != 0 {
			if err := db.QueryRow(ctx, "SELECT coalesce(source->>'proxy', '') FROM feeds WHERE id=$1", feedID).Scan(&mode); err != nil {
				return nil, err
			}
		}
		return sourceClient(mode)
	}
	mux.Handle("GET /api/media", newMediaCache(env("MEDIA_CACHE_DIR", "media-cache"), mediaRoute))
	mux.HandleFunc("POST /api/impressions", impressions(db))
	mux.HandleFunc("POST /api/fast-engagement", fastObservationsHandler(db))
	mux.HandleFunc("GET /api/progress", func(w http.ResponseWriter, r *http.Request) {
		reply(w, p.status(), nil)
	})

	mux.HandleFunc("GET /api/articles", func(w http.ResponseWriter, r *http.Request) {
		qs := r.URL.Query()
		order, ok := orders[qs.Get("sort")]
		if !ok {
			order = orders["rank"]
		}
		session := qs.Get("session")
		if len(session) > 96 {
			http.Error(w, "invalid session", 400)
			return
		}
		session = recommendationSession(session)
		// Scope before LIMIT, without changing the global recommendation session.
		var folder *string
		var feedID *int64
		if qs.Has("folder") {
			name := qs.Get("folder")
			if !validFolder(w, &name) {
				return
			}
			folder = &name
		}
		if qs.Has("feed_id") {
			id, err := strconv.ParseInt(qs.Get("feed_id"), 10, 32)
			if err != nil {
				http.Error(w, "bad feed id", 400)
				return
			}
			feedID = &id
		}
		filter := qs.Get("filter")
		switch filter {
		case "", "rated", "unrated", "outliers":
		default:
			http.Error(w, "invalid article filter", 400)
			return
		}
		cfg, err := loadConfig(r.Context(), db)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			reply(w, nil, err)
			return
		}
		w.Header().Set("X-Hypetrain-Ranking-Mode", cfg.RankingMode)
		rankSort := qs.Get("sort") == "" || qs.Get("sort") == "rank"
		if cfg.RankingMode == "fast" {
			// Archive operations must select before LIMIT, not from a recommendation slate.
			if rankSort && filter == "" && qs.Get("q") == "" {
				now := time.Now()
				key := archiveKey(session, folder, feedID)
				cached, generation := liveArchive.lookup(key, now)
				list, ids, err := fastRankWithArchive(r.Context(), db, "", folder, feedID, liveSessions.cutoff(session, now), cached)
				if err == nil && cached == nil {
					liveArchive.store(key, now, ids, generation)
				}
				reply(w, list, err)
				return
			}
			if qs.Get("sort") == "date" {
				order = "least(a.published_at,a.fetched_at) DESC"
			}
		}
		if folder == nil && feedID == nil && session != "" && rankSort && qs.Get("q") == "" && filter == "" {
			// Include new candidates even if they would miss a pure top-score cutoff.
			rows, _ := db.Query(r.Context(), `WITH balanced AS MATERIALIZED (
 SELECT x.id FROM feeds f CROSS JOIN LATERAL (
  SELECT id,published_at,row_number() OVER(ORDER BY published_at DESC,id DESC) slot
  FROM articles WHERE feed_id=f.id AND user_rating IS NULL ORDER BY published_at DESC,id DESC LIMIT 3
 ) x ORDER BY x.slot,x.published_at DESC,x.id DESC LIMIT 100
) `+articleSelect+`
 WHERE a.feed_id IS NOT NULL
 ORDER BY EXISTS(SELECT 1 FROM recommendations r WHERE r.session_id=$1 AND r.article_id=a.id) DESC,
 a.id IN (SELECT id FROM balanced) DESC,
 a.id IN (SELECT id FROM articles WHERE feed_id IS NOT NULL AND user_rating IS NULL ORDER BY published_at DESC,id DESC LIMIT 80) DESC,
 a.final_score DESC NULLS LAST,a.published_at DESC,a.id DESC LIMIT 300`, session)
			list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Article])
			if err != nil {
				reply(w, nil, err)
				return
			}
			sort.SliceStable(list, func(i, j int) bool {
				a, b := list[i], list[j]
				if a.FinalScore == nil {
					return false
				}
				return b.FinalScore == nil || *a.FinalScore > *b.FinalScore
			})
			result, err := p.recommend(r.Context(), session, list)
			reply(w, result, err)
			return
		}
		rows, err := db.Query(r.Context(), articleSelect+`
			WHERE ($1 = '' OR strpos(lower(a.title),lower($1))>0) AND a.feed_id IS NOT NULL
			AND ($2::text IS NULL OR f.folder = $2 OR ($2 <> '' AND starts_with(f.folder, $2 || '/'))) AND ($3::int IS NULL OR a.feed_id = $3)
			AND ($4='' OR ($4='rated' AND a.user_rating IS NOT NULL)
			 OR ($4='unrated' AND a.user_rating IS NULL) OR ($4='outliers' AND a.is_outlier))
			ORDER BY `+order+`, a.id DESC LIMIT 300`, qs.Get("q"), folder, feedID, filter)
		if err != nil {
			reply(w, nil, err)
			return
		}
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Article])
		reply(w, list, err)
	})

	mux.HandleFunc("GET /api/articles/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		rows, err := db.Query(r.Context(), articleSelect+`WHERE a.id = $1 AND a.feed_id IS NOT NULL`, id)
		if err != nil {
			reply(w, nil, err)
			return
		}
		a, err := pgx.CollectOneRow(rows, pgx.RowToStructByPos[Article])
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			reply(w, nil, err)
			return
		}
		item, err := st.articleBody(r.Context(), a)
		reply(w, map[string]any{"article": a, "item": json.RawMessage(item)}, err)
	})

	mux.HandleFunc("POST /api/articles/{id}/engagement", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		var err error
		if r.ContentLength == 0 {
			err = recordReading(r.Context(), db, id) // old clients
		} else {
			var body struct {
				Stage    string `json:"stage"`
				Fraction int16  `json:"fraction"`
			}
			if !decodeFastJSON(w, r, &body) {
				return
			}
			e := fastObservation{ID: id, Stage: body.Stage, Fraction: body.Fraction}
			if !validObservation(e) || fastStages[e.Stage] < 3 {
				http.Error(w, "invalid reading observation", 400)
				return
			}
			err = recordFastObservations(r.Context(), db, []fastObservation{e})
		}
		if err != nil {
			reply(w, nil, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/articles/{id}/rating", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		var body struct {
			Rating  float64 `json:"rating"`
			Session string  `json:"session"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Rating < 1 || body.Rating > 5 {
			http.Error(w, "rating must be a number in [1, 5]", http.StatusBadRequest)
			return
		}
		if err := rate(r.Context(), db, id, body.Rating, body.Session); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				http.NotFound(w, r)
				return
			}
			reply(w, nil, err)
			return
		}
		liveArchive.invalidate()
		p.Rescore(context.Background())
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /api/folders", func(w http.ResponseWriter, r *http.Request) {
		tree, err := readFolderTree(r.Context(), db)
		if r.URL.Query().Has("tree") {
			reply(w, tree, err)
		} else {
			reply(w, tree.Paths, err)
		}
	})
	mux.HandleFunc("PUT /api/folders", func(w http.ResponseWriter, r *http.Request) {
		handleMoveFolder(w, r, db)
	})
	changeFolder := func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Confirmed bool   `json:"confirmed"`
			Path      string `json:"path"`
			Name      string `json:"name"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body) != nil || strings.TrimSpace(body.Path) == "" {
			http.Error(w, "Укажите путь к папке", 400)
			return
		}
		if !validFolder(w, &body.Path) {
			return
		}
		ctx := r.Context()
		if r.Method == http.MethodPatch {
			handleRenameFolder(w, r, db, body.Path, body.Name)
			return
		}
		if r.Method == http.MethodDelete {
			err := deleteFolder(ctx, db, body.Path, body.Confirmed)
			switch err {
			case nil:
			case pgx.ErrNoRows:
				http.Error(w, "Папка больше не существует", 404)
				return
			case errFolderNotEmpty:
				http.Error(w, err.Error(), 409)
				return
			default:
				reply(w, nil, err)
				return
			}
		} else if _, err := db.Exec(ctx, `SELECT ensure_feed_folders($1)`, body.Path); err != nil {
			reply(w, nil, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
	mux.HandleFunc("POST /api/folders", changeFolder)
	mux.HandleFunc("PATCH /api/folders", changeFolder)
	mux.HandleFunc("DELETE /api/folders", changeFolder)

	mux.HandleFunc("GET /api/feeds", func(w http.ResponseWriter, r *http.Request) {
		rows, _ := db.Query(r.Context(), `SELECT id, route, title, last_fetched, last_error, last_error_code,
			(SELECT count(*) FROM articles WHERE feed_id = feeds.id)::int, source, folder,
			CASE WHEN icon IS NULL THEN '' ELSE '/api/feeds/' || id || '/icon?v=' || extract(epoch FROM icon_checked_at) END
			FROM feeds ORDER BY id`)
		list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Feed])
		reply(w, list, err)
	})

	mux.HandleFunc("GET /api/feeds/{id}/icon", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		var data []byte
		err := db.QueryRow(r.Context(), `SELECT icon FROM feeds WHERE id=$1 AND icon IS NOT NULL`, id).Scan(&data)
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			reply(w, nil, err)
			return
		}
		// Keep untrusted SVG inert even if the image is opened as a document.
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		w.Header().Set("Content-Type", iconType(data))
		w.Write(data)
	})

	mux.HandleFunc("GET /api/hub-routes", func(w http.ResponseWriter, r *http.Request) {
		cfg, err := loadConfig(r.Context(), db)
		if err != nil {
			failure := problem("internal", "Не удалось загрузить настройки RSSHub.", err)
			feedJournal.record("catalog", &Source{Kind: "hub"}, "", 0, failure, false)
			http.Error(w, safeSourceMessage(failure), http.StatusInternalServerError)
			return
		}
		hubCatalog(w, r, cfg.RSSHubURL)
	})
	mux.HandleFunc("GET /api/bridges", bridgeCatalog)
	mux.HandleFunc("POST /api/feeds/preview", func(w http.ResponseWriter, r *http.Request) {
		cfg, err := loadConfig(r.Context(), db)
		if err != nil {
			failure := problem("internal", "Не удалось прочитать настройки источников.", err)
			feedJournal.record("preview", nil, "", 0, failure, false)
			http.Error(w, safeSourceMessage(failure), http.StatusInternalServerError)
			return
		}
		previewSource(w, r, cfg.RSSHubURL)
	})
	saveFeed := func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Route  string  `json:"route"`
			Source *Source `json:"source"`
			Run    bool    `json:"run"`
			Folder *string `json:"folder"`
		}
		var feedID int
		resultErr := invalidSource(nil)
		defer func() { feedJournal.record("add", body.Source, body.Route, feedID, resultErr, false) }()
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&body) != nil {
			http.Error(w, "проверьте параметры фида", 400)
			return
		}
		if body.Folder != nil && !validFolder(w, body.Folder) {
			return
		}
		title := ""
		if body.Source != nil {
			if err := body.Source.validate(); err != nil {
				resultErr = invalidSource(err)
				http.Error(w, safeSourceMessage(resultErr), 400)
				return
			}
			body.Route = body.Source.route()
			title = body.Source.Name
		} else if !strings.HasPrefix(body.Route, "/") || len(body.Route) > 2000 {
			http.Error(w, "укажите маршрут RSSHub", 400)
			return
		}
		if len(body.Route) > 2200 {
			http.Error(w, "слишком длинный адрес фида", 400)
			return
		}
		var err error
		if r.Method == http.MethodPut {
			id, ok := pathID(w, r)
			if !ok {
				return
			}
			feedID = int(id)
			var tag pgconn.CommandTag
			tag, err = db.Exec(r.Context(), `UPDATE feeds SET route=$1,title=$2,source=$3,last_error='',last_error_code='',last_fetched=NULL,folder=coalesce($5,folder),
				icon=CASE WHEN route=$1 THEN icon END,icon_checked_at=CASE WHEN route=$1 THEN icon_checked_at END WHERE id=$4`, body.Route, title, body.Source, id, body.Folder)
			if err == nil && tag.RowsAffected() == 0 {
				resultErr = problem("invalid", "Фид не найден", nil)
				http.Error(w, "Фид не найден", http.StatusNotFound)
				return
			}
		} else {
			var id int
			err = db.QueryRow(r.Context(), `INSERT INTO feeds (route,title,source,folder) VALUES ($1,$2,$3,coalesce($4,'')) RETURNING id`, body.Route, title, body.Source, body.Folder).Scan(&id)
			if err == nil {
				feedID = id
				w.Header().Set("X-Feed-ID", strconv.Itoa(id))
			}
		}
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			resultErr = problem("invalid", "Этот фид уже добавлен", nil)
			http.Error(w, "Этот фид уже добавлен", http.StatusConflict)
			return
		}
		if err != nil {
			resultErr = problem("internal", "Не удалось сохранить источник.", err)
			http.Error(w, safeSourceMessage(resultErr), http.StatusInternalServerError)
			return
		}
		if body.Run {
			p.Run(context.Background())
		}
		resultErr = nil
		w.WriteHeader(http.StatusNoContent)
	}
	mux.HandleFunc("POST /api/feeds", saveFeed)
	mux.HandleFunc("PUT /api/feeds/{id}", saveFeed)
	mux.HandleFunc("PATCH /api/feeds/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		var body struct {
			Folder *string `json:"folder"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&body) != nil || body.Folder == nil {
			http.Error(w, "Укажите папку", 400)
			return
		}
		if !validFolder(w, body.Folder) {
			return
		}
		tag, err := db.Exec(r.Context(), `UPDATE feeds SET folder=$1 WHERE id=$2`, *body.Folder, id)
		if err != nil {
			reply(w, nil, err)
			return
		}
		if tag.RowsAffected() == 0 {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	// shortcut: the ~1 MB rule set is fetched on every lookup; cache it if lookups get frequent
	mux.HandleFunc("GET /api/resolve", func(w http.ResponseWriter, r *http.Request) {
		cfg, err := loadConfig(r.Context(), db)
		if err != nil {
			feedJournal.record("resolve", &Source{Kind: "hub"}, "", 0, err, false)
			http.Error(w, "Не удалось загрузить настройки поиска RSSHub.", http.StatusInternalServerError)
			return
		}
		resolveSource(w, r, cfg.RSSHubURL)
	})

	// shortcut: deleting a feed leaves its objects in MinIO; add a sweep if storage matters
	mux.HandleFunc("DELETE /api/feeds/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r)
		if !ok {
			return
		}
		if _, err := db.Exec(r.Context(), `DELETE FROM feeds WHERE id = $1`, id); err != nil {
			reply(w, nil, err)
			return
		}
		p.enqueue(false, true)
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/run", func(w http.ResponseWriter, r *http.Request) {
		p.Run(context.Background())
		w.WriteHeader(http.StatusAccepted)
	})

	mux.HandleFunc("POST /api/rescore", func(w http.ResponseWriter, r *http.Request) {
		p.Rescore(context.Background())
		w.WriteHeader(http.StatusAccepted)
	})

	mux.HandleFunc("PUT /api/proxy", func(w http.ResponseWriter, r *http.Request) { saveProxy(db, w, r) })
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		cfg, err := loadConfig(r.Context(), db)
		reply(w, cfg, err)
	})

	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		cfg := defaultConfig()
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := cfg.normalize(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if !p.processing.TryLock() {
			http.Error(w, "Дождитесь завершения обработки", 409)
			return
		}
		defer p.processing.Unlock()
		if p.pulling.Load() {
			http.Error(w, "Дождитесь загрузки модели", 409)
			return
		}
		changed, modeOnly := false, false
		err := pgx.BeginFunc(r.Context(), db, func(tx pgx.Tx) error {
			old, err := loadSettings(r.Context(), tx)
			if err != nil {
				return err
			}
			previousMode := old.RankingMode
			old.RankingMode = cfg.RankingMode
			modeOnly = previousMode != cfg.RankingMode && old == cfg
			changed = old.EmbedModel != cfg.EmbedModel || old.EmbedMaxChars != cfg.EmbedMaxChars || old.OllamaURL != cfg.OllamaURL
			if changed {
				if _, err = tx.Exec(r.Context(), `UPDATE articles SET score_version=NULL,embedding=NULL,knn_score=NULL,nn_dist=NULL,final_score=NULL,confidence=0,base_score=NULL,feed_score=NULL,ridge_used=false,is_outlier=false WHERE feed_id IS NOT NULL`); err != nil {
					return err
				}
			}
			_, err = tx.Exec(r.Context(), "UPDATE settings SET data=$1 WHERE id=1", cfg)
			return err
		})
		if err == nil {
			err = p.schedule(cfg.Cron)
		}
		if err == nil {
			if changed {
				p.pullError.Store("")
				p.pullMsg.Store("")
			} else if !modeOnly {
				p.enqueue(false, true)
			}
		}
		reply(w, cfg, err)
	})

	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		cfg, err := loadConfig(ctx, db)
		if err != nil {
			reply(w, nil, err)
			return
		}
		h := map[string]any{"ollama": "", "rsshub": "", "model": cfg.EmbedModel, "models": []string{}, "model_ready": false,
			"pulling": p.pulling.Load(), "pull_msg": p.pullMsg.Load(), "pull_error": p.pullError.Load()}
		var tags struct {
			Models []struct {
				Name    string `json:"name"`
				Details struct {
					Quant string `json:"quantization_level"`
				} `json:"details"`
			} `json:"models"`
		}
		if err := doJSON(ctx, client, "GET", cfg.OllamaURL+"/api/tags", nil, &tags); err != nil {
			h["ollama"] = err.Error()
		} else {
			names := make([]string, len(tags.Models))
			for i, m := range tags.Models {
				names[i] = m.Name
			}
			h["models"] = names
			h["model_ready"] = slices.Contains(names, cfg.EmbedModel) || slices.Contains(names, cfg.EmbedModel+":latest")
		}
		if err := ping(ctx, strings.TrimRight(cfg.RSSHubURL, "/")+"/healthz"); err != nil {
			h["rsshub"] = safeSourceMessage(err)
		}
		h["feed_proxy"] = currentProxy().status()
		reply(w, h, nil)
	})

	mux.HandleFunc("POST /api/pull", func(w http.ResponseWriter, r *http.Request) {
		cfg, err := loadConfig(r.Context(), db)
		if err != nil {
			reply(w, nil, err)
			return
		}
		go p.Pull(cfg)
		w.WriteHeader(http.StatusAccepted)
	})

	mux.HandleFunc("GET /api/stats", func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var total, embedded, rated, outliers int
		var avg *float64
		err := db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE embedding IS NOT NULL),
			count(*) FILTER (WHERE user_rating IS NOT NULL), count(*) FILTER (WHERE is_outlier), avg(final_score)::float8
			FROM articles WHERE feed_id IS NOT NULL`).Scan(&total, &embedded, &rated, &outliers, &avg)

		hist := make([]int, 8)
		var b, n int
		rows, _ := db.Query(ctx, `SELECT width_bucket(final_score, 1, 5.000001, 8), count(*) FROM articles
			WHERE feed_id IS NOT NULL AND final_score BETWEEN 1 AND 5 GROUP BY 1`)
		_, errH := pgx.ForEachRow(rows, []any{&b, &n}, func() error { hist[b-1] = n; return nil })

		rows, _ = db.Query(ctx, `SELECT to_char(d, 'DD.MM'), count(a.id)::int
			FROM generate_series(current_date - 13, current_date, interval '1 day') d
			LEFT JOIN articles a ON a.published_at::date = d::date AND a.feed_id IS NOT NULL
			GROUP BY d ORDER BY d`)
		daily, errD := pgx.CollectRows(rows, pgx.RowToStructByPos[Day])

		rows, _ = db.Query(ctx, `SELECT id, started_at, finished_at, fetched, embedded, scored, error FROM runs ORDER BY id DESC LIMIT 12`)
		runs, errR := pgx.CollectRows(rows, pgx.RowToStructByPos[Run])

		var quality json.RawMessage
		errQ := db.QueryRow(ctx, qualitySQL).Scan(&quality)
		cfg, errC := loadConfig(ctx, db)
		var labels int
		errL := db.QueryRow(ctx, `SELECT count(*) FROM rating_events e JOIN recommendations r USING(session_id,article_id)
			WHERE e.previous IS NULL AND e.version=$1 AND cardinality(r.features)=10`, cfg.version()).Scan(&labels)
		var ridge bool
		var personal int
		errP := db.QueryRow(ctx, "SELECT coalesce(bool_or(ridge_used),false),count(*) FILTER (WHERE user_rating IS NOT NULL) FROM articles WHERE feed_id IS NOT NULL").Scan(&ridge, &personal)
		evidence, errE := coldEvidence(ctx, db, cfg)
		reply(w, map[string]any{
			"version": cfg.version(), "labels": labels, "cold_weight": coldWeight(evidence),
			"progress": p.status(), "quality": quality, "ridge_active": ridge, "personal": personal,
			"articles": total, "embedded": embedded, "rated": rated, "outliers": outliers, "avg_score": avg,
			"archive_counts": map[string]int{"all": total, "rated": rated, "unrated": total - rated, "outliers": outliers},
			"hist":           hist, "daily": daily, "runs": runs, "running": p.running.Load(), "job_error": p.jobError.Load(), "next_run": p.nextRun(),
		}, errors.Join(err, errH, errD, errR, errQ, errP, errC, errL, errE))
	})

	// shortcut: PCA runs on every request over the newest 1000 vectors; cache it per run if the map gets slow
	mux.HandleFunc("GET /api/map", func(w http.ResponseWriter, r *http.Request) {
		type Point struct {
			ID    int64    `json:"id"`
			Title string   `json:"title"`
			Score *float64 `json:"score"`
			X     float64  `json:"x"`
			Y     float64  `json:"y"`
		}
		rows, _ := db.Query(r.Context(), `SELECT id, title, coalesce(user_rating, final_score), embedding::text
			FROM articles WHERE feed_id IS NOT NULL AND embedding IS NOT NULL ORDER BY id DESC LIMIT 1000`)
		pts := []Point{}
		var X [][]float64
		var id int64
		var title, vec string
		var score *float64
		_, err := pgx.ForEachRow(rows, []any{&id, &title, &score, &vec}, func() error {
			var v []float64
			if err := json.Unmarshal([]byte(vec), &v); err != nil {
				return err
			}
			p := Point{ID: id, Title: title}
			if score != nil {
				s := *score
				p.Score = &s
			}
			pts, X = append(pts, p), append(X, v)
			return nil
		})
		if err == nil && len(X) > 1 {
			for i, xy := range pca2(X) {
				pts[i].X, pts[i].Y = xy[0], xy[1]
			}
		}
		reply(w, pts, err)
	})

	web, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServerFS(web))
	return mux
}
