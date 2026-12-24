package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/engine"
	"github.com/usersaynoso/marrow/internal/mediafiles"
	"github.com/usersaynoso/marrow/internal/mediainfo"
	"github.com/usersaynoso/marrow/internal/mediasync"
	"github.com/usersaynoso/marrow/internal/naming"
	"github.com/usersaynoso/marrow/internal/player"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/storage"
)

func (s *Server) phase4Routes() {
	s.deleteItemFiles = func(ctx context.Context, itemID int64) error { return s.Files.DeleteItemFiles(byUser(ctx), itemID) }
	// ffmpeg reads remote files through this; the token is its credential.
	s.mux.HandleFunc("GET /api/v1/internal/raw/{token}", s.Files.ServeRaw)
	s.storageRoutes()
	s.rootFolderRoutes()
	s.trashRoutes()
	s.mediaServerRoutes()
	s.playerRoutes()
	s.phase5Routes()
}

// byUser names the signed-in user to the file service, for the history.
func byUser(ctx context.Context) context.Context {
	if p, _ := ctx.Value(principalKey).(*auth.Principal); p != nil {
		return mediafiles.WithActor(ctx, p.Username)
	}
	return ctx
}

// jsonRaw passes a stored JSON column through as JSON rather than a string.
func jsonRaw(s string) any {
	if s == "" || !json.Valid([]byte(s)) {
		return nil
	}
	return json.RawMessage(s)
}

func cfgStr(cfg map[string]any, key string) string {
	v, _ := cfg[key].(string)
	return strings.TrimSpace(v)
}

// ------------------------------------------------------------------ storage

// prepareStorage completes a backend's settings before they are stored or
// tested: it keeps the encryption salt, creates one when encryption is first
// switched on, and pins an SFTP server's host key on first contact.
func (s *Server) prepareStorage(ctx context.Context, kind string, cfg, stored map[string]any) (hostKey string, err error) {
	if !storage.Remote(kind) {
		return "", nil
	}
	// The salt is fixed for the life of the backend: changing it would make
	// every encrypted file unreadable.
	if salt := cfgStr(stored, "encryption_salt"); salt != "" {
		cfg["encryption_salt"] = salt
	} else if on, _ := cfg["encrypt"].(bool); on {
		cfg["encryption_salt"] = storage.NewSalt()
	} else {
		delete(cfg, "encryption_salt")
	}
	if kind == "sftp" && cfgStr(cfg, "host_key") == "" {
		key, err := storage.SFTPHostKey(ctx, cfg)
		if err != nil {
			return "", badRequest("%v", err)
		}
		cfg["host_key"] = key
		hostKey = key
	}
	return hostKey, nil
}

