// CSV export of shipments (GET /api/shipments/export.csv) and the helpers
// that format each column.

package httpapi

import (
	"bytes"
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"

	"transitlog/backend/internal/domain"
)

// exportHeader is the CSV header row; csvRow must emit columns in the same
// order.
var exportHeader = []string{
	"container_number", "bol_number", "mill", "price", "price_currency", "destination",
	"order_date", "eta", "status", "fulfillment_type", "warehouse_name", "notes",
	"gross_weight_kg", "cbm", "package_count", "purchased_count", "created_at", "updated_at",
}

// handleExportShipments serves the current filtered/sorted view as CSV. It
// accepts the same query params as the list endpoint; pagination is ignored
// so the export always contains every matching row. The file is built in
// memory first, so a failure is a 500 and never a truncated download.
func (s *Server) handleExportShipments(w http.ResponseWriter, r *http.Request) {
	p, err := parseListParams(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	if err := cw.Write(exportHeader); err != nil {
		s.serverError(w, r, err)
		return
	}
	err = s.shipments.Each(r.Context(), p, func(sh domain.Shipment) error {
		return cw.Write(csvRow(sh))
	})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		s.serverError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		`attachment; filename="shipments-`+time.Now().UTC().Format("2006-01-02")+`.csv"`)
	_, _ = w.Write(buf.Bytes())
}

// csvRow formats one shipment as a CSV record in exportHeader order.
// Prices always show two decimals; timestamps are RFC 3339 in UTC.
func csvRow(sh domain.Shipment) []string {
	price := ""
	if sh.Price.Valid {
		price = sh.Price.Decimal.StringFixed(2)
	}
	return []string{
		textCell(sh.ContainerNumber), textCell(sh.BolNumber), textCell(sh.Mill), price,
		textCell(sh.PriceCurrency), textCell(sh.Destination),
		dateCell(sh.OrderDate), dateCell(sh.ETA), string(sh.Status),
		string(sh.FulfillmentType), strCell(sh.WarehouseName), textCell(sh.Notes),
		floatCell(sh.GrossWeightKg), floatCell(sh.CBM),
		strconv.FormatInt(sh.PackageCount, 10), strconv.FormatInt(sh.PurchasedCount, 10),
		sh.CreatedAt.UTC().Format(time.RFC3339), sh.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

// dateCell formats d as YYYY-MM-DD, or "" when it is null.
func dateCell(d domain.Date) string {
	if !d.Valid {
		return ""
	}
	return d.Time.Format("2006-01-02")
}

// textCell returns s, prefixed with ' when Excel or Sheets would otherwise
// run it as a formula when the export is opened.
func textCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// strCell is textCell for an optional value, or "" when s is nil.
func strCell(s *string) string {
	if s == nil {
		return ""
	}
	return textCell(*s)
}

// floatCell formats *f with the fewest digits that round-trip exactly, or
// "" when f is nil.
func floatCell(f *float64) string {
	if f == nil {
		return ""
	}
	return strconv.FormatFloat(*f, 'f', -1, 64)
}
