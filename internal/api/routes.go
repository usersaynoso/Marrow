package api

import (
	"net/http"

	"github.com/usersaynoso/marrow/internal/auth"
)

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.DB.PingContext(r.Context()); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "unhealthy"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "app": "marrow"})
	})
	s.authRoutes()
	s.handle("GET /api/v1/events", auth.RoleViewer, s.getEvents)
	s.featureRoutes()
	s.mux.HandleFunc("/", s.spa)
}
