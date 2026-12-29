// Helpers shared by all handlers: JSON encoding, size-capped JSON body
// decoding, and mapping errors to HTTP status codes.

package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5/middleware"

	"transitlog/backend/internal/domain"
	"transitlog/backend/internal/store"
)

// maxJSONBody caps request bodies for JSON endpoints. A shipment is a few
// hundred bytes; anything near this is a mistake or abuse.
const maxJSONBody = 1 << 20

// writeJSON sends v as a JSON response with the given status code.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError sends a JSON error body of the form {"error": msg}.
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// decodeJSON reads a size-capped JSON body into v, rejecting unknown fields
// so a typo like "bol_numbr" fails loudly instead of being silently dropped.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &domain.ValidationError{Msg: "invalid JSON body: " + err.Error()}
	}
	if dec.More() {
		return &domain.ValidationError{Msg: "invalid JSON body: unexpected data after object"}
	}
	return nil
}

// writeStoreError maps an error from validation or the store to a response.
// Anything unrecognized is logged with the request ID and returned as a
// generic 500 so internal details never leak to the client.
func (s *Server) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	var ve *domain.ValidationError
	var sold *store.PacksSoldError
	switch {
	case errors.As(err, &ve):
		writeError(w, http.StatusBadRequest, ve.Msg)
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrPackageNotFound),
		errors.Is(err, store.ErrDocumentNotFound), errors.Is(err, store.ErrLinkNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrDuplicateContainer), errors.Is(err, store.ErrDuplicatePack):
		writeError(w, http.StatusConflict, err.Error())
	case errors.As(err, &sold):
		writeJSON(w, http.StatusConflict, map[string]any{"error": sold.Error(), "package_ids": sold.PackageIDs})
	case errors.Is(err, store.ErrStale), errors.Is(err, store.ErrStalePackage):
		writeError(w, http.StatusPreconditionFailed, err.Error())
	default:
		s.serverError(w, r, err)
	}
}

// serverError logs err with the request's ID, method and path, then sends a
// generic 500 that reveals nothing about the cause.
func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.ErrorContext(r.Context(), "request failed",
		slog.String("request_id", middleware.GetReqID(r.Context())),
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.Any("error", err),
	)
	writeError(w, http.StatusInternalServerError, "internal server error")
}
