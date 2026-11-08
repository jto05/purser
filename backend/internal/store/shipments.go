// Package store owns every SQL query the API runs. Handlers in httpapi only
// parse, validate and encode; they never see SQL or pgx error types.
//
// This file holds the shipment queries: list, stream, get, create, update,
// delete, and distinct values for typeahead.
package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"transitlog/backend/internal/domain"
)

// shipmentColumns and scanShipment are the single place the shipments column
// order is written down; every SELECT/RETURNING uses both together. The two
// subqueries compute package_count and purchased_count from packages.
const shipmentColumns = `id, container_number, bol_number, mill, price, price_currency, destination,
	order_date, eta, status, fulfillment_type, warehouse_name, notes,
	gross_weight_kg, cbm,
	(SELECT count(*) FROM packages p WHERE p.shipment_id = shipments.id),
	(SELECT count(*) FROM packages p WHERE p.shipment_id = shipments.id AND p.customer_po_number IS NOT NULL),
	created_at, updated_at`

// scanShipment reads one row selected with shipmentColumns into a Shipment.
func scanShipment(row pgx.Row) (domain.Shipment, error) {
	var sh domain.Shipment
	err := row.Scan(
		&sh.ID, &sh.ContainerNumber, &sh.BolNumber, &sh.Mill, &sh.Price, &sh.PriceCurrency,
		&sh.Destination, &sh.OrderDate, &sh.ETA, &sh.Status, &sh.FulfillmentType,
		&sh.WarehouseName, &sh.Notes, &sh.GrossWeightKg, &sh.CBM,
		&sh.PackageCount, &sh.PurchasedCount, &sh.CreatedAt, &sh.UpdatedAt,
	)
	return sh, err
}

// inputArgs returns ShipmentInput fields in the column order used by the
// INSERT and UPDATE statements below ($1..$14).
func inputArgs(in domain.ShipmentInput) []any {
	return []any{
		in.ContainerNumber, in.BolNumber, in.Mill, in.Price, in.PriceCurrency, in.Destination,
		in.OrderDate, in.ETA, in.Status, in.FulfillmentType, in.WarehouseName, in.Notes,
		in.GrossWeightKg, in.CBM,
	}
}

// Shipments runs the queries on the shipments table.
type Shipments struct {
	db *pgxpool.Pool
}

// NewShipments returns a Shipments that queries through db.
func NewShipments(db *pgxpool.Pool) *Shipments {
	return &Shipments{db: db}
}

// ListResult is one page of shipments plus the total match count, so a
// client can render pagination controls.
type ListResult struct {
	Items    []domain.Shipment `json:"items"`
	Total    int64             `json:"total"`
	Page     int               `json:"page"`
	PageSize int               `json:"page_size"`
}

// List returns one page of shipments matching p, plus the total number of
// matches. An unknown sort key is a ValidationError.
func (s *Shipments) List(ctx context.Context, p ListParams) (ListResult, error) {
	listSQL, countSQL, args, err := buildListQuery(p)
	if err != nil {
		return ListResult{}, &domain.ValidationError{Msg: err.Error()}
	}

	res := ListResult{Items: []domain.Shipment{}, Page: max(p.Page, 1), PageSize: p.PageSize}
	if err := s.db.QueryRow(ctx, countSQL, args...).Scan(&res.Total); err != nil {
		return ListResult{}, fmt.Errorf("count shipments: %w", err)
	}

	err = s.each(ctx, listSQL, args, func(sh domain.Shipment) error {
		res.Items = append(res.Items, sh)
		return nil
	})
	return res, err
}

// Each streams every shipment matching p (ignoring pagination) to fn, for
// exports that shouldn't hold the whole result in memory.
func (s *Shipments) Each(ctx context.Context, p ListParams, fn func(domain.Shipment) error) error {
	p.PageSize = 0
	listSQL, _, args, err := buildListQuery(p)
	if err != nil {
		return &domain.ValidationError{Msg: err.Error()}
	}
	return s.each(ctx, listSQL, args, fn)
}

// each runs query and calls fn for every row, stopping at the first error
// from fn or from the database.
func (s *Shipments) each(ctx context.Context, query string, args []any, fn func(domain.Shipment) error) error {
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("list shipments: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		sh, err := scanShipment(rows)
		if err != nil {
			return fmt.Errorf("scan shipment: %w", err)
		}
		if err := fn(sh); err != nil {
			return err
		}
	}
	// Without this, an error partway through iteration (e.g. a dropped
	// connection) would silently return a truncated list.
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list shipments: %w", err)
	}
	return nil
}

