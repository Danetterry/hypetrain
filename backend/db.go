package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// vector(1024): Ollama is asked for 1024 dims, so any qwen3-embedding size fits.
const schema = `
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS settings (
	id   int PRIMARY KEY CHECK (id = 1),
	data jsonb NOT NULL
);

CREATE TABLE IF NOT EXISTS proxy_settings (
 id int PRIMARY KEY CHECK (id=1),
 data jsonb NOT NULL
);

CREATE TABLE IF NOT EXISTS feeds (
	id           serial PRIMARY KEY,
	route        text UNIQUE NOT NULL,
	title        text NOT NULL DEFAULT '',
	last_fetched timestamptz,
	last_error   text NOT NULL DEFAULT ''
);

ALTER TABLE feeds ADD COLUMN IF NOT EXISTS source jsonb;
ALTER TABLE feeds ADD COLUMN IF NOT EXISTS last_error_code text NOT NULL DEFAULT '';
ALTER TABLE feeds ADD COLUMN IF NOT EXISTS icon bytea, ADD COLUMN IF NOT EXISTS icon_checked_at timestamptz;
ALTER TABLE feeds ADD COLUMN IF NOT EXISTS folder text NOT NULL DEFAULT '';

` + folderSchema + `
CREATE TABLE IF NOT EXISTS articles (
	id           bigserial PRIMARY KEY,
	feed_id      int REFERENCES feeds(id) ON DELETE CASCADE, -- NULL = retained legacy rows, not used by recommendations
	guid         text UNIQUE NOT NULL,
	url          text NOT NULL DEFAULT '',
	title        text NOT NULL,
	author       text NOT NULL DEFAULT '',
	published_at timestamptz NOT NULL DEFAULT now(),
	fetched_at   timestamptz NOT NULL DEFAULT now(),
	text_len     int NOT NULL DEFAULT 0,
	embedding    vector(1024),
	knn_score    real,
	final_score  real,
	nn_dist      real,
	is_outlier   boolean NOT NULL DEFAULT false,
	user_rating  real CHECK (user_rating BETWEEN 1 AND 5)
);

ALTER TABLE articles ADD COLUMN IF NOT EXISTS rated_at timestamptz,
 ADD COLUMN IF NOT EXISTS last_engaged_at timestamptz,
 ADD COLUMN IF NOT EXISTS confidence real NOT NULL DEFAULT 0,
 ADD COLUMN IF NOT EXISTS base_score real,
 ADD COLUMN IF NOT EXISTS feed_score real,
 ADD COLUMN IF NOT EXISTS score_version text,
 ADD COLUMN IF NOT EXISTS ridge_used boolean NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS recommendations (
 session_id text NOT NULL,
 position int NOT NULL,
 article_id bigint REFERENCES articles(id) ON DELETE CASCADE NOT NULL,
 version text NOT NULL, model text NOT NULL,
 generated_at timestamptz NOT NULL DEFAULT now(),
 shown_at timestamptz,
 prediction real NOT NULL, baseline real NOT NULL, knn real,
 confidence real NOT NULL, priority real NOT NULL, reason text NOT NULL,
 probability real NOT NULL, features double precision[] NOT NULL,
 diversity real, feed_id int NOT NULL,
 PRIMARY KEY(session_id,article_id), UNIQUE(session_id,position)
);
CREATE INDEX IF NOT EXISTS recommendations_history ON recommendations(version,model,generated_at);
CREATE INDEX IF NOT EXISTS recommendations_shown ON recommendations(shown_at);
CREATE TABLE IF NOT EXISTS rating_events (
 id bigserial PRIMARY KEY, article_id bigint REFERENCES articles(id) ON DELETE CASCADE NOT NULL,
 rated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 rating real NOT NULL, previous real, prediction real,
 session_id text, version text NOT NULL
);
CREATE INDEX IF NOT EXISTS feedback_lookup ON rating_events(article_id,session_id);

CREATE INDEX IF NOT EXISTS articles_embedding_idx ON articles USING hnsw (embedding vector_l2_ops);
CREATE INDEX IF NOT EXISTS articles_personal_idx ON articles USING hnsw (embedding vector_l2_ops)
 WHERE user_rating IS NOT NULL AND feed_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS articles_rated_idx ON articles USING hnsw (embedding vector_l2_ops) WHERE user_rating IS NOT NULL;
-- Bounded fast-ranking candidate and recent feedback lookups.
CREATE INDEX IF NOT EXISTS articles_live_source_effective_idx ON articles (feed_id,(coalesce(user_rating<=2,false)),(least(published_at,fetched_at)) DESC,id DESC) WHERE feed_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS articles_live_effective_recent_idx ON articles ((coalesce(user_rating<=2,false)),(least(published_at,fetched_at)) DESC,id DESC) WHERE feed_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS articles_live_feedback_idx ON articles (rated_at DESC,id DESC) WHERE user_rating IS NOT NULL AND feed_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS articles_live_engaged_idx ON articles (last_engaged_at DESC,id DESC) WHERE user_rating IS NULL AND feed_id IS NOT NULL;

` + fastEngagementSchema + `


CREATE TABLE IF NOT EXISTS runs (
	id          serial PRIMARY KEY,
	started_at  timestamptz NOT NULL DEFAULT now(),
	finished_at timestamptz,
	fetched     int NOT NULL DEFAULT 0,
	embedded    int NOT NULL DEFAULT 0,
	scored      int NOT NULL DEFAULT 0,
	error       text NOT NULL DEFAULT ''
);

-- Invalidate only old derived predictions incorporating the retired examples.
-- Keep article identity, body, embedding, explicit rating and historical events.
UPDATE articles SET final_score=NULL, knn_score=NULL, confidence=0, base_score=NULL, feed_score=NULL,
 nn_dist=NULL, is_outlier=false, ridge_used=false, score_version=NULL
WHERE feed_id IS NOT NULL AND coalesce(score_version,'') NOT LIKE 'linear-v2-%'
 AND (score_version IS NOT NULL OR final_score IS NOT NULL OR nn_dist IS NOT NULL OR is_outlier);
CREATE INDEX IF NOT EXISTS articles_recent_unrated_idx ON articles (feed_id,published_at DESC,id DESC)
 WHERE feed_id IS NOT NULL AND user_rating IS NULL;
CREATE INDEX IF NOT EXISTS articles_recent_feedback_idx ON articles (rated_at DESC NULLS LAST,id DESC)
 WHERE feed_id IS NOT NULL AND user_rating IS NOT NULL;
`

