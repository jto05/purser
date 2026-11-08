// Command api is the TransitLog HTTP server. It loads configuration from
// the environment, connects to Postgres (and S3 when configured), serves
// the JSON API defined in internal/httpapi, and shuts down gracefully on
// SIGINT/SIGTERM.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"transitlog/backend/internal/config"
	"transitlog/backend/internal/httpapi"
	"transitlog/backend/internal/storage"
)

// main sets up JSON logging and exits with status 1 if run fails.
func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "error", err)
		os.Exit(1)
	}
}

// run wires up dependencies and serves HTTP until the process is signalled
// or the listener fails. It returns nil after a clean shutdown.
func run(log *slog.Logger) error {
	// Cancelled on SIGINT/SIGTERM (Elastic Beanstalk sends SIGTERM on deploy),
	// which triggers the graceful shutdown below.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	// pgxpool connects lazily; ping now so a bad DATABASE_URL fails at boot
	// rather than on the first request.
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err = pool.Ping(pingCtx)
	cancel()
	if err != nil {
		return err
	}

	var files *storage.Store
	if cfg.S3Bucket != "" {
		files, err = storage.NewStore(ctx, storage.Options{
			Region:         cfg.AWSRegion,
			Bucket:         cfg.S3Bucket,
			Endpoint:       cfg.S3Endpoint,
			PublicEndpoint: cfg.S3PublicEndpoint,
		})
		if err != nil {
			return err
		}
	} else {
		log.Warn("S3_BUCKET not set, attachment upload/download will fail")
	}

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           httpapi.NewServer(pool, files, log).Router(),
		ReadHeaderTimeout: 5 * time.Second,
		// Generous enough for a proxied PDF upload over a slow connection.
		ReadTimeout:  60 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", srv.Addr)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}
	if err := <-errCh; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
