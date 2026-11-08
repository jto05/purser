// This file defines Date, a nullable calendar date that travels as
// "YYYY-MM-DD" in JSON and maps to a Postgres `date` column.

package domain

import (
	"database/sql/driver"
	"fmt"
	"time"
)

const dateLayout = "2006-01-02"

// Date is a nullable calendar date (no time-of-day, no timezone), matching
// Postgres's `date` columns and the plain "YYYY-MM-DD" strings a date
// picker or a human sends. encoding/json's built-in time.Time handling
// requires full RFC3339, which rejects bare dates — that's what this type
// fixes.
type Date struct {
	Time  time.Time
	Valid bool
}

// MarshalJSON encodes d as "YYYY-MM-DD", or as null when d is not Valid.
func (d Date) MarshalJSON() ([]byte, error) {
	if !d.Valid {
		return []byte("null"), nil
	}
	return []byte(`"` + d.Time.Format(dateLayout) + `"`), nil
}

// UnmarshalJSON accepts a "YYYY-MM-DD" string; null and "" both decode to
// a null Date. Any other format, including full RFC 3339 timestamps, is an
// error.
func (d *Date) UnmarshalJSON(b []byte) error {
	s := string(b)
	if s == "null" || s == `""` {
		d.Valid = false
		return nil
	}
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return fmt.Errorf("date must be a JSON string in YYYY-MM-DD format, got %s", s)
	}
	t, err := time.Parse(dateLayout, s[1:len(s)-1])
	if err != nil {
		return fmt.Errorf("date must be in YYYY-MM-DD format: %w", err)
	}
	d.Time = t
	d.Valid = true
	return nil
}

// Scan implements database/sql.Scanner so pgx can read `date` columns into this type.
func (d *Date) Scan(value any) error {
	if value == nil {
		*d = Date{}
		return nil
	}
	t, ok := value.(time.Time)
	if !ok {
		return fmt.Errorf("unsupported Scan type %T for domain.Date", value)
	}
	d.Time = t
	d.Valid = true
	return nil
}

// Value implements database/sql/driver.Valuer so pgx can write this type into `date` columns.
func (d Date) Value() (driver.Value, error) {
	if !d.Valid {
		return nil, nil
	}
	return d.Time, nil
}

// ParseDate parses a "YYYY-MM-DD" string (e.g. from a query parameter).
// An empty string yields an invalid (null) Date and no error.
func ParseDate(s string) (Date, error) {
	if s == "" {
		return Date{}, nil
	}
	t, err := time.Parse(dateLayout, s)
	if err != nil {
		return Date{}, fmt.Errorf("date must be in YYYY-MM-DD format: %w", err)
	}
	return Date{Time: t, Valid: true}, nil
}
