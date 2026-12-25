package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/library"
	"github.com/usersaynoso/marrow/internal/lists"
	"github.com/usersaynoso/marrow/internal/requests"
)

func (s *Server) requestRoutes() {
	s.handle("GET /api/v1/requests", auth.RoleRequester, func(w http.ResponseWriter, r *http.Request) error {
		p := principalOf(r)
		where, args := []string{"1"}, []any{}
		if !p.Role.AtLeast(auth.RoleEditor) || r.URL.Query().Get("mine") == "1" {
			where = append(where, "r.user_id = ?")
			args = append(args, p.UserID)
		}
		if st := r.URL.Query().Get("status"); st != "" {
			where = append(where, "r.status = ?")
			args = append(args, st)
		}
		rows, err := s.DB.Rows(r.Context(), `SELECT r.*, u.username, COALESCE(NULLIF(u.display_name, ''), u.username) AS requested_by, m.status AS library_status
			FROM media_requests r JOIN users u ON u.id = r.user_id LEFT JOIN media_items m ON m.id = r.media_item_id
			WHERE `+strings.Join(where, " AND ")+` ORDER BY (r.status = 'pending') DESC, r.id DESC LIMIT 1000`, args...)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if str, ok := row["seasons_json"].(string); ok {
				row["seasons"] = json.RawMessage(str)
				delete(row, "seasons_json")
			}
		}
		return ok(w, rows)
	})
	s.handle("GET /api/v1/requests/quota", auth.RoleRequester, func(w http.ResponseWriter, r *http.Request) error {
		q, err := s.Requests.QuotaFor(r.Context(), principalOf(r).UserID)
		if err != nil {
			return err
		}
		return ok(w, q)
	})
	s.handle("POST /api/v1/requests", auth.RoleRequester, func(w http.ResponseWriter, r *http.Request) error {
		var in requests.Input
		if err := decode(r, &in); err != nil {
			return err
		}
		id, status, err := s.Requests.Create(r.Context(), principalOf(r), in)
		if err != nil {
			var qe *requests.QuotaError
			switch {
			case errors.As(err, &qe):
				return errf(http.StatusTooManyRequests, "%v", err)
			case errors.Is(err, requests.ErrDuplicate), errors.Is(err, requests.ErrInLibrary), errors.Is(err, library.ErrExcluded):
				return errf(http.StatusConflict, "%v", err)
			case strings.Contains(err.Error(), "must be"):
				return badRequest("%v", err)
			}
			return metaErr(err)
		}
		s.audit(r, "request.create", fmt.Sprint(id), map[string]any{"tmdb_id": in.TMDBID, "type": in.MediaType, "status": status})
		return ok(w, map[string]any{"id": id, "status": status})
	})
	decide := func(approve bool) handlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			id, err := pathID(r, "id")
			if err != nil {
				return err
			}
			p := principalOf(r)
			if approve {
				err = s.Requests.Approve(r.Context(), id, p.UserID)
			} else {
				var in struct {
					Note string `json:"note"`
				}
				_ = decode(r, &in)
				err = s.Requests.Deny(r.Context(), id, p.UserID, in.Note)
			}
			if err != nil {
				if errors.Is(err, requests.ErrNotFound) {
					return errNotFound
				}
				if strings.Contains(err.Error(), "already") || strings.Contains(err.Error(), "only pending") {
					return errf(http.StatusConflict, "%v", err)
				}
				return metaErr(err)
			}
			action := "request.deny"
			if approve {
				action = "request.approve"
			}
			s.audit(r, action, r.PathValue("id"), nil)
			return ok(w, map[string]any{"ok": true})
		}
	}
	s.handle("POST /api/v1/requests/{id}/approve", auth.RoleEditor, decide(true))
	s.handle("POST /api/v1/requests/{id}/deny", auth.RoleEditor, decide(false))
	s.handle("DELETE /api/v1/requests/{id}", auth.RoleRequester, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if err := s.Requests.Delete(r.Context(), id, principalOf(r)); err != nil {
			if errors.Is(err, requests.ErrNotFound) {
				return errNotFound
			}
			return errf(http.StatusForbidden, "%v", err)
		}
		return noContent(w)
	})
	s.handle("GET /api/v1/settings/requests", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		return ok(w, s.Requests.Config(r.Context()))
	})
	s.handle("PUT /api/v1/settings/requests", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in requests.Config
		if err := decode(r, &in); err != nil {
			return err
		}
		if in.DefaultQuota < 0 || in.DefaultQuotaDays < 1 || in.DefaultQuotaDays > 365 {
			return badRequest("the quota must be 0 or more, over 1 to 365 days")
		}
		if err := s.Settings.Set(r.Context(), requests.SettingsKey, in); err != nil {
			return err
		}
		s.audit(r, "settings.requests", "", nil)
		return ok(w, in)
	})
}

