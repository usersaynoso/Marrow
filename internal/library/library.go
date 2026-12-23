// Package library owns the media catalogue: adding films and series from
// metadata, refreshing them, monitoring rules and status.
package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/metadata"
)

// Monitor modes for series.
var MonitorModes = []string{"all", "future", "missing", "existing", "first_season", "latest_season", "pilot", "none"}

// Orderings a series can use to match releases to episodes.
var Orderings = []string{"aired", "dvd", "absolute"}

var (
	ErrNotFound = errors.New("not in the library")
	ErrExcluded = errors.New("this title is on the exclusion list")
)

// Service is the library.
type Service struct {
	DB   *db.DB
	Meta metadata.Provider
	Hub  *events.Hub
	Log  *slog.Logger
	// OnAdded runs after an item is added with search-on-add; the search
	// engine sets it.
	OnAdded func(itemID int64)
	// Defaults supplies the preset, storage and root used when an add does
	// not name them.
	Defaults func(ctx context.Context, mediaType string) (presetID, backendID *int64, rootPath string)
}

// AddOptions describes an add.
type AddOptions struct {
	MediaType        string `json:"media_type"`
	TMDBID           int64  `json:"tmdb_id"`
	PresetID         *int64 `json:"preset_id"`
	StorageBackendID *int64 `json:"storage_backend_id"`
	RootPath         string `json:"root_path"`
	Monitored        *bool  `json:"monitored"`
	MonitorMode      string `json:"monitor_mode"`
	OrderingType     string `json:"ordering_type"`
	SeasonPacksFirst bool   `json:"season_packs_first"`
	Specials         bool   `json:"specials_enabled"`
	SearchOnAdd      *bool  `json:"search_on_add"`
	Seasons          []int  `json:"seasons"` // requests: monitor only these seasons
	AddedBy          int64  `json:"-"`
	ImportListID     int64  `json:"-"`
	IgnoreExclusion  bool   `json:"-"`
}

func oneOf(v string, set []string, def string) string {
	for _, s := range set {
		if s == v {
			return v
		}
	}
	return def
}

// SortTitle drops a leading article and lowercases.
func SortTitle(t string) string {
	l := strings.ToLower(strings.TrimSpace(t))
	for _, a := range []string{"the ", "a ", "an "} {
		if strings.HasPrefix(l, a) && len(l) > len(a) {
			return l[len(a):]
		}
	}
	return l
}

// FolderName is the default item folder: "Title (Year)" with characters no
// filesystem likes removed.
func FolderName(title string, year int) string {
	r := strings.NewReplacer("/", " ", "\\", " ", ":", " -", "*", "", "?", "", "\"", "'", "<", "", ">", "", "|", "")
	name := strings.Join(strings.Fields(r.Replace(title)), " ")
	name = strings.TrimRight(name, ". ")
	if name == "" {
		name = "Untitled"
	}
	if year > 0 {
		name = fmt.Sprintf("%s (%d)", name, year)
	}
	return name
}

