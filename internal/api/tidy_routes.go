package api

import (
	"context"
	"net/http"

	"github.com/usersaynoso/marrow/internal/auth"
)

// tidyRoutes are two housekeeping jobs: clearing finished rows out of the
// queue, and renaming library files to match their folder's naming scheme.
func (s *Server) tidyRoutes() {
	// Clear every imported download from the queue and, when asked, the
	// failed ones too. Library files are not touched.
	s.handle("POST /api/v1/queue/clear", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Failed bool `json:"failed"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		n, err := s.Engine.ClearQueue(context.WithoutCancel(r.Context()), in.Failed)
		if err != nil {
			return err
		}
		s.audit(r, "queue.clear", "", map[string]any{"removed": n, "failed": in.Failed})
		return ok(w, map[string]any{"removed": n})
	})

	// What renaming would do, without doing it.
	s.handle("GET /api/v1/library/rename", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		plan, err := s.Files.RenamePlan(r.Context(), int64(queryInt(r, "root", 0)))
		if err != nil {
			return err
		}
		sample := plan[:min(len(plan), 50)]
		return ok(w, map[string]any{"count": len(plan), "sample": sample})
	})
	// Rename every library file that is not named as its folder's scheme
	// would name it. root narrows it to one library folder.
	s.handle("POST /api/v1/library/rename", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Root int64 `json:"root"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		res, err := s.Files.RenameAll(context.WithoutCancel(r.Context()), in.Root)
		if err != nil {
			return err
		}
		s.audit(r, "library.rename", "", map[string]any{"renamed": res.Renamed, "failed": len(res.Failed)})
		return ok(w, res)
	})
}
