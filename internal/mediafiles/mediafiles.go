// Package mediafiles is how the rest of Marrow reaches library files: where
// a file lives, a source ffmpeg can read, the subtitles beside it, and the
// trash that deleted and replaced files pass through.
package mediafiles

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/settings"
	"github.com/usersaynoso/marrow/internal/storage"
)

// SettingsKey is where the file settings live.
const SettingsKey = "files"

// Config holds the file settings.
type Config struct {
	// TrashDays is how long deleted and replaced files are kept. 0 deletes
	// at once.
	TrashDays int `json:"trash_days"`
	// UnmonitorDeleted stops monitoring a film or episode whose file was
	// deleted outside Marrow, so it is not fetched again.
	UnmonitorDeleted bool `json:"unmonitor_deleted"`
}

// DefaultConfig keeps deleted files for a week.
func DefaultConfig() Config { return Config{TrashDays: 7} }

// Service reaches library files.
type Service struct {
	DB       *db.DB
	Store    *storage.Manager
	Settings *settings.Store
	Log      *slog.Logger
	Hub      *events.Hub
	// Loopback is this server's own address, e.g. http://127.0.0.1:7373. It
	// is how ffmpeg reads files that are not on a local disk.
	Loopback string
	// OnChanged is called after an item gains or loses a file.
	OnChanged func(ctx context.Context, itemID int64)
	// OnRemoved is called with the folder a file was taken from, so media
	// servers can be told.
	OnRemoved func(ctx context.Context, backendID int64, dir string)
	// History records what happens to a file in its title's history.
	History func(ctx context.Context, event string, itemID int64, episodeIDs []int64, title string, size int64, details map[string]any)

	mu     sync.Mutex
	tokens map[string]token
}

type token struct {
	fileID  int64
	expires time.Time
}

// Config returns the current file settings.
func (s *Service) Config(ctx context.Context) Config {
	c := DefaultConfig()
	_, _ = s.Settings.Get(ctx, SettingsKey, &c)
	if c.TrashDays < 0 {
		c.TrashDays = 0
	}
	if c.TrashDays > 365 {
		c.TrashDays = 365
	}
	return c
}

// SaveConfig stores the file settings.
func (s *Service) SaveConfig(ctx context.Context, c Config) error {
	if c.TrashDays < 0 || c.TrashDays > 365 {
		return errors.New("keep deleted files for between 0 and 365 days")
	}
	return s.Settings.Set(ctx, SettingsKey, c)
}

// Located is a library file and where it lives.
type Located struct {
	ID        int64
	ItemID    int64
	EpisodeID int64
	BackendID int64
	Key       string
	Size      int64
	Container string
	RootPath  string
	Title     string
	Backend   storage.Backend
	Meta      storage.Meta
}

// ErrNoFile means the file is not in the library.
var ErrNoFile = errors.New("that file is not in the library")

