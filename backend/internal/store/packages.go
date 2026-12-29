// Pack queries: list a container's packs, create one or many identical
// packs, get, replace (optionally moving to another container), delete.

package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"transitlog/backend/internal/domain"
)

// querier is what both *pgxpool.Pool and pgx.Tx provide, so the same insert
// code runs standalone or inside a larger transaction.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// packageColumns and scanPackage are the single place the packages column
// order is written down.
const packageColumns = `id, shipment_id, pack_number, product, grade, surface,
	width_mm, length_mm, thickness_mm, quantity, volume_m3, weight_kg,
	customer_po_number, created_at, updated_at`

// scanPackage reads one row selected with packageColumns into a Package and
// derives Purchased from the PO.
func scanPackage(row pgx.Row) (domain.Package, error) {
	var p domain.Package
	err := row.Scan(
		&p.ID, &p.ShipmentID, &p.PackNumber, &p.Product, &p.Grade, &p.Surface,
		&p.WidthMM, &p.LengthMM, &p.ThicknessMM, &p.Quantity, &p.VolumeM3, &p.WeightKg,
		&p.CustomerPONumber, &p.CreatedAt, &p.UpdatedAt,
	)
	p.Purchased = p.CustomerPONumber != nil
	return p, err
}

// packageInputArgs returns PackageInput fields in the column order used by
// the INSERT and UPDATE statements below.
func packageInputArgs(in domain.PackageInput) []any {
	return []any{
		in.PackNumber, in.Product, in.Grade, in.Surface,
		in.WidthMM, in.LengthMM, in.ThicknessMM, in.Quantity, in.VolumeM3, in.WeightKg,
		in.CustomerPONumber,
	}
}

// Packages runs the queries on the packages table.
type Packages struct {
	db *pgxpool.Pool
}

// NewPackages returns a Packages that queries through db.
func NewPackages(db *pgxpool.Pool) *Packages {
	return &Packages{db: db}
}

// List returns the packs in shipment shipmentID, oldest first, or
// ErrNotFound if the shipment doesn't exist.
func (s *Packages) List(ctx context.Context, shipmentID uuid.UUID) ([]domain.Package, error) {
	var exists bool
	if err := s.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM shipments WHERE id = $1)`, shipmentID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("check shipment: %w", err)
	}
	if !exists {
		return nil, ErrNotFound
	}
	return collectPackages(s.db.Query(ctx,
		`SELECT `+packageColumns+` FROM packages WHERE shipment_id = $1
		 ORDER BY created_at, pack_number NULLS LAST, id`, shipmentID))
}

// Create inserts count identical packs into shipment shipmentID and returns
// them. in must already be Normalize()d. An unknown shipment is
// ErrNotFound; a pack number already used in that container is
// ErrDuplicatePack.
func (s *Packages) Create(ctx context.Context, shipmentID uuid.UUID, in domain.PackageInput, count int) ([]domain.Package, error) {
	return createPackages(ctx, s.db, shipmentID, in, count)
}

// createPackages is Create on any querier, so it can also run inside the
// transaction that creates a container together with its packs.
func createPackages(ctx context.Context, q querier, shipmentID uuid.UUID, in domain.PackageInput, count int) ([]domain.Package, error) {
	args := append([]any{shipmentID}, packageInputArgs(in)...)
	args = append(args, count)
	pkgs, err := collectPackages(q.Query(ctx, `
		INSERT INTO packages (
			shipment_id, pack_number, product, grade, surface,
			width_mm, length_mm, thickness_mm, quantity, volume_m3, weight_kg,
			customer_po_number
		)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12
		FROM generate_series(1, $13::int)
		RETURNING `+packageColumns, args...))
	if err != nil {
		return nil, translate(err)
	}
	return pkgs, nil
}

// Get returns the pack with the given id, or ErrPackageNotFound.
func (s *Packages) Get(ctx context.Context, id uuid.UUID) (domain.Package, error) {
	p, err := scanPackage(s.db.QueryRow(ctx,
		`SELECT `+packageColumns+` FROM packages WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Package{}, ErrPackageNotFound
	}
	if err != nil {
		return domain.Package{}, fmt.Errorf("get package: %w", err)
	}
	return p, nil
}

