package api

// Compatibility shims. Tools written for Radarr, Sonarr or Overseerr can be
// pointed at Marrow instead:
//
//	Radarr     http://marrow:7373/compat/radarr     (API v3)
//	Sonarr     http://marrow:7373/compat/sonarr     (API v3)
//	Overseerr  http://marrow:7373/compat/overseerr  (API v1)
//
// Each answers the subset of the original API that request portals, bots and
// phone apps use: status, profiles, root folders, lookup, list, add, update,
// delete, search commands and requests. Callers authenticate with a Marrow
// API key in the X-Api-Key header, exactly as they would with the original.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/library"
	"github.com/usersaynoso/marrow/internal/metadata"
	"github.com/usersaynoso/marrow/internal/requests"
	"github.com/usersaynoso/marrow/internal/storage"
)

// arrErr answers in the shape the *arr APIs use for failures.
func arrErr(w http.ResponseWriter, code int, msg string) error {
	writeJSON(w, code, map[string]any{"message": msg})
	return nil
}

func isoTime(unix int64) string { return time.Unix(unix, 0).UTC().Format(time.RFC3339) }

func images(poster, backdrop string) []map[string]any {
	out := []map[string]any{}
	if poster != "" {
		out = append(out, map[string]any{"coverType": "poster", "url": poster, "remoteUrl": poster})
	}
	if backdrop != "" {
		out = append(out, map[string]any{"coverType": "fanart", "url": backdrop, "remoteUrl": backdrop})
	}
	return out
}

const itemCols = `id, media_type, COALESCE(tmdb_id, 0), COALESCE(tvdb_id, 0), imdb_id, title, original_title, sort_title, year, overview, poster_url, backdrop_url, runtime_seconds, release_date, digital_date, physical_date, series_status, root_path, folder, COALESCE(preset_id, 0), monitored, status, added_at`

type compatItem struct {
	ID                                       int64
	Type                                     string
	TMDB, TVDB                               int64
	IMDB, Title, Original, Sort              string
	Year                                     int
	Overview, Poster, Backdrop               string
	Runtime                                  int64
	Release, Digital, Physical, SeriesStatus string
	Root, Folder                             string
	Preset                                   int64
	Monitored                                bool
	Status                                   string
	Added                                    int64
}

