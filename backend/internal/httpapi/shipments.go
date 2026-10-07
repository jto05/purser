package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"transitlog/backend/internal/domain"
	"transitlog/backend/internal/store"
)

const (
	defaultPageSize = 50
	maxPageSize     = 200
)

// shipmentRequest is the body accepted by create/replace/patch. It accepts
// (and ignores) the read-only fields of a fetched shipment, so a client can
// send back an object it just GET'd without tripping DisallowUnknownFields.
type shipmentRequest struct {
	domain.ShipmentInput
	ID        json.RawMessage `json:"id"`
	CreatedAt json.RawMessage `json:"created_at"`
	UpdatedAt json.RawMessage `json:"updated_at"`
}

// parseListParams turns list/export query parameters into validated
// store.ListParams. Multi-value filters accept either repeated params
// (?status=a&status=b) or a comma-separated list (?status=a,b).
func parseListParams(q url.Values) (store.ListParams, error) {
	p := store.ListParams{
		Sort:    q.Get("sort"),
		Query:   strings.TrimSpace(q.Get("q")),
		Filters: map[string][]string{},
	}
	if p.Sort != "" && !store.ValidSortKey(p.Sort) {
		return p, fmt.Errorf("unknown sort field %q", p.Sort)
	}

	switch strings.ToLower(q.Get("dir")) {
	case "", "asc":
	case "desc":
		p.Desc = true
	default:
		return p, fmt.Errorf("dir must be asc or desc")
	}

	for _, key := range store.FilterKeys() {
		for _, raw := range q[key] {
			for _, v := range strings.Split(raw, ",") {
				if v = strings.TrimSpace(v); v != "" {
					p.Filters[key] = append(p.Filters[key], v)
				}
			}
		}
	}

	dates := []struct {
		param string
		dst   *domain.Date
	}{
		{"eta_from", &p.ETAFrom}, {"eta_to", &p.ETATo},
		{"order_date_from", &p.OrderDateFrom}, {"order_date_to", &p.OrderDateTo},
	}
	for _, d := range dates {
		v, err := domain.ParseDate(q.Get(d.param))
		if err != nil {
			return p, fmt.Errorf("%s: %w", d.param, err)
		}
		*d.dst = v
	}

	var err error
	if p.Page, err = intParam(q, "page", 1); err != nil {
		return p, err
	}
	if p.PageSize, err = intParam(q, "page_size", defaultPageSize); err != nil {
		return p, err
	}
	if p.Page < 1 {
		return p, fmt.Errorf("page must be >= 1")
	}
	if p.PageSize < 1 || p.PageSize > maxPageSize {
		return p, fmt.Errorf("page_size must be between 1 and %d", maxPageSize)
	}
	return p, nil
}

func intParam(q url.Values, key string, def int) (int, error) {
	v := q.Get(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer", key)
	}
	return n, nil
}

func (s *Server) handleListShipments(w http.ResponseWriter, r *http.Request) {
	p, err := parseListParams(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.shipments.List(r.Context(), p)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleCreateShipment(w http.ResponseWriter, r *http.Request) {
	var req shipmentRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if err := req.Normalize(); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	sh, err := s.shipments.Create(r.Context(), req.ShipmentInput)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/shipments/"+sh.ID.String())
	writeShipment(w, http.StatusCreated, sh)
}

func (s *Server) handleGetShipment(w http.ResponseWriter, r *http.Request) {
	id, ok := shipmentID(w, r)
	if !ok {
		return
	}
	sh, err := s.shipments.Get(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeShipment(w, http.StatusOK, sh)
}

// handleUpdateShipment is a full replace: omitted fields are reset to their
// defaults. Send If-Match with the ETag from a previous GET to avoid
// overwriting someone else's concurrent edit (412 if it changed).
func (s *Server) handleUpdateShipment(w http.ResponseWriter, r *http.Request) {
	id, ok := shipmentID(w, r)
	if !ok {
		return
	}
	ifMatch, err := parseIfMatch(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var req shipmentRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if err := req.Normalize(); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	sh, err := s.shipments.Update(r.Context(), id, req.ShipmentInput, ifMatch)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeShipment(w, http.StatusOK, sh)
}

// handlePatchShipment applies only the fields present in the body (JSON
// merge-patch semantics: an explicit null clears a nullable field). The
// read-modify-write is guarded by updated_at, so two concurrent patches
// can't silently clobber each other.
func (s *Server) handlePatchShipment(w http.ResponseWriter, r *http.Request) {
	id, ok := shipmentID(w, r)
	if !ok {
		return
	}
	ifMatch, err := parseIfMatch(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	current, err := s.shipments.Get(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if ifMatch == nil {
		ifMatch = &current.UpdatedAt
	}

	req := shipmentRequest{ShipmentInput: current.ShipmentInput}
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if err := req.Normalize(); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	sh, err := s.shipments.Update(r.Context(), id, req.ShipmentInput, ifMatch)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeShipment(w, http.StatusOK, sh)
}

func (s *Server) handleDeleteShipment(w http.ResponseWriter, r *http.Request) {
	id, ok := shipmentID(w, r)
	if !ok {
		return
	}
	if err := s.shipments.Delete(r.Context(), id); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleMetaDistinct backs the typeahead endpoints. key is a fixed literal
// from the router, never user input.
func (s *Server) handleMetaDistinct(key string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		values, err := s.shipments.DistinctValues(r.Context(), key)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, values)
	}
}

func shipmentID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "shipmentID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid shipment id")
		return uuid.Nil, false
	}
	return id, true
}

// etag derives a shipment's version tag from updated_at. Postgres stores
// microseconds, so UnixMicro round-trips exactly.
func etag(sh domain.Shipment) string {
	return `"` + strconv.FormatInt(sh.UpdatedAt.UnixMicro(), 10) + `"`
}

func writeShipment(w http.ResponseWriter, status int, sh domain.Shipment) {
	w.Header().Set("ETag", etag(sh))
	writeJSON(w, status, sh)
}

// parseIfMatch returns the updated_at encoded in an If-Match header, or nil
// if the header is absent.
func parseIfMatch(r *http.Request) (*time.Time, error) {
	v := strings.TrimSpace(r.Header.Get("If-Match"))
	if v == "" {
		return nil, nil
	}
	micros, err := strconv.ParseInt(strings.Trim(strings.TrimPrefix(v, "W/"), `"`), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("If-Match must be an ETag returned by this API")
	}
	t := time.UnixMicro(micros)
	return &t, nil
}
