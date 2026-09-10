package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"transitlog/backend/internal/storage"
)

type Server struct {
	db    *pgxpool.Pool
	store *storage.Store
}

func NewServer(db *pgxpool.Pool, store *storage.Store) *Server {
	return &Server{db: db, store: store}
}

func (s *Server) Router() http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	// Not using middleware.RealIP: it's spoofable unless paired with a
	// trusted-proxy allowlist (see chi's deprecation notice). Revisit once
	// the reverse proxy setup (Caddy/EB) is in place and IPs are needed
	// for logging or rate limiting.
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)

	r.Get("/healthz", s.handleHealthz)

	r.Route("/api", func(r chi.Router) {
		r.Route("/shipments", func(r chi.Router) {
			r.Get("/", s.handleListShipments)
			r.Post("/", s.handleCreateShipment)
			r.Route("/{shipmentID}", func(r chi.Router) {
				r.Get("/", s.handleGetShipment)
				r.Put("/", s.handleUpdateShipment)
				r.Delete("/", s.handleDeleteShipment)
			})
		})

		r.Get("/meta/mills", s.handleMetaMills)
		r.Get("/meta/destinations", s.handleMetaDestinations)
		r.Get("/meta/warehouses", s.handleMetaWarehouses)
	})

	return r
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if err := s.db.Ping(r.Context()); err != nil {
		http.Error(w, "database unreachable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}