func (s *Server) compatItems(ctx context.Context, mediaType, where string, args ...any) ([]compatItem, error) {
	q := `SELECT ` + itemCols + ` FROM media_items WHERE media_type = ?`
	if where != "" {
		q += " AND " + where
	}
	rows, err := s.DB.QueryContext(ctx, q+` ORDER BY sort_title, id`, append([]any{mediaType}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []compatItem
	for rows.Next() {
		var it compatItem
		if err := rows.Scan(&it.ID, &it.Type, &it.TMDB, &it.TVDB, &it.IMDB, &it.Title, &it.Original, &it.Sort, &it.Year, &it.Overview, &it.Poster, &it.Backdrop, &it.Runtime,
			&it.Release, &it.Digital, &it.Physical, &it.SeriesStatus, &it.Root, &it.Folder, &it.Preset, &it.Monitored, &it.Status, &it.Added); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (it compatItem) path() string {
	folder := it.Folder
	if folder == "" {
		folder = fmt.Sprintf("%s (%d)", it.Title, it.Year)
	}
	return path.Join(it.Root, folder)
}

func (s *Server) radarrMovie(ctx context.Context, it compatItem) map[string]any {
	var size int64
	var files int
	_ = s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(size_bytes), 0), COUNT(*) FROM media_files WHERE media_item_id = ? AND trashed_at IS NULL`, it.ID).Scan(&size, &files)
	m := map[string]any{
		"id": it.ID, "title": it.Title, "originalTitle": it.Original, "sortTitle": it.Sort, "year": it.Year, "tmdbId": it.TMDB, "imdbId": it.IMDB,
		"overview": it.Overview, "monitored": it.Monitored, "hasFile": files > 0, "isAvailable": true, "status": "released", "minimumAvailability": "released",
		"qualityProfileId": it.Preset, "path": it.path(), "rootFolderPath": it.Root, "folderName": it.path(), "sizeOnDisk": size, "runtime": it.Runtime / 60,
		"added": isoTime(it.Added), "titleSlug": strconv.FormatInt(it.TMDB, 10), "images": images(it.Poster, it.Backdrop), "tags": []int{}, "genres": []string{},
	}
	for k, v := range map[string]string{"inCinemas": it.Release, "digitalRelease": it.Digital, "physicalRelease": it.Physical} {
		if len(v) >= 10 {
			m[k] = v[:10] + "T00:00:00Z"
		}
	}
	return m
}

func (s *Server) sonarrSeries(ctx context.Context, it compatItem) map[string]any {
	type stat struct{ files, aired, total int }
	bySeason := map[int]*stat{}
	today := time.Now().Format("2006-01-02")
	rows, err := s.DB.QueryContext(ctx, `SELECT season_number, status, air_date FROM episodes WHERE media_item_id = ?`, it.ID)
	if err == nil {
		for rows.Next() {
			var n int
			var status, air string
			if rows.Scan(&n, &status, &air) != nil {
				continue
			}
			st := bySeason[n]
			if st == nil {
				st = &stat{}
				bySeason[n] = st
			}
			st.total++
			if air != "" && air <= today {
				st.aired++
			}
			if status == "available" {
				st.files++
			}
		}
		rows.Close()
	}
	pct := func(a, b int) float64 {
		if b == 0 {
			return 0
		}
		return float64(a) * 100 / float64(b)
	}
	seasons := []map[string]any{}
	var all stat
	srows, _ := s.DB.Rows(ctx, `SELECT season_number, monitored FROM seasons WHERE media_item_id = ? ORDER BY season_number`, it.ID)
	for _, r := range srows {
		n64, _ := r["season_number"].(int64)
		mon, _ := r["monitored"].(int64)
		st := bySeason[int(n64)]
		if st == nil {
			st = &stat{}
		}
		if n64 > 0 {
			all.files, all.aired, all.total = all.files+st.files, all.aired+st.aired, all.total+st.total
		}
		seasons = append(seasons, map[string]any{"seasonNumber": n64, "monitored": mon != 0,
			"statistics": map[string]any{"episodeFileCount": st.files, "episodeCount": st.aired, "totalEpisodeCount": st.total, "percentOfEpisodes": pct(st.files, st.aired)}})
	}
	var size int64
	_ = s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(size_bytes), 0) FROM (SELECT DISTINCT storage_key, size_bytes FROM media_files WHERE media_item_id = ? AND trashed_at IS NULL)`, it.ID).Scan(&size)
	status := it.SeriesStatus
	if status == "" {
		status = "continuing"
	}
	m := map[string]any{
		"id": it.ID, "title": it.Title, "sortTitle": it.Sort, "year": it.Year, "tvdbId": it.TVDB, "tmdbId": it.TMDB, "imdbId": it.IMDB, "overview": it.Overview,
		"monitored": it.Monitored, "status": status, "ended": status == "ended", "qualityProfileId": it.Preset, "languageProfileId": 1, "seasonFolder": true,
		"path": it.path(), "rootFolderPath": it.Root, "seriesType": "standard", "titleSlug": strconv.FormatInt(it.TVDB, 10), "runtime": it.Runtime / 60,
		"images": images(it.Poster, it.Backdrop), "tags": []int{}, "genres": []string{}, "seasons": seasons, "added": isoTime(it.Added),
		"statistics": map[string]any{"seasonCount": len(seasons), "episodeFileCount": all.files, "episodeCount": all.aired, "totalEpisodeCount": all.total, "sizeOnDisk": size, "percentOfEpisodes": pct(all.files, all.aired)},
	}
	if len(it.Release) >= 10 {
		m["firstAired"] = it.Release[:10] + "T00:00:00Z"
	}
	return m
}

// compatRoot finds the library folder a caller named, or the default one.
func (s *Server) compatRoot(ctx context.Context, mediaType, wanted string) (*int64, string) {
	roots, _ := s.rootFolders(ctx)
	wanted = strings.TrimRight(wanted, "/")
	var first *rootRow
	for i := range roots {
		if roots[i].MediaType != mediaType {
			continue
		}
		if first == nil {
			first = &roots[i]
		}
		if wanted != "" && strings.TrimRight(roots[i].Path, "/") == wanted {
			return &roots[i].BackendID, roots[i].Path
		}
	}
	if first != nil {
		return &first.BackendID, first.Path
	}
	return nil, ""
}

func (s *Server) compatPreset(ctx context.Context, id int64) *int64 {
	if id > 0 {
		if _, err := s.Presets.Get(ctx, id); err == nil {
			return &id
		}
	}
	return nil
}

// compatPaths lets the Radarr and Sonarr shims answer in any letter case, as
// the real apps do: Seerr, for one, asks for /qualityProfile.
func compatPaths(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		low := strings.ToLower(r.URL.Path)
		if low != r.URL.Path && (strings.HasPrefix(low, "/compat/radarr/") || strings.HasPrefix(low, "/compat/sonarr/")) {
			r2 := r.Clone(r.Context())
			r2.URL.Path, r2.URL.RawPath = low, ""
			r = r2
		}
		next.ServeHTTP(w, r)
	})
}

// compatID is the title an update names: in the address, or, as the real apps
// also allow, only in the body.
func compatID(r *http.Request, body int64) int64 {
	if v := r.PathValue("id"); v != "" {
		id, _ := strconv.ParseInt(v, 10, 64)
		return id
	}
	return body
}

// compatTag is a label a Radarr or Sonarr client made.
type compatTag struct {
	ID    int64  `json:"id"`
	Label string `json:"label"`
}

var compatTagMu sync.Mutex

