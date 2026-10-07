package httpapi

import (
	"encoding/csv"
	"net/http"
	"strconv"
	"time"

	"transitlog/backend/internal/domain"
)

var exportHeader = []string{
	"bol_number", "item_product", "mill", "price", "price_currency", "destination",
	"order_date", "eta", "status", "client_purchased", "customer_po_number",
	"fulfillment_type", "warehouse_name", "notes", "total_containers",
	"total_gross_weight_kg", "total_cbm", "created_at", "updated_at",
}

// handleExportShipments streams the current filtered/sorted view as CSV. It
// accepts the same query params as the list endpoint; pagination is ignored
// so the export always contains every matching row.
func (s *Server) handleExportShipments(w http.ResponseWriter, r *http.Request) {
	p, err := parseListParams(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		`attachment; filename="shipments-`+time.Now().UTC().Format("2006-01-02")+`.csv"`)

	cw := csv.NewWriter(w)
	_ = cw.Write(exportHeader)
	err = s.shipments.Each(r.Context(), p, func(sh domain.Shipment) error {
		return cw.Write(csvRow(sh))
	})
	cw.Flush()
	if err == nil {
		err = cw.Error()
	}
	if err != nil {
		// Headers (and possibly rows) are already sent, so a JSON error body
		// is no longer possible — log it; the client sees a truncated file.
		s.log.ErrorContext(r.Context(), "csv export failed", "error", err)
	}
}

func csvRow(sh domain.Shipment) []string {
	price := ""
	if sh.Price.Valid {
		price = sh.Price.Decimal.StringFixed(2)
	}
	return []string{
		sh.BolNumber, sh.ItemProduct, sh.Mill, price, sh.PriceCurrency, sh.Destination,
		dateCell(sh.OrderDate), dateCell(sh.ETA), string(sh.Status),
		strconv.FormatBool(sh.ClientPurchased), strCell(sh.CustomerPONumber),
		string(sh.FulfillmentType), strCell(sh.WarehouseName), sh.Notes,
		intCell(sh.TotalContainers), floatCell(sh.TotalGrossWeightKg), floatCell(sh.TotalCBM),
		sh.CreatedAt.UTC().Format(time.RFC3339), sh.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func dateCell(d domain.Date) string {
	if !d.Valid {
		return ""
	}
	return d.Time.Format("2006-01-02")
}

func strCell(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func intCell(n *int) string {
	if n == nil {
		return ""
	}
	return strconv.Itoa(*n)
}

func floatCell(f *float64) string {
	if f == nil {
		return ""
	}
	return strconv.FormatFloat(*f, 'f', -1, 64)
}