// Excluded reports whether a title is on the exclusion list.
func (s *Service) Excluded(ctx context.Context, mediaType string, tmdbID int64) bool {
	var n int
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM exclusions WHERE media_type = ? AND tmdb_id = ?`, mediaType, tmdbID).Scan(&n)
	return n > 0
}

// Find returns the library id for a TMDB id, or 0.
func (s *Service) Find(ctx context.Context, mediaType string, tmdbID int64) int64 {
	var id int64
	_ = s.DB.QueryRowContext(ctx, `SELECT id FROM media_items WHERE media_type = ? AND tmdb_id = ?`, mediaType, tmdbID).Scan(&id)
	return id
}

// Add puts a film or series in the library. Adding something already there
// returns its id with created = false.
func (s *Service) Add(ctx context.Context, o AddOptions) (id int64, created bool, err error) {
	if o.MediaType != "movie" && o.MediaType != "tv" {
		return 0, false, errors.New("media_type must be movie or tv")
	}
	if o.TMDBID <= 0 {
		return 0, false, errors.New("a TMDB id is required")
	}
	if id := s.Find(ctx, o.MediaType, o.TMDBID); id > 0 {
		return id, false, nil
	}
	if !o.IgnoreExclusion && s.Excluded(ctx, o.MediaType, o.TMDBID) {
		return 0, false, ErrExcluded
	}
	if s.Defaults != nil && (o.PresetID == nil || o.StorageBackendID == nil || o.RootPath == "") {
		p, b, root := s.Defaults(ctx, o.MediaType)
		if o.PresetID == nil {
			o.PresetID = p
		}
		if o.StorageBackendID == nil {
			o.StorageBackendID = b
			if o.RootPath == "" {
				o.RootPath = root
			}
		}
	}
	monitored := o.Monitored == nil || *o.Monitored
	mode := oneOf(o.MonitorMode, MonitorModes, "all")
	ordering := oneOf(o.OrderingType, Orderings, "aired")
	now := db.Now()
	var listID any
	if o.ImportListID > 0 {
		listID = o.ImportListID
	}
	var addedBy any
	if o.AddedBy > 0 {
		addedBy = o.AddedBy
	}

	if o.MediaType == "movie" {
		m, err := s.Meta.Movie(ctx, o.TMDBID)
		if err != nil {
			return 0, false, err
		}
		aliases, _ := json.Marshal(m.Aliases)
		genres, _ := json.Marshal(m.Genres)
		res, err := s.DB.ExecContext(ctx, `INSERT INTO media_items (media_type, tmdb_id, imdb_id, title, original_title, original_language, sort_title, year, overview, poster_url, backdrop_url, runtime_seconds, release_date, digital_date, physical_date, storage_backend_id, root_path, folder, preset_id, monitored, monitor_mode, status, added_at, updated_at, aliases_json, genres_json, added_by, import_list_id, metadata_refreshed_at)
			VALUES ('movie', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'all', ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.TMDBID, m.IMDBID, m.Title, m.OriginalTitle, m.OriginalLanguage, SortTitle(m.Title), m.Year, m.Overview, m.PosterURL, m.BackdropURL, m.RuntimeSeconds, m.ReleaseDate, m.DigitalDate, m.PhysicalDate,
			o.StorageBackendID, o.RootPath, FolderName(m.Title, m.Year), o.PresetID, monitored, movieStatus(m.ReleaseDate, m.DigitalDate, m.PhysicalDate, false), now, now, string(aliases), string(genres), addedBy, listID, now)
		if err != nil {
			return 0, false, err
		}
		id, _ = res.LastInsertId()
	} else {
		sr, err := s.Meta.Series(ctx, o.TMDBID)
		if err != nil {
			return 0, false, err
		}
		aliases, _ := json.Marshal(sr.Aliases)
		genres, _ := json.Marshal(sr.Genres)
		err = s.DB.Tx(ctx, func(tx *sql.Tx) error {
			var tvdb any
			if sr.TVDBID > 0 {
				tvdb = sr.TVDBID
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO media_items (media_type, tmdb_id, tvdb_id, imdb_id, title, original_title, original_language, sort_title, year, overview, poster_url, backdrop_url, runtime_seconds, release_date, series_status, storage_backend_id, root_path, folder, preset_id, monitored, monitor_mode, ordering_type, season_packs_first, specials_enabled, status, added_at, updated_at, aliases_json, genres_json, added_by, import_list_id, metadata_refreshed_at)
				VALUES ('tv', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'wanted', ?, ?, ?, ?, ?, ?, ?)`,
				sr.TMDBID, tvdb, sr.IMDBID, sr.Title, sr.OriginalTitle, sr.OriginalLanguage, SortTitle(sr.Title), sr.Year, sr.Overview, sr.PosterURL, sr.BackdropURL, sr.RuntimeSeconds, sr.ReleaseDate, sr.Status,
				o.StorageBackendID, o.RootPath, FolderName(sr.Title, sr.Year), o.PresetID, monitored, mode, ordering, o.SeasonPacksFirst, o.Specials, now, now, string(aliases), string(genres), addedBy, listID, now)
			if err != nil {
				return err
			}
			id, _ = res.LastInsertId()
			if err := syncEpisodes(ctx, tx, id, sr, ordering); err != nil {
				return err
			}
			if err := applyMonitorMode(ctx, tx, id, mode, o.Specials); err != nil {
				return err
			}
			if len(o.Seasons) > 0 {
				return monitorOnlySeasons(ctx, tx, id, o.Seasons)
			}
			return nil
		})
		if err != nil {
			return 0, false, err
		}
		if err := s.RecomputeStatus(ctx, id); err != nil {
			return 0, false, err
		}
	}
	s.Hub.Publish(events.TopicMedia, map[string]any{"op": "added", "id": id})
	if (o.SearchOnAdd == nil || *o.SearchOnAdd) && monitored && s.OnAdded != nil {
		go s.OnAdded(id)
	}
	return id, true, nil
}

func today() string { return time.Now().UTC().Format("2006-01-02") }

// movieStatus: available with a file; unreleased before any release date;
// otherwise wanted.
func movieStatus(release, digital, physical string, hasFile bool) string {
	if hasFile {
		return "available"
	}
	first := ""
	for _, d := range []string{release, digital, physical} {
		if d != "" && (first == "" || d < first) {
			first = d
		}
	}
	if first == "" || first > today() {
		return "unreleased"
	}
	return "wanted"
}

// syncEpisodes upserts seasons and episodes from metadata, keeping each
// episode's monitored flag and file status.
func syncEpisodes(ctx context.Context, tx *sql.Tx, itemID int64, sr *metadata.Series, ordering string) error {
	keep := map[[2]int]bool{}
	for _, season := range sr.Seasons {
		if _, err := tx.ExecContext(ctx, `INSERT INTO seasons (media_item_id, season_number, title) VALUES (?, ?, ?) ON CONFLICT(media_item_id, season_number) DO UPDATE SET title = excluded.title`, itemID, season.Number, season.Title); err != nil {
			return err
		}
		var seasonID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM seasons WHERE media_item_id = ? AND season_number = ?`, itemID, season.Number).Scan(&seasonID); err != nil {
			return err
		}
		for _, e := range season.Episodes {
			keep[[2]int{e.Season, e.Number}] = true
			var tvdb any
			if e.TVDBID > 0 {
				tvdb = e.TVDBID
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO episodes (media_item_id, season_id, season_number, episode_number, dvd_season, dvd_episode, absolute_number, ordering_type, tmdb_id, tvdb_id, title, overview, air_date, runtime_seconds)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(media_item_id, season_number, episode_number) DO UPDATE SET season_id = excluded.season_id, dvd_season = excluded.dvd_season, dvd_episode = excluded.dvd_episode, absolute_number = excluded.absolute_number, ordering_type = excluded.ordering_type, tmdb_id = excluded.tmdb_id, tvdb_id = excluded.tvdb_id, title = excluded.title, overview = excluded.overview, air_date = excluded.air_date, runtime_seconds = excluded.runtime_seconds`,
				itemID, seasonID, e.Season, e.Number, e.DVDSeason, e.DVDEpisode, e.Absolute, ordering, e.TMDBID, tvdb, e.Title, e.Overview, e.AirDate, e.RuntimeSeconds); err != nil {
				return err
			}
		}
	}
	// Episodes the provider has withdrawn go, unless a file is attached.
	rows, err := tx.QueryContext(ctx, `SELECT id, season_number, episode_number FROM episodes WHERE media_item_id = ?`, itemID)
	if err != nil {
		return err
	}
	var stale []int64
	for rows.Next() {
		var id int64
		var sn, en int
		if err := rows.Scan(&id, &sn, &en); err != nil {
			rows.Close()
			return err
		}
		if !keep[[2]int{sn, en}] {
			stale = append(stale, id)
		}
	}
	rows.Close()
	for _, id := range stale {
		if _, err := tx.ExecContext(ctx, `DELETE FROM episodes WHERE id = ? AND NOT EXISTS (SELECT 1 FROM media_files WHERE episode_id = ? AND trashed_at IS NULL)`, id, id); err != nil {
			return err
		}
	}
	return nil
}

// applyMonitorMode sets season and episode monitoring from a mode. Season 0
// (specials) stays off unless enabled.
func applyMonitorMode(ctx context.Context, tx *sql.Tx, itemID int64, mode string, specials bool) error {
	t := today()
	var where string
	args := []any{itemID}
	switch mode {
	case "all":
		where = `1`
	case "future":
		where = `(air_date = '' OR air_date > ?)`
		args = append(args, t)
	case "missing":
		where = `NOT EXISTS (SELECT 1 FROM media_files f WHERE f.episode_id = episodes.id AND f.trashed_at IS NULL)`
	case "existing":
		where = `EXISTS (SELECT 1 FROM media_files f WHERE f.episode_id = episodes.id AND f.trashed_at IS NULL)`
	case "first_season":
		where = `season_number = 1`
	case "latest_season":
		where = `season_number = (SELECT MAX(season_number) FROM episodes e2 WHERE e2.media_item_id = episodes.media_item_id)`
	case "pilot":
		where = `season_number = 1 AND episode_number = 1`
	default: // none
		where = `0`
	}
	if !specials {
		where = `(` + where + `) AND season_number <> 0`
	}
	if _, err := tx.ExecContext(ctx, `UPDATE episodes SET monitored = CASE WHEN `+where+` THEN 1 ELSE 0 END WHERE media_item_id = ?`, append(args[1:], itemID)...); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE seasons SET monitored = EXISTS (SELECT 1 FROM episodes e WHERE e.season_id = seasons.id AND e.monitored = 1) WHERE media_item_id = ?`, itemID)
	return err
}

func monitorOnlySeasons(ctx context.Context, tx *sql.Tx, itemID int64, seasons []int) error {
	if _, err := tx.ExecContext(ctx, `UPDATE episodes SET monitored = 0 WHERE media_item_id = ?`, itemID); err != nil {
		return err
	}
	for _, n := range seasons {
		if _, err := tx.ExecContext(ctx, `UPDATE episodes SET monitored = 1 WHERE media_item_id = ? AND season_number = ?`, itemID, n); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE seasons SET monitored = EXISTS (SELECT 1 FROM episodes e WHERE e.season_id = seasons.id AND e.monitored = 1) WHERE media_item_id = ?`, itemID)
	return err
}

// SetMonitorMode re-applies a monitoring mode to a series.
func (s *Service) SetMonitorMode(ctx context.Context, itemID int64, mode string) error {
	mode = oneOf(mode, MonitorModes, "")
	if mode == "" {
		return errors.New("unknown monitor mode")
	}
	var specials bool
	if err := s.DB.QueryRowContext(ctx, `SELECT specials_enabled FROM media_items WHERE id = ? AND media_type = 'tv'`, itemID).Scan(&specials); err != nil {
		return ErrNotFound
	}
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE media_items SET monitor_mode = ?, updated_at = ? WHERE id = ?`, mode, db.Now(), itemID); err != nil {
			return err
		}
		return applyMonitorMode(ctx, tx, itemID, mode, specials)
	})
	if err != nil {
		return err
	}
	return s.RecomputeStatus(ctx, itemID)
}

// SetSeasonMonitored toggles a whole season.
func (s *Service) SetSeasonMonitored(ctx context.Context, itemID int64, season int, on bool) error {
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE seasons SET monitored = ? WHERE media_item_id = ? AND season_number = ?`, on, itemID, season); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE episodes SET monitored = ? WHERE media_item_id = ? AND season_number = ?`, on, itemID, season)
		return err
	})
	if err != nil {
		return err
	}
	return s.RecomputeStatus(ctx, itemID)
}