func (s *Server) compatRoutes() {
	// An address the shims do not know is an error, not the web page, whatever
	// the method.
	s.handle("/compat/", public, func(w http.ResponseWriter, r *http.Request) error {
		return arrErr(w, http.StatusNotFound, "NotFound")
	})
	for _, app := range []struct{ name, title, version, mediaType string }{
		{"radarr", "Radarr", "5.14.0.9383", "movie"},
		{"sonarr", "Sonarr", "4.0.10.2544", "tv"},
	} {
		base := "/compat/" + app.name + "/api/v3"
		mt := app.mediaType
		s.handle("GET "+base+"/system/status", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
			return ok(w, map[string]any{"appName": app.title, "instanceName": "Marrow", "version": app.version, "authentication": "apiKey", "urlBase": "/compat/" + app.name,
				"isProduction": true, "osName": s.Runtime.OS, "isDocker": s.Runtime.InContainer, "branch": "main", "startTime": isoTime(db.Now())})
		})
		s.handle("GET "+base+"/health", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error { return ok(w, []any{}) })
		// Tags are kept so that clients which label what they add (Seerr's "tag
		// requests") can make and find theirs. Marrow does not use them itself.
		tagsKey := "compat." + app.name + ".tags"
		tags := func(ctx context.Context) ([]compatTag, error) {
			list := []compatTag{}
			_, err := s.Settings.Get(ctx, tagsKey, &list)
			return list, err
		}
		s.handle("GET "+base+"/tag", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
			list, err := tags(r.Context())
			if err != nil {
				return err
			}
			return ok(w, list)
		})
		saveTag := func(w http.ResponseWriter, r *http.Request) error {
			var in compatTag
			if err := decode(r, &in); err != nil {
				return arrErr(w, http.StatusBadRequest, "the tag could not be read")
			}
			if in.Label = strings.ToLower(strings.TrimSpace(in.Label)); in.Label == "" {
				return arrErr(w, http.StatusBadRequest, "label is required")
			}
			compatTagMu.Lock()
			defer compatTagMu.Unlock()
			list, err := tags(r.Context())
			if err != nil {
				return err
			}
			code := http.StatusAccepted
			if r.Method == http.MethodPost {
				code, in.ID = http.StatusCreated, 1
				for _, t := range list {
					if t.Label == in.Label { // the same label is the same tag
						writeJSON(w, code, t)
						return nil
					}
					in.ID = max(in.ID, t.ID+1)
				}
				list = append(list, in)
			} else {
				in.ID = compatID(r, in.ID)
				at := -1
				for i, t := range list {
					if t.ID == in.ID {
						at = i
					}
				}
				if at < 0 {
					return arrErr(w, http.StatusNotFound, "NotFound")
				}
				list[at] = in
			}
			if err := s.Settings.Set(r.Context(), tagsKey, list); err != nil {
				return err
			}
			writeJSON(w, code, in)
			return nil
		}
		s.handle("POST "+base+"/tag", auth.RoleEditor, saveTag)
		s.handle("PUT "+base+"/tag", auth.RoleEditor, saveTag)
		s.handle("PUT "+base+"/tag/{id}", auth.RoleEditor, saveTag)
		s.handle("GET "+base+"/qualityprofile", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
			list, err := s.Presets.List(r.Context())
			if err != nil {
				return err
			}
			out := make([]map[string]any, 0, len(list))
			for _, p := range list {
				out = append(out, map[string]any{"id": p.ID, "name": p.Name, "upgradeAllowed": p.UpgradeEnabled, "cutoff": p.UpgradeCutoffTier, "items": []any{}})
			}
			return ok(w, out)
		})
		s.handle("GET "+base+"/rootfolder", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
			roots, err := s.rootFolders(r.Context())
			if err != nil {
				return err
			}
			out := []map[string]any{}
			for _, rt := range roots {
				if rt.MediaType != mt {
					continue
				}
				m := map[string]any{"id": rt.ID, "path": rt.Path, "accessible": true, "unmappedFolders": []any{}}
				if rt.Kind == "local" {
					if free, _, err := storage.FreeAt(r.Context(), rt.Path); err == nil {
						m["freeSpace"] = free
					} else {
						m["accessible"] = false
					}
				}
				out = append(out, m)
			}
			return ok(w, out)
		})
		s.handle("GET "+base+"/queue", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
			rows, err := s.DB.Rows(r.Context(), `SELECT q.id, q.media_item_id, q.release_title, q.size_bytes, q.progress, q.status, q.protocol FROM queue_items q JOIN media_items m ON m.id = q.media_item_id
				WHERE m.media_type = ? AND q.status NOT IN ('imported') ORDER BY q.id`, mt)
			if err != nil {
				return err
			}
			key := map[string]string{"movie": "movieId", "tv": "seriesId"}[mt]
			recs := make([]map[string]any, 0, len(rows))
			for _, q := range rows {
				size, _ := q["size_bytes"].(int64)
				frac, _ := q["progress"].(float64)
				if frac > 1 {
					frac /= 100
				}
				done := int64(float64(size) * frac)
				st, _ := q["status"].(string)
				state := map[string]string{"queued": "queued", "downloading": "downloading", "stalled": "warning", "completed": "completed", "importing": "completed", "quarantined": "warning", "failed": "failed"}[st]
				recs = append(recs, map[string]any{"id": q["id"], key: q["media_item_id"], "title": q["release_title"], "size": size, "sizeleft": max(size-done, 0), "status": state,
					"trackedDownloadState": map[bool]string{true: "importPending", false: "downloading"}[st == "completed" || st == "importing"], "protocol": q["protocol"]})
			}
			return ok(w, map[string]any{"page": 1, "pageSize": max(len(recs), 10), "totalRecords": len(recs), "records": recs})
		})
		s.handle("POST "+base+"/command", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
			var in struct {
				Name       string  `json:"name"`
				MovieIDs   []int64 `json:"movieIds"`
				SeriesID   int64   `json:"seriesId"`
				EpisodeIDs []int64 `json:"episodeIds"`
			}
			if err := decode(r, &in); err != nil {
				return arrErr(w, http.StatusBadRequest, "the command could not be read")
			}
			ids := in.MovieIDs
			if in.SeriesID > 0 {
				ids = append(ids, in.SeriesID)
			}
			// An episode search names episodes, not their series.
			for _, ep := range in.EpisodeIDs {
				var series int64
				if s.DB.QueryRowContext(r.Context(), `SELECT media_item_id FROM episodes WHERE id = ?`, ep).Scan(&series) == nil {
					ids = append(ids, series)
				}
			}
			switch in.Name {
			case "MoviesSearch", "SeriesSearch", "SeasonSearch", "EpisodeSearch", "MissingMoviesSearch", "MissingEpisodeSearch":
				if ids = uniqueIDs(ids); len(ids) > 0 {
					s.searchInBackground(ids, false)
				} else {
					_ = s.Sched.Trigger("search.wanted")
				}
			case "RefreshMovie", "RefreshSeries", "RescanMovie", "RescanSeries":
				_ = s.Sched.Trigger("metadata.refresh")
				_ = s.Sched.Trigger("files.verify")
			}
			now := isoTime(db.Now())
			writeJSON(w, http.StatusCreated, map[string]any{"id": db.Now(), "name": in.Name, "commandName": in.Name, "status": "queued", "queued": now, "started": now, "trigger": "manual"})
			return nil
		})
	}
	s.handle("GET /compat/sonarr/api/v3/languageprofile", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		return ok(w, []map[string]any{{"id": 1, "name": "Any"}})
	})
	s.radarrRoutes()
	s.sonarrRoutes()
	s.overseerrRoutes()
}

