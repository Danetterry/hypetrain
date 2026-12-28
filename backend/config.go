package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/robfig/cron/v3"
)

// Config is everything tunable from the web UI; env vars only seed the first row.
type Config struct {
	RankingMode    string  `json:"ranking_mode,omitempty"`
	SeedUntil      int     `json:"seed_until,omitempty"` // retained for existing config round trips; no longer used
	HalfLife       float64 `json:"half_life"`
	FeedPrior      float64 `json:"feed_prior"`
	FeedWeight     float64 `json:"feed_weight"`
	RidgeLimit     float64 `json:"ridge_limit"`
	MMR            float64 `json:"mmr"`
	Explore        int     `json:"explore"`
	ThompsonScale  float64 `json:"thompson_scale"`
	ControlPercent int     `json:"control_percent"`

	Cron          string  `json:"cron"`
	RSSHubURL     string  `json:"rsshub_url"`
	OllamaURL     string  `json:"ollama_url"`
	EmbedModel    string  `json:"embed_model"`
	EmbedMaxChars int     `json:"embed_max_chars"`
	KNNK          int     `json:"knn_k"`
	MinTrain      int     `json:"min_train"`
	RidgeLambda   float64 `json:"ridge_lambda"`
	OutlierSigma  float64 `json:"outlier_sigma"`
}

func defaultConfig() Config {
	return Config{
		RankingMode: "classic",
		HalfLife:    90, FeedPrior: 10, FeedWeight: .2,
		RidgeLimit: .5, MMR: .8, Explore: 2, ThompsonScale: .35, ControlPercent: 10,
		Cron:          env("CRON", "*/30 * * * *"),
		RSSHubURL:     env("RSSHUB_URL", "http://localhost:1200"),
		OllamaURL:     env("OLLAMA_URL", "http://localhost:11434"),
		EmbedModel:    env("EMBED_MODEL", "qwen3-embedding:4b"),
		EmbedMaxChars: 8000,
		KNNK:          7,
		MinTrain:      10,
		RidgeLambda:   0.1,
		OutlierSigma:  2,
	}
}

func (c *Config) normalize() error {
	c.RSSHubURL = strings.TrimRight(strings.TrimSpace(c.RSSHubURL), "/")
	c.OllamaURL = strings.TrimRight(strings.TrimSpace(c.OllamaURL), "/")
	c.EmbedModel = strings.TrimSpace(c.EmbedModel)
	if _, err := cron.ParseStandard(c.Cron); err != nil {
		return fmt.Errorf("cron: %w", err)
	}
	for _, u := range []string{c.RSSHubURL, c.OllamaURL} {
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			return fmt.Errorf("url %q must start with http:// or https://", u)
		}
	}
	if c.RankingMode == "" {
		c.RankingMode = "classic"
	}
	switch {
	case c.RankingMode != "classic" && c.RankingMode != "fast":
		return errors.New("Недопустимый режим рекомендаций")
	case c.EmbedModel == "":
		return errors.New("embed_model is empty")
	case c.EmbedMaxChars < 100:
		return errors.New("embed_max_chars must be >= 100")
	case c.KNNK < 1 || c.KNNK > 100:
		return errors.New("knn_k must be in [1, 100]")
	case c.MinTrain < 2:
		return errors.New("min_train must be >= 2")
	case c.HalfLife < 0 || c.HalfLife > 36500 || c.FeedPrior < .1 || c.FeedPrior > 10000 || c.FeedWeight < 0 || c.FeedWeight > 1:
		return errors.New("Проверьте веса источников и сроки затухания")
	case c.RidgeLimit < 0 || c.RidgeLimit > 1 || c.MMR < 0 || c.MMR > 1 || c.Explore < 0 || c.Explore > 5 || c.ThompsonScale < .01 || c.ThompsonScale > 5 || c.ControlPercent < 0 || c.ControlPercent > 100:
		return errors.New("Недопустимые параметры ранжирования")
	case c.RidgeLambda < 0:
		return errors.New("ridge_lambda must be >= 0")
	case c.OutlierSigma <= 0:
		return errors.New("outlier_sigma must be > 0")
	}
	return nil
}

func loadConfig(ctx context.Context, db *pgxpool.Pool) (Config, error) {
	return loadSettings(ctx, db)
}
func loadSettings(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) (Config, error) {
	c := defaultConfig()
	err := db.QueryRow(ctx, `SELECT $1::jsonb || data FROM settings WHERE id = 1`, defaultConfig()).Scan(&c)
	return c, err
}

func initConfig(ctx context.Context, db *pgxpool.Pool) error {
	_, err := db.Exec(ctx, `INSERT INTO settings (id, data) VALUES (1, $1) ON CONFLICT DO NOTHING`, defaultConfig())
	return err
}
