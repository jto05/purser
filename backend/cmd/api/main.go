package main

import (
	"context"
	"log"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"transitlog/backend/internal/config"
	"transitlog/backend/internal/db"
	"transitlog/backend/internal/httpapi"
	"transitlog/backend/internal/storage"
)

func main() {
	ctx := context.Background()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	if err := db.Migrate(cfg.DatabaseURL); err != nil {
		log.Fatalf("migrate: %v", err)
	}

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("db pool: %v", err)
	}
	defer pool.Close()

	var store *storage.Store
	if cfg.S3Bucket != "" {
		store, err = storage.NewStore(ctx, cfg.AWSRegion, cfg.S3Bucket)
		if err != nil {
			log.Fatalf("s3 store: %v", err)
		}
	} else {
		log.Println("warning: S3_BUCKET not set, attachment upload/download will fail")
	}

	srv := httpapi.NewServer(pool, store)

	log.Printf("listening on :%s", cfg.Port)
	if err := http.ListenAndServe(":"+cfg.Port, srv.Router()); err != nil {
		log.Fatal(err)
	}
}