// lookupTerm reads "tmdb:603", "tvdb:1234", "imdb:tt123" or plain words.
func (s *Server) lookup(ctx context.Context, mediaType, term string) ([]metadata.Summary, error) {
	term = strings.TrimSpace(term)
	kind, id, has := strings.Cut(term, ":")
	if has {
		id = strings.TrimSpace(id)
		pick := func(list []metadata.Summary, err error) ([]metadata.Summary, error) {
			out := []metadata.Summary{}
			for _, m := range list {
				if m.MediaType == mediaType {
					out = append(out, m)
				}
			}
			return out, err
		}
		switch strings.ToLower(kind) {
		case "tmdb", "tmdbid":
			n, err := strconv.ParseInt(id, 10, 64)
			if err != nil {
				return nil, nil
			}
			if mediaType == "movie" {
				m, err := s.Meta.Movie(ctx, n)
				if err != nil {
					return nil, err
				}
				return []metadata.Summary{m.Summary}, nil
			}
			sr, err := s.Meta.Series(ctx, n)
			if err != nil {
				return nil, err
			}
			return []metadata.Summary{sr.Summary}, nil
		case "tvdb", "tvdbid":
			return pick(s.Meta.FindExternal(ctx, "tvdb_id", id))
		case "imdb", "imdbid":
			return pick(s.Meta.FindExternal(ctx, "imdb_id", id))
		}
	}
	return s.Meta.Search(ctx, mediaType, term, 0)
}

func (s *Server) radarrRoutes() {
	const base = "/compat/radarr/api/v3"
	one := func(ctx context.Context, id int64) (map[string]any, bool) {
		items, err := s.compatItems(ctx, "movie", "id = ?", id)
		if err != nil || len(items) == 0 {
			return nil, false
		}
		return s.radarrMovie(ctx, items[0]), true
	}
	s.handle("GET "+base+"/movie", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		where, args := "", []any{}
		if v := r.URL.Query().Get("tmdbId"); v != "" {
			where, args = "tmdb_id = ?", []any{v}
		}
		items, err := s.compatItems(r.Context(), "movie", where, args...)
		if err != nil {
			return err
		}
		out := make([]map[string]any, 0, len(items))
		for _, it := range items {
			out = append(out, s.radarrMovie(r.Context(), it))
		}
		return ok(w, out)
	})
	s.handle("GET "+base+"/movie/lookup", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		list, err := s.lookup(r.Context(), "movie", r.URL.Query().Get("term"))
		if err != nil {
			return arrErr(w, http.StatusServiceUnavailable, err.Error())
		}
		out := make([]map[string]any, 0, len(list))
		for _, m := range list {
			row := map[string]any{"title": m.Title, "originalTitle": m.OriginalTitle, "year": m.Year, "tmdbId": m.TMDBID, "overview": m.Overview, "images": images(m.PosterURL, m.BackdropURL),
				"remotePoster": m.PosterURL, "titleSlug": strconv.FormatInt(m.TMDBID, 10), "monitored": false, "hasFile": false, "status": "released", "isAvailable": true, "tags": []int{}}
			if id := s.Library.Find(r.Context(), "movie", m.TMDBID); id > 0 {
				if full, found := one(r.Context(), id); found {
					row = full
				}
			}
			out = append(out, row)
		}
		return ok(w, out)
	})
	s.handle("GET "+base+"/movie/{id}", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		m, found := one(r.Context(), id)
		if !found {
			return arrErr(w, http.StatusNotFound, "NotFound")
		}
		return ok(w, m)
	})
	s.handle("POST "+base+"/movie", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			TMDBID     int64  `json:"tmdbId"`
			Profile    int64  `json:"qualityProfileId"`
			Root       string `json:"rootFolderPath"`
			Monitored  *bool  `json:"monitored"`
			AddOptions struct {
				Search bool `json:"searchForMovie"`
			} `json:"addOptions"`
		}
		if err := decode(r, &in); err != nil || in.TMDBID <= 0 {
			return arrErr(w, http.StatusBadRequest, "tmdbId is required")
		}
		ctx := r.Context()
		if id := s.Library.Find(ctx, "movie", in.TMDBID); id > 0 {
			return arrErr(w, http.StatusBadRequest, "This movie has already been added")
		}
		backend, root := s.compatRoot(ctx, "movie", in.Root)
		search := in.AddOptions.Search
		id, _, err := s.Library.Add(ctx, library.AddOptions{MediaType: "movie", TMDBID: in.TMDBID, PresetID: s.compatPreset(ctx, in.Profile), StorageBackendID: backend, RootPath: root,
			Monitored: in.Monitored, SearchOnAdd: &search, AddedBy: principalOf(r).UserID})
		if err != nil {
			return arrErr(w, http.StatusBadRequest, err.Error())
		}
		s.audit(r, "compat.radarr.add", fmt.Sprint(id), map[string]any{"tmdb_id": in.TMDBID})
		m, _ := one(ctx, id)
		writeJSON(w, http.StatusCreated, m)
		return nil
	})
	updateMovie := func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			ID        int64 `json:"id"`
			Monitored *bool `json:"monitored"`
			Profile   int64 `json:"qualityProfileId"`
		}
		if err := decode(r, &in); err != nil {
			return arrErr(w, http.StatusBadRequest, "the movie could not be read")
		}
		id := compatID(r, in.ID)
		ctx := r.Context()
		if _, found := one(ctx, id); !found {
			return arrErr(w, http.StatusNotFound, "NotFound")
		}
		if in.Monitored != nil {
			if _, err := s.DB.ExecContext(ctx, `UPDATE media_items SET monitored = ?, updated_at = ? WHERE id = ? AND media_type = 'movie'`, *in.Monitored, db.Now(), id); err != nil {
				return err
			}
		}
		if p := s.compatPreset(ctx, in.Profile); p != nil {
			if _, err := s.DB.ExecContext(ctx, `UPDATE media_items SET preset_id = ? WHERE id = ? AND media_type = 'movie'`, *p, id); err != nil {
				return err
			}
		}
		if err := s.Library.RecomputeStatus(ctx, id); err != nil {
			return err
		}
		m, _ := one(ctx, id)
		writeJSON(w, http.StatusAccepted, m)
		return nil
	}
	s.handle("PUT "+base+"/movie", auth.RoleEditor, updateMovie)
	s.handle("PUT "+base+"/movie/{id}", auth.RoleEditor, updateMovie)
	s.handle("DELETE "+base+"/movie/{id}", auth.RoleEditor, s.compatDelete("movie"))
}