// Locate finds a library file and opens its backend.
func (s *Service) Locate(ctx context.Context, fileID int64) (*Located, error) {
	var l Located
	var ep, backend sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT f.id, f.media_item_id, f.episode_id, f.storage_backend_id, f.storage_key, f.size_bytes, f.container, m.root_path, m.title
		FROM media_files f JOIN media_items m ON m.id = f.media_item_id WHERE f.id = ? AND f.trashed_at IS NULL`, fileID).
		Scan(&l.ID, &l.ItemID, &ep, &backend, &l.Key, &l.Size, &l.Container, &l.RootPath, &l.Title)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoFile
	}
	if err != nil {
		return nil, err
	}
	l.EpisodeID, l.BackendID = ep.Int64, backend.Int64
	l.Backend, l.Meta, err = s.Store.Get(ctx, l.BackendID)
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// Source returns something ffmpeg and ffprobe can read: the path of a local
// file, or a short-lived address on this server for anything else. Call done
// when finished.
func (s *Service) Source(ctx context.Context, fileID int64) (src string, done func(), err error) {
	l, err := s.Locate(ctx, fileID)
	if err != nil {
		return "", nil, err
	}
	return s.sourceFor(l)
}

func (s *Service) sourceFor(l *Located) (string, func(), error) {
	if lp, ok := l.Backend.(storage.LocalPather); ok {
		if p := lp.LocalPath(l.Key); p != "" {
			return p, func() {}, nil
		}
	}
	if s.Loopback == "" {
		return "", nil, errors.New("this file is on remote storage and Marrow does not know its own address to read it through")
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	tok := hex.EncodeToString(raw)
	s.mu.Lock()
	if s.tokens == nil {
		s.tokens = map[string]token{}
	}
	now := time.Now()
	for k, t := range s.tokens {
		if now.After(t.expires) {
			delete(s.tokens, k)
		}
	}
	s.tokens[tok] = token{fileID: l.ID, expires: now.Add(12 * time.Hour)}
	s.mu.Unlock()
	return s.Loopback + "/api/v1/internal/raw/" + tok, func() {
		s.mu.Lock()
		delete(s.tokens, tok)
		s.mu.Unlock()
	}, nil
}

// ServeRaw streams a file to ffmpeg running on this machine. The token is
// the only credential, and only loopback callers are answered.
func (s *Service) ServeRaw(w http.ResponseWriter, r *http.Request) {
	if !sameMachine(r) || r.Header.Get("X-Forwarded-For") != "" {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	t, ok := s.tokens[r.PathValue("token")]
	s.mu.Unlock()
	if !ok || time.Now().After(t.expires) {
		http.NotFound(w, r)
		return
	}
	l, err := s.Locate(r.Context(), t.fileID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := storage.OpenFile(r.Context(), l.Backend, l.Key)
	if err != nil {
		http.Error(w, "the file could not be opened", http.StatusBadGateway)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "", time.Time{}, f)
}

// sameMachine reports whether a request came from this host: over loopback,
// or from the very address it arrived on (when Marrow is bound to one
// interface rather than all of them).
func sameMachine(r *http.Request) bool {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	remote, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	if remote.Unmap().IsLoopback() {
		return true
	}
	if la, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		lh, _, _ := net.SplitHostPort(la.String())
		if local, err := netip.ParseAddr(lh); err == nil {
			return local.Unmap() == remote.Unmap()
		}
	}
	return false
}

// ---- subtitles.Files

// Open implements subtitles.Files.
func (s *Service) Open(ctx context.Context, mediaFileID int64) (string, int64, io.ReaderAt, func(), error) {
	l, err := s.Locate(ctx, mediaFileID)
	if err != nil {
		return "", 0, nil, nil, err
	}
	src, done, err := s.sourceFor(l)
	if err != nil {
		return "", 0, nil, nil, err
	}
	f, err := storage.OpenFile(ctx, l.Backend, l.Key)
	if err != nil {
		done()
		return "", 0, nil, nil, err
	}
	return src, f.Size(), f, func() { f.Close(); done() }, nil
}

func stem(key string) string { return strings.TrimSuffix(key, path.Ext(key)) }

// WriteSidecar stores a subtitle beside the media file.
func (s *Service) WriteSidecar(ctx context.Context, mediaFileID int64, suffix string, data []byte) (string, error) {
	l, err := s.Locate(ctx, mediaFileID)
	if err != nil {
		return "", err
	}
	suffix = strings.Trim(strings.NewReplacer("/", "", "\\", "", "..", "").Replace(suffix), ".")
	if suffix == "" {
		return "", errors.New("the subtitle needs a name")
	}
	key := stem(l.Key) + "." + suffix
	if err := l.Backend.Put(ctx, key, strings.NewReader(string(data)), int64(len(data))); err != nil {
		return "", err
	}
	return key, nil
}

// sidecar checks that key really is a file beside the media file.
func (l *Located) sidecar(key string) error {
	if key == "" || key == l.Key || path.Dir(key) != path.Dir(l.Key) || !strings.HasPrefix(path.Base(key), path.Base(stem(l.Key))+".") {
		return errors.New("that subtitle does not belong to this file")
	}
	return nil
}

// ReadSidecar reads a subtitle stored beside the media file.
func (s *Service) ReadSidecar(ctx context.Context, mediaFileID int64, key string) ([]byte, error) {
	l, err := s.Locate(ctx, mediaFileID)
	if err != nil {
		return nil, err
	}
	if err := l.sidecar(key); err != nil {
		return nil, err
	}
	rc, err := l.Backend.Open(ctx, key, 0, -1)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, 16<<20))
}

// DeleteSidecar removes a subtitle stored beside the media file.
func (s *Service) DeleteSidecar(ctx context.Context, mediaFileID int64, key string) error {
	l, err := s.Locate(ctx, mediaFileID)
	if err != nil {
		return err
	}
	if err := l.sidecar(key); err != nil {
		return err
	}
	return l.Backend.Delete(ctx, key)
}

// ---- trash

// TrashEntry is a file waiting in the trash.
type TrashEntry struct {
	ID          int64  `json:"id"`
	BackendID   int64  `json:"storage_backend_id"`
	BackendName string `json:"backend_name"`
	ItemID      int64  `json:"media_item_id"`
	ItemExists  bool   `json:"item_exists"`
	Title       string `json:"title"`
	OriginalKey string `json:"original_key"`
	Size        int64  `json:"size_bytes"`
	Reason      string `json:"reason"`
	TrashedAt   int64  `json:"trashed_at"`
	ExpiresAt   int64  `json:"expires_at"`
}

// fileColumns are the media_files columns kept for a restore.
var fileColumns = []string{"container", "codec", "audio_codec", "audio_languages", "resolution", "source", "quality_tier", "release_group", "release_title", "duration_seconds"}

// Trash takes a file out of the library. It waits in the trash for the
// configured number of days, or is deleted at once when that is zero.
func (s *Service) Trash(ctx context.Context, fileID int64, reason string) error {
	return s.Remove(ctx, fileID, Removal{Reason: reason})
}

// Remove is Trash with more to say for the history.
func (s *Service) Remove(ctx context.Context, fileID int64, why Removal) error {
	l, err := s.Locate(ctx, fileID)
	if err != nil {
		return err
	}
	cfg := s.Config(ctx)
	story, told := s.storyOf(ctx, fileID)
	var trashID int64

	// Subtitles Marrow wrote beside the file go with it.
	subs, _ := s.DB.Rows(ctx, `SELECT storage_key FROM subtitle_tracks WHERE media_file_id = ? AND storage_key != ''`, fileID)
	for _, r := range subs {
		if k, _ := r["storage_key"].(string); l.sidecar(k) == nil {
			if err := l.Backend.Delete(ctx, k); err != nil {
				s.Log.Warn("could not remove a subtitle", "key", k, "err", err)
			}
		}
	}

	if cfg.TrashDays == 0 {
		if err := l.Backend.Delete(ctx, l.Key); err != nil {
			return fmt.Errorf("could not delete %s: %w", path.Base(l.Key), err)
		}
	} else {
		root := l.RootPath
		if root == "" || !strings.HasPrefix(l.Key, strings.TrimRight(root, "/")+"/") {
			root = path.Dir(l.Key)
		}
		trashKey := storage.Join(root, storage.TrashDir, fmt.Sprintf("%d-%d-%s", time.Now().Unix(), l.ID, path.Base(l.Key)))
		err := l.Backend.Move(ctx, l.Key, trashKey)
		switch {
		case errors.Is(err, storage.ErrNotFound):
			// Already gone from disk: there is nothing to keep.
		case err != nil:
			return fmt.Errorf("could not move %s to the trash: %w", path.Base(l.Key), err)
		default:
			row, _, _ := s.DB.Row(ctx, `SELECT `+strings.Join(fileColumns, ", ")+` FROM media_files WHERE id = ?`, fileID)
			if row != nil && len(story.episodes) > 1 {
				// One file, several episodes: a restore gives it back to all.
				row["episode_ids"] = story.episodes
			}
			meta, _ := json.Marshal(row)
			now := db.Now()
			var ep any
			if l.EpisodeID > 0 {
				ep = l.EpisodeID
			}
			res, err := s.DB.ExecContext(ctx, `INSERT INTO trash (storage_backend_id, trash_key, original_key, media_item_id, episode_id, title, size_bytes, reason, file_json, trashed_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				l.BackendID, trashKey, l.Key, l.ItemID, ep, l.Title, l.Size, why.Reason, string(meta), now, now+int64(cfg.TrashDays)*86400)
			if err != nil {
				// Put it back rather than lose track of it.
				_ = l.Backend.Move(ctx, trashKey, l.Key)
				return err
			}
			trashID, _ = res.LastInsertId()
		}
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM media_files WHERE id = ?`, fileID); err != nil {
		return err
	}
	if told {
		s.recordRemoval(ctx, story, why, trashID, cfg)
	}
	s.tidy(ctx, l.Backend, path.Dir(l.Key), l.RootPath)
	s.changed(ctx, l.ItemID)
	if s.OnRemoved != nil {
		s.OnRemoved(ctx, l.BackendID, path.Dir(l.Key))
	}
	return nil
}

// Verify looks for library files that have gone from disk (deleted in a file
// manager or on the server, not through Marrow) and forgets them, so their
// titles stop counting as available. It returns how many were forgotten.
//
// An unplugged or unmounted disk looks like an empty or missing folder, so a
// file is only believed gone when its library folder is there and has
// something in it. Anything less certain is left alone.
func (s *Service) Verify(ctx context.Context) (int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT f.id, f.media_item_id, f.episode_id, f.storage_backend_id, f.storage_key, m.root_path, m.title
		FROM media_files f JOIN media_items m ON m.id = f.media_item_id WHERE f.trashed_at IS NULL ORDER BY f.id`)
	if err != nil {
		return 0, err
	}
	type file struct {
		id, item, backend int64
		episode           sql.NullInt64
		key, root, title  string
	}
	var all []file
	for rows.Next() {
		var f file
		var backend sql.NullInt64
		if err := rows.Scan(&f.id, &f.item, &f.episode, &backend, &f.key, &f.root, &f.title); err != nil {
			rows.Close()
			return 0, err
		}
		f.backend = backend.Int64
		all = append(all, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	type place struct {
		backend int64
		root    string
	}
	present := map[place]bool{}
	cfg := s.Config(ctx)
	gone := 0
	touched := map[int64]bool{}
	for _, f := range all {
		if ctx.Err() != nil {
			return gone, ctx.Err()
		}
		root := strings.TrimRight(f.root, "/")
		if root == "" || !strings.HasPrefix(f.key, root+"/") {
			continue
		}
		b, _, err := s.Store.Get(ctx, f.backend)
		if err != nil {
			continue
		}
		at := place{f.backend, root}
		ok, seen := present[at]
		if !seen {
			list, err := b.List(ctx, root)
			ok = err == nil && len(list) > 0
			present[at] = ok
			if !ok {
				s.Log.Warn("library folder is empty or cannot be read, so its files were not checked", "folder", root)
			}
		}
		if !ok {
			continue
		}
		if _, err := b.Stat(ctx, f.key); !errors.Is(err, storage.ErrNotFound) {
			continue
		}
		story, told := s.storyOf(ctx, f.id)
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM media_files WHERE id = ?`, f.id); err != nil {
			return gone, err
		}
		if told {
			s.recordRemoval(ctx, story, Removal{Reason: "missing", Why: "gone from disk, but not deleted in Marrow"}, 0, cfg)
		}
		gone++
		touched[f.item] = true
		s.Log.Info("a library file has gone from disk", "title", f.title, "file", path.Base(f.key))
		if cfg.UnmonitorDeleted {
			if f.episode.Valid {
				_, _ = s.DB.ExecContext(ctx, `UPDATE episodes SET monitored = 0 WHERE id = ?`, f.episode.Int64)
			} else {
				_, _ = s.DB.ExecContext(ctx, `UPDATE media_items SET monitored = 0 WHERE id = ?`, f.item)
			}
		}
		if s.OnRemoved != nil {
			s.OnRemoved(ctx, f.backend, path.Dir(f.key))
		}
	}
	for item := range touched {
		s.changed(ctx, item)
	}
	return gone, nil
}

// VerifyJob runs Verify for the scheduler.
func (s *Service) VerifyJob(ctx context.Context) error {
	_, err := s.Verify(ctx)
	return err
}

// tidy removes folders left empty, up to but not including the root.
func (s *Service) tidy(ctx context.Context, b storage.Backend, dir, root string) {
	rm, ok := b.(storage.Remover)
	root = strings.TrimRight(root, "/")
	if !ok || root == "" {
		return
	}
	for i := 0; i < 3 && dir != root && strings.HasPrefix(dir, root+"/"); i++ {
		if err := rm.RemoveEmptyDir(ctx, dir); err != nil {
			return
		}
		if _, err := b.Stat(ctx, dir); !errors.Is(err, storage.ErrNotFound) {
			return
		}
		dir = path.Dir(dir)
	}
}

func (s *Service) changed(ctx context.Context, itemID int64) {
	if s.OnChanged != nil {
		s.OnChanged(ctx, itemID)
	}
	if s.Hub != nil {
		s.Hub.Publish(events.TopicMedia, map[string]any{"op": "files", "id": itemID})
	}
}

// DeleteItemFiles trashes every file of an item. It runs before the item
// itself is removed from the library.
func (s *Service) DeleteItemFiles(ctx context.Context, itemID int64) error {
	rows, err := s.DB.Rows(ctx, `SELECT id FROM media_files WHERE media_item_id = ? AND trashed_at IS NULL`, itemID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		id, _ := r["id"].(int64)
		if err := s.Remove(ctx, id, Removal{Reason: "deleted", Why: "removed with its title"}); err != nil && !errors.Is(err, ErrNoFile) {
			return err
		}
	}
	return nil
}

// TrashList lists what is in the trash, newest first.
func (s *Service) TrashList(ctx context.Context) ([]TrashEntry, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT t.id, t.storage_backend_id, b.name, COALESCE(t.media_item_id, 0), EXISTS (SELECT 1 FROM media_items m WHERE m.id = t.media_item_id),
		t.title, t.original_key, t.size_bytes, t.reason, t.trashed_at, t.expires_at FROM trash t JOIN storage_backends b ON b.id = t.storage_backend_id ORDER BY t.trashed_at DESC, t.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TrashEntry{}
	for rows.Next() {
		var e TrashEntry
		if err := rows.Scan(&e.ID, &e.BackendID, &e.BackendName, &e.ItemID, &e.ItemExists, &e.Title, &e.OriginalKey, &e.Size, &e.Reason, &e.TrashedAt, &e.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

type trashRow struct {
	ID        int64
	BackendID int64
	TrashKey  string
	Original  string
	ItemID    sql.NullInt64
	EpisodeID sql.NullInt64
	Size      int64
	FileJSON  string
}

func (s *Service) trashRow(ctx context.Context, id int64) (*trashRow, error) {
	var t trashRow
	err := s.DB.QueryRowContext(ctx, `SELECT id, storage_backend_id, trash_key, original_key, media_item_id, episode_id, size_bytes, file_json FROM trash WHERE id = ?`, id).
		Scan(&t.ID, &t.BackendID, &t.TrashKey, &t.Original, &t.ItemID, &t.EpisodeID, &t.Size, &t.FileJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("that file is no longer in the trash")
	}
	return &t, err
}

// Restore puts a trashed file back in the library and returns its new id.
func (s *Service) Restore(ctx context.Context, trashID int64) (int64, error) {
	t, err := s.trashRow(ctx, trashID)
	if err != nil {
		return 0, err
	}
	var exists bool
	_ = s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM media_items WHERE id = ?)`, t.ItemID.Int64).Scan(&exists)
	if !exists {
		return 0, errors.New("the title this file belonged to is no longer in the library - add it again first, then restore")
	}
	// One file per film or episode: restoring beside a newer copy would
	// leave two.
	var taken bool
	if t.EpisodeID.Valid {
		_ = s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM media_files WHERE media_item_id = ? AND episode_id = ? AND trashed_at IS NULL)`, t.ItemID.Int64, t.EpisodeID.Int64).Scan(&taken)
	} else {
		_ = s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM media_files WHERE media_item_id = ? AND episode_id IS NULL AND trashed_at IS NULL)`, t.ItemID.Int64).Scan(&taken)
	}
	if taken {
		return 0, errors.New("the library has a newer copy of this - delete that one first if you want this one back")
	}
	b, _, err := s.Store.Get(ctx, t.BackendID)
	if err != nil {
		return 0, err
	}
	if _, err := b.Stat(ctx, t.Original); err == nil {
		return 0, errors.New("a newer file is already in its place - delete that one first if you want this one back")
	}
	if err := b.Move(ctx, t.TrashKey, t.Original); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			_, _ = s.DB.ExecContext(ctx, `DELETE FROM trash WHERE id = ?`, trashID)
			return 0, errors.New("the file is no longer in the trash folder")
		}
		return 0, err
	}
	meta := map[string]any{}
	_ = json.Unmarshal([]byte(t.FileJSON), &meta)
	cols := []string{"media_item_id", "episode_id", "storage_backend_id", "storage_key", "size_bytes", "created_at"}
	var ep any
	if t.EpisodeID.Valid {
		var ok bool
		_ = s.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM episodes WHERE id = ? AND media_item_id = ?)`, t.EpisodeID.Int64, t.ItemID.Int64).Scan(&ok)
		if ok {
			ep = t.EpisodeID.Int64
		}
	}
	args := []any{t.ItemID.Int64, ep, t.BackendID, t.Original, t.Size, db.Now()}
	for _, c := range fileColumns {
		if v, ok := meta[c]; ok && v != nil {
			cols = append(cols, c)
			args = append(args, v)
		}
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO media_files (`+strings.Join(cols, ", ")+`) VALUES (?`+strings.Repeat(", ?", len(cols)-1)+`)`, args...)
	if err != nil {
		_ = b.Move(ctx, t.Original, t.TrashKey)
		return 0, err
	}
	fileID, _ := res.LastInsertId()
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM trash WHERE id = ?`, trashID)
	story := storyOfTrash(t)
	story.episodes = s.restoreEpisodes(ctx, fileID, story.episodes)
	s.record(ctx, eventRestored, story, map[string]any{"reason": "put back from the trash"})
	s.changed(ctx, t.ItemID.Int64)
	return fileID, nil
}

// restoreEpisodes gives a restored file back to the other episodes it holds,
// leaving out any that has gone or has another copy by now. It returns the
// episodes the file now stands for.
func (s *Service) restoreEpisodes(ctx context.Context, fileID int64, episodes []int64) []int64 {
	carried := strings.Join(fileColumns, ", ")
	for _, ep := range episodes {
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO media_files (media_item_id, episode_id, storage_backend_id, storage_key, size_bytes, created_at, `+carried+`)
			SELECT f.media_item_id, e.id, f.storage_backend_id, f.storage_key, f.size_bytes, f.created_at, `+prefixed("f.", fileColumns)+`
			FROM media_files f JOIN episodes e ON e.id = ? AND e.media_item_id = f.media_item_id
			WHERE f.id = ? AND NOT EXISTS (SELECT 1 FROM media_files o WHERE o.episode_id = e.id AND o.trashed_at IS NULL)`, ep, fileID); err != nil {
			s.Log.Warn("a restored file was not given back to one of its episodes", "episode", ep, "err", err)
		}
	}
	st, _ := s.storyOf(ctx, fileID)
	return st.episodes
}

