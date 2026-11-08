// Errors the store returns to callers, and the translation of Postgres
// constraint violations into them.

package store

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"

	"transitlog/backend/internal/domain"
)

var (
	// ErrNotFound means no shipment matched the given id.
	ErrNotFound = errors.New("shipment not found")
	// ErrDuplicateContainer means another shipment already has this
	// container_number.
	ErrDuplicateContainer = errors.New("a shipment with this container_number already exists")
	// ErrStale means the row changed since the client read it (optimistic
	// concurrency check on updated_at failed).
	ErrStale = errors.New("shipment was modified by someone else; reload and retry")
)

// Postgres SQLSTATE codes we translate into domain errors.
const (
	pgUniqueViolation = "23505"
	pgCheckViolation  = "23514"
	pgNotNull         = "23502"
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
		if pgErr.ConstraintName == "shipments_container_number_key" {
			return ErrDuplicateContainer
		}
	case pgCheckViolation, pgNotNull:
		return &domain.ValidationError{Msg: "violates constraint " + pgErr.ConstraintName}
	}
	return err
}