// compatDelete removes a title; files go to the trash when asked.
func (s *Server) compatDelete(mediaType string) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		ctx := r.Context()
		var n int
		_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items WHERE id = ? AND media_type = ?`, id, mediaType).Scan(&n)
		if n == 0 {
			return arrErr(w, http.StatusNotFound, "NotFound")
		}
		q := r.URL.Query()
		if q.Get("deleteFiles") == "true" && s.deleteItemFiles != nil {
			if err := s.deleteItemFiles(ctx, id); err != nil {
				return arrErr(w, http.StatusInternalServerError, err.Error())
			}
		}
		s.Engine.RemoveItemDownloads(context.WithoutCancel(ctx), id)
		if err := s.Library.Delete(ctx, id, q.Get("addImportExclusion") == "true" || q.Get("addImportListExclusion") == "true"); err != nil {
			return arrErr(w, http.StatusInternalServerError, err.Error())
		}
		s.audit(r, "compat."+mediaType+".delete", fmt.Sprint(id), nil)
		return ok(w, map[string]any{})
	}
}

func (s *Server) sonarrRoutes() {
	const base = "/compat/sonarr/api/v3"
	one := func(ctx context.Context, id int64) (map[string]any, bool) {
		items, err := s.compatItems(ctx, "tv", "id = ?", id)
		if err != nil || len(items) == 0 {
			return nil, false
		}
		return s.sonarrSeries(ctx, items[0]), true
	}
	type seasonIn struct {
		Number    int  `json:"seasonNumber"`
		Monitored bool `json:"monitored"`
	}
	// Only a season whose switch changed is touched, as in Sonarr: clients send
	// every season back, and re-applying one would undo the episodes chosen
	// one by one inside it.
	applySeasons := func(ctx context.Context, id int64, seasons []seasonIn) error {
		for _, sn := range seasons {
			var on bool
			if sn.Number == 0 || s.DB.QueryRowContext(ctx, `SELECT monitored FROM seasons WHERE media_item_id = ? AND season_number = ?`, id, sn.Number).Scan(&on) != nil || on == sn.Monitored {
				continue
			}
			if err := s.Library.SetSeasonMonitored(ctx, id, sn.Number, sn.Monitored); err != nil {
				return err
			}
		}
		return nil
	}
	s.handle("GET "+base+"/series", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		where, args := "", []any{}
		if v := r.URL.Query().Get("tvdbId"); v != "" {
			where, args = "tvdb_id = ?", []any{v}
		}
		items, err := s.compatItems(r.Context(), "tv", where, args...)
		if err != nil {
			return err
		}
		out := make([]map[string]any, 0, len(items))
		for _, it := range items {
			out = append(out, s.sonarrSeries(r.Context(), it))
		}
		return ok(w, out)
	})
	s.handle("GET "+base+"/series/lookup", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		list, err := s.lookup(ctx, "tv", r.URL.Query().Get("term"))
		if err != nil {
			return arrErr(w, http.StatusServiceUnavailable, err.Error())
		}
		out := make([]map[string]any, 0, len(list))
		for i, m := range list {
			if id := s.Library.Find(ctx, "tv", m.TMDBID); id > 0 {
				if full, found := one(ctx, id); found {
					out = append(out, full)
					continue
				}
			}
			row := map[string]any{"title": m.Title, "year": m.Year, "tmdbId": m.TMDBID, "overview": m.Overview, "images": images(m.PosterURL, m.BackdropURL), "remotePoster": m.PosterURL,
				"monitored": false, "status": "continuing", "seasons": []any{}, "tags": []int{}, "seriesType": "standard"}
			// Sonarr clients key everything on the TVDB id, so the first few
			// results are filled in with it and their seasons.
			if i < 5 {
				if sr, err := s.Meta.Series(ctx, m.TMDBID); err == nil {
					row["tvdbId"], row["imdbId"], row["status"], row["titleSlug"] = sr.TVDBID, sr.IMDBID, sr.Status, strconv.FormatInt(sr.TVDBID, 10)
					seasons := []map[string]any{}
					for _, sn := range sr.Seasons {
						seasons = append(seasons, map[string]any{"seasonNumber": sn.Number, "monitored": false})
					}
					row["seasons"] = seasons
				}
			}
			out = append(out, row)
		}
		return ok(w, out)
	})
	s.handle("GET "+base+"/series/{id}", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		m, found := one(r.Context(), id)
		if !found {
			return arrErr(w, http.StatusNotFound, "NotFound")
		}
		return ok(w, m)
	})
	s.handle("POST "+base+"/series", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			TVDBID     int64      `json:"tvdbId"`
			TMDBID     int64      `json:"tmdbId"`
			Profile    int64      `json:"qualityProfileId"`
			Root       string     `json:"rootFolderPath"`
			Monitored  *bool      `json:"monitored"`
			Seasons    []seasonIn `json:"seasons"`
			AddOptions struct {
				Search bool `json:"searchForMissingEpisodes"`
			} `json:"addOptions"`
		}
		if err := decode(r, &in); err != nil || (in.TVDBID <= 0 && in.TMDBID <= 0) {
			return arrErr(w, http.StatusBadRequest, "tvdbId is required")
		}
		ctx := r.Context()
		tmdb, err := s.resolveTMDB(ctx, work{MediaType: "tv", TMDBID: in.TMDBID, TVDBID: in.TVDBID})
		if err != nil {
			return arrErr(w, http.StatusBadRequest, "that series could not be found: "+err.Error())
		}
		if id := s.Library.Find(ctx, "tv", tmdb); id > 0 {
			return arrErr(w, http.StatusBadRequest, "This series has already been added")
		}
		var only []int
		allOn := true
		for _, sn := range in.Seasons {
			if sn.Number == 0 {
				continue
			}
			if sn.Monitored {
				only = append(only, sn.Number)
			} else {
				allOn = false
			}
		}
		if allOn {
			only = nil
		}
		backend, root := s.compatRoot(ctx, "tv", in.Root)
		search := in.AddOptions.Search
		opts := library.AddOptions{MediaType: "tv", TMDBID: tmdb, PresetID: s.compatPreset(ctx, in.Profile), StorageBackendID: backend, RootPath: root,
			Monitored: in.Monitored, SearchOnAdd: &search, Seasons: only, AddedBy: principalOf(r).UserID}
		if len(in.Seasons) > 0 && len(only) == 0 && !allOn {
			opts.MonitorMode = "none"
		}
		id, _, err := s.Library.Add(ctx, opts)
		if err != nil {
			return arrErr(w, http.StatusBadRequest, err.Error())
		}
		s.audit(r, "compat.sonarr.add", fmt.Sprint(id), map[string]any{"tvdb_id": in.TVDBID})
		m, _ := one(ctx, id)
		writeJSON(w, http.StatusCreated, m)
		return nil
	})
	updateSeries := func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			ID        int64      `json:"id"`
			Monitored *bool      `json:"monitored"`
			Profile   int64      `json:"qualityProfileId"`
			Seasons   []seasonIn `json:"seasons"`
		}
		if err := decode(r, &in); err != nil {
			return arrErr(w, http.StatusBadRequest, "the series could not be read")
		}
		id := compatID(r, in.ID)
		ctx := r.Context()
		if _, found := one(ctx, id); !found {
			return arrErr(w, http.StatusNotFound, "NotFound")
		}
		if in.Monitored != nil {
			if _, err := s.DB.ExecContext(ctx, `UPDATE media_items SET monitored = ?, updated_at = ? WHERE id = ? AND media_type = 'tv'`, *in.Monitored, db.Now(), id); err != nil {
				return err
			}
		}
		if p := s.compatPreset(ctx, in.Profile); p != nil {
			if _, err := s.DB.ExecContext(ctx, `UPDATE media_items SET preset_id = ? WHERE id = ? AND media_type = 'tv'`, *p, id); err != nil {
				return err
			}
		}
		if err := applySeasons(ctx, id, in.Seasons); err != nil {
			return err
		}
		if err := s.Library.RecomputeStatus(ctx, id); err != nil {
			return err
		}
		m, _ := one(ctx, id)
		writeJSON(w, http.StatusAccepted, m)
		return nil
	}
	s.handle("PUT "+base+"/series", auth.RoleEditor, updateSeries)
	s.handle("PUT "+base+"/series/{id}", auth.RoleEditor, updateSeries)
	s.handle("DELETE "+base+"/series/{id}", auth.RoleEditor, s.compatDelete("tv"))
	s.handle("GET "+base+"/episode", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, _ := strconv.ParseInt(r.URL.Query().Get("seriesId"), 10, 64)
		if id <= 0 {
			return arrErr(w, http.StatusBadRequest, "seriesId is required")
		}
		rows, err := s.DB.QueryContext(r.Context(), `SELECT id, season_number, episode_number, title, overview, air_date, monitored, status FROM episodes WHERE media_item_id = ? ORDER BY season_number, episode_number`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var epID int64
			var season, number int
			var title, overview, air, status string
			var mon bool
			if err := rows.Scan(&epID, &season, &number, &title, &overview, &air, &mon, &status); err != nil {
				return err
			}
			m := map[string]any{"id": epID, "seriesId": id, "seasonNumber": season, "episodeNumber": number, "title": title, "overview": overview, "monitored": mon, "hasFile": status == "available"}
			if len(air) >= 10 {
				m["airDate"], m["airDateUtc"] = air[:10], air[:10]+"T00:00:00Z"
			}
			out = append(out, m)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return ok(w, out)
	})
	s.handle("PUT "+base+"/episode/monitor", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			IDs       []int64 `json:"episodeIds"`
			Monitored bool    `json:"monitored"`
		}
		if err := decode(r, &in); err != nil || len(in.IDs) == 0 {
			return arrErr(w, http.StatusBadRequest, "episodeIds is required")
		}
		ctx := r.Context()
		bySeries := map[int64][]int64{}
		for _, id := range in.IDs {
			var series int64
			if s.DB.QueryRowContext(ctx, `SELECT media_item_id FROM episodes WHERE id = ?`, id).Scan(&series) == nil {
				bySeries[series] = append(bySeries[series], id)
			}
		}
		out := []map[string]any{}
		for series, ids := range bySeries {
			if err := s.Library.SetEpisodesMonitored(ctx, series, ids, in.Monitored); err != nil {
				return err
			}
			for _, id := range ids {
				out = append(out, map[string]any{"id": id, "seriesId": series, "monitored": in.Monitored})
			}
		}
		writeJSON(w, http.StatusAccepted, out)
		return nil
	})
}

// ---------------------------------------------------------------- Overseerr

// tmdbPath turns a full TMDB image address back into the bare path
// Overseerr clients expect ("/abc.jpg").
func tmdbPath(u string) string {
	if u == "" {
		return ""
	}
	return "/" + path.Base(u)
}

func (s *Server) overseerrMediaInfo(ctx context.Context, mediaType string, tmdb int64) map[string]any {
	var id int64
	var status string
	if s.DB.QueryRowContext(ctx, `SELECT id, status FROM media_items WHERE media_type = ? AND tmdb_id = ?`, mediaType, tmdb).Scan(&id, &status) != nil {
		var pending int
		_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_requests WHERE media_type = ? AND tmdb_id = ? AND status = 'pending'`, mediaType, tmdb).Scan(&pending)
		if pending == 0 {
			return nil
		}
		return map[string]any{"tmdbId": tmdb, "mediaType": mediaType, "status": 2}
	}
	// 3 processing, 4 partially available, 5 available.
	code := map[string]int{"available": 5, "partial": 4}[status]
	if code == 0 {
		code = 3
	}
	return map[string]any{"id": id, "tmdbId": tmdb, "mediaType": mediaType, "status": code}
}