func prefixed(p string, cols []string) string { return p + strings.Join(cols, ", "+p) }

// Purge deletes one trashed file for good.
func (s *Service) Purge(ctx context.Context, trashID int64) error {
	return s.purge(ctx, trashID, "deleted from the trash")
}

func (s *Service) purge(ctx context.Context, trashID int64, why string) error {
	t, err := s.trashRow(ctx, trashID)
	if err != nil {
		return err
	}
	b, _, err := s.Store.Get(ctx, t.BackendID)
	if err != nil {
		return err
	}
	if err := b.Delete(ctx, t.TrashKey); err != nil {
		return err
	}
	if rm, ok := b.(storage.Remover); ok {
		_ = rm.RemoveEmptyDir(ctx, path.Dir(t.TrashKey))
	}
	if _, err = s.DB.ExecContext(ctx, `DELETE FROM trash WHERE id = ?`, trashID); err != nil {
		return err
	}
	s.record(ctx, eventPurged, storyOfTrash(t), map[string]any{"reason": why})
	return nil
}

func (s *Service) purgeWhere(ctx context.Context, why, where string, args ...any) (int, error) {
	rows, err := s.DB.Rows(ctx, `SELECT id FROM trash WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return 0, err
	}
	var firstErr error
	n := 0
	for _, r := range rows {
		id, _ := r["id"].(int64)
		if err := s.purge(ctx, id, why); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		n++
	}
	return n, firstErr
}

// PurgeExpired deletes trashed files whose time is up. It is the trash job.
func (s *Service) PurgeExpired(ctx context.Context) error {
	n, err := s.purgeWhere(ctx, "its time in the trash was up", `expires_at <= ?`, db.Now())
	if n > 0 {
		s.Log.Info("emptied expired files from the trash", "files", n)
	}
	return err
}

// EmptyTrash deletes everything in the trash now.
func (s *Service) EmptyTrash(ctx context.Context) (int, error) {
	return s.purgeWhere(ctx, "the trash was emptied", `1 = 1`)
}
