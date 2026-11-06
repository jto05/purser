package domain

import (
	"time"

	"github.com/google/uuid"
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

func (f FulfillmentType) Valid() bool {
	switch f {
	case FulfillmentClientPickup, FulfillmentWarehouseStorage:
		return true
	}
	return false
}

// Shipment is one row per Bill of Lading.
type Shipment struct {
	ID                 uuid.UUID       `json:"id"`
	ContainerNumber    string          `json:"container_number"`
	BolNumber          string          `json:"bol_number"`
	ItemProduct        string          `json:"item_product"`
	Mill               string          `json:"mill"`
	Price              *float64        `json:"price,omitempty"`
	PriceCurrency      string          `json:"price_currency"`
	Destination        string          `json:"destination"`
	OrderDate          Date            `json:"order_date"`
	ETA                Date            `json:"eta"`
	Status             Status          `json:"status"`
	ClientPurchased    bool            `json:"client_purchased"`
	CustomerPONumber   *string         `json:"customer_po_number,omitempty"`
	FulfillmentType    FulfillmentType `json:"fulfillment_type"`
	WarehouseName      *string         `json:"warehouse_name,omitempty"`
	Notes              string          `json:"notes"`
	TotalContainers    *int            `json:"total_containers,omitempty"`
	TotalGrossWeightKg *float64        `json:"total_gross_weight_kg,omitempty"`
	TotalCBM           *float64        `json:"total_cbm,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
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