func (s *Server) storageRoutes() {
	kindOK := func(k string) bool {
		for _, x := range storage.Kinds {
			if x == k {
				return true
			}
		}
		return false
	}
	s.registerResource(resource{
		name: "storage-backends", table: "storage_backends", cols: []string{"name", "kind", "enabled"}, bools: []string{"enabled"}, config: true,
		read: auth.RoleAdmin, write: auth.RoleAdmin, order: "id", stamp: "created_at",
		validate: func(r *http.Request, row map[string]any, cfg map[string]any) error {
			ctx := r.Context()
			id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
			var current, enc string
			if id > 0 {
				if err := s.DB.QueryRowContext(ctx, `SELECT kind, config_enc FROM storage_backends WHERE id = ?`, id).Scan(&current, &enc); err != nil {
					return errNotFound
				}
			}
			kind, _ := row["kind"].(string)
			if kind == "" {
				kind = current
			}
			if !kindOK(kind) {
				return badRequest("the storage type must be one of: %s", strings.Join(storage.Kinds, ", "))
			}
			if current != "" && kind != current {
				return badRequest("a storage's type cannot be changed - add a new one instead")
			}
			if name, ok := row["name"].(string); ok && strings.TrimSpace(name) == "" {
				return badRequest("give the storage a name")
			}
			if kind == "local" {
				var n int
				_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM storage_backends WHERE kind = 'local' AND id != ?`, id).Scan(&n)
				if n > 0 {
					return badRequest("this server's disks are already set up as a storage - add folders to it under Library folders")
				}
				for k := range cfg {
					delete(cfg, k)
				}
				return nil
			}
			stored := s.storedConfig(enc)
			if id > 0 {
				was, _ := stored["encrypt"].(bool)
				now, _ := cfg["encrypt"].(bool)
				var files int
				_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_files WHERE storage_backend_id = ?`, id).Scan(&files)
				if was != now && files > 0 {
					return badRequest("encryption cannot be switched once a storage holds files: the %d already there would become unreadable", files)
				}
			}
			if _, err := s.prepareStorage(ctx, kind, cfg, stored); err != nil {
				return err
			}
			if _, err := s.Store.Build(kind, cfg); err != nil {
				return badRequest("%v", err)
			}
			return nil
		},
		canDelete: func(ctx context.Context, id int64) error {
			var kind string
			var titles, files, trashed int
			_ = s.DB.QueryRowContext(ctx, `SELECT kind FROM storage_backends WHERE id = ?`, id).Scan(&kind)
			if kind == "local" {
				return badRequest("this server's own disks cannot be removed")
			}
			_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items WHERE storage_backend_id = ?`, id).Scan(&titles)
			_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_files WHERE storage_backend_id = ?`, id).Scan(&files)
			_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM trash WHERE storage_backend_id = ?`, id).Scan(&trashed)
			if titles+files+trashed > 0 {
				return errf(http.StatusConflict, "this storage still holds %d titles, %d files and %d trashed files. Move the titles elsewhere and empty the trash first", titles, files, trashed)
			}
			return nil
		},
		decorate: func(_ context.Context, row map[string]any) {
			kind, _ := row["kind"].(string)
			row["remote"], row["metered"] = storage.Remote(kind), storage.Metered(kind)
			if cfg, ok := row["config"].(map[string]any); ok {
				// Not a secret, but not something to edit either.
				delete(cfg, "encryption_salt")
			}
		},
	})

	s.handle("POST /api/v1/storage-backends/test", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			ID     int64          `json:"id"`
			Kind   string         `json:"kind"`
			Config map[string]any `json:"config"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		stored := map[string]any{}
		if in.ID > 0 {
			var enc string
			if err := s.DB.QueryRowContext(r.Context(), `SELECT kind, config_enc FROM storage_backends WHERE id = ?`, in.ID).Scan(&in.Kind, &enc); err != nil {
				return errNotFound
			}
			stored = s.storedConfig(enc)
		}
		if !kindOK(in.Kind) {
			return badRequest("unknown storage type")
		}
		if in.Kind == "local" {
			return ok(w, map[string]any{"ok": true, "message": "This server's disks need no connection. Add folders under Library folders."})
		}
		// With no settings sent, test what is saved.
		cfg := stored
		if in.Config != nil {
			cfg = secrets.MergeMasked(in.Config, stored)
		}
		hostKey, err := s.prepareStorage(r.Context(), in.Kind, cfg, stored)
		if err != nil {
			return err
		}
		b, err := s.Store.Build(in.Kind, cfg)
		if err != nil {
			return badRequest("%v", err)
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		if err := b.Test(ctx); err != nil {
			return errf(http.StatusBadGateway, "%v", err)
		}
		out := map[string]any{"ok": true, "message": "Connected, and Marrow can read and write."}
		if hostKey != "" {
			out["host_key"] = hostKey
			out["message"] = "Connected. The server's host key (" + hostKey + ") will be remembered when you save."
		}
		if sp, ok := b.(storage.Spacer); ok {
			if free, total, err := sp.Free(ctx); err == nil {
				out["free_bytes"], out["total_bytes"] = free, total
			}
		}
		return ok(w, out)
	})

	// Browse lists folders, for choosing a library folder.
	s.handle("GET /api/v1/storage-backends/{id}/browse", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		b, meta, err := s.Store.Get(r.Context(), id)
		if err != nil {
			return badRequest("%v", err)
		}
		dir := r.URL.Query().Get("path")
		type entry struct {
			Name string `json:"name"`
			Path string `json:"path"`
		}
		out := []entry{}
		parent := ""
		if meta.Kind == "local" {
			if dir == "" {
				dir = string(filepath.Separator)
				if home, err := os.UserHomeDir(); err == nil && !s.Runtime.InContainer {
					dir = home
				}
			}
			dir = filepath.Clean(dir)
			if !filepath.IsAbs(dir) {
				return badRequest("the path must be absolute")
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				return badRequest("cannot open %s: %v", dir, errors.Unwrap(err))
			}
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".") {
					continue
				}
				full := filepath.Join(dir, e.Name())
				if st, err := os.Stat(full); err == nil && st.IsDir() {
					out = append(out, entry{Name: e.Name(), Path: filepath.ToSlash(full)})
				}
			}
			if p := filepath.Dir(dir); p != dir {
				parent = filepath.ToSlash(p)
			}
			dir = filepath.ToSlash(dir)
		} else {
			ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
			defer cancel()
			list, err := b.List(ctx, dir)
			if err != nil && !errors.Is(err, storage.ErrNotFound) {
				return errf(http.StatusBadGateway, "%v", err)
			}
			for _, i := range list {
				if i.Dir && !strings.HasPrefix(i.Name, ".") {
					out = append(out, entry{Name: i.Name, Path: i.Key})
				}
			}
			dir = strings.Trim(dir, "/")
			if dir != "" {
				parent = strings.Trim(filepath.ToSlash(filepath.Dir(dir)), "./")
			}
		}
		sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
		return ok(w, map[string]any{"path": dir, "parent": parent, "at_root": parent == "" && (meta.Kind != "local" || dir == "/"), "folders": out})
	})

	s.handle("GET /api/v1/settings/files", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		return ok(w, s.Files.Config(r.Context()))
	})
	s.handle("PUT /api/v1/settings/files", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in mediafiles.Config
		if err := decode(r, &in); err != nil {
			return err
		}
		if err := s.Files.SaveConfig(r.Context(), in); err != nil {
			return badRequest("%v", err)
		}
		s.audit(r, "settings.files", "", nil)
		return ok(w, s.Files.Config(r.Context()))
	})
}

