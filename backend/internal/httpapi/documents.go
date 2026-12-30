// Handlers for documents: upload (deduplicated by SHA-256), list, get,
// download through a presigned URL, delete, and linking documents to
// containers. /api/documents/... and /api/shipments/{id}/documents.

package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	"transitlog/backend/internal/domain"
	"transitlog/backend/internal/storage"
	"transitlog/backend/internal/store"
)

const (
	// maxDocumentBytes caps an uploaded file. Ingestion sends the whole PDF
	// to the Claude API, whose 32 MB request limit applies after base64
	// (+33%), so anything stored here stays extractable. Real packing
	// lists and BoLs are well under 1 MB.
	maxDocumentBytes = 20 << 20
	// maxUploadLinks caps the shipment_id fields on one upload. A BoL
	// covers a handful of containers.
	maxUploadLinks = 100
	// downloadURLTTL is how long a presigned download link stays valid.
	downloadURLTTL = 5 * time.Minute
	// uploadSaveTimeout bounds storing a file once it has been received.
	uploadSaveTimeout = 30 * time.Second
	// pdfContentType is the only type accepted, and what S3 serves back.
	pdfContentType = "application/pdf"
)

// FileStore is the object storage behind documents. *storage.Store
// implements it; tests use an in-memory fake.
type FileStore interface {
	Upload(ctx context.Context, key, contentType string, body io.Reader) error
	Delete(ctx context.Context, key string) error
	PresignedDownloadURL(ctx context.Context, key, filename string, ttl time.Duration) (string, error)
}

// requireFiles writes a 503 and returns false when no object storage is
// configured (S3_BUCKET unset), for the endpoints that need it.
func (s *Server) requireFiles(w http.ResponseWriter) bool {
	if s.files == nil {
		writeError(w, http.StatusServiceUnavailable, "file storage is not configured (S3_BUCKET)")
		return false
	}
	return true
}

// upload is a parsed multipart upload: the file plus the containers to
// link it to.
type upload struct {
	filename    string
	data        []byte
	shipmentIDs []uuid.UUID
}

// readUpload parses a multipart/form-data body with exactly one "file"
// part and any number of "shipment_id" parts. Every failure is the
// client's, so it comes back as the status and message to send.
func readUpload(w http.ResponseWriter, r *http.Request) (upload, *httpError) {
	var up upload
	// Room for the multipart framing and the shipment_id fields.
	r.Body = http.MaxBytesReader(w, r.Body, maxDocumentBytes+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		return up, &httpError{http.StatusBadRequest, "expected a multipart/form-data body with a \"file\" field"}
	}
	gotFile := false
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return up, bodyError(err)
		}
		switch part.FormName() {
		case "file":
			if gotFile {
				return up, &httpError{http.StatusBadRequest, "upload one file per request"}
			}
			gotFile = true
			up.filename = domain.NormalizeFilename(part.FileName())
			up.data, err = io.ReadAll(io.LimitReader(part, maxDocumentBytes+1))
			if err != nil {
				return up, bodyError(err)
			}
			if len(up.data) > maxDocumentBytes {
				return up, tooLarge()
			}
		case "shipment_id":
			v, err := io.ReadAll(io.LimitReader(part, 64))
			if err != nil {
				return up, bodyError(err)
			}
			id, err := uuid.Parse(string(v))
			if err != nil {
				return up, &httpError{http.StatusBadRequest, "invalid shipment_id"}
			}
			up.shipmentIDs = append(up.shipmentIDs, id)
			if len(up.shipmentIDs) > maxUploadLinks {
				return up, &httpError{http.StatusBadRequest, fmt.Sprintf("at most %d shipment_id fields", maxUploadLinks)}
			}
		default:
			return up, &httpError{http.StatusBadRequest, fmt.Sprintf("unknown field %q (expected file, shipment_id)", part.FormName())}
		}
	}
	switch {
	case !gotFile:
		return up, &httpError{http.StatusBadRequest, "file is required"}
	case len(up.data) == 0:
		return up, &httpError{http.StatusBadRequest, "file is empty"}
	// Check the bytes, not the browser's Content-Type, which is just a
	// guess from the file extension.
	case !bytes.HasPrefix(up.data, []byte("%PDF-")):
		return up, &httpError{http.StatusUnsupportedMediaType, "file must be a PDF"}
	}
	return up, nil
}

