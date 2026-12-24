package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/usersaynoso/marrow/internal/app"
	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/library"
)

func (s *Server) libraryRoutes() {
	s.handle("GET /api/v1/library", auth.RoleViewer, s.listLibrary)
	s.handle("POST /api/v1/library", auth.RoleEditor, s.addToLibrary)
	s.handle("GET /api/v1/library/{id}", auth.RoleViewer, s.getLibraryItem)
	s.handle("PATCH /api/v1/library/{id}", auth.RoleEditor, s.patchLibraryItem)
	s.handle("DELETE /api/v1/library/{id}", auth.RoleEditor, s.deleteLibraryItem)
	s.handle("POST /api/v1/library/{id}/refresh", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if err := s.Library.Refresh(r.Context(), id); err != nil {
			return metaErr(err)
		}
		return s.getLibraryItem(w, r)
	})
	s.handle("PUT /api/v1/library/{id}/seasons/{n}", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil {
			return errNotFound
		}
		var in struct {
			Monitored bool `json:"monitored"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if err := s.Library.SetSeasonMonitored(r.Context(), id, n, in.Monitored); err != nil {
			return metaErr(err)
		}
		return s.getLibraryItem(w, r)
	})
	s.handle("PUT /api/v1/library/{id}/episodes", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		var in struct {
			IDs       []int64 `json:"ids"`
			Monitored bool    `json:"monitored"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if err := s.Library.SetEpisodesMonitored(r.Context(), id, in.IDs, in.Monitored); err != nil {
			return metaErr(err)
		}
		return s.getLibraryItem(w, r)
	})
	s.handle("GET /api/v1/library/options", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		roots, err := s.DB.Rows(ctx, `SELECT r.id, r.storage_backend_id, r.path, r.media_type, b.name AS backend_name, b.kind AS backend_kind FROM root_folders r JOIN storage_backends b ON b.id = r.storage_backend_id ORDER BY r.id`)
		if err != nil {
			return err
		}
		presets, err := s.Presets.List(ctx)
		if err != nil {
			return err
		}
		var def app.LibraryDefaults
		_, _ = s.Settings.Get(ctx, app.LibraryDefaultsKey, &def)
		return ok(w, map[string]any{"roots": roots, "presets": presets, "defaults": def, "monitor_modes": library.MonitorModes, "orderings": library.Orderings, "metadata_configured": s.Meta.Configured()})
	})
	s.handle("PUT /api/v1/settings/library-defaults", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in app.LibraryDefaults
		if err := decode(r, &in); err != nil {
			return err
		}
		if err := s.Settings.Set(r.Context(), app.LibraryDefaultsKey, in); err != nil {
			return err
		}
		s.audit(r, "settings.library_defaults", "", nil)
		return ok(w, in)
	})
}

var itemBools = []string{"monitored", "season_packs_first", "specials_enabled"}

func presentItem(row map[string]any) {
	for _, b := range itemBools {
		if v, ok := row[b].(int64); ok {
			row[b] = v != 0
		}
	}
	for _, j := range []string{"aliases_json", "genres_json"} {
		if str, ok := row[j].(string); ok {
			row[strings.TrimSuffix(j, "_json")] = json.RawMessage(str)
			delete(row, j)
		}
	}
}

