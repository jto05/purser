package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"transitlog/backend/internal/domain"
)

// sortableColumns is the allowlist guarding the dynamic ORDER BY clause.
// This is the actual SQL-injection defense for the list endpoint: user input
// never reaches the query as anything but a value bound via a placeholder,
// and column identifiers are only ever looked up through this map.
var sortableColumns = map[string]string{
	"container_number": "container_number",
	"bol_number":       "bol_number",
	"item_product":     "item_product",
	"mill":             "mill",
	"price":            "price",
	"destination":      "destination",
	"order_date":       "order_date",
	"eta":              "eta",
	"status":           "status",
	"created_at":       "created_at",
}

// filterableColumns is the equivalent allowlist for equality filters in WHERE.
var filterableColumns = map[string]string{
	"status":           "status",
	"mill":             "mill",
	"destination":      "destination",
	"fulfillment_type": "fulfillment_type",
	"warehouse_name":   "warehouse_name",
}

func (s *Server) handleListShipments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	sortKey := q.Get("sort")
	sortCol, ok := sortableColumns[sortKey]
	if sortKey == "" {
		sortCol = "eta"
	} else if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown sort field %q", sortKey))
		return
	}

	dir := strings.ToUpper(q.Get("dir"))
	if dir != "ASC" && dir != "DESC" {
		dir = "ASC"
	}

	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(q.Get("page_size"))
	if pageSize < 1 || pageSize > 200 {
		pageSize = 50
	}

	var (
		whereClauses []string
		args         []any
	)

	for apiKey, col := range filterableColumns {
		if v := q.Get(apiKey); v != "" {
			args = append(args, v)
			whereClauses = append(whereClauses, fmt.Sprintf("%s = $%d", col, len(args)))
		}
	}

	if search := q.Get("q"); search != "" {
		args = append(args, "%"+search+"%")
		whereClauses = append(whereClauses, fmt.Sprintf(
			"(item_product ILIKE $%d OR notes ILIKE $%d OR customer_po_number ILIKE $%d)",
			len(args), len(args), len(args),
		))
	}

	where := ""
	if len(whereClauses) > 0 {
		where = "WHERE " + strings.Join(whereClauses, " AND ")
	}

	args = append(args, pageSize, (page-1)*pageSize)
	query := fmt.Sprintf(`
		SELECT id, container_number, bol_number, item_product, mill, price, price_currency, destination,
		       order_date, eta, status, client_purchased, customer_po_number,
		       fulfillment_type, warehouse_name, notes, total_containers,
		       total_gross_weight_kg, total_cbm, created_at, updated_at
		FROM shipments
		%s
		ORDER BY %s %s
		LIMIT $%d OFFSET $%d`,
		where, sortCol, dir, len(args)-1, len(args),
	)

	rows, err := s.db.Query(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	defer rows.Close()

	shipments := []domain.Shipment{}
	for rows.Next() {
		var sh domain.Shipment
		if err := rows.Scan(
			&sh.ID, &sh.ContainerNumber, &sh.BolNumber, &sh.ItemProduct, &sh.Mill, &sh.Price, &sh.PriceCurrency,
			&sh.Destination, &sh.OrderDate, &sh.ETA, &sh.Status, &sh.ClientPurchased,
			&sh.CustomerPONumber, &sh.FulfillmentType, &sh.WarehouseName, &sh.Notes,
			&sh.TotalContainers, &sh.TotalGrossWeightKg, &sh.TotalCBM, &sh.CreatedAt, &sh.UpdatedAt,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "scan failed")
			return
		}
		shipments = append(shipments, sh)
	}

	writeJSON(w, http.StatusOK, shipments)
}

func (s *Server) handleCreateShipment(w http.ResponseWriter, r *http.Request) {
	var in domain.Shipment
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	if in.BolNumber == "" {
		writeError(w, http.StatusBadRequest, "bol_number is required")
		return
	}
	if in.Status == "" {
		in.Status = domain.StatusOrdered
	}
	if !in.Status.Valid() {
		writeError(w, http.StatusBadRequest, "invalid status")
		return
	}
	if in.FulfillmentType == "" {
		in.FulfillmentType = domain.FulfillmentClientPickup
	}
	if !in.FulfillmentType.Valid() {
		writeError(w, http.StatusBadRequest, "invalid fulfillment_type")
		return
	}
	if in.PriceCurrency == "" {
		in.PriceCurrency = "USD"
	}

	row := s.db.QueryRow(r.Context(), `
		INSERT INTO shipments (
			container_number, bol_number, item_product, mill, price, price_currency, destination,
			order_date, eta, status, client_purchased, customer_po_number,
			fulfillment_type, warehouse_name, notes, total_containers,
			total_gross_weight_kg, total_cbm
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
		RETURNING id, created_at, updated_at`,
		in.ContainerNumber, in.BolNumber, in.ItemProduct, in.Mill, in.Price, in.PriceCurrency, in.Destination,
		in.OrderDate, in.ETA, in.Status, in.ClientPurchased, in.CustomerPONumber,
		in.FulfillmentType, in.WarehouseName, in.Notes, in.TotalContainers,
		in.TotalGrossWeightKg, in.TotalCBM,
	)
	if err := row.Scan(&in.ID, &in.CreatedAt, &in.UpdatedAt); err != nil {
		writeError(w, http.StatusInternalServerError, "insert failed")
		return
	}

	writeJSON(w, http.StatusCreated, in)
}