// httpError is a client error with the status code to send.
type httpError struct {
	status int
	msg    string
}

func tooLarge() *httpError {
	return &httpError{http.StatusRequestEntityTooLarge, fmt.Sprintf("file is larger than %d MB", maxDocumentBytes>>20)}
}

// bodyError maps a failure while reading the request body: over the size
// cap is 413, anything else a malformed upload.
func bodyError(err error) *httpError {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return tooLarge()
	}
	return &httpError{http.StatusBadRequest, "malformed multipart body"}
}

// handleUploadDocument serves POST /api/documents. The body is
// multipart/form-data: one PDF in "file", plus optional "shipment_id"
// fields to link it to containers. A new file is stored and returned with
// 201. A file that was uploaded before (same SHA-256) gets no second
// document: the existing one gets the new links and comes back with 200.
func (s *Server) handleUploadDocument(w http.ResponseWriter, r *http.Request) {
	if !s.requireFiles(w) {
		return
	}
	up, he := readUpload(w, r)
	if he != nil {
		writeError(w, he.status, he.msg)
		return
	}
	// The router's timeout has been running since before the body was read,
	// so a slow upload may have used it up; saving gets its own.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), uploadSaveTimeout)
	defer cancel()
	digest := sha256.Sum256(up.data)
	sum := hex.EncodeToString(digest[:])

	// Known file: write the same bytes to the same key again, so
	// re-uploading repairs a document whose stored file went missing.
	existing, err := s.documents.GetBySHA256(ctx, sum)
	if err == nil {
		if err := s.files.Upload(ctx, existing.S3Key, pdfContentType, bytes.NewReader(up.data)); err != nil {
			s.serverError(w, r, err)
			return
		}
		if err := s.documents.Link(ctx, existing.ID, up.shipmentIDs); err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		doc, err := s.documents.Get(ctx, existing.ID)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, doc)
		return
	}
	if !errors.Is(err, store.ErrDocumentNotFound) {
		s.serverError(w, r, err)
		return
	}

	// Store the file first, so a row never points at a missing object.
	id := uuid.New()
	key := storage.DocumentKey(id.String())
	if err := s.files.Upload(ctx, key, pdfContentType, bytes.NewReader(up.data)); err != nil {
		s.serverError(w, r, err)
		return
	}
	doc, created, err := s.documents.Create(ctx, store.NewDocument{
		ID:               id,
		SHA256:           sum,
		S3Key:            key,
		OriginalFilename: up.filename,
		ContentType:      pdfContentType,
		SizeBytes:        int64(len(up.data)),
	}, up.shipmentIDs)
	if err != nil {
		s.deleteObjectIfUnsaved(r, id, key)
		s.writeStoreError(w, r, err)
		return
	}
	status := http.StatusCreated
	if !created {
		// The same file was uploaded concurrently and that document won:
		// our object is unused.
		s.deleteObject(r, key)
		status = http.StatusOK
	}
	writeJSON(w, status, doc)
}

// deleteObjectIfUnsaved removes the file stored for document id after saving
// its row failed, but only once the row is confirmed absent. A failed commit
// may still have reached Postgres, and deleting then would leave a document
// without its file; an unreferenced object is the harmless outcome.
func (s *Server) deleteObjectIfUnsaved(r *http.Request, id uuid.UUID, key string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	_, err := s.documents.Get(ctx, id)
	if errors.Is(err, store.ErrDocumentNotFound) {
		s.deleteObject(r, key)
		return
	}
	s.log.WarnContext(ctx, "kept stored file: its document may have been saved",
		slog.String("request_id", middleware.GetReqID(r.Context())),
		slog.String("key", key),
		slog.Any("error", err),
	)
}