func (s *Server) listLibrary(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	where, args := []string{"1"}, []any{}
	if t := q.Get("type"); t == "movie" || t == "tv" {
		where = append(where, "m.media_type = ?")
		args = append(args, t)
	}
	if st := q.Get("status"); st != "" {
		where = append(where, "m.status = ?")
		args = append(args, st)
	}
	if mon := q.Get("monitored"); mon == "1" || mon == "0" {
		where = append(where, "m.monitored = ?")
		args = append(args, mon == "1")
	}
	if text := strings.TrimSpace(q.Get("q")); text != "" {
		where = append(where, "(m.title LIKE ? OR m.original_title LIKE ?)")
		args = append(args, "%"+text+"%", "%"+text+"%")
	}
	order := "m.sort_title"
	switch q.Get("sort") {
	case "added":
		order = "m.added_at DESC"
	case "year":
		order = "m.year DESC, m.sort_title"
	case "release":
		order = "m.release_date DESC"
	}
	// The library pages count and filter what they are given, so a list of one
	// type is always whole.
	limit := " LIMIT 5000"
	if t := q.Get("type"); t == "movie" || t == "tv" {
		limit = ""
	}
	// Specials are left out of all three episode numbers. "Missing" has aired
	// and is not here; an episode still to come is not missing.
	rows, err := s.DB.Rows(r.Context(), `SELECT m.id, m.media_type, m.tmdb_id, m.title, m.year, m.poster_url, m.status, m.monitored, m.preset_id, m.runtime_seconds, m.release_date, m.series_status, m.added_at, m.root_path, m.storage_backend_id, m.genres_json,
		(SELECT COUNT(*) FROM episodes e WHERE e.media_item_id = m.id AND e.season_number > 0) AS episode_count,
		(SELECT COUNT(*) FROM episodes e WHERE e.media_item_id = m.id AND e.season_number > 0 AND e.status = 'available') AS episode_have,
		(SELECT COUNT(*) FROM episodes e WHERE e.media_item_id = m.id AND e.season_number > 0 AND e.status = 'wanted') AS episode_missing,
		(SELECT COALESCE(SUM(f.size_bytes), 0) FROM media_files f WHERE f.media_item_id = m.id AND f.trashed_at IS NULL) AS size_bytes
		FROM media_items m WHERE `+strings.Join(where, " AND ")+` ORDER BY `+order+limit, args...)
	if err != nil {
		return err
	}
	for _, row := range rows {
		presentItem(row)
	}
	return ok(w, rows)
}

func (s *Server) addToLibrary(w http.ResponseWriter, r *http.Request) error {
	var in library.AddOptions
	if err := decode(r, &in); err != nil {
		return err
	}
	in.AddedBy = principalOf(r).UserID
	id, created, err := s.Library.Add(r.Context(), in)
	if err != nil {
		if errors.Is(err, library.ErrExcluded) {
			return errf(http.StatusConflict, "%v", err)
		}
		if strings.Contains(err.Error(), "required") || strings.Contains(err.Error(), "must be") {
			return badRequest("%v", err)
		}
		return metaErr(err)
	}
	if created {
		s.audit(r, "library.add", strconv.FormatInt(id, 10), map[string]any{"tmdb_id": in.TMDBID, "type": in.MediaType})
	}
	return ok(w, map[string]any{"id": id, "created": created})
}