// Update replaces every editable field of pack id and puts it in shipment
// shipmentID (which moves it if that differs from its current container).
// in must already be Normalize()d. The update only applies while the row's
// updated_at still equals ifUnmodifiedSince; otherwise it is ErrStalePackage.
func (s *Packages) Update(ctx context.Context, id, shipmentID uuid.UUID, in domain.PackageInput, ifUnmodifiedSince time.Time) (domain.Package, error) {
	args := append([]any{shipmentID}, packageInputArgs(in)...)
	args = append(args, id, ifUnmodifiedSince)
	p, err := scanPackage(s.db.QueryRow(ctx, `
		UPDATE packages SET
			shipment_id = $1, pack_number = $2, product = $3, grade = $4, surface = $5,
			width_mm = $6, length_mm = $7, thickness_mm = $8, quantity = $9,
			volume_m3 = $10, weight_kg = $11, customer_po_number = $12
		WHERE id = $13 AND updated_at = $14
		RETURNING `+packageColumns, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		// Either the pack doesn't exist or it changed since it was read.
		if _, err := s.Get(ctx, id); err != nil {
			return domain.Package{}, err
		}
		return domain.Package{}, ErrStalePackage
	}
	if err != nil {
		return domain.Package{}, translate(err)
	}
	return p, nil
}

// Delete removes the pack with the given id, or returns ErrPackageNotFound.
func (s *Packages) Delete(ctx context.Context, id uuid.UUID) error {
	cmd, err := s.db.Exec(ctx, `DELETE FROM packages WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete package: %w", err)
	}
	if cmd.RowsAffected() == 0 {
		return ErrPackageNotFound
	}
	return nil
}

// collectPackages scans every row of a packageColumns query. It takes
// Query's two results directly so callers can pass the call through.
func collectPackages(rows pgx.Rows, err error) ([]domain.Package, error) {
	if err != nil {
		return nil, err
	}
	pkgs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (domain.Package, error) {
		return scanPackage(r)
	})
	if err != nil {
		return nil, err
	}
	if pkgs == nil {
		pkgs = []domain.Package{}
	}
	return pkgs, nil
}

// AssignPO sets customer_po_number on every pack in ids (nil clears it,
// marking the packs available again) and returns how many changed. It is
// all-or-nothing: nothing is updated if any id doesn't exist
// (ErrPackageNotFound) or, when po is set, if any pack already has a
// different PO (*PacksSoldError).
func (s *Packages) AssignPO(ctx context.Context, ids []uuid.UUID, po *string) (int64, error) {
	unique := make([]uuid.UUID, 0, len(ids))
	seen := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	// Locking the rows makes a concurrent sale of the same packs wait and
	// then see this PO; the fixed order keeps the two from deadlocking.
	pkgs, err := collectPackages(tx.Query(ctx,
		`SELECT `+packageColumns+` FROM packages WHERE id = ANY($1) ORDER BY id FOR UPDATE`, unique))
	if err != nil {
		return 0, fmt.Errorf("lock packages: %w", err)
	}
	if len(pkgs) != len(unique) {
		return 0, ErrPackageNotFound
	}
	if po != nil {
		var sold []uuid.UUID
		for _, p := range pkgs {
			if p.CustomerPONumber != nil && *p.CustomerPONumber != *po {
				sold = append(sold, p.ID)
			}
		}
		if len(sold) > 0 {
			return 0, &PacksSoldError{PackageIDs: sold}
		}
	}

	cmd, err := tx.Exec(ctx,
		`UPDATE packages SET customer_po_number = $2 WHERE id = ANY($1)`, unique, po)
	if err != nil {
		return 0, fmt.Errorf("assign po: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}
	return cmd.RowsAffected(), nil
}
