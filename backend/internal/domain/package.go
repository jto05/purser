// Package (pack) types and their validation. A pack is one strapped bundle
// of identical sheets; each physical pack is one row, so a customer PO can
// be put on exactly the packs that were sold.

package domain

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

// PackageInput is the client-editable part of a pack. Dimensions are in
// millimetres; Quantity is the number of sheets in the pack.
type PackageInput struct {
	PackNumber       *string  `json:"pack_number"`
	Product          string   `json:"product"`
	Grade            string   `json:"grade"`
	Surface          string   `json:"surface"`
	WidthMM          *float64 `json:"width_mm"`
	LengthMM         *float64 `json:"length_mm"`
	ThicknessMM      *float64 `json:"thickness_mm"`
	Quantity         int      `json:"quantity"`
	VolumeM3         *float64 `json:"volume_m3"`
	WeightKg         *float64 `json:"weight_kg"`
	CustomerPONumber *string  `json:"customer_po_number"`
}

// Package is one physical pack inside a container (shipment).
type Package struct {
	ID         uuid.UUID `json:"id"`
	ShipmentID uuid.UUID `json:"shipment_id"`
	PackageInput
	// Purchased is derived: true iff CustomerPONumber is set. It is never
	// stored, so it can't disagree with the PO.
	Purchased bool      `json:"purchased"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Normalize trims text fields, turns a blank pack number or PO into null,
// and rejects non-positive quantities and measurements.
func (in *PackageInput) Normalize() error {
	in.PackNumber = trimOptional(in.PackNumber)
	in.Product = strings.TrimSpace(in.Product)
	in.Grade = strings.TrimSpace(in.Grade)
	in.Surface = strings.TrimSpace(in.Surface)
	in.CustomerPONumber = trimOptional(in.CustomerPONumber)

	if in.Quantity <= 0 {
		return invalid("quantity (sheets in the pack) must be greater than 0")
	}
	positive := []struct {
		name string
		v    *float64
	}{
		{"width_mm", in.WidthMM}, {"length_mm", in.LengthMM}, {"thickness_mm", in.ThicknessMM},
		{"volume_m3", in.VolumeM3}, {"weight_kg", in.WeightKg},
	}
	for _, f := range positive {
		if f.v != nil && *f.v <= 0 {
			return invalid(f.name + " must be greater than 0")
		}
	}
	return nil
}

// NormalizePONumber trims a customer PO and turns blank into null (meaning
// "not purchased").
func NormalizePONumber(po *string) *string { return trimOptional(po) }