func (s *Server) handleGetShipment(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "shipmentID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid shipment id")
		return
	}

	var sh domain.Shipment
	err = s.db.QueryRow(r.Context(), `
		SELECT id, container_number, bol_number, item_product, mill, price, price_currency, destination,
		       order_date, eta, status, client_purchased, customer_po_number,
		       fulfillment_type, warehouse_name, notes, total_containers,
		       total_gross_weight_kg, total_cbm, created_at, updated_at
		FROM shipments WHERE id = $1`, id,
	).Scan(
		&sh.ID, &sh.ContainerNumber, &sh.BolNumber, &sh.ItemProduct, &sh.Mill, &sh.Price, &sh.PriceCurrency,
		&sh.Destination, &sh.OrderDate, &sh.ETA, &sh.Status, &sh.ClientPurchased,
		&sh.CustomerPONumber, &sh.FulfillmentType, &sh.WarehouseName, &sh.Notes,
		&sh.TotalContainers, &sh.TotalGrossWeightKg, &sh.TotalCBM, &sh.CreatedAt, &sh.UpdatedAt,
	)
	if err != nil {
		writeError(w, http.StatusNotFound, "shipment not found")
		return
	}

	writeJSON(w, http.StatusOK, sh)
}

func (s *Server) handleUpdateShipment(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "shipmentID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid shipment id")
		return
	}

	var in domain.Shipment
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if !in.Status.Valid() {
		writeError(w, http.StatusBadRequest, "invalid status")
		return
	}
	if !in.FulfillmentType.Valid() {
		writeError(w, http.StatusBadRequest, "invalid fulfillment_type")
		return
	}

	row := s.db.QueryRow(r.Context(), `
		UPDATE shipments SET
			container_number = $1, bol_number = $2, item_product = $3, mill = $4, price = $5, price_currency = $6,
			destination = $7, order_date = $8, eta = $9, status = $10, client_purchased = $11,
			customer_po_number = $12, fulfillment_type = $13, warehouse_name = $14, notes = $15,
			total_containers = $16, total_gross_weight_kg = $17, total_cbm = $18, updated_at = now()
		WHERE id = $19
		RETURNING created_at, updated_at`,
		in.ContainerNumber, in.BolNumber, in.ItemProduct, in.Mill, in.Price, in.PriceCurrency, in.Destination,
		in.OrderDate, in.ETA, in.Status, in.ClientPurchased, in.CustomerPONumber,
		in.FulfillmentType, in.WarehouseName, in.Notes, in.TotalContainers,
		in.TotalGrossWeightKg, in.TotalCBM, id,
	)
	if err := row.Scan(&in.CreatedAt, &in.UpdatedAt); err != nil {
		writeError(w, http.StatusNotFound, "shipment not found")
		return
	}

	in.ID = id
	writeJSON(w, http.StatusOK, in)
}

func (s *Server) handleDeleteShipment(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "shipmentID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid shipment id")
		return
	}

	cmd, err := s.db.Exec(r.Context(), `DELETE FROM shipments WHERE id = $1`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "delete failed")
		return
	}
	if cmd.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "shipment not found")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMetaMills(w http.ResponseWriter, r *http.Request) {
	s.handleMetaDistinct(w, r, "mill")
}

func (s *Server) handleMetaDestinations(w http.ResponseWriter, r *http.Request) {
	s.handleMetaDistinct(w, r, "destination")
}

func (s *Server) handleMetaWarehouses(w http.ResponseWriter, r *http.Request) {
	s.handleMetaDistinct(w, r, "warehouse_name")
}

// handleMetaDistinct backs the typeahead endpoints. column is never taken
// from user input — each caller passes a fixed, trusted literal.
func (s *Server) handleMetaDistinct(w http.ResponseWriter, r *http.Request, column string) {
	query := fmt.Sprintf(`
		SELECT DISTINCT %s FROM shipments
		WHERE %s IS NOT NULL AND %s <> ''
		ORDER BY %s LIMIT 100`, column, column, column, column)

	rows, err := s.db.Query(r.Context(), query)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "query failed")
		return
	}
	defer rows.Close()

	values := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			writeError(w, http.StatusInternalServerError, "scan failed")
			return
		}
		values = append(values, v)
	}

	writeJSON(w, http.StatusOK, values)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