// SetEpisodesMonitored toggles individual episodes.
func (s *Service) SetEpisodesMonitored(ctx context.Context, itemID int64, episodeIDs []int64, on bool) error {
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		for _, id := range episodeIDs {
			if _, err := tx.ExecContext(ctx, `UPDATE episodes SET monitored = ? WHERE id = ? AND media_item_id = ?`, on, id, itemID); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE seasons SET monitored = EXISTS (SELECT 1 FROM episodes e WHERE e.season_id = seasons.id AND e.monitored = 1) WHERE media_item_id = ?`, itemID)
		return err
	})
	if err != nil {
		return err
	}
	return s.RecomputeStatus(ctx, itemID)
}

// RecomputeStatus derives episode and item status from files and air dates.
func (s *Service) RecomputeStatus(ctx context.Context, itemID int64) error {
	var mediaType, release, digital, physical, cur string
	if err := s.DB.QueryRowContext(ctx, `SELECT media_type, release_date, digital_date, physical_date, status FROM media_items WHERE id = ?`, itemID).Scan(&mediaType, &release, &digital, &physical, &cur); err != nil {
		return ErrNotFound
	}
	var downloading int
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM queue_items WHERE media_item_id = ? AND status IN ('queued','downloading','completed','importing','stalled')`, itemID).Scan(&downloading)
	status := ""
	if mediaType == "movie" {
		var files int
		_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_files WHERE media_item_id = ? AND trashed_at IS NULL`, itemID).Scan(&files)
		status = movieStatus(release, digital, physical, files > 0)
		if files == 0 && downloading > 0 {
			status = "downloading"
		}
	} else {
		t := today()
		if _, err := s.DB.ExecContext(ctx, `UPDATE episodes SET status = CASE
			WHEN EXISTS (SELECT 1 FROM media_files f WHERE f.episode_id = episodes.id AND f.trashed_at IS NULL) THEN 'available'
			WHEN air_date = '' OR air_date > ? THEN 'unreleased'
			ELSE 'wanted' END WHERE media_item_id = ?`, t, itemID); err != nil {
			return err
		}
		var have, wanted, total int
		_ = s.DB.QueryRowContext(ctx, `SELECT COALESCE(SUM(status = 'available'), 0), COALESCE(SUM(status = 'wanted' AND monitored = 1), 0), COUNT(*) FROM episodes WHERE media_item_id = ?`, itemID).Scan(&have, &wanted, &total)
		switch {
		case downloading > 0 && wanted > 0:
			status = "downloading"
		case have > 0 && wanted == 0:
			status = "available"
		case have > 0:
			status = "partial"
		case wanted > 0:
			status = "wanted"
		default:
			status = "unreleased"
		}
	}
	if status != cur {
		if _, err := s.DB.ExecContext(ctx, `UPDATE media_items SET status = ?, updated_at = ? WHERE id = ?`, status, db.Now(), itemID); err != nil {
			return err
		}
		s.Hub.Publish(events.TopicMedia, map[string]any{"op": "status", "id": itemID, "status": status})
	}
	return nil
}

// Refresh re-reads an item's metadata.
func (s *Service) Refresh(ctx context.Context, itemID int64) error {
	var mediaType, ordering string
	var tmdbID sql.NullInt64
	if err := s.DB.QueryRowContext(ctx, `SELECT media_type, tmdb_id, ordering_type FROM media_items WHERE id = ?`, itemID).Scan(&mediaType, &tmdbID, &ordering); err != nil {
		return ErrNotFound
	}
	if !tmdbID.Valid {
		return errors.New("this item has no TMDB id to refresh from")
	}
	now := db.Now()
	if mediaType == "movie" {
		m, err := s.Meta.Movie(ctx, tmdbID.Int64)
		if err != nil {
			return err
		}
		aliases, _ := json.Marshal(m.Aliases)
		genres, _ := json.Marshal(m.Genres)
		if _, err := s.DB.ExecContext(ctx, `UPDATE media_items SET imdb_id = ?, title = ?, original_title = ?, original_language = ?, sort_title = ?, year = ?, overview = ?, poster_url = ?, backdrop_url = ?, runtime_seconds = ?, release_date = ?, digital_date = ?, physical_date = ?, aliases_json = ?, genres_json = ?, metadata_refreshed_at = ?, updated_at = ? WHERE id = ?`,
			m.IMDBID, m.Title, m.OriginalTitle, m.OriginalLanguage, SortTitle(m.Title), m.Year, m.Overview, m.PosterURL, m.BackdropURL, m.RuntimeSeconds, m.ReleaseDate, m.DigitalDate, m.PhysicalDate, string(aliases), string(genres), now, now, itemID); err != nil {
			return err
		}
	} else {
		sr, err := s.Meta.Series(ctx, tmdbID.Int64)
		if err != nil {
			return err
		}
		aliases, _ := json.Marshal(sr.Aliases)
		genres, _ := json.Marshal(sr.Genres)
		err = s.DB.Tx(ctx, func(tx *sql.Tx) error {
			var tvdb any
			if sr.TVDBID > 0 {
				tvdb = sr.TVDBID
			}
			if _, err := tx.ExecContext(ctx, `UPDATE media_items SET tvdb_id = ?, imdb_id = ?, title = ?, original_title = ?, original_language = ?, sort_title = ?, year = ?, overview = ?, poster_url = ?, backdrop_url = ?, runtime_seconds = ?, release_date = ?, series_status = ?, aliases_json = ?, genres_json = ?, metadata_refreshed_at = ?, updated_at = ? WHERE id = ?`,
				tvdb, sr.IMDBID, sr.Title, sr.OriginalTitle, sr.OriginalLanguage, SortTitle(sr.Title), sr.Year, sr.Overview, sr.PosterURL, sr.BackdropURL, sr.RuntimeSeconds, sr.ReleaseDate, sr.Status, string(aliases), string(genres), now, now, itemID); err != nil {
				return err
			}
			// New episodes inherit monitoring from the item's mode: a
			// "future" or "all" series picks them up, "none" does not.
			var before int
			_ = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM episodes`).Scan(&before)
			if err := syncEpisodes(ctx, tx, itemID, sr, ordering); err != nil {
				return err
			}
			var mode string
			var specials bool
			_ = tx.QueryRowContext(ctx, `SELECT monitor_mode, specials_enabled FROM media_items WHERE id = ?`, itemID).Scan(&mode, &specials)
			newOn := mode == "all" || mode == "future" || mode == "missing" || mode == "latest_season"
			q := `UPDATE episodes SET monitored = ? WHERE media_item_id = ? AND id > ?`
			if !specials {
				q += ` AND season_number <> 0`
			}
			if _, err := tx.ExecContext(ctx, q, newOn, itemID, before); err != nil {
				return err
			}
			if !specials {
				if _, err := tx.ExecContext(ctx, `UPDATE episodes SET monitored = 0 WHERE media_item_id = ? AND id > ? AND season_number = 0`, itemID, before); err != nil {
					return err
				}
			}
			_, err := tx.ExecContext(ctx, `UPDATE seasons SET monitored = EXISTS (SELECT 1 FROM episodes e WHERE e.season_id = seasons.id AND e.monitored = 1) WHERE media_item_id = ?`, itemID)
			return err
		})
		if err != nil {
			return err
		}
	}
	return s.RecomputeStatus(ctx, itemID)
}