func (s *Server) getLibraryItem(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	ctx := r.Context()
	item, found, err := s.DB.Row(ctx, `SELECT * FROM media_items WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if !found {
		return errNotFound
	}
	presentItem(item)
	files, err := s.DB.Rows(ctx, `SELECT id, episode_id, storage_backend_id, storage_key, size_bytes, container, codec, audio_codec, audio_languages, resolution, source, quality_tier, release_group, release_title, duration_seconds, created_at,
		EXISTS (SELECT 1 FROM grab_history h WHERE h.media_item_id = media_files.media_item_id AND h.release_title = media_files.release_title AND h.event = 'grabbed') AS grabbed
		FROM media_files WHERE media_item_id = ? AND trashed_at IS NULL ORDER BY storage_key`, id)
	if err != nil {
		return err
	}
	for _, f := range files {
		f["grabbed"] = f["grabbed"] == int64(1) // Marrow downloaded it, so its release can be blocked
	}
	out := map[string]any{"item": item, "files": files, "seasons": []any{}}
	if item["media_type"] == "tv" {
		seasons, err := s.DB.Rows(ctx, `SELECT id, season_number, title, monitored FROM seasons WHERE media_item_id = ? ORDER BY season_number`, id)
		if err != nil {
			return err
		}
		eps, err := s.DB.Rows(ctx, `SELECT id, season_id, season_number, episode_number, dvd_season, dvd_episode, absolute_number, title, overview, air_date, runtime_seconds, monitored, status FROM episodes WHERE media_item_id = ? ORDER BY season_number, episode_number`, id)
		if err != nil {
			return err
		}
		bySeason := map[int64][]map[string]any{}
		for _, e := range eps {
			e["monitored"] = e["monitored"] == int64(1)
			sid, _ := e["season_id"].(int64)
			bySeason[sid] = append(bySeason[sid], e)
		}
		for _, sn := range seasons {
			sn["monitored"] = sn["monitored"] == int64(1)
			sid, _ := sn["id"].(int64)
			list := bySeason[sid]
			if list == nil {
				list = []map[string]any{}
			}
			sn["episodes"] = list
		}
		out["seasons"] = seasons
	}
	history, _ := s.DB.Rows(ctx, `SELECT id, event, release_title, size_bytes, score, details, created_at FROM grab_history WHERE media_item_id = ? ORDER BY id DESC LIMIT 50`, id)
	if history == nil {
		history = []map[string]any{}
	}
	out["history"] = history
	return ok(w, out)
}

func (s *Server) patchLibraryItem(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	var in map[string]any
	if err := decode(r, &in); err != nil {
		return err
	}
	ctx := r.Context()
	sets, args := []string{}, []any{}
	for _, col := range []string{"monitored", "season_packs_first", "specials_enabled"} {
		if v, ok := in[col].(bool); ok {
			sets = append(sets, col+" = ?")
			args = append(args, v)
		}
	}
	for _, col := range []string{"preset_id", "storage_backend_id"} {
		if v, present := in[col]; present {
			sets = append(sets, col+" = ?")
			if f, ok := v.(float64); ok && f > 0 {
				args = append(args, int64(f))
			} else {
				args = append(args, nil)
			}
		}
	}
	for _, col := range []string{"root_path", "folder"} {
		if v, ok := in[col].(string); ok {
			sets = append(sets, col+" = ?")
			args = append(args, v)
		}
	}
	if v, ok := in["ordering_type"].(string); ok {
		valid := false
		for _, o := range library.Orderings {
			valid = valid || o == v
		}
		if !valid {
			return badRequest("unknown ordering")
		}
		sets = append(sets, "ordering_type = ?")
		args = append(args, v)
		if _, err := s.DB.ExecContext(ctx, `UPDATE episodes SET ordering_type = ? WHERE media_item_id = ?`, v, id); err != nil {
			return err
		}
	}
	if len(sets) > 0 {
		sets = append(sets, "updated_at = ?")
		args = append(args, db.Now(), id)
		res, err := s.DB.ExecContext(ctx, `UPDATE media_items SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
		if err != nil {
			return constraintErr(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errNotFound
		}
	}
	if mode, ok := in["monitor_mode"].(string); ok {
		if err := s.Library.SetMonitorMode(ctx, id, mode); err != nil {
			return badRequest("%v", err)
		}
	} else if _, ok := in["specials_enabled"]; ok {
		var mode string
		if s.DB.QueryRowContext(ctx, `SELECT monitor_mode FROM media_items WHERE id = ? AND media_type = 'tv'`, id).Scan(&mode) == nil {
			_ = s.Library.SetMonitorMode(ctx, id, mode)
		}
	}
	s.audit(r, "library.update", r.PathValue("id"), nil)
	return s.getLibraryItem(w, r)
}

func (s *Server) deleteLibraryItem(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	q := r.URL.Query()
	if q.Get("delete_files") == "1" && s.deleteItemFiles != nil {
		if err := s.deleteItemFiles(r.Context(), id); err != nil {
			return errf(http.StatusBadGateway, "could not remove the files: %v", err)
		}
	}
	// Its downloads go first: once the title is gone nothing remembers them.
	s.Engine.RemoveItemDownloads(context.WithoutCancel(r.Context()), id)
	if err := s.Library.Delete(r.Context(), id, q.Get("exclude") == "1"); err != nil {
		return metaErr(err)
	}
	s.audit(r, "library.delete", r.PathValue("id"), map[string]any{"exclude": q.Get("exclude") == "1", "delete_files": q.Get("delete_files") == "1"})
	return noContent(w)
}
