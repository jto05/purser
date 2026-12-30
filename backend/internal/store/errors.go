// Errors the store returns to callers, and the translation of Postgres
// constraint violations into them.

package store

import (
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"transitlog/backend/internal/domain"
)

var (
	// ErrNotFound means no shipment matched the given id.
	ErrNotFound = errors.New("shipment not found")
	// ErrDuplicateContainer means another shipment already has this
	// container_number.
	ErrDuplicateContainer = errors.New("a shipment with this container_number already exists")
	// ErrPackageNotFound means no pack matched the given id.
	ErrPackageNotFound = errors.New("package not found")
	// ErrDuplicatePack means the container already has a pack with this
	// pack_number.
	ErrDuplicatePack = errors.New("this container already has a pack with that pack_number")
	// ErrStale means the row changed since the client read it (optimistic
	// concurrency check on updated_at failed).
	ErrStale = errors.New("shipment was modified by someone else; reload and retry")
	// ErrStalePackage is ErrStale for a pack.
	ErrStalePackage = errors.New("package was modified by someone else; reload and retry")
	// ErrDocumentNotFound means no document matched the given id.
	ErrDocumentNotFound = errors.New("document not found")
	// ErrLinkNotFound means the document isn't linked to that shipment.
	ErrLinkNotFound = errors.New("document is not linked to this shipment")
)

// PacksSoldError means some packs already carry a different customer PO, so
// assigning a new one would silently take them from that customer.
type PacksSoldError struct {
	PackageIDs []uuid.UUID
}

// Error says how many packs conflict and how to reassign them on purpose.
func (e *PacksSoldError) Error() string {
	return fmt.Sprintf("%d of these packs already have a different customer PO; clear it first to reassign them", len(e.PackageIDs))
}

// Postgres SQLSTATE codes we translate into domain errors.
const (
	pgUniqueViolation     = "23505"
	pgCheckViolation      = "23514"
	pgNotNull             = "23502"
	pgForeignKeyViolation = "23503"
	pgNumericOutOfRange   = "22003"
)

// translate turns constraint violations the database caught into errors the
// HTTP layer can map to 4xx responses. Everything else passes through as-is
// and becomes a 500.
func translate(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch pgErr.Code {
	case pgUniqueViolation:
		switch pgErr.ConstraintName {
		case "shipments_container_number_key":
			return ErrDuplicateContainer
		case "packages_shipment_id_pack_number_key":
			return ErrDuplicatePack
		}
	case pgForeignKeyViolation:
		// The FKs a client can break: a pack or a document link pointing at
		// a shipment that doesn't exist, or a link to a missing document.
		switch pgErr.ConstraintName {
		case "packages_shipment_id_fkey", "document_shipments_shipment_id_fkey":
			return ErrNotFound
		case "document_shipments_document_id_fkey":
			return ErrDocumentNotFound
		}
	case pgCheckViolation, pgNotNull:
		return &domain.ValidationError{Msg: "violates constraint " + pgErr.ConstraintName}
	case pgNumericOutOfRange:
		return &domain.ValidationError{Msg: "a numeric value is too large"}
	}
	return err
}
