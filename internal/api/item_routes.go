package api

import (
	"net/http"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/db"
)

// itemRoutes are the extras a title's own page needs beyond the title itself.
func (s *Server) itemRoutes() {
	// What is on its way for one title, and what failed in the last day. The queue itself is for editors, but
	// anyone who can open a title may see how far along it is. The reason a
	// download is stuck can name folders on the server, so only editors get it.
	s.handle("GET /api/v1/library/{id}/downloads", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		ctx := r.Context()
		if _, found, err := s.DB.Row(ctx, `SELECT id FROM media_items WHERE id = ?`, id); err != nil {
			return err
		} else if !found {
			return errNotFound
		}
		// Anything stuck comes first: it is what a person can do something about.
		// Failures come last, so that a run of them never hides its replacement.
		rows, err := s.DB.Rows(ctx, `SELECT id, episode_ids, release_title, size_bytes, status, paused, progress, updated_at,
			CASE WHEN error <> '' THEN error ELSE quarantine_reason END AS reason
			FROM queue_items WHERE media_item_id = ? AND status <> 'imported' AND (status <> 'failed' OR updated_at > ?)
			ORDER BY CASE status WHEN 'quarantined' THEN 0 WHEN 'failed' THEN 2 ELSE 1 END, CASE WHEN status = 'failed' THEN -updated_at ELSE added_at END, id`, id, db.Now()-int64((24*time.Hour).Seconds()))
		if err != nil {
			return err
		}
		editor := principalOf(r).Role.AtLeast(auth.RoleEditor)
		for _, row := range rows {
			if e, ok := row["episode_ids"].(string); ok {
				row["episode_ids"] = jsonRaw(e)
			}
			row["paused"] = row["paused"] == int64(1)
			if !editor {
				row["reason"] = ""
			}
		}
		if rows == nil {
			rows = []map[string]any{}
		}
		return ok(w, rows)
	})

	// The titles either side of this one, films among films and series among
	// series, in the order the library lists them by title.
	s.handle("GET /api/v1/library/{id}/neighbours", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		ctx := r.Context()
		item, found, err := s.DB.Row(ctx, `SELECT media_type, sort_title FROM media_items WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if !found {
			return errNotFound
		}
		out := map[string]any{"previous": nil, "next": nil}
		for name, q := range map[string]string{
			"previous": `(sort_title, id) < (?, ?) ORDER BY sort_title DESC, id DESC`,
			"next":     `(sort_title, id) > (?, ?) ORDER BY sort_title, id`,
		} {
			row, found, err := s.DB.Row(ctx, `SELECT id, title FROM media_items WHERE media_type = ? AND `+q+` LIMIT 1`, item["media_type"], item["sort_title"], id)
			if err != nil {
				return err
			}
			if found {
				out[name] = row
			}
		}
		return ok(w, out)
	})
}
