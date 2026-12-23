package api

import (
	"net/http"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/update"
)

// updateRoutes tell an admin whether a newer Marrow is out. They only look:
// nothing is downloaded or installed from here.
func (s *Server) updateRoutes() {
	// The last check, as it stands. It never goes to GitHub itself.
	s.handle("GET /api/v1/updates", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		return ok(w, s.Updates.Status(r.Context()))
	})
	s.handle("POST /api/v1/updates/check", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		st, _ := s.Updates.Check(r.Context())
		return ok(w, st)
	})
	// Changing the channel looks again straight away.
	s.handle("PUT /api/v1/updates", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in update.Config
		if err := decode(r, &in); err != nil {
			return err
		}
		if err := s.Updates.SaveConfig(r.Context(), in); err != nil {
			return badRequest("%v", err)
		}
		s.audit(r, "settings.updates", "", map[string]any{"channel": in.Channel})
		st, _ := s.Updates.Check(r.Context())
		return ok(w, st)
	})
}
