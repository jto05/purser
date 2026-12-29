// Handlers for packs: /api/shipments/{id}/packages (list, create) and
// /api/packages/{id} (get, replace, delete).

package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"transitlog/backend/internal/domain"
)

// maxPackCount caps how many identical packs one request may create. A
// container holds well under 100; this only stops runaway requests.
const maxPackCount = 1000

// packageCreateRequest is a pack plus how many identical copies to create.
// Count lets a packing-list line like "40 packs x 33 sheets" become 40 rows
// in one call.
type packageCreateRequest struct {
	domain.PackageInput
	Count *int `json:"count"`
}

// packCount validates the optional count (default 1). Several copies can't
// share one pack_number, since pack numbers are unique per container.
func (req packageCreateRequest) packCount() (int, error) {
	n := 1
	if req.Count != nil {
		n = *req.Count
	}
	if n < 1 || n > maxPackCount {
		return 0, &domain.ValidationError{Msg: fmt.Sprintf("count must be between 1 and %d", maxPackCount)}
	}
	if n > 1 && req.PackNumber != nil {
		return 0, &domain.ValidationError{Msg: "pack_number can't be set when count is greater than 1"}
	}
	return n, nil
}

// packageRequest is the body accepted by PUT /api/packages/{id}. ShipmentID,
// when present, moves the pack to that container. It accepts (and ignores)
// the read-only fields of a fetched pack, so a client can send back an
// object it just GET'd.
type packageRequest struct {
	domain.PackageInput
	ShipmentID *uuid.UUID      `json:"shipment_id"`
	ID         json.RawMessage `json:"id"`
	Purchased  json.RawMessage `json:"purchased"`
	CreatedAt  json.RawMessage `json:"created_at"`
	UpdatedAt  json.RawMessage `json:"updated_at"`
}

// handleListPackages serves GET /api/shipments/{id}/packages: every pack in
// the container, or 404 if the container doesn't exist.
func (s *Server) handleListPackages(w http.ResponseWriter, r *http.Request) {
	id, ok := shipmentID(w, r)
	if !ok {
		return
	}
	pkgs, err := s.packages.List(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, pkgs)
}

// handleCreatePackages serves POST /api/shipments/{id}/packages: creates
// count identical packs (default 1) and responds 201 with all of them.
func (s *Server) handleCreatePackages(w http.ResponseWriter, r *http.Request) {
	id, ok := shipmentID(w, r)
	if !ok {
		return
	}
	var req packageCreateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if err := req.Normalize(); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	n, err := req.packCount()
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	pkgs, err := s.packages.Create(r.Context(), id, req.PackageInput, n)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, pkgs)
}

// handleGetPackage serves GET /api/packages/{id}: the pack and its ETag.
func (s *Server) handleGetPackage(w http.ResponseWriter, r *http.Request) {
	id, ok := packageID(w, r)
	if !ok {
		return
	}
	p, err := s.packages.Get(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writePackage(w, p)
}

// handleUpdatePackage serves PUT /api/packages/{id}: a full replace of the
// pack's fields. Omitting shipment_id keeps it in its current container.
// If-Match is required (428 without it, 412 if the pack changed): a replace
// based on an old copy could otherwise erase a PO someone just assigned.
func (s *Server) handleUpdatePackage(w http.ResponseWriter, r *http.Request) {
	id, ok := packageID(w, r)
	if !ok {
		return
	}
	ifMatch, err := parseIfMatch(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if ifMatch == nil {
		writeError(w, http.StatusPreconditionRequired, "If-Match is required: send the ETag from GET /api/packages/{id}")
		return
	}
	var req packageRequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if err := req.Normalize(); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	target := req.ShipmentID
	if target == nil {
		current, err := s.packages.Get(r.Context(), id)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		target = &current.ShipmentID
	}
	p, err := s.packages.Update(r.Context(), id, *target, req.PackageInput, *ifMatch)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writePackage(w, p)
}

// handleDeletePackage serves DELETE /api/packages/{id}: 204, or 404.
func (s *Server) handleDeletePackage(w http.ResponseWriter, r *http.Request) {
	id, ok := packageID(w, r)
	if !ok {
		return
	}
	if err := s.packages.Delete(r.Context(), id); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writePackage sends p as JSON with the ETag a later PUT must send back.
func writePackage(w http.ResponseWriter, p domain.Package) {
	w.Header().Set("ETag", etag(p.UpdatedAt))
	writeJSON(w, http.StatusOK, p)
}

// packageID parses the {packageID} URL parameter, writing a 400 and
// returning false if it is not a valid UUID.
func packageID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "packageID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid package id")
		return uuid.Nil, false
	}
	return id, true
}

// maxAssignIDs caps how many packs one assign-po request may touch.
const maxAssignIDs = 1000

// assignPORequest is the body of POST /api/packages/assign-po.
// CustomerPONumber must be present: a string assigns it, null clears it.
// Requiring the key means a forgotten field can't silently un-sell packs.
type assignPORequest struct {
	PackageIDs       []uuid.UUID     `json:"package_ids"`
	CustomerPONumber json.RawMessage `json:"customer_po_number"`
}

// handleAssignPO serves POST /api/packages/assign-po: tags the packs a
// customer bought with their PO (or clears it with null) in one
// transaction, and responds with {"updated": n}. If any pack already has a
// different PO it is a 409 listing those packs in package_ids.
func (s *Server) handleAssignPO(w http.ResponseWriter, r *http.Request) {
	var req assignPORequest
	if err := decodeJSON(w, r, &req); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if len(req.PackageIDs) == 0 || len(req.PackageIDs) > maxAssignIDs {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("package_ids must list 1 to %d packs", maxAssignIDs))
		return
	}
	if req.CustomerPONumber == nil {
		writeError(w, http.StatusBadRequest, "customer_po_number is required (use null to clear it)")
		return
	}
	var po *string
	if err := json.Unmarshal(req.CustomerPONumber, &po); err != nil {
		writeError(w, http.StatusBadRequest, "customer_po_number must be a string or null")
		return
	}
	po = domain.NormalizePONumber(po)

	n, err := s.packages.AssignPO(r.Context(), req.PackageIDs, po)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"updated": n})
}