// deleteObject removes a stored file whose row is gone or was never
// written. A failure only leaves an unreferenced object behind, so it is
// logged rather than reported to the client. It uses a fresh context so a
// cancelled request still cleans up.
func (s *Server) deleteObject(r *http.Request, key string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	if err := s.files.Delete(ctx, key); err != nil {
		s.log.ErrorContext(ctx, "delete stored file",
			slog.String("request_id", middleware.GetReqID(r.Context())),
			slog.String("key", key),
			slog.Any("error", err),
		)
	}
}

// handleListDocuments serves GET /api/documents: one page of every
// document, newest first, in a {items, total, page, page_size} envelope.
func (s *Server) handleListDocuments(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, err := intParam(q, "page", 1)
	if err == nil && page < 1 {
		err = fmt.Errorf("page must be >= 1")
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	size, err := intParam(q, "page_size", defaultPageSize)
	if err == nil && (size < 1 || size > maxPageSize) {
		err = fmt.Errorf("page_size must be between 1 and %d", maxPageSize)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.documents.List(r.Context(), page, size)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleListShipmentDocuments serves GET /api/shipments/{id}/documents:
// every document linked to the container, or 404 if it doesn't exist.
func (s *Server) handleListShipmentDocuments(w http.ResponseWriter, r *http.Request) {
	id, ok := shipmentID(w, r)
	if !ok {
		return
	}
	docs, err := s.documents.ListForShipment(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, docs)
}

// handleGetDocument serves GET /api/documents/{id}.
func (s *Server) handleGetDocument(w http.ResponseWriter, r *http.Request) {
	id, ok := documentID(w, r)
	if !ok {
		return
	}
	doc, err := s.documents.Get(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

// handleDownloadDocument serves GET /api/documents/{id}/download: a 302 to
// a presigned S3 URL valid for a few minutes, so the bytes go straight
// from S3 to the browser. A plain link or <iframe> to this path works.
func (s *Server) handleDownloadDocument(w http.ResponseWriter, r *http.Request) {
	if !s.requireFiles(w) {
		return
	}
	id, ok := documentID(w, r)
	if !ok {
		return
	}
	doc, err := s.documents.Get(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	url, err := s.files.PresignedDownloadURL(r.Context(), doc.S3Key, doc.OriginalFilename, downloadURLTTL)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// The URL expires, so neither the browser nor a proxy may reuse it.
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, url, http.StatusFound)
}

// handleDeleteDocument serves DELETE /api/documents/{id}: removes the
// document, its links and the stored file. 204, or 404.
func (s *Server) handleDeleteDocument(w http.ResponseWriter, r *http.Request) {
	if !s.requireFiles(w) {
		return
	}
	id, ok := documentID(w, r)
	if !ok {
		return
	}
	// Row first: if the file delete then fails, the leftover object is
	// unreferenced, which is harmless. The reverse would leave a document
	// whose download is broken.
	key, err := s.documents.Delete(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.deleteObject(r, key)
	w.WriteHeader(http.StatusNoContent)
}

// handleLinkDocument serves PUT /api/documents/{id}/shipments/{shipmentID}:
// links the document to the container. Idempotent; 204, or 404 if either
// doesn't exist.
func (s *Server) handleLinkDocument(w http.ResponseWriter, r *http.Request) {
	docID, ok := documentID(w, r)
	if !ok {
		return
	}
	shipID, ok := shipmentID(w, r)
	if !ok {
		return
	}
	if err := s.documents.Link(r.Context(), docID, []uuid.UUID{shipID}); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleUnlinkDocument serves DELETE /api/documents/{id}/shipments/{shipmentID}:
// removes the link (the document and container stay). 204, or 404 if they
// weren't linked.
func (s *Server) handleUnlinkDocument(w http.ResponseWriter, r *http.Request) {
	docID, ok := documentID(w, r)
	if !ok {
		return
	}
	shipID, ok := shipmentID(w, r)
	if !ok {
		return
	}
	if err := s.documents.Unlink(r.Context(), docID, shipID); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// documentID parses the {documentID} URL parameter, writing a 400 and
// returning false if it is not a valid UUID.
func documentID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(chi.URLParam(r, "documentID"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid document id")
		return uuid.Nil, false
	}
	return id, true
}
