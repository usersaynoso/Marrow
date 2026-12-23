package importer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/release"
	"github.com/usersaynoso/marrow/internal/storage"
)

// Adopted says what Adopt did.
type Adopted struct {
	Files    int      `json:"files"`    // files newly registered
	Existing int      `json:"existing"` // files Marrow already knew
	Skipped  []string `json:"skipped"`  // files left alone, with the reason
}

// Adopt registers the video files already sitting in a folder as a title's
// files, leaving every one exactly where it is. It is how a library that
// existed before Marrow is taken on: nothing is moved, renamed or deleted.
func (s *Service) Adopt(ctx context.Context, itemID int64, folder string) (Adopted, error) {
	var res Adopted
	it, err := s.loadItem(ctx, itemID)
	if err != nil {
		return res, err
	}
	b, meta, err := s.Store.Get(ctx, it.BackendID)
	if err != nil {
		return res, err
	}
	if _, local := b.(storage.LocalPather); !local || meta.Kind != "local" {
		return res, errors.New("existing files can only be taken on from this server's disks")
	}
	root := filepath.FromSlash(it.RootPath)
	folder = filepath.Clean(folder)
	if !storage.Within(folder, root) || folder == filepath.Clean(root) {
		return res, fmt.Errorf("%s is not inside the library folder %s", folder, root)
	}
	if fi, err := os.Stat(folder); err != nil || !fi.IsDir() {
		return res, fmt.Errorf("%s is not a folder", folder)
	}
	files, err := scan(folder)
	if err != nil {
		return res, err
	}
	all := classify(files)
	var eps []episode
	if it.Type == "tv" {
		if eps, err = s.loadEpisodes(ctx, it.ID); err != nil {
			return res, err
		}
	}
	videos := all.videos
	if it.Type == "movie" && len(videos) > 1 {
		// The largest file is the film; the rest are extras.
		for _, v := range videos[1:] {
			res.Skipped = append(res.Skipped, v.Rel+" (not the main file)")
		}
		videos = videos[:1]
	}
	var newIDs []int64
	for _, v := range videos {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		key := filepath.ToSlash(v.Path)
		var known int
		_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_files WHERE storage_backend_id = ? AND storage_key = ? AND trashed_at IS NULL`, it.BackendID, key).Scan(&known)
		if known > 0 {
			res.Existing++
			continue
		}
		p := release.Parse(v.name())
		var targets []episode
		if it.Type == "tv" {
			targets = matchEpisodes(p, eps, it.Ordering)
			if len(targets) == 0 {
				// "Season 02/05 - Title.mkv": the folder names the season.
				if dp := release.Parse(filepath.Base(filepath.Dir(v.Path)) + " " + v.name()); len(dp.Episodes) > 0 || dp.AirDate != "" {
					targets = matchEpisodes(dp, eps, it.Ordering)
				}
			}
			if len(targets) == 0 {
				res.Skipped = append(res.Skipped, v.Rel+" (could not tell which episode it is)")
				continue
			}
		}
		// Leave out anything the title already has a file for.
		free := targets[:0:0]
		taken := false
		if it.Type == "movie" {
			var n int
			_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_files WHERE media_item_id = ? AND episode_id IS NULL AND trashed_at IS NULL`, it.ID).Scan(&n)
			taken = n > 0
		} else {
			for _, e := range targets {
				var n int
				_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_files WHERE episode_id = ? AND trashed_at IS NULL`, e.ID).Scan(&n)
				if n == 0 {
					free = append(free, e)
				}
			}
			taken = len(free) == 0
		}
		if taken {
			res.Skipped = append(res.Skipped, v.Rel+" (the library already has a file for it)")
			continue
		}

		resolution, source, codec, audio := p.Resolution, p.Source, p.Codec, p.Audio
		container := strings.TrimPrefix(v.Ext, ".")
		var duration int64
		languages := ""
		if info, err := s.probe(ctx, v.Path); err == nil && info != nil {
			if info.Video != nil {
				if probed := info.Video.Resolution(); probed > 0 {
					resolution = probed
				}
				codec = info.Video.ShortCodec()
			}
			if len(info.Audio) > 0 {
				audio = info.Audio[0].ShortCodec()
			}
			duration, languages = int64(info.Duration), strings.Join(info.Languages(), ",")
			if info.Container != "" {
				container = info.Container
			}
		}
		tier := 0
		if s.Tier != nil {
			tier = s.Tier(ctx, it.PresetID, resolution, source)
		}
		ids := []any{nil}
		if it.Type == "tv" {
			ids = ids[:0]
			for _, e := range free {
				ids = append(ids, e.ID)
			}
		}
		var first int64
		for _, ep := range ids {
			r, err := s.DB.ExecContext(ctx, `INSERT INTO media_files (media_item_id, episode_id, storage_backend_id, storage_key, size_bytes, container, codec, audio_codec, audio_languages, resolution, source, quality_tier, release_group, release_title, duration_seconds, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				it.ID, ep, it.BackendID, key, v.Size, container, codec, audio, languages, resolution, source, tier, p.Group, v.stem(), duration, db.Now())
			if err != nil {
				return res, err
			}
			id, _ := r.LastInsertId()
			newIDs = append(newIDs, id)
			if first == 0 {
				first = id
			}
		}
		res.Files++
		s.importSubs(ctx, []int64{first}, unit{file: v}, all, len(all.videos) == 1)
	}
	// The title now lives where its files already are.
	if rel, err := filepath.Rel(root, folder); err == nil && rel != "." && res.Files > 0 {
		top := strings.SplitN(filepath.ToSlash(rel), "/", 2)[0]
		_, _ = s.DB.ExecContext(ctx, `UPDATE media_items SET folder = ?, updated_at = ? WHERE id = ?`, top, db.Now(), it.ID)
	}
	if res.Files > 0 {
		if s.Queue != nil {
			s.Queue.History(ctx, "imported", it.ID, nil, "Existing files in "+filepath.Base(folder), 0, map[string]any{"adopted": res.Files})
		}
		if s.Recompute != nil {
			s.Recompute(ctx, it.ID)
		}
		if s.AfterImport != nil {
			s.AfterImport(ctx, it.ID, newIDs)
		}
	}
	return res, nil
}
