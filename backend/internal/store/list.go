// The dynamic part of the list, search and export query: allowlists of
// sortable and filterable columns, ListParams, and the builder that turns
// them into parameterized SQL.

package store

import (
	"fmt"
	"sort"
	"strings"

	"transitlog/backend/internal/domain"
)

// sortableColumns is the allowlist guarding the dynamic ORDER BY clause.
// This is the actual SQL-injection defense for the list endpoint: user input
// never reaches the query as anything but a value bound via a placeholder,
// and column identifiers are only ever looked up through this map.
var sortableColumns = map[string]string{
	"bol_number":   "bol_number",
	"item_product": "item_product",
	"mill":         "mill",
	"price":        "price",
	"destination":  "destination",
	"order_date":   "order_date",
	"eta":          "eta",
	"status":       "status",
	"created_at":   "created_at",
	"updated_at":   "updated_at",
}

type filterColumn struct {
	col string
	// foldCase compares case-insensitively. Used for free-text columns, where
	// "Long Beach, CA" and "long beach, ca" are the same place; enum columns
	// compare exactly so their btree indexes stay usable.
	foldCase bool
}

// filterableColumns is the equivalent allowlist for equality filters in WHERE.
var filterableColumns = map[string]filterColumn{
	"status":           {col: "status"},
	"fulfillment_type": {col: "fulfillment_type"},
	"mill":             {col: "mill", foldCase: true},
	"destination":      {col: "destination", foldCase: true},
	"warehouse_name":   {col: "warehouse_name", foldCase: true},
}

// FilterKeys returns the API filter parameter names, sorted.
func FilterKeys() []string {
	keys := make([]string, 0, len(filterableColumns))
	for k := range filterableColumns {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ValidSortKey reports whether key may be used as ListParams.Sort.
func ValidSortKey(key string) bool {
	_, ok := sortableColumns[key]
	return ok
}

// searchExpr must match the idx_shipments_search index expression in
// database/migrations exactly — otherwise Postgres can't use the trigram
// index and falls back to a sequential scan.
const searchExpr = `(bol_number || ' ' || item_product || ' ' || mill || ' ' || destination || ' ' || ` +
	`notes || ' ' || coalesce(customer_po_number, ''))`

// ListParams is a validated list/search request.
type ListParams struct {
	Sort    string // API sort key; must satisfy ValidSortKey (default "eta")
	Desc    bool
	Filters map[string][]string // API filter key -> accepted values (OR'd)
	Query   string              // free-text search

	ETAFrom, ETATo             domain.Date // inclusive bounds; zero value = unbounded
	OrderDateFrom, OrderDateTo domain.Date

	Page     int // 1-based
	PageSize int // 0 = no limit (CSV export)
}

// buildWhere returns the WHERE clause (or "") and its placeholder args.
func buildWhere(p ListParams) (string, []any) {
	var (
		clauses []string
		args    []any
	)
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}

	// Iterate in a fixed order so the same request always produces the same
	// SQL text (stable plans, readable logs, deterministic tests).
	for _, key := range FilterKeys() {
		values := p.Filters[key]
		if len(values) == 0 {
			continue
		}
		fc := filterableColumns[key]
		if fc.foldCase {
			lowered := make([]string, len(values))
			for i, v := range values {
				lowered[i] = strings.ToLower(v)
			}
			clauses = append(clauses, fmt.Sprintf("lower(%s) = ANY(%s)", fc.col, arg(lowered)))
		} else {
			clauses = append(clauses, fmt.Sprintf("%s = ANY(%s)", fc.col, arg(values)))
		}
	}

	if p.Query != "" {
		clauses = append(clauses, fmt.Sprintf("%s ILIKE %s", searchExpr, arg("%"+escapeLike(p.Query)+"%")))
	}

	dateRange := func(col string, from, to domain.Date) {
		if from.Valid {
			clauses = append(clauses, fmt.Sprintf("%s >= %s", col, arg(from)))
		}
		if to.Valid {
			clauses = append(clauses, fmt.Sprintf("%s <= %s", col, arg(to)))
		}
	}
	dateRange("eta", p.ETAFrom, p.ETATo)
	dateRange("order_date", p.OrderDateFrom, p.OrderDateTo)

	if len(clauses) == 0 {
		return "", args
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

// buildListQuery returns the page query and the matching count query (which
// shares the same WHERE args).
func buildListQuery(p ListParams) (listSQL, countSQL string, args []any, err error) {
	sortKey := p.Sort
	if sortKey == "" {
		sortKey = "eta"
	}
	sortCol, ok := sortableColumns[sortKey]
	if !ok {
		return "", "", nil, fmt.Errorf("unknown sort field %q", sortKey)
	}
	dir := "ASC"
	if p.Desc {
		dir = "DESC"
	}

	where, args := buildWhere(p)
	countSQL = "SELECT count(*) FROM shipments " + where

	// id breaks ties so pages never repeat or skip rows when many shipments
	// share an eta/status; NULLS LAST keeps undated rows out of the way in
	// both directions.
	listSQL = fmt.Sprintf("SELECT %s FROM shipments %s ORDER BY %s %s NULLS LAST, id ASC",
		shipmentColumns, where, sortCol, dir)
	if p.PageSize > 0 {
		page := max(p.Page, 1)
		listSQL += fmt.Sprintf(" LIMIT %d OFFSET %d", p.PageSize, (page-1)*p.PageSize)
	}
	return listSQL, countSQL, args, nil
}

// escapeLike makes LIKE metacharacters in user input match literally, so a
// search for "50%" or "A_B" isn't treated as a wildcard pattern.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