// RefreshStale refreshes items whose metadata is older than maxAge. Ended
// series and released films are refreshed far less often.
func (s *Service) RefreshStale(ctx context.Context, limit int) {
	now := db.Now()
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM media_items WHERE media_type IN ('movie','tv') AND tmdb_id IS NOT NULL AND (
		metadata_refreshed_at IS NULL
		OR (media_type = 'tv' AND series_status <> 'ended' AND metadata_refreshed_at < ?)
		OR (status = 'unreleased' AND metadata_refreshed_at < ?)
		OR metadata_refreshed_at < ?) ORDER BY COALESCE(metadata_refreshed_at, 0) LIMIT ?`,
		now-12*3600, now-24*3600, now-14*24*3600, limit)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if err := s.Refresh(ctx, id); err != nil {
			s.Log.Warn("metadata refresh failed", "item", id, "err", err)
			// Do not hammer a failing item: push its clock forward.
			_, _ = s.DB.ExecContext(ctx, `UPDATE media_items SET metadata_refreshed_at = ? WHERE id = ?`, now, id)
		}
	}
}

// Delete removes an item from the library. Files are the caller's concern.
func (s *Service) Delete(ctx context.Context, itemID int64, exclude bool) error {
	row, found, err := s.DB.Row(ctx, `SELECT media_type, tmdb_id, tvdb_id, imdb_id, title, year FROM media_items WHERE id = ?`, itemID)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	if exclude && row["tmdb_id"] != nil {
		_, _ = s.DB.ExecContext(ctx, `INSERT INTO exclusions (media_type, tmdb_id, tvdb_id, imdb_id, title, year, reason, created_at) VALUES (?, ?, ?, ?, ?, ?, 'removed from the library', ?) ON CONFLICT DO NOTHING`,
			row["media_type"], row["tmdb_id"], row["tvdb_id"], row["imdb_id"], row["title"], row["year"], db.Now())
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM media_items WHERE id = ?`, itemID); err != nil {
		return err
	}
	s.Hub.Publish(events.TopicMedia, map[string]any{"op": "deleted", "id": itemID})
	return nil
}
