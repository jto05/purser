// Package domain defines TransitLog's core types (Shipment, Attachment,
// Date) and the validation rules a shipment must satisfy. It has no
// database or HTTP dependencies, so both layers can share it.
//
// This file holds the shipment and attachment types and Normalize, the
// single validation path for every create, replace and patch.
package domain

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Status tracks where a shipment is in its lifecycle. Deliberately richer
// than the SRS's literal "in transit / ordered" boolean: a shipment that
// has arrived at port but not yet been picked up is operationally distinct
// from one still on the water.
type Status string

const (
	StatusOrdered     Status = "ordered"
	StatusInTransit   Status = "in_transit"
	StatusArrivedPort Status = "arrived_port"
	StatusDelivered   Status = "delivered"
)

// Valid reports whether s is one of the defined Status values.
func (s Status) Valid() bool {
	switch s {
	case StatusOrdered, StatusInTransit, StatusArrivedPort, StatusDelivered:
		return true
	}
	return false
}

// FulfillmentType records whether the client picks the product up directly
// or it is stored at one of the client's warehouses. Revised from a single
// "port or warehouse" flag once the client's three-warehouse setup meant a
// boolean alone couldn't say *which* warehouse.
type FulfillmentType string

const (
	FulfillmentClientPickup     FulfillmentType = "client_pickup"
	FulfillmentWarehouseStorage FulfillmentType = "warehouse_storage"
)

// Valid reports whether f is one of the defined FulfillmentType values.
func (f FulfillmentType) Valid() bool {
	switch f {
	case FulfillmentClientPickup, FulfillmentWarehouseStorage:
		return true
	}
	return false
}

// ShipmentInput is the client-editable part of a shipment: everything except
// the server-assigned id and timestamps. Create, full replace (PUT) and
// partial update (PATCH) all funnel through it and through Normalize, so the
// three paths can't drift apart in what they accept.
type ShipmentInput struct {
	BolNumber          string              `json:"bol_number"`
	ItemProduct        string              `json:"item_product"`
	Mill               string              `json:"mill"`
	Price              decimal.NullDecimal `json:"price"`
	PriceCurrency      string              `json:"price_currency"`
	Destination        string              `json:"destination"`
	OrderDate          Date                `json:"order_date"`
	ETA                Date                `json:"eta"`
	Status             Status              `json:"status"`
	ClientPurchased    bool                `json:"client_purchased"`
	CustomerPONumber   *string             `json:"customer_po_number"`
	FulfillmentType    FulfillmentType     `json:"fulfillment_type"`
	WarehouseName      *string             `json:"warehouse_name"`
	Notes              string              `json:"notes"`
	TotalContainers    *int                `json:"total_containers"`
	TotalGrossWeightKg *float64            `json:"total_gross_weight_kg"`
	TotalCBM           *float64            `json:"total_cbm"`
}

// Shipment is one row per Bill of Lading.
type Shipment struct {
	ID uuid.UUID `json:"id"`
	ShipmentInput
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ValidationError is a client mistake in a shipment payload (HTTP 400).
type ValidationError struct{ Msg string }

// Error returns the client-facing validation message.
func (e *ValidationError) Error() string { return e.Msg }

// invalid is shorthand for a *ValidationError carrying msg.
func invalid(msg string) error { return &ValidationError{Msg: msg} }

// IsValidationError reports whether err is (or wraps) a ValidationError.
func IsValidationError(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve)
}

// Normalize trims text fields, fills defaults, and rejects anything the
// database would refuse anyway — so the client gets a specific 400 instead
// of a generic constraint error.
func (in *ShipmentInput) Normalize() error {
	in.BolNumber = strings.TrimSpace(in.BolNumber)
	in.ItemProduct = strings.TrimSpace(in.ItemProduct)
	in.Mill = strings.TrimSpace(in.Mill)
	in.Destination = strings.TrimSpace(in.Destination)
	in.CustomerPONumber = trimOptional(in.CustomerPONumber)
	in.WarehouseName = trimOptional(in.WarehouseName)

	if in.BolNumber == "" {
		return invalid("bol_number is required")
	}

	if in.Status == "" {
		in.Status = StatusOrdered
	}
	if !in.Status.Valid() {
		return invalid("invalid status")
	}

	if in.FulfillmentType == "" {
		in.FulfillmentType = FulfillmentClientPickup
	}
	if !in.FulfillmentType.Valid() {
		return invalid("invalid fulfillment_type")
	}
	if in.FulfillmentType == FulfillmentWarehouseStorage && in.WarehouseName == nil {
		return invalid("warehouse_name is required when fulfillment_type is warehouse_storage")
	}

	in.PriceCurrency = strings.ToUpper(strings.TrimSpace(in.PriceCurrency))
	if in.PriceCurrency == "" {
		in.PriceCurrency = "USD"
	}
	if len(in.PriceCurrency) != 3 {
		return invalid("price_currency must be a 3-letter currency code")
	}
	if in.Price.Valid {
		if in.Price.Decimal.IsNegative() {
			return invalid("price must not be negative")
		}
		// numeric(12,2): at most 10 digits before the decimal point.
		if in.Price.Decimal.GreaterThanOrEqual(decimal.New(1, 10)) {
			return invalid("price is too large")
		}
		in.Price.Decimal = in.Price.Decimal.Round(2)
	}

	if in.TotalContainers != nil && *in.TotalContainers < 0 {
		return invalid("total_containers must not be negative")
	}
	return nil
}

// trimOptional trims a nullable text field and turns blank into null.
func trimOptional(s *string) *string {
	if s == nil {
		return nil
	}
	t := strings.TrimSpace(*s)
	if t == "" {
		return nil
	}
	return &t
}

// Attachment is a PDF (or other document) stored in S3 and linked to a shipment.
type Attachment struct {
	ID               uuid.UUID `json:"id"`
	ShipmentID       uuid.UUID `json:"shipment_id"`
	S3Key            string    `json:"-"`
	OriginalFilename string    `json:"original_filename"`
	ContentType      string    `json:"content_type"`
	SizeBytes        int64     `json:"size_bytes"`
	UploadedAt       time.Time `json:"uploaded_at"`
}