func (s *Server) listRoutes() {
	validate := func(r *http.Request, row map[string]any, cfg map[string]any) error {
		if kind, ok := row["kind"].(string); ok {
			if _, known := lists.Kinds[kind]; !known {
				return badRequest("unknown list kind %q", kind)
			}
		}
		if mt, ok := row["media_type"].(string); ok && mt != "movie" && mt != "tv" {
			return badRequest("media_type must be movie or tv")
		}
		if iv, ok := row["interval_minutes"].(int64); ok && iv < 15 {
			return badRequest("lists sync at most every 15 minutes")
		}
		if u, _ := cfg["url"].(string); u != "" {
			if pu, err := url.Parse(u); err != nil || (pu.Scheme != "http" && pu.Scheme != "https") {
				return badRequest("the feed URL must start with http:// or https://")
			}
		}
		return nil
	}
	s.registerResource(resource{
		name: "import-lists", table: "import_lists", config: true, read: auth.RoleEditor, write: auth.RoleAdmin, order: "id",
		cols:  []string{"name", "kind", "media_type", "preset_id", "storage_backend_id", "root_path", "monitor_mode", "search_on_add", "enabled", "interval_minutes"},
		bools: []string{"search_on_add", "enabled"}, validate: validate,
	})
	s.handle("POST /api/v1/import-lists/{id}/sync", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if !s.Meta.Configured() {
			return errf(http.StatusPreconditionFailed, "add a TMDB API key under Settings > Metadata first")
		}
		// A big list can take minutes: do not tie it to the request.
		res, err := s.Lists.Sync(context.WithoutCancel(r.Context()), id)
		if err != nil {
			return errf(http.StatusBadGateway, "%v", err)
		}
		return ok(w, res)
	})
	s.registerResource(resource{
		name: "exclusions", table: "exclusions", read: auth.RoleEditor, write: auth.RoleEditor, order: "id DESC", stamp: "created_at",
		cols: []string{"media_type", "tmdb_id", "tvdb_id", "imdb_id", "title", "year", "reason"},
		validate: func(r *http.Request, row map[string]any, _ map[string]any) error {
			if mt, ok := row["media_type"].(string); ok && mt != "movie" && mt != "tv" {
				return badRequest("media_type must be movie or tv")
			}
			return nil
		},
	})
}

