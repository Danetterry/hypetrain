package main

import (
	"context"
	"embed"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/robfig/cron/v3"
)

//go:embed all:web
var webFS embed.FS

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	ctx := context.Background()
	db, err := pgxpool.New(ctx, env("DATABASE_URL", "postgres://hype@localhost:5432/hype"))
	check(err)
	check(migrate(ctx, db))
	check(initConfig(ctx, db))
	check(initProxy(ctx, db))
	if os.Getenv("ADAPTER_PROXY") == "1" {
		gateway := &http.Server{Addr: ":8081", Handler: http.HandlerFunc(adapterProxy), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second}
		go func() { log.Fatal(gateway.ListenAndServe()) }()
	}
	st, err := newStore(ctx, env("MINIO_ENDPOINT", "localhost:9000"), env("MINIO_USER", "minio"),
		os.Getenv("MINIO_PASSWORD"), env("MINIO_BUCKET", "articles"))
	check(err)

	p := &Pipeline{db: db, st: st, sched: cron.New()}
	check(p.seed(ctx))
	cfg, err := loadConfig(ctx, db)
	check(err)
	check(p.schedule(cfg.Cron))
	_, err = p.sched.AddFunc("* * * * *", func() {
		currentProxy().refreshLists(ctx)
	})
	check(err)
	p.sched.Start()
	go p.Run(ctx)

	log.Print("listening on :8080")
	log.Fatal(http.ListenAndServe(":8080", routes(db, st, p)))
}
