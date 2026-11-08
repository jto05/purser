// Unit tests for the list query builder. They inspect the generated SQL
// and need no database.

package store

import (
	"reflect"
	"strings"
	"testing"

	"transitlog/backend/internal/domain"
)

// TestEscapeLike checks that %, _ and \ in search text are escaped so they
// match literally.
func TestEscapeLike(t *testing.T) {
	cases := map[string]string{
		"birch":   "birch",
		"50%":     `50\%`,
		"A_B":     `A\_B`,
		`C:\path`: `C:\\path`,
	}
	for in, want := range cases {
		if got := escapeLike(in); got != want {
			t.Errorf("escapeLike(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestBuildListQueryDefaults checks the query for an empty request: no
// WHERE, sorted by eta with ties broken by id, first page of 50.
func TestBuildListQueryDefaults(t *testing.T) {
	list, count, args, err := buildListQuery(ListParams{Page: 1, PageSize: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 0 {
		t.Errorf("args = %v, want none", args)
	}
	if !strings.Contains(list, "ORDER BY eta ASC NULLS LAST, id ASC LIMIT 50 OFFSET 0") {
		t.Errorf("unexpected list SQL: %s", list)
	}
	if strings.Contains(count, "WHERE") {
		t.Errorf("count SQL should have no WHERE: %s", count)
	}
}

// TestBuildListQueryUnknownSort checks that a sort key outside the
// allowlist is rejected rather than interpolated into SQL.
func TestBuildListQueryUnknownSort(t *testing.T) {
	_, _, _, err := buildListQuery(ListParams{Sort: "price; DROP TABLE shipments"})
	if err == nil {
		t.Fatal("expected error for unknown sort key")
	}
}

// TestBuildListQueryFiltersAreDeterministic checks that identical params
// always yield identical SQL and args despite Go's random map order, and
// that filters, search, date bounds, sort and paging land in the right
// clauses.
func TestBuildListQueryFiltersAreDeterministic(t *testing.T) {
	p := ListParams{
		Sort:  "price",
		Desc:  true,
		Query: "50%",
		Filters: map[string][]string{
			"status": {"ordered", "in_transit"},
			"mill":   {"Example Mill A"},
		},
		ETAFrom:  domain.Date{Valid: true},
		Page:     3,
		PageSize: 10,
	}
	first, _, firstArgs, err := buildListQuery(p)
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		again, _, againArgs, _ := buildListQuery(p)
		if again != first || !reflect.DeepEqual(againArgs, firstArgs) {
			t.Fatal("same params produced different SQL or args")
		}
	}

	// Filter keys are applied in sorted order: mill, then status.
	wantWhere := "WHERE lower(mill) = ANY($1) AND status = ANY($2) AND " +
		"id IN (SELECT id FROM shipments WHERE " + searchExpr + " ILIKE $3 " +
		"UNION SELECT shipment_id FROM packages WHERE " + packageSearchExpr + " ILIKE $3) AND eta >= $4"
	if !strings.Contains(first, wantWhere) {
		t.Errorf("list SQL missing expected WHERE.\n got: %s\nwant: %s", first, wantWhere)
	}
	if !strings.Contains(first, "ORDER BY price DESC NULLS LAST, id ASC LIMIT 10 OFFSET 20") {
		t.Errorf("unexpected ORDER/LIMIT: %s", first)
	}
	if got := firstArgs[0]; !reflect.DeepEqual(got, []string{"example mill a"}) {
		t.Errorf("mill arg not lowercased: %v", got)
	}
	if got := firstArgs[2]; got != `%50\%%` {
		t.Errorf("search arg = %v, want escaped pattern", got)
	}
}

// TestBuildListQueryNoLimitForExport checks that PageSize 0 (used by the
// CSV export) produces no LIMIT.
func TestBuildListQueryNoLimitForExport(t *testing.T) {
	list, _, _, err := buildListQuery(ListParams{PageSize: 0})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(list, "LIMIT") {
		t.Errorf("export query should not paginate: %s", list)
	}
}
