package mediafiles

import (
	"context"
	"encoding/json"
	"path"
	"slices"

	"github.com/usersaynoso/marrow/internal/db"
)

// What the history says about a file.
const (
	eventDeleted  = "deleted"  // taken out of the library by somebody, or gone from disk
	eventTrashed  = "trashed"  // made way for another copy, and waits in the trash
	eventRestored = "restored" // back from the trash
	eventPurged   = "purged"   // left the trash for good
)

type actorKey struct{}

// WithActor notes who asked for a change to a file, for the history.
func WithActor(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, actorKey{}, name)
}

// Removal says why a file leaves the library.
type Removal struct {
	// Reason is kept with the file in the trash: "deleted" or "upgraded".
	Reason string
	// Why is the same in words for the history. Empty uses a plain default.
	Why string
	// Blocked means its release is being blocked as well.
	Blocked bool
}

// fileStory is what the history needs to know about a library file. It is
// read before the file's row goes.
type fileStory struct {
	item     int64
	episodes []int64
	key      string
	release  string // "" when it is not known
	size     int64
	since    int64 // when the file joined the library
}

// storyOf reads a library file's story. A file holding two episodes has a
// row for each: they are one file here.
func (s *Service) storyOf(ctx context.Context, fileID int64) (fileStory, bool) {
	rows, err := s.DB.Rows(ctx, `SELECT f.media_item_id, f.episode_id, f.storage_key, f.release_title, f.size_bytes, f.created_at FROM media_files f
		JOIN media_files me ON me.id = ? AND me.media_item_id = f.media_item_id AND me.storage_backend_id IS f.storage_backend_id AND me.storage_key = f.storage_key
		WHERE f.trashed_at IS NULL ORDER BY f.id = me.id DESC, f.id`, fileID)
	if err != nil || len(rows) == 0 {
		return fileStory{}, false
	}
	var st fileStory
	for i, r := range rows {
		if ep, ok := r["episode_id"].(int64); ok {
			st.episodes = append(st.episodes, ep)
		}
		if i == 0 {
			st.item, _ = r["media_item_id"].(int64)
			st.key, _ = r["storage_key"].(string)
			st.release, _ = r["release_title"].(string)
			st.size, _ = r["size_bytes"].(int64)
			st.since, _ = r["created_at"].(int64)
		}
	}
	return st, true
}

// record writes one history entry about a file. Nothing is written for a
// title that has left the library: its history went with it.
func (s *Service) record(ctx context.Context, event string, st fileStory, details map[string]any) {
	if s.History == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	var exists bool
	if s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM media_items WHERE id = ?)`, st.item).Scan(&exists) != nil || !exists {
		return
	}
	name := path.Base(st.key)
	details["file"] = name
	if by, _ := ctx.Value(actorKey{}).(string); by != "" {
		details["by"] = by
	}
	title := st.release
	if title == "" {
		title = name
	}
	s.History(ctx, event, st.item, st.episodes, title, st.size, details)
}

// alreadyGone reports whether the history has this file leaving since it
// joined the library. The rows of a file with two episodes go one at a time,
// but it is only one file that went.
func (s *Service) alreadyGone(ctx context.Context, st fileStory) bool {
	if len(st.episodes) == 0 {
		return false
	}
	rows, err := s.DB.Rows(ctx, `SELECT event, episode_ids, details FROM grab_history WHERE media_item_id = ? AND event IN ('deleted','trashed','restored') AND created_at >= ? ORDER BY id DESC`, st.item, st.since)
	if err != nil {
		return false
	}
	for _, r := range rows {
		var eps []int64
		var d struct {
			File string `json:"file"`
		}
		raw, _ := r["episode_ids"].(string)
		_ = json.Unmarshal([]byte(raw), &eps)
		raw, _ = r["details"].(string)
		_ = json.Unmarshal([]byte(raw), &d)
		if d.File == path.Base(st.key) && slices.Contains(eps, st.episodes[0]) {
			return r["event"] != eventRestored
		}
	}
	return false
}

// recordRemoval writes the history entry for a file that has just gone.
// trashID is its place in the trash, or 0 when it was deleted at once.
func (s *Service) recordRemoval(ctx context.Context, st fileStory, why Removal, trashID int64, cfg Config) {
	// A file that has just been put in the trash was there to be moved.
	if trashID == 0 && s.alreadyGone(ctx, st) {
		return
	}
	event, reason := eventDeleted, why.Why
	if why.Reason == "upgraded" && trashID > 0 {
		event = eventTrashed
	}
	if reason == "" {
		reason = "deleted"
		if why.Reason == "upgraded" {
			reason = "replaced by a better copy"
		}
	}
	details := map[string]any{"reason": reason}
	if trashID > 0 {
		details["trash_id"] = trashID
		details["trash_until"] = db.Now() + int64(cfg.TrashDays)*86400
	}
	if why.Blocked {
		details["blocked"] = true
	}
	s.record(ctx, event, st, details)
}

// storyOfTrash is the story of a file in the trash.
func storyOfTrash(t *trashRow) fileStory {
	st := fileStory{item: t.ItemID.Int64, key: t.Original, size: t.Size}
	if t.EpisodeID.Valid {
		st.episodes = []int64{t.EpisodeID.Int64}
	}
	var meta struct {
		Release  string  `json:"release_title"`
		Episodes []int64 `json:"episode_ids"`
	}
	_ = json.Unmarshal([]byte(t.FileJSON), &meta)
	st.release = meta.Release
	if len(meta.Episodes) > 1 {
		st.episodes = meta.Episodes
	}
	return st
}