func migrate(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, schema)
	return err
}

const folderSchema = `
CREATE TABLE IF NOT EXISTS feed_folders (path text PRIMARY KEY);
-- NULL preserves the default path order until siblings are rearranged.
ALTER TABLE feed_folders ADD COLUMN IF NOT EXISTS sort_index bigint;
-- Materialize ancestors even if a feed is added directly to a deep path.
CREATE OR REPLACE FUNCTION ensure_feed_folders(p text) RETURNS void LANGUAGE sql AS $$
 INSERT INTO feed_folders(path)
 SELECT array_to_string(parts[1:i], '/') FROM (SELECT string_to_array(p, '/') AS parts) t,
 generate_subscripts(parts, 1) AS i ON CONFLICT DO NOTHING;
$$;
CREATE OR REPLACE FUNCTION register_feed_folder() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 PERFORM ensure_feed_folders(NEW.folder);
 RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS feed_folder_insert ON feeds;
CREATE TRIGGER feed_folder_insert AFTER INSERT OR UPDATE OF folder ON feeds
 FOR EACH ROW WHEN (NEW.folder <> '') EXECUTE FUNCTION register_feed_folder();
-- Canonicalize old free-form labels before treating slashes as separators.
UPDATE feeds SET folder = regexp_replace(btrim(folder, ' /'), ' *(/ *)+', '/', 'g')
 WHERE folder ~ '(^/|/$| /|/ |//)';
SELECT ensure_feed_folders(folder) FROM (SELECT DISTINCT folder FROM feeds WHERE folder <> '') f;

`
