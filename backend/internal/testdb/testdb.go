// Package testdb gives integration tests an isolated, freshly migrated
// Postgres schema. Tests are skipped unless TEST_DATABASE_URL is set.
//
// Each caller gets its own schema (dropped and recreated per run), so tests
// can point at the normal dev database without touching its data, and
// packages running in parallel don't collide.
package testdb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// New returns a pool whose search_path is a fresh schema named schema, with
// every database/migrations/*.up.sql applied. Use Truncate between tests.
func New(t *testing.T, schema string) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping integration test")
	}
	ctx := context.Background()

	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer admin.Close(ctx)
	ensureExtensions(t, ctx, admin)
	ident := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "DROP SCHEMA IF EXISTS "+ident+" CASCADE; CREATE SCHEMA "+ident); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	// public stays on the path so extensions installed there (pg_trgm,
	// pgcrypto) resolve.
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	t.Cleanup(pool.Close)

	for _, path := range migrationFiles(t) {
		sql, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		if _, err := pool.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("apply %s: %v", filepath.Base(path), err)
		}
	}
	return pool
}

// extensions are the ones the migrations need. Extensions are database-wide,
// so they must live in public: if a migration created one while a test
// schema was first on search_path, it would land in that schema, become
// invisible to every other test schema, and be dropped with it.
var extensions = []string{"pg_trgm", "pgcrypto"}

// ensureExtensions installs (or moves) every extension into public before
// any migration runs. Test packages run in parallel, so an advisory lock
// serializes this.
func ensureExtensions(t *testing.T, ctx context.Context, admin *pgx.Conn) {
	t.Helper()
	const lockKey = 7_410_530 // arbitrary, unique to this helper
	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		t.Fatalf("advisory lock: %v", err)
	}
	defer admin.Exec(ctx, "SELECT pg_advisory_unlock($1)", lockKey) //nolint:errcheck

	for _, ext := range extensions {
		var current string
		err := admin.QueryRow(ctx, `
			SELECT n.nspname FROM pg_extension e
			JOIN pg_namespace n ON n.oid = e.extnamespace
			WHERE e.extname = $1`, ext).Scan(&current)
		ident := pgx.Identifier{ext}.Sanitize()
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			_, err = admin.Exec(ctx, "CREATE EXTENSION "+ident+" SCHEMA public")
		case err == nil && current != "public":
			_, err = admin.Exec(ctx, "ALTER EXTENSION "+ident+" SET SCHEMA public")
		}
		if err != nil {
			t.Fatalf("extension %s: %v", ext, err)
		}
	}
}

// Truncate empties every table, for a clean slate between tests.
func Truncate(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		"TRUNCATE shipments, attachments, sessions, users CASCADE"); err != nil {
		t.Fatalf("truncate: %v", err)
	}
}

// migrationFiles returns every *.up.sql in database/migrations in version
// order. The directory is found relative to this source file, so tests
// work no matter which directory they run from.
func migrationFiles(t *testing.T) []string {
	t.Helper()
	_, here, _, _ := runtime.Caller(0)
	dir := filepath.Join(filepath.Dir(here), "..", "..", "..", "database", "migrations")
	files, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations found in %s", dir)
	}
	sort.Strings(files)
	return files
}