// Get returns the shipment with the given id, or ErrNotFound.
func (s *Shipments) Get(ctx context.Context, id uuid.UUID) (domain.Shipment, error) {
	sh, err := scanShipment(s.db.QueryRow(ctx,
		`SELECT `+shipmentColumns+` FROM shipments WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Shipment{}, ErrNotFound
	}
	if err != nil {
		return domain.Shipment{}, fmt.Errorf("get shipment: %w", err)
	}
	return sh, nil
}

// Create inserts a shipment. in must already be Normalize()d.
func (s *Shipments) Create(ctx context.Context, in domain.ShipmentInput) (domain.Shipment, error) {
	sh, err := scanShipment(s.db.QueryRow(ctx, `
		INSERT INTO shipments (
			container_number, bol_number, mill, price, price_currency, destination,
			order_date, eta, status, fulfillment_type, warehouse_name, notes,
			gross_weight_kg, cbm
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING `+shipmentColumns,
		inputArgs(in)...,
	))
	if err != nil {
		return domain.Shipment{}, translate(err)
	}
	return sh, nil
}

// Update replaces every editable field of shipment id. in must already be
// Normalize()d. If ifUnmodifiedSince is non-nil, the update only applies when
// the row's updated_at still equals it; otherwise ErrStale is returned.
// updated_at itself is maintained by the shipments_set_updated_at trigger.
func (s *Shipments) Update(ctx context.Context, id uuid.UUID, in domain.ShipmentInput, ifUnmodifiedSince *time.Time) (domain.Shipment, error) {
	args := append(inputArgs(in), id, ifUnmodifiedSince)
	sh, err := scanShipment(s.db.QueryRow(ctx, `
		UPDATE shipments SET
			container_number = $1, bol_number = $2, mill = $3, price = $4, price_currency = $5,
			destination = $6, order_date = $7, eta = $8, status = $9, fulfillment_type = $10,
			warehouse_name = $11, notes = $12, gross_weight_kg = $13, cbm = $14
		WHERE id = $15 AND ($16::timestamptz IS NULL OR updated_at = $16)
		RETURNING `+shipmentColumns,
		args...,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		// Either the row doesn't exist or the concurrency check failed —
		// tell them apart so the client knows whether to reload or give up.
		if ifUnmodifiedSince != nil {
			if _, getErr := s.Get(ctx, id); getErr == nil {
				return domain.Shipment{}, ErrStale
			}
		}
		return domain.Shipment{}, ErrNotFound
	}
	if err != nil {
		return domain.Shipment{}, translate(err)
	}
	return sh, nil
}

// Delete removes the shipment with the given id, or returns ErrNotFound.
// Its package and attachment rows are removed by ON DELETE CASCADE; the S3
// objects attachments point to are not.
func (s *Shipments) Delete(ctx context.Context, id uuid.UUID) error {
	cmd, err := s.db.Exec(ctx, `DELETE FROM shipments WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete shipment: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// distinctColumns are the columns DistinctValues may read. Callers pass a
// fixed key; it is never interpolated into SQL unless found here.
var distinctColumns = map[string]string{
	"mill":           "mill",
	"destination":    "destination",
	"warehouse_name": "warehouse_name",
}

// DistinctValues backs the typeahead endpoints: up to 100 distinct non-empty
// values currently used in the given column, alphabetically.
func (s *Shipments) DistinctValues(ctx context.Context, key string) ([]string, error) {
	col, ok := distinctColumns[key]
	if !ok {
		return nil, fmt.Errorf("unknown distinct column %q", key)
	}
	rows, err := s.db.Query(ctx, fmt.Sprintf(`
		SELECT DISTINCT %[1]s FROM shipments
		WHERE %[1]s IS NOT NULL AND %[1]s <> ''
		ORDER BY %[1]s LIMIT 100`, col))
	if err != nil {
		return nil, fmt.Errorf("distinct %s: %w", col, err)
	}
	values, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("distinct %s: %w", col, err)
	}
	return values, nil
}

// PackLine is one line of a packing list: Count identical packs.
type PackLine struct {
	domain.PackageInput
	Count int
}

// CreateWithPackages inserts a shipment and all of its packs in one
// transaction, so a packing list is either recorded completely or not at
// all. in and every line must already be Normalize()d. The returned
// shipment's counts include the new packs.
func (s *Shipments) CreateWithPackages(ctx context.Context, in domain.ShipmentInput, lines []PackLine) (domain.Shipment, []domain.Package, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return domain.Shipment{}, nil, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	sh, err := scanShipment(tx.QueryRow(ctx, `
		INSERT INTO shipments (
			container_number, bol_number, mill, price, price_currency, destination,
			order_date, eta, status, fulfillment_type, warehouse_name, notes,
			gross_weight_kg, cbm
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING `+shipmentColumns,
		inputArgs(in)...,
	))
	if err != nil {
		return domain.Shipment{}, nil, translate(err)
	}

	pkgs := []domain.Package{}
	for _, line := range lines {
		created, err := createPackages(ctx, tx, sh.ID, line.PackageInput, line.Count)
		if err != nil {
			return domain.Shipment{}, nil, err
		}
		pkgs = append(pkgs, created...)
	}

	// Re-read so package_count/purchased_count reflect the inserted packs.
	sh, err = scanShipment(tx.QueryRow(ctx, `SELECT `+shipmentColumns+` FROM shipments WHERE id = $1`, sh.ID))
	if err != nil {
		return domain.Shipment{}, nil, fmt.Errorf("reload shipment: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Shipment{}, nil, fmt.Errorf("commit: %w", err)
	}
	return sh, pkgs, nil
}

// BOLUpdate is a change applied to every container on one BoL. Nil fields
// are left alone; SetETA with a zero ETA clears it.
type BOLUpdate struct {
	Status *domain.Status
	SetETA bool
	ETA    domain.Date
}

// UpdateByBOL applies u to every shipment with the given bol_number in one
// statement and returns how many changed, or ErrNotFound if none match.
func (s *Shipments) UpdateByBOL(ctx context.Context, bolNumber string, u BOLUpdate) (int64, error) {
	// Fixed fragments only; values are always placeholders.
	sets := []string{}
	args := []any{bolNumber}
	if u.Status != nil {
		args = append(args, *u.Status)
		sets = append(sets, fmt.Sprintf("status = $%d", len(args)))
	}
	if u.SetETA {
		args = append(args, u.ETA)
		sets = append(sets, fmt.Sprintf("eta = $%d", len(args)))
	}
	if len(sets) == 0 {
		return 0, &domain.ValidationError{Msg: "nothing to update"}
	}
	cmd, err := s.db.Exec(ctx,
		"UPDATE shipments SET "+strings.Join(sets, ", ")+" WHERE bol_number = $1", args...)
	if err != nil {
		return 0, translate(err)
	}
	if cmd.RowsAffected() == 0 {
		return 0, ErrNotFound
	}
	return cmd.RowsAffected(), nil
}