func (s *Server) overseerrResult(ctx context.Context, m metadata.Summary) map[string]any {
	row := map[string]any{"id": m.TMDBID, "mediaType": m.MediaType, "overview": m.Overview, "posterPath": tmdbPath(m.PosterURL), "backdropPath": tmdbPath(m.BackdropURL),
		"popularity": m.Popularity, "voteAverage": m.Rating}
	if m.MediaType == "tv" {
		row["name"], row["originalName"], row["firstAirDate"] = m.Title, m.OriginalTitle, m.ReleaseDate
	} else {
		row["title"], row["originalTitle"], row["releaseDate"] = m.Title, m.OriginalTitle, m.ReleaseDate
	}
	if info := s.overseerrMediaInfo(ctx, m.MediaType, m.TMDBID); info != nil {
		row["mediaInfo"] = info
	}
	return row
}

func (s *Server) overseerrRoutes() {
	const base = "/compat/overseerr/api/v1"
	oErr := func(w http.ResponseWriter, code int, msg string) error {
		writeJSON(w, code, map[string]any{"message": msg})
		return nil
	}
	s.handle("GET "+base+"/status", public, func(w http.ResponseWriter, r *http.Request) error {
		return ok(w, map[string]any{"version": "1.33.2", "commitTag": "marrow", "updateAvailable": false, "commitsBehind": 0, "restartRequired": false})
	})
	s.handle("GET "+base+"/auth/me", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		p := principalOf(r)
		// Overseerr permission bits: 2 admin, 32 request.
		perms := 0
		switch {
		case p.Role.AtLeast(auth.RoleAdmin):
			perms = 2
		case p.Role.AtLeast(auth.RoleRequester):
			perms = 32
		}
		return ok(w, map[string]any{"id": p.UserID, "username": p.Username, "displayName": p.Username, "email": "", "permissions": perms, "userType": 2})
	})
	s.handle("GET "+base+"/search", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		query := r.URL.Query().Get("query")
		out := []map[string]any{}
		for _, mt := range []string{"movie", "tv"} {
			list, err := s.Meta.Search(ctx, mt, query, 0)
			if err != nil {
				return oErr(w, http.StatusServiceUnavailable, err.Error())
			}
			for _, m := range list {
				out = append(out, s.overseerrResult(ctx, m))
			}
		}
		return ok(w, map[string]any{"page": 1, "totalPages": 1, "totalResults": len(out), "results": out})
	})
	s.handle("GET "+base+"/movie/{id}", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		m, err := s.Meta.Movie(r.Context(), id)
		if err != nil {
			return oErr(w, http.StatusNotFound, "Movie not found.")
		}
		row := s.overseerrResult(r.Context(), m.Summary)
		row["imdbId"], row["runtime"], row["status"] = m.IMDBID, m.RuntimeSeconds/60, m.Status
		return ok(w, row)
	})
	s.handle("GET "+base+"/tv/{id}", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		sr, err := s.Meta.Series(r.Context(), id)
		if err != nil {
			return oErr(w, http.StatusNotFound, "Series not found.")
		}
		row := s.overseerrResult(r.Context(), sr.Summary)
		seasons := []map[string]any{}
		for _, sn := range sr.Seasons {
			seasons = append(seasons, map[string]any{"id": sn.Number, "seasonNumber": sn.Number, "name": sn.Title, "episodeCount": len(sn.Episodes)})
		}
		row["seasons"], row["numberOfSeasons"], row["status"] = seasons, len(seasons), sr.Status
		row["externalIds"] = map[string]any{"tvdbId": sr.TVDBID, "imdbId": sr.IMDBID}
		return ok(w, row)
	})
	reqRow := func(ctx context.Context, r map[string]any) map[string]any {
		status, _ := r["status"].(string)
		// 1 pending, 2 approved, 3 declined.
		code := map[string]int{"pending": 1, "denied": 3}[status]
		if code == 0 {
			code = 2
		}
		mt, _ := r["media_type"].(string)
		tmdb, _ := r["tmdb_id"].(int64)
		media := s.overseerrMediaInfo(ctx, mt, tmdb)
		if media == nil {
			media = map[string]any{"tmdbId": tmdb, "mediaType": mt, "status": 1}
		}
		created, _ := r["created_at"].(int64)
		return map[string]any{"id": r["id"], "status": code, "type": mt, "media": media, "createdAt": isoTime(created), "updatedAt": isoTime(created), "is4k": false,
			"requestedBy": map[string]any{"id": r["user_id"], "displayName": r["username"], "username": r["username"]}, "seasons": jsonRaw(fmt.Sprint(r["seasons_json"]))}
	}
	s.handle("GET "+base+"/request", auth.RoleRequester, func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		take, skip := min(max(queryInt(r, "take", 20), 1), 100), max(queryInt(r, "skip", 0), 0)
		p := principalOf(r)
		where, args := "", []any{}
		if !p.Role.AtLeast(auth.RoleEditor) {
			where, args = " WHERE q.user_id = ?", []any{p.UserID}
		}
		var total int
		_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_requests q`+where, args...).Scan(&total)
		rows, err := s.DB.Rows(ctx, `SELECT q.id, q.user_id, u.username, q.media_type, q.tmdb_id, q.status, q.seasons_json, q.created_at FROM media_requests q JOIN users u ON u.id = q.user_id`+where+` ORDER BY q.id DESC LIMIT ? OFFSET ?`, append(args, take, skip)...)
		if err != nil {
			return err
		}
		out := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			out = append(out, reqRow(ctx, row))
		}
		return ok(w, map[string]any{"pageInfo": map[string]any{"pages": (total + take - 1) / take, "pageSize": take, "results": total, "page": skip/take + 1}, "results": out})
	})
	s.handle("POST "+base+"/request", auth.RoleRequester, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			MediaType string `json:"mediaType"`
			MediaID   int64  `json:"mediaId"`
			Seasons   any    `json:"seasons"` // a list of numbers, or "all"
		}
		if err := decode(r, &in); err != nil || in.MediaID <= 0 {
			return oErr(w, http.StatusBadRequest, "mediaType and mediaId are required")
		}
		req := requests.Input{MediaType: in.MediaType, TMDBID: in.MediaID}
		if list, isList := in.Seasons.([]any); isList {
			for _, v := range list {
				if n, isNum := v.(float64); isNum && n > 0 {
					req.Seasons = append(req.Seasons, int(n))
				}
			}
		}
		ctx := r.Context()
		id, _, err := s.Requests.Create(ctx, principalOf(r), req)
		if err != nil {
			var qe *requests.QuotaError
			switch {
			case errors.As(err, &qe):
				return oErr(w, http.StatusForbidden, err.Error())
			case errors.Is(err, requests.ErrDuplicate), errors.Is(err, requests.ErrInLibrary), errors.Is(err, library.ErrExcluded):
				return oErr(w, http.StatusConflict, err.Error())
			}
			return oErr(w, http.StatusInternalServerError, err.Error())
		}
		s.audit(r, "compat.overseerr.request", fmt.Sprint(id), map[string]any{"tmdb_id": in.MediaID, "type": in.MediaType})
		row, found, _ := s.DB.Row(ctx, `SELECT q.id, q.user_id, u.username, q.media_type, q.tmdb_id, q.status, q.seasons_json, q.created_at FROM media_requests q JOIN users u ON u.id = q.user_id WHERE q.id = ?`, id)
		if !found {
			return oErr(w, http.StatusInternalServerError, "the request was saved but could not be read back")
		}
		writeJSON(w, http.StatusCreated, reqRow(ctx, row))
		return nil
	})
}
