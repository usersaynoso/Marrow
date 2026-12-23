package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/arrimport"
	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/library"
	"github.com/usersaynoso/marrow/internal/metadata"
	"github.com/usersaynoso/marrow/internal/storage"
)

// importJob tracks the one bulk import that may run at a time.
type importJob struct {
	mu sync.Mutex
	st importStatus
}

type importStatus struct {
	Running    bool     `json:"running"`
	Label      string   `json:"label"`
	Total      int      `json:"total"`
	Done       int      `json:"done"`
	Added      int      `json:"added"`
	Existing   int      `json:"existing"`
	Files      int      `json:"files"`
	Problems   []string `json:"problems"`
	StartedAt  int64    `json:"started_at"`
	FinishedAt int64    `json:"finished_at"`
}

func (j *importJob) snapshot() importStatus {
	j.mu.Lock()
	defer j.mu.Unlock()
	st := j.st
	st.Problems = append([]string{}, j.st.Problems...)
	return st
}

func (j *importJob) start(label string, total int) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.st.Running {
		return false
	}
	j.st = importStatus{Running: true, Label: label, Total: total, StartedAt: db.Now(), Problems: []string{}}
	return true
}

func (j *importJob) update(fn func(st *importStatus)) {
	j.mu.Lock()
	fn(&j.st)
	j.mu.Unlock()
}

func (j *importJob) problem(format string, args ...any) {
	j.update(func(st *importStatus) {
		if len(st.Problems) < 500 {
			st.Problems = append(st.Problems, fmt.Sprintf(format, args...))
		}
	})
}

// work is one title to bring in.
type work struct {
	Label     string
	MediaType string
	TMDBID    int64
	TVDBID    int64
	IMDBID    string
	Title     string
	Year      int
	Monitored bool
	Seasons   []int
	Episodes  []arrimport.EpisodeFlag
	Folder    string // absolute path of existing files as Marrow sees it, "" for none
}

type rootRow struct {
	ID        int64
	BackendID int64
	Path      string
	MediaType string
	Kind      string
}