func (s *Server) portalRoutes() {
	validRole := map[string]bool{"viewer": true, "requester": true, "editor": true, "admin": true}
	s.registerResource(resource{
		name: "portal/tiles", table: "portal_tiles", read: auth.RoleAdmin, write: auth.RoleAdmin, order: "position, id",
		cols:  []string{"title", "url", "icon", "category", "embed", "health_url", "min_role", "position"},
		bools: []string{"embed"},
		validate: func(r *http.Request, row map[string]any, _ map[string]any) error {
			for _, k := range []string{"url", "health_url"} {
				if u, _ := row[k].(string); u != "" {
					pu, err := url.Parse(u)
					if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
						return badRequest("%s must be a full http:// or https:// address", k)
					}
				}
			}
			if role, ok := row["min_role"].(string); ok && !validRole[role] {
				return badRequest("unknown role")
			}
			return nil
		},
		changed: func(ctx context.Context, id int64, op string) {
			if op != "delete" {
				_ = s.Sched.Trigger("portal.health")
			}
		},
	})
	// Whether the home page shows services at all. Off until an admin asks for it.
	type portalConfig struct {
		Enabled bool `json:"enabled"`
	}
	const portalKey = "portal"
	s.handle("GET /api/v1/portal/settings", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		var c portalConfig
		_, _ = s.Settings.Get(r.Context(), portalKey, &c) // unreadable means the default, like every other setting
		return ok(w, c)
	})
	s.handle("PUT /api/v1/portal/settings", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in portalConfig
		if err := decode(r, &in); err != nil {
			return err
		}
		if err := s.Settings.Set(r.Context(), portalKey, in); err != nil {
			return err
		}
		s.audit(r, "settings.portal", "", map[string]any{"enabled": in.Enabled})
		return ok(w, in)
	})
	// The portal as a user sees it: only tiles their role may open.
	s.handle("GET /api/v1/portal", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		rows, err := s.DB.Rows(r.Context(), `SELECT * FROM portal_tiles ORDER BY position, id`)
		if err != nil {
			return err
		}
		p := principalOf(r)
		out := []map[string]any{}
		for _, row := range rows {
			min, _ := row["min_role"].(string)
			if !p.Role.AtLeast(auth.Role(min)) {
				continue
			}
			row["embed"] = row["embed"] == int64(1)
			out = append(out, row)
		}
		return ok(w, out)
	})
	s.handle("PUT /api/v1/portal/order", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			IDs []int64 `json:"ids"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		for i, id := range in.IDs {
			if _, err := s.DB.ExecContext(r.Context(), `UPDATE portal_tiles SET position = ? WHERE id = ?`, i, id); err != nil {
				return err
			}
		}
		return ok(w, map[string]any{"ok": true})
	})
	s.handle("POST /api/v1/portal/check", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		if err := s.Portal.CheckAll(r.Context()); err != nil {
			return err
		}
		return ok(w, map[string]any{"ok": true})
	})
	// Unified search: the library, the portal, then the wider world.
	s.handle("GET /api/v1/search", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		p := principalOf(r)
		text := strings.TrimSpace(r.URL.Query().Get("q"))
		out := map[string]any{"library": []any{}, "tiles": []any{}, "discover": []any{}}
		if text == "" {
			return ok(w, out)
		}
		like := "%" + text + "%"
		lib, err := s.DB.Rows(ctx, `SELECT id, media_type, title, year, poster_url, status, monitored, series_status FROM media_items WHERE title LIKE ? OR original_title LIKE ? OR aliases_json LIKE ? ORDER BY (title LIKE ?) DESC, sort_title LIMIT 12`, like, like, like, text+"%")
		if err != nil {
			return err
		}
		for _, m := range lib {
			m["monitored"] = m["monitored"] == int64(1)
		}
		out["library"] = lib
		tiles, err := s.DB.Rows(ctx, `SELECT id, title, url, icon, category, embed, min_role, health_status FROM portal_tiles WHERE title LIKE ? OR category LIKE ? ORDER BY position LIMIT 8`, like, like)
		if err != nil {
			return err
		}
		visible := []map[string]any{}
		for _, t := range tiles {
			min, _ := t["min_role"].(string)
			if p.Role.AtLeast(auth.Role(min)) {
				t["embed"] = t["embed"] == int64(1)
				visible = append(visible, t)
			}
		}
		out["tiles"] = visible
		if p.Role.AtLeast(auth.RoleRequester) && s.Meta.Configured() && len(text) >= 2 {
			if sums, err := s.Meta.Search(ctx, "", text, 0); err == nil {
				if len(sums) > 8 {
					sums = sums[:8]
				}
				out["discover"] = s.annotate(r, sums)
			}
		}
		return ok(w, out)
	})
}

func (s *Server) taskRoutes() {
	s.handle("GET /api/v1/tasks", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		return ok(w, s.Sched.Statuses())
	})
	s.handle("POST /api/v1/tasks/{name}/run", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		if err := s.Sched.Trigger(r.PathValue("name")); err != nil {
			return errNotFound
		}
		s.audit(r, "task.run", r.PathValue("name"), nil)
		return ok(w, map[string]any{"ok": true})
	})
}
