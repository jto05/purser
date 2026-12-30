// Handlers for the /api/shipments endpoints (list, create, get, replace,
// patch, delete) and the /api/meta typeahead endpoints, plus the
// query-parameter, ETag and If-Match parsing they share.

package httpapi

import (
	"encoding/json"
	"errors"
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

// Page size used when page_size is omitted, and the largest a client may
// request.
const (
	defaultPageSize = 50
	maxPageSize     = 200
)

// shipmentRequest is the body accepted by create/replace/patch. It accepts
// (and ignores) the read-only fields of a fetched shipment, so a client can
// send back an object it just GET'd without tripping DisallowUnknownFields.
// Packages is only allowed on create: a whole packing list in one request.
type shipmentRequest struct {
	domain.ShipmentInput
	Packages       []packageCreateRequest `json:"packages"`
	ID             json.RawMessage        `json:"id"`
	PackageCount   json.RawMessage        `json:"package_count"`
	PurchasedCount json.RawMessage        `json:"purchased_count"`
	CreatedAt      json.RawMessage        `json:"created_at"`
	UpdatedAt      json.RawMessage        `json:"updated_at"`
}

// parseListParams turns list/export query parameters into validated
// store.ListParams. Multi-value filters accept repeated params
// (?status=a&status=b). The enum filters also accept a comma-separated list
// (?status=a,b); the others don't, since "Long Beach, CA" is one value.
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
			values := []string{raw}
			if key == "status" || key == "fulfillment_type" {
				values = strings.Split(raw, ",")
			}
			for _, v := range values {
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

// intParam parses the integer query parameter key. It returns def when the
// parameter is absent and an error when it is not a number.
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

// handleListShipments serves GET /api/shipments: one page of shipments
// matching the search, filter and sort parameters, in a
// {items, total, page, page_size} envelope.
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

// maxPacksPerCreate caps the total packs one nested create may insert.
const maxPacksPerCreate = 5000

// handleCreateShipment serves POST /api/shipments. It validates the body,
// inserts the shipment, and responds 201 with the new shipment, its ETag
// and a Location header. A duplicate container number gets a 409.
//
// With a "packages" array (each entry a pack plus an optional count), the
// container and all its packs are created in one transaction and the
// response also carries the created packs.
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
	if req.Packages == nil {
		sh, err := s.shipments.Create(r.Context(), req.ShipmentInput)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		w.Header().Set("Location", "/api/shipments/"+sh.ID.String())
		writeShipment(w, http.StatusCreated, sh)
		return
	}

	lines, err := packLines(req.Packages)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	sh, pkgs, err := s.shipments.CreateWithPackages(r.Context(), req.ShipmentInput, lines)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/shipments/"+sh.ID.String())
	w.Header().Set("ETag", etag(sh.UpdatedAt))
	writeJSON(w, http.StatusCreated, struct {
		domain.Shipment
		Packages []domain.Package `json:"packages"`
	}{sh, pkgs})
}

// packLines validates each packing-list line and its count, prefixing
// errors with the line's index, and caps the total number of packs.
func packLines(reqs []packageCreateRequest) ([]store.PackLine, error) {
	lines := make([]store.PackLine, 0, len(reqs))
	total := 0
	for i, req := range reqs {
		if err := req.Normalize(); err != nil {
			return nil, &domain.ValidationError{Msg: fmt.Sprintf("packages[%d]: %v", i, err)}
		}
		n, err := req.packCount()
		if err != nil {
			return nil, &domain.ValidationError{Msg: fmt.Sprintf("packages[%d]: %v", i, err)}
		}
		total += n
		lines = append(lines, store.PackLine{PackageInput: req.PackageInput, Count: n})
	}
	if total > maxPacksPerCreate {
		return nil, &domain.ValidationError{Msg: fmt.Sprintf("at most %d packs per request", maxPacksPerCreate)}
	}
	return lines, nil
}

// rejectPackages refuses a packages array on replace/patch: packs are
// edited through their own endpoints, and silently ignoring the field
// would look like it worked.
func rejectPackages(req shipmentRequest) error {
	if req.Packages != nil {
		return &domain.ValidationError{Msg: "packages can only be sent when creating a shipment; use /api/shipments/{id}/packages"}
	}
	return nil
}

// handleGetShipment serves GET /api/shipments/{id}: the shipment and its
// ETag, or 404.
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
	if err := rejectPackages(req); err != nil {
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
	if err := rejectPackages(req); err != nil {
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

// handleDeleteShipment serves DELETE /api/shipments/{id}: 204 on success,
// 404 if it did not exist.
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

// shipmentID parses the {shipmentID} URL parameter. If it is not a valid
// UUID it writes a 400 and returns false, and the caller should just
// return.
func shipmentID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "shipmentID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid shipment id")
		return uuid.Nil, false
	}
	return id, true
}

// etag derives a row's version tag from its updated_at. Postgres stores
// microseconds, so UnixMicro round-trips exactly.
func etag(updatedAt time.Time) string {
	return `"` + strconv.FormatInt(updatedAt.UnixMicro(), 10) + `"`
}

// writeShipment sends sh as JSON with its ETag header set, so the client
// can send it back in a later If-Match.
func writeShipment(w http.ResponseWriter, status int, sh domain.Shipment) {
	w.Header().Set("ETag", etag(sh.UpdatedAt))
	writeJSON(w, status, sh)
}

// parseIfMatch returns the updated_at encoded in an If-Match header, or nil
// if the header is absent.
func parseIfMatch(r *http.Request) (*time.Time, error) {
	v := strings.TrimSpace(r.Header.Get("If-Match"))
	if v == "" {
		return nil, nil
	}
	// Caddy appends "-gzip" or "-zstd" to the ETag of a response it compresses.
	version, _, _ := strings.Cut(strings.Trim(strings.TrimPrefix(v, "W/"), `"`), "-")
	micros, err := strconv.ParseInt(version, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("If-Match must be an ETag returned by this API")
	}
	t := time.UnixMicro(micros)
	return &t, nil
}

// bolPatchRequest is the body of PATCH /api/shipments?bol_number=X. Only
// status and eta can change BoL-wide: they belong to the vessel booking,
// so every container on it moves together. eta: null clears it.
type bolPatchRequest struct {
	Status *domain.Status  `json:"status"`
	ETA    json.RawMessage `json:"eta"`
}

// handlePatchBOL serves PATCH /api/shipments?bol_number=X: updates status
// and/or eta on every container of that BoL and responds {"updated": n},
// or 404 if no container has that BoL.
func (s *Server) handlePatchBOL(w http.ResponseWriter, r *http.Request) {
	bol := strings.TrimSpace(r.URL.Query().Get("bol_number"))
	if bol == "" {
		writeError(w, http.StatusBadRequest, "bol_number query parameter is required")
		return
	}
	var req bolPatchRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeStoreError(w, r, err)
		return
	}

	var u store.BOLUpdate
	if req.Status != nil {
		if !req.Status.Valid() {
			writeError(w, http.StatusBadRequest, "invalid status")
			return
		}
		u.Status = req.Status
	}
	if req.ETA != nil {
		if err := json.Unmarshal(req.ETA, &u.ETA); err != nil {
			writeError(w, http.StatusBadRequest, "eta: "+err.Error())
			return
		}
		u.SetETA = true
	}
	if u.Status == nil && !u.SetETA {
		writeError(w, http.StatusBadRequest, "send status and/or eta")
		return
	}

	n, err := s.shipments.UpdateByBOL(r.Context(), bol, u)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no shipments with that bol_number")
		return
	}
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"updated": n})
}