// -------------------------------------------------------------- root folders

func (s *Server) rootFolderRoutes() {
	s.registerResource(resource{
		name: "root-folders", table: "root_folders", cols: []string{"storage_backend_id", "path", "media_type", "naming_preset", "naming_template"},
		read: auth.RoleEditor, write: auth.RoleAdmin, order: "media_type, id",
		validate: func(r *http.Request, row map[string]any, _ map[string]any) error {
			ctx := r.Context()
			id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
			cur := map[string]any{}
			if id > 0 {
				c, found, err := s.DB.Row(ctx, `SELECT storage_backend_id, path, media_type, naming_preset, naming_template FROM root_folders WHERE id = ?`, id)
				if err != nil || !found {
					return errNotFound
				}
				cur = c
			}
			get := func(k string) any {
				if v, ok := row[k]; ok {
					return v
				}
				return cur[k]
			}
			mediaType, _ := get("media_type").(string)
			if mediaType != "movie" && mediaType != "tv" {
				return badRequest("choose whether the folder holds films or series")
			}
			backendID, _ := get("storage_backend_id").(int64)
			_, meta, err := s.Store.Get(ctx, backendID)
			if err != nil {
				return badRequest("choose where the folder is stored")
			}
			p, _ := get("path").(string)
			p = strings.TrimSpace(p)
			if p == "" {
				return badRequest("a folder path is required")
			}
			if meta.Kind == "local" {
				p = filepath.Clean(p)
				if !filepath.IsAbs(p) {
					return badRequest("the folder must be a full path, such as /mnt/media/Films")
				}
				if err := os.MkdirAll(p, 0o755); err != nil {
					return badRequest("Marrow could not create %s: %v", p, errors.Unwrap(err))
				}
				if err := storage.TestDir(p); err != nil {
					return badRequest("%v", err)
				}
				p = filepath.ToSlash(p)
			} else {
				clean, err := storage.CleanKey(p)
				if err != nil {
					return badRequest("that is not a valid folder path")
				}
				p = strings.Trim(clean, "/")
			}
			if id > 0 && (p != cur["path"] || backendID != cur["storage_backend_id"]) {
				var used int
				_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items WHERE storage_backend_id = ? AND root_path = ?`, cur["storage_backend_id"], cur["path"]).Scan(&used)
				if used > 0 {
					return badRequest("%d titles live in this folder, so it cannot be pointed somewhere else. Add a new folder instead", used)
				}
			}
			row["path"] = p
			preset, _ := get("naming_preset").(string)
			known := false
			for _, np := range naming.Presets {
				known = known || np.ID == preset
			}
			if !known {
				row["naming_preset"] = naming.DefaultPreset
			}
			tmpl, _ := get("naming_template").(string)
			if err := naming.Validate(tmpl, mediaType); err != nil {
				return badRequest("%v", err)
			}
			return nil
		},
		canDelete: func(ctx context.Context, id int64) error {
			var titles int
			_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items m JOIN root_folders r ON r.storage_backend_id = m.storage_backend_id AND r.path = m.root_path WHERE r.id = ?`, id).Scan(&titles)
			if titles > 0 {
				return errf(http.StatusConflict, "%d titles live in this folder. Move them to another folder first", titles)
			}
			return nil
		},
		decorate: func(ctx context.Context, row map[string]any) {
			id, _ := row["storage_backend_id"].(int64)
			var name, kind string
			_ = s.DB.QueryRowContext(ctx, `SELECT name, kind FROM storage_backends WHERE id = ?`, id).Scan(&name, &kind)
			row["backend_name"], row["backend_kind"] = name, kind
			preset, _ := row["naming_preset"].(string)
			tmpl, _ := row["naming_template"].(string)
			mediaType, _ := row["media_type"].(string)
			row["example"], _ = naming.Example(naming.Template(preset, tmpl, mediaType), mediaType)
			p, _ := row["path"].(string)
			var titles int
			_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items WHERE storage_backend_id = ? AND root_path = ?`, id, p).Scan(&titles)
			row["titles"] = titles
			if kind == "local" {
				if free, total, err := storage.FreeAt(ctx, filepath.FromSlash(p)); err == nil {
					row["free_bytes"], row["total_bytes"] = free, total
				} else {
					row["missing"] = true
				}
			}
		},
	})

	s.handle("GET /api/v1/naming", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		type preset struct {
			naming.Preset
			MovieExample string `json:"movie_example"`
			TVExample    string `json:"tv_example"`
		}
		out := make([]preset, 0, len(naming.Presets))
		for _, p := range naming.Presets {
			m, _ := naming.Example(p.Movie, "movie")
			t, _ := naming.Example(p.TV, "tv")
			out = append(out, preset{Preset: p, MovieExample: m, TVExample: t})
		}
		return ok(w, map[string]any{"presets": out, "tokens": naming.Tokens, "default": naming.DefaultPreset})
	})
	s.handle("POST /api/v1/naming/preview", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Preset    string `json:"preset"`
			Template  string `json:"template"`
			MediaType string `json:"media_type"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if in.MediaType != "tv" {
			in.MediaType = "movie"
		}
		if err := naming.Validate(in.Template, in.MediaType); err != nil {
			return ok(w, map[string]any{"error": err.Error()})
		}
		example, err := naming.Example(naming.Template(in.Preset, in.Template, in.MediaType), in.MediaType)
		if err != nil {
			return ok(w, map[string]any{"error": err.Error()})
		}
		return ok(w, map[string]any{"example": example})
	})
}

// -------------------------------------------------------------------- trash

func (s *Server) trashRoutes() {
	s.handle("GET /api/v1/trash", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		list, err := s.Files.TrashList(r.Context())
		if err != nil {
			return err
		}
		return ok(w, map[string]any{"entries": list, "trash_days": s.Files.Config(r.Context()).TrashDays})
	})
	s.handle("POST /api/v1/trash/{id}/restore", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		fileID, err := s.Files.Restore(byUser(r.Context()), id)
		if err != nil {
			return errf(http.StatusConflict, "%v", err)
		}
		s.audit(r, "trash.restore", fmt.Sprint(id), nil)
		// Embedded subtitle tracks were dropped with the old row.
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			_, _ = s.Subs.ScanEmbedded(ctx, fileID)
		}()
		return ok(w, map[string]any{"file_id": fileID})
	})
	s.handle("DELETE /api/v1/trash/{id}", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if err := s.Files.Purge(byUser(r.Context()), id); err != nil {
			return errf(http.StatusBadGateway, "%v", err)
		}
		s.audit(r, "trash.purge", fmt.Sprint(id), nil)
		return noContent(w)
	})
	s.handle("DELETE /api/v1/trash", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		n, err := s.Files.EmptyTrash(byUser(r.Context()))
		s.audit(r, "trash.empty", "", map[string]any{"files": n})
		if err != nil {
			return errf(http.StatusBadGateway, "%d files were deleted, then: %v", n, err)
		}
		return ok(w, map[string]any{"deleted": n})
	})

	// Deleting one file sends it to the trash. With ?blocklist=true the
	// release it came from is never grabbed again, and another is looked for.
	s.handle("DELETE /api/v1/files/{id}", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		var rel engine.FileRelease
		block := r.URL.Query().Get("blocklist") == "true"
		if block {
			rel, block = s.Engine.ReleaseOfFile(r.Context(), id)
		}
		if err := s.Files.Remove(byUser(r.Context()), id, mediafiles.Removal{Reason: "deleted", Blocked: block}); err != nil {
			if errors.Is(err, mediafiles.ErrNoFile) {
				return errNotFound
			}
			return errf(http.StatusBadGateway, "%v", err)
		}
		if block {
			s.Engine.RejectRelease(context.WithoutCancel(r.Context()), rel)
		}
		s.audit(r, "file.delete", fmt.Sprint(id), map[string]any{"blocklist": block})
		return noContent(w)
	})

	// Retry an import that was held, optionally overruling the checks.
	s.handle("POST /api/v1/queue/{id}/import", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		var in struct {
			Force bool `json:"force"`
		}
		_ = decode(r, &in)
		var status string
		if err := s.DB.QueryRowContext(r.Context(), `SELECT status FROM queue_items WHERE id = ?`, id).Scan(&status); err != nil {
			return errNotFound
		}
		if status != "quarantined" && status != "completed" {
			return errf(http.StatusConflict, "that download is %s, so there is nothing to import", status)
		}
		s.audit(r, "queue.import", fmt.Sprint(id), map[string]any{"force": in.Force})
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Hour)
			defer cancel()
			if err := s.Importer.Import(ctx, id, in.Force); err != nil {
				s.Log.Warn("import did not run", "queue", id, "err", err)
			}
		}()
		writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
		return nil
	})
}

