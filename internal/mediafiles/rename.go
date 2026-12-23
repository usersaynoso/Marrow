package mediafiles

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/naming"
	"github.com/usersaynoso/marrow/internal/release"
	"github.com/usersaynoso/marrow/internal/storage"
)

// Renaming brings files already in the library into line with the naming
// scheme chosen for their library folder. New imports are always named by
// the scheme; this is for files that arrived under an older one, or were
// adopted with whatever name they had.

// Rename is one file that is not named as the scheme would name it.
type Rename struct {
	ItemID int64  `json:"media_item_id"`
	Title  string `json:"title"`
	From   string `json:"from"`
	To     string `json:"to"`

	backendID int64
	root      string
	fileIDs   []int64
	folder    string
}

// RenameFailure is a file that could not be renamed, and why.
type RenameFailure struct {
	From  string `json:"from"`
	Error string `json:"error"`
}

// RenameResult is what a run did.
type RenameResult struct {
	Renamed int             `json:"renamed"`
	Failed  []RenameFailure `json:"failed"`
}

var renameMu sync.Mutex

// RenamePlan lists every library file whose name differs from the one its
// folder's naming scheme gives it. rootID narrows it to one library folder;
// 0 means all of them. Nothing is changed.
func (s *Service) RenamePlan(ctx context.Context, rootID int64) ([]Rename, error) {
	q := `SELECT f.id, f.media_item_id, COALESCE(f.storage_backend_id, 0), f.storage_key, f.resolution, f.source, f.codec, f.audio_codec, f.release_group, f.release_title,
			m.media_type, m.title, m.year, m.tmdb_id, m.tvdb_id, m.imdb_id, m.root_path,
			f.episode_id, e.season_number, e.episode_number, e.title, e.air_date, e.absolute_number,
			r.naming_preset, r.naming_template
		FROM media_files f
		JOIN media_items m ON m.id = f.media_item_id
		JOIN root_folders r ON r.storage_backend_id = m.storage_backend_id AND r.path = m.root_path
		LEFT JOIN episodes e ON e.id = f.episode_id
		WHERE f.trashed_at IS NULL AND (? = 0 OR r.id = ?)
		ORDER BY f.storage_backend_id, f.storage_key, e.season_number, e.episode_number`
	rows, err := s.DB.QueryContext(ctx, q, rootID, rootID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type group struct {
		Rename
		m      naming.Media
		tmpl   string
		titles []string
		skip   bool
	}
	var groups []*group
	byKey := map[string]*group{}
	for rows.Next() {
		var (
			id, item, backend                           int64
			key, source, codec, audio, grp, relTitle    string
			mediaType, title, root                      string
			resolution                                  int
			year, tmdb, tvdb, episodeID, season, number sql.NullInt64
			absolute                                    sql.NullInt64
			imdb, epTitle, airDate, preset, custom      sql.NullString
		)
		if err := rows.Scan(&id, &item, &backend, &key, &resolution, &source, &codec, &audio, &grp, &relTitle,
			&mediaType, &title, &year, &tmdb, &tvdb, &imdb, &root,
			&episodeID, &season, &number, &epTitle, &airDate, &absolute, &preset, &custom); err != nil {
			return nil, err
		}
		gk := fmt.Sprint(backend, "\x00", key)
		g := byKey[gk]
		if g == nil {
			stem := strings.TrimSuffix(path.Base(key), path.Ext(key))
			// What the names say, for the parts the database does not keep.
			fromName, fromRelease := release.Parse(stem), release.Parse(relTitle)
			g = &group{tmpl: naming.Template(preset.String, custom.String, mediaType)}
			g.Rename = Rename{ItemID: item, Title: title, From: key, backendID: backend, root: root}
			g.m = naming.Media{Type: mediaType, Title: title, Year: int(year.Int64), TmdbID: tmdb.Int64, TvdbID: tvdb.Int64, ImdbID: imdb.String,
				Resolution: resolution, Source: source, Codec: codec, Audio: audio,
				HDR:     firstNonEmpty(fromName.HDR, fromRelease.HDR),
				Group:   firstNonEmpty(grp, fromName.Group, fromRelease.Group),
				Edition: firstNonEmpty(fromName.Edition, fromRelease.Edition),
				// The name it has now: a scheme that keeps the original
				// name must leave the file where it is.
				Original: stem}
			// Only files inside their library folder are Marrow's to rename.
			g.skip = root == "" || !strings.HasPrefix(key, strings.TrimRight(root, "/")+"/")
			byKey[gk] = g
			groups = append(groups, g)
		}
		g.fileIDs = append(g.fileIDs, id)
		if mediaType == "tv" {
			if !episodeID.Valid || !season.Valid {
				g.skip = true // no longer tied to an episode: nothing to name it by
				continue
			}
			if len(g.m.Episodes) == 0 {
				g.m.Season, g.m.AirDate, g.m.Absolute = int(season.Int64), airDate.String, int(absolute.Int64)
			}
			g.m.Episodes = append(g.m.Episodes, int(number.Int64))
			if epTitle.String != "" {
				g.titles = append(g.titles, epTitle.String)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []Rename{}
	for _, g := range groups {
		if g.skip {
			continue
		}
		g.m.EpisodeTitle = strings.Join(g.titles, " + ")
		rel, err := naming.Render(g.tmpl, &g.m)
		if err != nil || rel == "" {
			continue
		}
		to := storage.Join(g.root, rel+path.Ext(g.From))
		if to == g.From {
			continue
		}
		g.To = to
		g.folder = path.Dir(rel)
		if g.m.Type == "tv" {
			g.folder = strings.SplitN(rel, "/", 2)[0]
		}
		out = append(out, g.Rename)
	}
	return out, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// RenameAll renames every file RenamePlan lists. A file that cannot be
// moved is left exactly as it was and reported; the rest carry on.
func (s *Service) RenameAll(ctx context.Context, rootID int64) (RenameResult, error) {
	renameMu.Lock()
	defer renameMu.Unlock()
	res := RenameResult{Failed: []RenameFailure{}}
	plan, err := s.RenamePlan(ctx, rootID)
	if err != nil {
		return res, err
	}
	touched := map[int64]bool{}
	for _, r := range plan {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if err := s.renameOne(ctx, r); err != nil {
			res.Failed = append(res.Failed, RenameFailure{From: r.From, Error: err.Error()})
			continue
		}
		res.Renamed++
		touched[r.ItemID] = true
	}
	for item := range touched {
		s.changed(ctx, item)
	}
	if res.Renamed > 0 && s.Log != nil {
		s.Log.Info("library files renamed to match the naming scheme", "renamed", res.Renamed, "failed", len(res.Failed))
	}
	return res, nil
}

func (s *Service) renameOne(ctx context.Context, r Rename) error {
	b, _, err := s.Store.Get(ctx, r.backendID)
	if err != nil {
		return err
	}
	lp, local := b.(storage.LocalPather)
	if _, err := b.Stat(ctx, r.From); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return errors.New("the file is not there any more")
		}
		return err
	}
	// Never write over something else. (A change of capitals only finds
	// the file itself on a disk that ignores case: that is fine.)
	if _, err := b.Stat(ctx, r.To); err == nil {
		if !local || !storage.SameFile(lp.LocalPath(r.From), lp.LocalPath(r.To)) {
			return errors.New("another file already has the name " + path.Base(r.To))
		}
	} else if !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	if err := b.Move(ctx, r.From, r.To); err != nil {
		return err
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(r.fileIDs)), ",")
	args := []any{r.To}
	for _, id := range r.fileIDs {
		args = append(args, id)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE media_files SET storage_key = ? WHERE id IN (`+marks+`)`, args...); err != nil {
		// The record must match the disk: put the file back.
		_ = b.Move(ctx, r.To, r.From)
		return err
	}
	s.renameSubtitles(ctx, b, r, marks, args[1:])
	if r.folder != "" && r.folder != "." {
		_, _ = s.DB.ExecContext(ctx, `UPDATE media_items SET folder = ?, updated_at = ? WHERE id = ?`, r.folder, db.Now(), r.ItemID)
	}
	if local {
		pruneEmpty(lp.LocalPath(path.Dir(r.From)), lp.LocalPath(r.root))
	}
	if s.OnRemoved != nil && path.Dir(r.From) != path.Dir(r.To) {
		s.OnRemoved(ctx, r.backendID, path.Dir(r.From))
	}
	return nil
}

// renameSubtitles takes along the subtitle files that sit beside the video
// and are named after it.
func (s *Service) renameSubtitles(ctx context.Context, b storage.Backend, r Rename, marks string, ids []any) {
	rows, err := s.DB.Rows(ctx, `SELECT id, storage_key FROM subtitle_tracks WHERE storage_key != '' AND media_file_id IN (`+marks+`)`, ids...)
	if err != nil {
		return
	}
	oldStem := strings.TrimSuffix(path.Base(r.From), path.Ext(r.From))
	newStem := strings.TrimSuffix(path.Base(r.To), path.Ext(r.To))
	moved := map[string]string{}
	for _, row := range rows {
		id, _ := row["id"].(int64)
		key, _ := row["storage_key"].(string)
		name := path.Base(key)
		if path.Dir(key) != path.Dir(r.From) || !strings.HasPrefix(name, oldStem+".") {
			continue
		}
		to, done := moved[key]
		if !done {
			to = storage.Join(path.Dir(r.To), newStem+strings.TrimPrefix(name, oldStem))
			if _, err := b.Stat(ctx, to); err == nil {
				continue // something is already there: leave this one be
			}
			if err := b.Move(ctx, key, to); err != nil {
				if s.Log != nil {
					s.Log.Warn("could not rename a subtitle with its video", "file", key, "err", err)
				}
				continue
			}
			moved[key] = to
		}
		_, _ = s.DB.ExecContext(ctx, `UPDATE subtitle_tracks SET storage_key = ? WHERE id = ?`, to, id)
	}
}

// pruneEmpty removes folders a rename left empty, working up from dir and
// stopping at (and never removing) the library folder itself.
func pruneEmpty(dir, root string) {
	if dir == "" || root == "" {
		return
	}
	root = filepath.Clean(root)
	for dir = filepath.Clean(dir); dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		if err := os.Remove(dir); err != nil {
			return // not empty, or not ours to remove
		}
	}
}
