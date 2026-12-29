// Command api is the TransitLog HTTP server. It loads configuration from
// the environment, connects to Postgres (and S3 when configured), serves
// the JSON API defined in internal/httpapi, and shuts down gracefully on
// SIGINT/SIGTERM.
//
// "api healthcheck" instead probes the running server's /healthz and exits
// 0 or 1. The container image has no shell or curl, so Docker's
// HEALTHCHECK runs the binary itself.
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
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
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

	// Stays a nil interface (not a nil *storage.Store) without S3, so the
	// document handlers can tell storage isn't configured.
	var files httpapi.FileStore
	if cfg.S3Bucket != "" {
		st, err := storage.NewStore(ctx, storage.Options{
			Region:         cfg.AWSRegion,
			Bucket:         cfg.S3Bucket,
			Endpoint:       cfg.S3Endpoint,
			PublicEndpoint: cfg.S3PublicEndpoint,
		})
		if err != nil {
			return err
		}
		files = st
	} else {
		log.Warn("S3_BUCKET not set: document upload, download and delete will answer 503")
	}

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           httpapi.NewServer(pool, files, log).Router(),
		ReadHeaderTimeout: 5 * time.Second,
		// Generous enough for a proxied PDF upload over a slow connection.
		ReadTimeout: 60 * time.Second,
		// Counts from the end of the request headers, so it has to cover
		// that upload plus the time to save it.
		WriteTimeout: 95 * time.Second,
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

// healthcheck GETs /healthz on the local server (PORT, default 8080) and
// returns the process exit code: 0 if it answered 200, 1 otherwise.
func healthcheck() int {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	client := http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
