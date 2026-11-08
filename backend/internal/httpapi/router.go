// Package httpapi is the HTTP layer of the API: routing, middleware,
// request parsing, and JSON/CSV responses. Handlers validate input and
// delegate all data access to internal/store; they never build SQL.
//
// This file holds the Server type, the route table, and the middleware
// every request passes through (request IDs, logging, panic recovery,
// timeout).
package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"transitlog/backend/internal/store"
)

// Server holds the dependencies shared by every handler.
type Server struct {
	db        *pgxpool.Pool
	shipments *store.Shipments
	packages  *store.Packages
	documents *store.Documents
	files     FileStore
	log       *slog.Logger
}

// NewServer builds a Server backed by db. files is nil when S3 is not
// configured: the document endpoints that need the stored file then answer
// 503. log receives request and error logs.
func NewServer(db *pgxpool.Pool, files FileStore, log *slog.Logger) *Server {
	return &Server{
		db:        db,
		shipments: store.NewShipments(db),
		packages:  store.NewPackages(db),
		documents: store.NewDocuments(db),
		files:     files,
		log:       log,
	}
}

// Router returns the handler for the whole API: the middleware stack plus
// every route under /healthz and /api.
func (s *Server) Router() http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	// Not using middleware.RealIP: it's spoofable unless paired with a
	// trusted-proxy allowlist (see chi's deprecation notice). Revisit once
	// the reverse proxy setup (Caddy/EB) is in place and IPs are needed
	// for logging or rate limiting.
	r.Use(s.requestLogger)
	r.Use(middleware.Recoverer)
	// Bounds how long a handler may hold a DB connection. CSV export is the
	// slowest path and still finishes well inside this at expected volumes.
	r.Use(middleware.Timeout(30 * time.Second))

	r.Get("/healthz", s.handleHealthz)

	r.Route("/api", func(r chi.Router) {
		r.Route("/shipments", func(r chi.Router) {
			r.Get("/", s.handleListShipments)
			r.Post("/", s.handleCreateShipment)
			r.Patch("/", s.handlePatchBOL)
			r.Get("/export.csv", s.handleExportShipments)
			r.Route("/{shipmentID}", func(r chi.Router) {
				r.Get("/", s.handleGetShipment)
				r.Put("/", s.handleUpdateShipment)
				r.Patch("/", s.handlePatchShipment)
				r.Delete("/", s.handleDeleteShipment)
				r.Get("/packages", s.handleListPackages)
				r.Post("/packages", s.handleCreatePackages)
				r.Get("/documents", s.handleListShipmentDocuments)
			})
		})

		r.Route("/documents", func(r chi.Router) {
			r.Get("/", s.handleListDocuments)
			r.Post("/", s.handleUploadDocument)
			r.Route("/{documentID}", func(r chi.Router) {
				r.Get("/", s.handleGetDocument)
				r.Delete("/", s.handleDeleteDocument)
				r.Get("/download", s.handleDownloadDocument)
				r.Put("/shipments/{shipmentID}", s.handleLinkDocument)
				r.Delete("/shipments/{shipmentID}", s.handleUnlinkDocument)
			})
		})

		r.Post("/packages/assign-po", s.handleAssignPO)
		r.Route("/packages/{packageID}", func(r chi.Router) {
			r.Get("/", s.handleGetPackage)
			r.Put("/", s.handleUpdatePackage)
			r.Delete("/", s.handleDeletePackage)
		})

		r.Get("/meta/mills", s.handleMetaDistinct("mill"))
		r.Get("/meta/destinations", s.handleMetaDistinct("destination"))
		r.Get("/meta/warehouses", s.handleMetaDistinct("warehouse_name"))
	})

	return r
}

// requestLogger emits one structured log line per request, tagged with the
// request ID so it can be correlated with any error logged by the handler.
func (s *Server) requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		start := time.Now()
		next.ServeHTTP(ww, r)
		s.log.InfoContext(r.Context(), "request",
			slog.String("request_id", middleware.GetReqID(r.Context())),
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", ww.Status()),
			slog.Int("bytes", ww.BytesWritten()),
			slog.Duration("duration", time.Since(start)),
		)
	})
}

// handleHealthz answers the load balancer's health check: 200 "ok" if
// Postgres responds to a ping, 503 otherwise.
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if err := s.db.Ping(r.Context()); err != nil {
		http.Error(w, "database unreachable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}