// ------------------------------------------------------------ media servers

func (s *Server) mediaServerRoutes() {
	s.registerResource(resource{
		name: "media-servers", table: "sync_targets", cols: []string{"name", "kind", "enabled"}, bools: []string{"enabled"}, config: true,
		read: auth.RoleAdmin, write: auth.RoleAdmin, order: "id",
		validate: func(r *http.Request, row map[string]any, cfg map[string]any) error {
			kind, _ := row["kind"].(string)
			if kind == "" {
				id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
				_ = s.DB.QueryRowContext(r.Context(), `SELECT kind FROM sync_targets WHERE id = ?`, id).Scan(&kind)
			}
			if _, err := mediasync.FromConfig(kind, cfg); err != nil {
				return badRequest("%v", err)
			}
			return nil
		},
	})
	s.handle("POST /api/v1/media-servers/test", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			ID     int64          `json:"id"`
			Kind   string         `json:"kind"`
			Config map[string]any `json:"config"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		stored := map[string]any{}
		if in.ID > 0 {
			var enc string
			if err := s.DB.QueryRowContext(r.Context(), `SELECT config_enc FROM sync_targets WHERE id = ?`, in.ID).Scan(&enc); err != nil {
				return errNotFound
			}
			stored = s.storedConfig(enc)
		}
		cfg := stored
		if in.Config != nil {
			cfg = secrets.MergeMasked(in.Config, stored)
		}
		if in.ID > 0 && in.Kind == "" {
			_ = s.DB.QueryRowContext(r.Context(), `SELECT kind FROM sync_targets WHERE id = ?`, in.ID).Scan(&in.Kind)
		}
		t, err := mediasync.FromConfig(in.Kind, cfg)
		if err != nil {
			return badRequest("%v", err)
		}
		msg, err := s.Sync.Test(r.Context(), t)
		if err != nil {
			return errf(http.StatusBadGateway, "%v", err)
		}
		return ok(w, map[string]any{"ok": true, "message": msg})
	})
	// Where a title can be opened on the media servers.
	s.handle("GET /api/v1/library/{id}/links", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		var mediaType, title string
		var year int
		var tmdb *int64
		if err := s.DB.QueryRowContext(r.Context(), `SELECT media_type, title, year, tmdb_id FROM media_items WHERE id = ?`, id).Scan(&mediaType, &title, &year, &tmdb); err != nil {
			return errNotFound
		}
		var tid int64
		if tmdb != nil {
			tid = *tmdb
		}
		return ok(w, s.Sync.Links(r.Context(), mediaType, title, year, tid))
	})
}

// ------------------------------------------------------------------- player

func playErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, mediafiles.ErrNoFile):
		return errNotFound
	case errors.Is(err, mediainfo.ErrNotMedia):
		return errf(http.StatusUnprocessableEntity, "%v", err)
	case errors.Is(err, player.ErrNoFFmpeg), errors.Is(err, mediainfo.ErrNoFFprobe):
		return errf(http.StatusPreconditionFailed, "%v", err)
	}
	var he *HTTPError
	if errors.As(err, &he) {
		return err
	}
	return errf(http.StatusBadGateway, "%v", err)
}

func (s *Server) playerRoutes() {
	s.handle("GET /api/v1/files/{id}/playback", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		p, err := s.Player.Info(r.Context(), id)
		if err != nil {
			return playErr(err)
		}
		tracks, _ := s.Subs.Tracks(r.Context(), id)
		var episode map[string]any
		if row, found, _ := s.DB.Row(r.Context(), `SELECT e.season_number, e.episode_number, e.title FROM media_files f JOIN episodes e ON e.id = f.episode_id WHERE f.id = ?`, id); found {
			episode = row
		}
		out := map[string]any{"playback": p, "subtitles": tracks, "episode": episode, "previous": nil, "next": nil}
		if episode != nil {
			prev, next, err := s.Player.Neighbours(r.Context(), id)
			if err != nil {
				return err
			}
			if prev != nil {
				out["previous"] = prev
			}
			if next != nil {
				out["next"] = next
			}
		}
		var poster string
		_ = s.DB.QueryRowContext(r.Context(), `SELECT poster_url FROM media_items WHERE id = ?`, p.ItemID).Scan(&poster)
		out["poster_url"] = poster
		if out["position"], err = s.positionIn(r, p.ItemID, id); err != nil {
			return err
		}
		return ok(w, out)
	})
	s.handle("GET /api/v1/files/{id}/stream", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		return playErr(s.Player.Stream(w, r, id, r.URL.Query().Get("download") == "1"))
	})
	s.handle("POST /api/v1/files/{id}/hls", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		var in struct {
			Audio *int    `json:"audio"`
			Start float64 `json:"start"` // where to begin, in seconds
		}
		_ = decode(r, &in)
		audio := -1
		if in.Audio != nil {
			audio = *in.Audio
		}
		session, start, err := s.Player.HLSStartAt(r.Context(), id, audio, in.Start)
		if err != nil {
			return playErr(err)
		}
		return ok(w, map[string]any{"session": session, "start": start, "reached": s.Player.HLSReached(session), "url": fmt.Sprintf("/api/v1/files/%d/hls/%s/index.m3u8", id, session)})
	})
	s.handle("GET /api/v1/files/{id}/hls/{session}/{name}", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		s.Player.HLSServe(w, r, r.PathValue("session"), r.PathValue("name"))
		return nil
	})
}
