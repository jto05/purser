// Integration test tying the Go search predicate to the database index.
// Skipped unless TEST_DATABASE_URL is set.

package store

import (
	"context"
	"strings"
	"testing"

	"transitlog/backend/internal/testdb"
)

// TestSearchUsesTrigramIndex guards the contract between searchExpr /
// packageSearchExpr and the idx_shipments_search / idx_packages_search
// expressions in database/migrations: if they drift apart, search silently
// degrades to a sequential scan.
func TestSearchUsesTrigramIndex(t *testing.T) {
	pool := testdb.New(t, "store_test")
	listSQL, _, args, err := buildListQuery(ListParams{Query: "birch", PageSize: 50})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	// With an empty table the planner would always pick a seq scan; forbid
	// it so the plan shows whether the index is *usable* for this predicate.
	if _, err := conn.Exec(ctx, "SET enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	rows, err := conn.Query(ctx, "EXPLAIN "+listSQL, args...)
	if err != nil {
		t.Fatal(err)
	}
	var plan strings.Builder
	for rows.Next() {
		var line string
		_ = rows.Scan(&line)
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, idx := range []string{"idx_shipments_search", "idx_packages_search"} {
		if !strings.Contains(plan.String(), idx) {
			t.Errorf("search predicate does not use %s:\n%s", idx, plan.String())
		}
	}
}