func (s *Server) rootFolders(ctx context.Context) ([]rootRow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT r.id, r.storage_backend_id, r.path, r.media_type, b.kind FROM root_folders r JOIN storage_backends b ON b.id = r.storage_backend_id ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []rootRow
	for rows.Next() {
		var r rootRow
		if err := rows.Scan(&r.ID, &r.BackendID, &r.Path, &r.MediaType, &r.Kind); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// resolveTMDB finds the TMDB id for a title known by another id or by name.
func (s *Server) resolveTMDB(ctx context.Context, w work) (int64, error) {
	if w.TMDBID > 0 {
		return w.TMDBID, nil
	}
	pick := func(list []metadata.Summary) int64 {
		for _, m := range list {
			if m.MediaType == w.MediaType {
				return m.TMDBID
			}
		}
		return 0
	}
	if w.TVDBID > 0 {
		if list, err := s.Meta.FindExternal(ctx, "tvdb_id", strconv.FormatInt(w.TVDBID, 10)); err != nil {
			return 0, err
		} else if id := pick(list); id > 0 {
			return id, nil
		}
	}
	if w.IMDBID != "" {
		if list, err := s.Meta.FindExternal(ctx, "imdb_id", w.IMDBID); err != nil {
			return 0, err
		} else if id := pick(list); id > 0 {
			return id, nil
		}
	}
	if w.Title == "" {
		return 0, errors.New("nothing to identify it by")
	}
	list, err := s.Meta.Search(ctx, w.MediaType, w.Title, w.Year)
	if err != nil {
		return 0, err
	}
	// Take a search result only when it is plainly the same title: a wrong
	// guess would file someone's films under the wrong name.
	want := arrimport.Norm(w.Title)
	for _, m := range list {
		same := arrimport.Norm(m.Title) == want || arrimport.Norm(m.OriginalTitle) == want
		yearOK := w.Year == 0 || m.Year == 0 || abs(m.Year-w.Year) <= 1
		if same && yearOK && m.MediaType == w.MediaType {
			return m.TMDBID, nil
		}
	}
	return 0, errors.New("no confident match on TMDB")
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// runImport adds each title, then takes on any files it already has.
func (s *Server) runImport(items []work, presetID *int64, fallback map[string]*rootRow, roots []rootRow, userID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Hour)
	defer cancel()
	no := false
	for _, w := range items {
		if ctx.Err() != nil {
			break
		}
		func() {
			defer s.importJob.update(func(st *importStatus) { st.Done++ })
			tmdb, err := s.resolveTMDB(ctx, w)
			if err != nil {
				s.importJob.problem("%s: %v", w.Label, err)
				return
			}
			// Existing files decide the library folder: they are not moved.
			root := fallback[w.MediaType]
			if w.Folder != "" {
				root = nil
				for i := range roots {
					r := &roots[i]
					if r.Kind == "local" && r.MediaType == w.MediaType && storage.Within(w.Folder, filepath.FromSlash(r.Path)) && filepath.Clean(w.Folder) != filepath.Clean(filepath.FromSlash(r.Path)) {
						root = r
						break
					}
				}
				if root == nil {
					root = fallback[w.MediaType]
					s.importJob.problem("%s: its files at %s are not inside any library folder, so it was added without them", w.Label, w.Folder)
					w.Folder = ""
				}
			}
			if root == nil {
				s.importJob.problem("%s: there is no library folder for %s", w.Label, map[string]string{"movie": "films", "tv": "series"}[w.MediaType])
				return
			}
			mon := w.Monitored
			opts := library.AddOptions{MediaType: w.MediaType, TMDBID: tmdb, PresetID: presetID, StorageBackendID: &root.BackendID, RootPath: root.Path,
				Monitored: &mon, SearchOnAdd: &no, Seasons: w.Seasons, AddedBy: userID, IgnoreExclusion: true}
			if w.MediaType == "tv" && !w.Monitored {
				opts.MonitorMode = "none"
			}
			id, created, err := s.Library.Add(ctx, opts)
			if err != nil {
				s.importJob.problem("%s: %v", w.Label, err)
				return
			}
			s.importJob.update(func(st *importStatus) {
				if created {
					st.Added++
				} else {
					st.Existing++
				}
			})
			// Episodes chosen one by one keep their own setting. A title that
			// was already here is left as it is.
			if created && len(w.Episodes) > 0 {
				byState := map[bool][]int64{}
				for _, ep := range w.Episodes {
					var epID int64
					if s.DB.QueryRowContext(ctx, `SELECT id FROM episodes WHERE media_item_id = ? AND season_number = ? AND episode_number = ?`, id, ep.Season, ep.Episode).Scan(&epID) == nil {
						byState[ep.Monitored] = append(byState[ep.Monitored], epID)
					}
				}
				for on, ids := range byState {
					if err := s.Library.SetEpisodesMonitored(ctx, id, ids, on); err != nil {
						s.importJob.problem("%s: its episode monitoring could not be copied: %v", w.Label, err)
					}
				}
			}
			if w.Folder == "" {
				return
			}
			// An existing title keeps its own folder; only adopt when the
			// files are inside it.
			var itemRoot string
			var itemBackend int64
			_ = s.DB.QueryRowContext(ctx, `SELECT COALESCE(storage_backend_id, 0), root_path FROM media_items WHERE id = ?`, id).Scan(&itemBackend, &itemRoot)
			if itemBackend != root.BackendID || itemRoot != root.Path {
				if created {
					_, _ = s.DB.ExecContext(ctx, `UPDATE media_items SET storage_backend_id = ?, root_path = ? WHERE id = ?`, root.BackendID, root.Path, id)
				} else {
					s.importJob.problem("%s: already in the library under another folder, so its files at %s were left alone", w.Label, w.Folder)
					return
				}
			}
			res, err := s.Importer.Adopt(ctx, id, w.Folder)
			if err != nil {
				s.importJob.problem("%s: %v", w.Label, err)
				return
			}
			s.importJob.update(func(st *importStatus) { st.Files += res.Files })
			for _, sk := range res.Skipped {
				s.importJob.problem("%s: skipped %s", w.Label, sk)
			}
		}()
	}
	st := s.importJob.snapshot()
	s.importJob.update(func(st *importStatus) { st.Running, st.FinishedAt = false, db.Now() })
	s.Hub.Notify("info", "Import finished", fmt.Sprintf("%d titles added, %d already here, %d files taken on, %d problems", st.Added, st.Existing, st.Files, len(st.Problems)), nil)
	s.Hub.Publish("media", map[string]any{"op": "bulk"})
}

func (s *Server) importRoutes() {
	s.handle("GET /api/v1/import/status", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		return ok(w, s.importJob.snapshot())
	})

	type arrIn struct {
		Kind          string `json:"kind"`
		URL           string `json:"url"`
		APIKey        string `json:"api_key"`
		PresetID      *int64 `json:"preset_id"`
		MonitoredOnly bool   `json:"monitored_only"`
		TakeFiles     bool   `json:"take_files"`
		PathFrom      string `json:"path_from"`
		PathTo        string `json:"path_to"`
	}
	fetch := func(ctx context.Context, in arrIn) (arrimport.Info, []arrimport.Title, error) {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		info, titles, err := arrimport.Fetch(ctx, arrimport.Source{Kind: in.Kind, URL: in.URL, APIKey: in.APIKey})
		if err != nil {
			return info, nil, errf(http.StatusBadGateway, "%v", err)
		}
		return info, titles, nil
	}
	// Preview: what the other app tracks, and what Marrow already has.
	s.handle("POST /api/v1/import/arr/preview", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in arrIn
		if err := decode(r, &in); err != nil {
			return err
		}
		info, titles, err := fetch(r.Context(), in)
		if err != nil {
			return err
		}
		roots, err := s.rootFolders(r.Context())
		if err != nil {
			return err
		}
		type row struct {
			arrimport.Title
			InLibrary bool   `json:"in_library"`
			LocalPath string `json:"local_path"`
			Reachable bool   `json:"files_reachable"`
		}
		out := make([]row, 0, len(titles))
		reachable, monitored, here := 0, 0, 0
		for _, t := range titles {
			rw := row{Title: t, LocalPath: arrimport.MapPath(t.Path, in.PathFrom, in.PathTo)}
			if t.TMDBID > 0 {
				rw.InLibrary = s.Library.Find(r.Context(), t.MediaType, t.TMDBID) > 0
			} else if t.TVDBID > 0 {
				var n int
				_ = s.DB.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM media_items WHERE media_type = 'tv' AND tvdb_id = ?`, t.TVDBID).Scan(&n)
				rw.InLibrary = n > 0
			}
			if t.HasFiles {
				for _, rt := range roots {
					if rt.Kind == "local" && rt.MediaType == t.MediaType && storage.Within(filepath.FromSlash(rw.LocalPath), filepath.FromSlash(rt.Path)) {
						rw.Reachable = dirExists(filepath.FromSlash(rw.LocalPath))
						break
					}
				}
			}
			if rw.Reachable {
				reachable++
			}
			if t.Monitored {
				monitored++
			}
			if rw.InLibrary {
				here++
			}
			out = append(out, rw)
		}
		return ok(w, map[string]any{"app": info, "titles": out, "monitored": monitored, "in_library": here, "files_reachable": reachable})
	})

	s.handle("POST /api/v1/import/arr/run", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in arrIn
		if err := decode(r, &in); err != nil {
			return err
		}
		ctx := r.Context()
		if !s.Meta.Configured() {
			return errf(http.StatusPreconditionFailed, "%v", metadata.ErrNoKey)
		}
		if in.PresetID != nil {
			if _, err := s.Presets.Get(ctx, *in.PresetID); err != nil {
				return badRequest("that quality preset no longer exists")
			}
		}
		_, titles, err := fetch(ctx, in)
		if err != nil {
			return err
		}
		roots, err := s.rootFolders(ctx)
		if err != nil {
			return err
		}
		fallback := map[string]*rootRow{}
		for i := range roots {
			if fallback[roots[i].MediaType] == nil {
				fallback[roots[i].MediaType] = &roots[i]
			}
		}
		var items []work
		for _, t := range titles {
			if in.MonitoredOnly && !t.Monitored {
				continue
			}
			wk := work{Label: t.Title, MediaType: t.MediaType, TMDBID: t.TMDBID, TVDBID: t.TVDBID, IMDBID: t.IMDBID, Title: t.Title, Year: t.Year, Monitored: t.Monitored, Seasons: t.Seasons, Episodes: t.Episodes}
			if in.TakeFiles && t.HasFiles {
				if p := filepath.FromSlash(arrimport.MapPath(t.Path, in.PathFrom, in.PathTo)); dirExists(p) {
					wk.Folder = p
				}
			}
			items = append(items, wk)
		}
		if len(items) == 0 {
			return badRequest("there is nothing to import")
		}
		name := map[string]string{"radarr": "Radarr", "sonarr": "Sonarr"}[in.Kind]
		if !s.importJob.start("Importing from "+name, len(items)) {
			return errf(http.StatusConflict, "an import is already running")
		}
		s.audit(r, "import.arr", in.Kind, map[string]any{"titles": len(items), "take_files": in.TakeFiles})
		var uid int64
		if p := principalOf(r); p != nil {
			uid = p.UserID
		}
		go s.runImport(items, in.PresetID, fallback, roots, uid)
		writeJSON(w, http.StatusAccepted, s.importJob.snapshot())
		return nil
	})

	// Folder scan: titles already on disk in a library folder.
	scan := func(ctx context.Context, rootID int64) (*rootRow, []arrimport.Folder, error) {
		roots, err := s.rootFolders(ctx)
		if err != nil {
			return nil, nil, err
		}
		for i := range roots {
			if roots[i].ID != rootID {
				continue
			}
			if roots[i].Kind != "local" {
				return nil, nil, badRequest("only folders on this server's disks can be scanned")
			}
			ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
			defer cancel()
			folders, err := arrimport.ScanFolders(ctx, filepath.FromSlash(roots[i].Path))
			if err != nil {
				return nil, nil, badRequest("%v", err)
			}
			return &roots[i], folders, nil
		}
		return nil, nil, badRequest("that library folder no longer exists")
	}
	s.handle("POST /api/v1/import/scan/preview", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			RootFolderID int64 `json:"root_folder_id"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		root, folders, err := scan(r.Context(), in.RootFolderID)
		if err != nil {
			return err
		}
		type row struct {
			arrimport.Folder
			ItemID    int64  `json:"item_id"`
			ItemTitle string `json:"item_title"`
			Known     int    `json:"known_files"`
		}
		out := make([]row, 0, len(folders))
		fresh := 0
		for _, f := range folders {
			rw := row{Folder: f}
			// Already tracked: by its folder name, or by an id in the name.
			_ = s.DB.QueryRowContext(r.Context(), `SELECT id, title FROM media_items WHERE storage_backend_id = ? AND root_path = ? AND folder = ? AND media_type = ?`, root.BackendID, root.Path, f.Name, root.MediaType).Scan(&rw.ItemID, &rw.ItemTitle)
			if rw.ItemID == 0 && f.TMDBID > 0 {
				_ = s.DB.QueryRowContext(r.Context(), `SELECT id, title FROM media_items WHERE media_type = ? AND tmdb_id = ?`, root.MediaType, f.TMDBID).Scan(&rw.ItemID, &rw.ItemTitle)
			}
			if rw.ItemID > 0 {
				prefix := filepath.ToSlash(f.Path) + "/"
				_ = s.DB.QueryRowContext(r.Context(), `SELECT COUNT(DISTINCT storage_key) FROM media_files WHERE media_item_id = ? AND trashed_at IS NULL AND substr(storage_key, 1, ?) = ?`, rw.ItemID, len(prefix), prefix).Scan(&rw.Known)
			}
			if rw.Known < f.Videos {
				fresh++
			}
			out = append(out, rw)
		}
		return ok(w, map[string]any{"root": map[string]any{"id": root.ID, "path": root.Path, "media_type": root.MediaType}, "folders": out, "with_new_files": fresh, "metadata_configured": s.Meta.Configured()})
	})
	s.handle("POST /api/v1/import/scan/run", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			RootFolderID int64    `json:"root_folder_id"`
			PresetID     *int64   `json:"preset_id"`
			Folders      []string `json:"folders"` // names; empty means all
			Monitored    *bool    `json:"monitored"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		ctx := r.Context()
		if !s.Meta.Configured() {
			return errf(http.StatusPreconditionFailed, "%v", metadata.ErrNoKey)
		}
		if in.PresetID != nil {
			if _, err := s.Presets.Get(ctx, *in.PresetID); err != nil {
				return badRequest("that quality preset no longer exists")
			}
		}
		root, folders, err := scan(ctx, in.RootFolderID)
		if err != nil {
			return err
		}
		only := map[string]bool{}
		for _, n := range in.Folders {
			only[n] = true
		}
		mon := in.Monitored == nil || *in.Monitored
		var items []work
		for _, f := range folders {
			if len(only) > 0 && !only[f.Name] {
				continue
			}
			wk := work{Label: f.Name, MediaType: root.MediaType, TMDBID: f.TMDBID, TVDBID: f.TVDBID, IMDBID: f.IMDBID, Title: f.Title, Year: f.Year, Monitored: mon, Folder: f.Path}
			// A folder Marrow already tracks is matched to that title.
			var tmdb int64
			if s.DB.QueryRowContext(ctx, `SELECT COALESCE(tmdb_id, 0) FROM media_items WHERE storage_backend_id = ? AND root_path = ? AND folder = ? AND media_type = ?`, root.BackendID, root.Path, f.Name, root.MediaType).Scan(&tmdb) == nil && tmdb > 0 {
				wk.TMDBID = tmdb
			}
			items = append(items, wk)
		}
		if len(items) == 0 {
			return badRequest("there is nothing to import")
		}
		if !s.importJob.start("Scanning "+root.Path, len(items)) {
			return errf(http.StatusConflict, "an import is already running")
		}
		s.audit(r, "import.scan", strings.TrimSpace(root.Path), map[string]any{"folders": len(items)})
		var uid int64
		if p := principalOf(r); p != nil {
			uid = p.UserID
		}
		roots, _ := s.rootFolders(ctx)
		go s.runImport(items, in.PresetID, map[string]*rootRow{root.MediaType: root}, roots, uid)
		writeJSON(w, http.StatusAccepted, s.importJob.snapshot())
		return nil
	})
}
