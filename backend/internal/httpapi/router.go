package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"transitlog/backend/internal/storage"
	"transitlog/backend/internal/store"
)

type Server struct {
	db        *pgxpool.Pool
	shipments *store.Shipments
	files     *storage.Store
	log       *slog.Logger
}

func NewServer(db *pgxpool.Pool, files *storage.Store, log *slog.Logger) *Server {
	return &Server{
		db:        db,
		shipments: store.NewShipments(db),
		files:     files,
		log:       log,
	}
}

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
			r.Get("/export.csv", s.handleExportShipments)
			r.Route("/{shipmentID}", func(r chi.Router) {
				r.Get("/", s.handleGetShipment)
				r.Put("/", s.handleUpdateShipment)
				r.Patch("/", s.handlePatchShipment)
				r.Delete("/", s.handleDeleteShipment)
			})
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

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if err := s.db.Ping(r.Context()); err != nil {
		http.Error(w, "database unreachable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}
