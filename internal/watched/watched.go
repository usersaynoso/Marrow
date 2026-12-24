// Package watched records what each person has watched and how far they have
// got. Both are kept against the film or episode, not the file, so they
// outlive upgrades and deleted files, and a title can be marked with no file
// at all.
//
// It is the one place that writes this state. The player, the marks people
// set by hand and any sync with another service all go through it.
package watched

import (
	"context"
	"database/sql"
	"errors"
	"math"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
)

// SourceMarrow marks a change made here: played to the end, or set by hand.
// Another service uses its own name, such as "trakt".
const SourceMarrow = "marrow"

const (
	// MinPosition is how far in, in seconds, a place is worth remembering.
	MinPosition = 60
	// finishedPart is how much of a title counts as having watched it: the
	// rest is credits.
	finishedPart = 0.95
)

// ErrNotFound means there is no such film or episode in the library.
var ErrNotFound = errors.New("that title is not in the library")

// Ref names something that can be watched: a film, or one episode of a series.
type Ref struct {
	ItemID    int64
	EpisodeID int64 // 0 for a film
}

// Mark is the watched state of one film or episode.
type Mark struct {
	Ref
	Watched   bool
	WatchedAt int64 // when it was last watched, even if unmarked since
	// Source is who made the latest change: SourceMarrow or a remote service.
	Source string
	// UpdatedAt is when the mark last changed here.
	UpdatedAt int64
}

// Position is a place someone stopped part-way.
type Position struct {
	Ref
	FileID    int64 // the copy being played, 0 when it has gone
	Seconds   float64
	Duration  float64 // 0 when it is not known
	UpdatedAt int64
}

// Changed is the data of a TopicWatched event. It is only for the person
// whose marks changed.
type Changed struct {
	UserID int64 `json:"-"`
	ItemID int64 `json:"media_item_id"`
}

// ForUser implements events.Private.
func (c Changed) ForUser() int64 { return c.UserID }

// Service reads and writes watched marks and positions.
type Service struct {
	DB  *db.DB
	Hub *events.Hub
}

func null(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// check makes sure ref is a film, or an episode of the series it names.
func check(ctx context.Context, tx *sql.Tx, ref Ref) error {
	var n int
	q := `SELECT COUNT(*) FROM media_items WHERE id = ? AND media_type != 'tv'`
	args := []any{ref.ItemID}
	if ref.EpisodeID != 0 {
		q, args = `SELECT COUNT(*) FROM episodes WHERE media_item_id = ? AND id = ?`, []any{ref.ItemID, ref.EpisodeID}
	}
	if err := tx.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func markOf(ctx context.Context, tx *sql.Tx, userID int64, ref Ref) (m Mark, found bool, err error) {
	m.Ref = ref
	err = tx.QueryRowContext(ctx, `SELECT watched, watched_at, source, updated_at FROM watched WHERE user_id = ? AND media_item_id = ? AND COALESCE(episode_id, 0) = ?`, userID, ref.ItemID, ref.EpisodeID).
		Scan(&m.Watched, &m.WatchedAt, &m.Source, &m.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return m, false, nil
	}
	return m, err == nil, err
}

func put(ctx context.Context, tx *sql.Tx, userID int64, m Mark) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO watched (user_id, media_item_id, episode_id, watched, watched_at, source, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, media_item_id, COALESCE(episode_id, 0)) DO UPDATE SET watched = excluded.watched, watched_at = excluded.watched_at, source = excluded.source, updated_at = excluded.updated_at`,
		userID, m.ItemID, null(m.EpisodeID), m.Watched, m.WatchedAt, m.Source, db.Now())
	return err
}

// dropPosition forgets where someone was in a title and reports whether they
// were anywhere.
func dropPosition(ctx context.Context, tx *sql.Tx, userID int64, ref Ref) (bool, error) {
	res, err := tx.ExecContext(ctx, `DELETE FROM play_positions WHERE user_id = ? AND media_item_id = ? AND COALESCE(episode_id, 0) = ?`, userID, ref.ItemID, ref.EpisodeID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Service) publish(userID int64, items map[int64]bool) {
	if s.Hub == nil {
		return
	}
	for id := range items {
		s.Hub.Publish(events.TopicWatched, Changed{UserID: userID, ItemID: id})
	}
}

// each runs fn for every ref in one transaction, then announces the titles
// for which it reported a change. It returns how many refs changed.
func (s *Service) each(ctx context.Context, userID int64, refs []Ref, fn func(tx *sql.Tx, i int) (bool, error)) (int, error) {
	changed, items := 0, map[int64]bool{}
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		for i, ref := range refs {
			if err := check(ctx, tx, ref); err != nil {
				return err
			}
			did, err := fn(tx, i)
			if err != nil {
				return err
			}
			if did {
				changed++
				items[ref.ItemID] = true
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.publish(userID, items)
	return changed, nil
}

// MarkWatched records that a person has watched some films or episodes, at
// the given time (unix seconds; 0 means now). What is already marked keeps
// its date, and marking something again just after unmarking it puts the old
// date back. Any place kept in them is forgotten. All or none are recorded.
func (s *Service) MarkWatched(ctx context.Context, userID int64, refs []Ref, at int64, source string) (changed int, err error) {
	now := at <= 0
	if now {
		at = db.Now()
	}
	return s.each(ctx, userID, refs, func(tx *sql.Tx, i int) (bool, error) {
		if _, err := dropPosition(ctx, tx, userID, refs[i]); err != nil {
			return false, err
		}
		m, found, err := markOf(ctx, tx, userID, refs[i])
		if err != nil || m.Watched {
			return false, err
		}
		if !now || !found || m.Source != source || db.Now()-m.UpdatedAt > undoWithin {
			m.WatchedAt = at
		}
		m.Watched, m.Source = true, source
		return true, put(ctx, tx, userID, m)
	})
}

// undoWithin is how many seconds after unmarking something marking it again
// is a change of mind rather than a new viewing.
const undoWithin = 5 * 60

// Reassert makes marks that are already there Marrow's own, changed just now,
// with their dates as they were. It is for someone who wants to keep marks
// that another service no longer has.
func (s *Service) Reassert(ctx context.Context, userID int64, refs []Ref) (changed int, err error) {
	return s.each(ctx, userID, refs, func(tx *sql.Tx, i int) (bool, error) {
		m, _, err := markOf(ctx, tx, userID, refs[i])
		if err != nil || !m.Watched {
			return false, err
		}
		m.Source = SourceMarrow
		return true, put(ctx, tx, userID, m)
	})
}

// MarkUnwatched takes the mark off. The row stays, with its own time, so a
// sync can see that it was unmarked. What was never marked is left alone.
func (s *Service) MarkUnwatched(ctx context.Context, userID int64, refs []Ref, source string) (changed int, err error) {
	return s.each(ctx, userID, refs, func(tx *sql.Tx, i int) (bool, error) {
		m, _, err := markOf(ctx, tx, userID, refs[i])
		if err != nil || !m.Watched {
			return false, err
		}
		m.Watched, m.Source = false, source
		return true, put(ctx, tx, userID, m)
	})
}

// RemoteMark is a watched state reported by another service.
type RemoteMark struct {
	Ref
	Watched bool
	// At is when it was watched there, or for an unwatched mark, when it was
	// unmarked (or last seen to be missing).
	At int64
}

// SetFromRemote applies marks from another service. The newer side wins: a
// mark changed here after the remote one is kept. A mark that already agrees
// is not touched, so nothing is echoed back. Titles that are not in the
// library are skipped.
func (s *Service) SetFromRemote(ctx context.Context, userID int64, source string, marks []RemoteMark) (changed int, err error) {
	items := map[int64]bool{}
	err = s.DB.Tx(ctx, func(tx *sql.Tx) error {
		for _, r := range marks {
			if err := check(ctx, tx, r.Ref); errors.Is(err, ErrNotFound) {
				continue
			} else if err != nil {
				return err
			}
			m, found, err := markOf(ctx, tx, userID, r.Ref)
			if err != nil {
				return err
			}
			switch {
			case r.Watched && m.Watched && r.At <= m.WatchedAt,
				r.Watched && found && !m.Watched && r.At <= m.UpdatedAt,
				!r.Watched && !m.Watched,
				!r.Watched && r.At < max(m.WatchedAt, m.UpdatedAt):
				continue
			}
			m.Watched, m.Source = r.Watched, source
			if r.Watched {
				m.WatchedAt = r.At
				if _, err := tx.ExecContext(ctx, `DELETE FROM play_positions WHERE user_id = ? AND media_item_id = ? AND COALESCE(episode_id, 0) = ? AND updated_at <= ?`, userID, r.ItemID, r.EpisodeID, r.At); err != nil {
					return err
				}
			}
			if err := put(ctx, tx, userID, m); err != nil {
				return err
			}
			changed++
			items[r.ItemID] = true
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.publish(userID, items)
	return changed, nil
}

func (s *Service) marks(ctx context.Context, where string, args ...any) ([]Mark, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT media_item_id, COALESCE(episode_id, 0), watched, watched_at, source, updated_at FROM watched WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Mark{}
	for rows.Next() {
		var m Mark
		if err := rows.Scan(&m.ItemID, &m.EpisodeID, &m.Watched, &m.WatchedAt, &m.Source, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListChangedSince returns every mark of a person's that changed at or after
// a time (unix seconds), oldest first, unmarked ones included. A caller that
// passes the time of its last run may see a mark twice, but never misses one.
func (s *Service) ListChangedSince(ctx context.Context, userID, since int64) ([]Mark, error) {
	return s.marks(ctx, `user_id = ? AND updated_at >= ? ORDER BY updated_at, id`, userID, since)
}

// List returns a person's marks in one title, unmarked ones included.
func (s *Service) List(ctx context.Context, userID, itemID int64) ([]Mark, error) {
	return s.marks(ctx, `user_id = ? AND media_item_id = ? ORDER BY id`, userID, itemID)
}

// SavePosition records how far a person has got in a file. Near the end, or
// with ended set, it counts as watched instead. Less than MinPosition in, it
// is not worth keeping. A file that holds several episodes counts for each.
func (s *Service) SavePosition(ctx context.Context, userID, fileID int64, seconds, duration float64, ended bool) error {
	rows, err := s.DB.QueryContext(ctx, `SELECT f.media_item_id, COALESCE(f.episode_id, 0), m.media_type FROM media_files me
		JOIN media_files f ON f.media_item_id = me.media_item_id AND f.storage_key = me.storage_key AND f.storage_backend_id IS me.storage_backend_id AND f.trashed_at IS NULL
		JOIN media_items m ON m.id = f.media_item_id
		WHERE me.id = ? AND me.trashed_at IS NULL`, fileID)
	if err != nil {
		return err
	}
	var refs []Ref
	found := false
	for rows.Next() {
		var ref Ref
		var kind string
		if err := rows.Scan(&ref.ItemID, &ref.EpisodeID, &kind); err != nil {
			rows.Close()
			return err
		}
		found = true
		if kind != "tv" || ref.EpisodeID != 0 { // a file not matched to an episode has nothing to mark
			refs = append(refs, ref)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	return s.save(ctx, userID, refs, fileID, seconds, duration, ended)
}

// SaveItemPosition is SavePosition for a film or episode that has no file in
// the library yet: a download being watched before it has finished.
func (s *Service) SaveItemPosition(ctx context.Context, userID int64, ref Ref, seconds, duration float64, ended bool) error {
	return s.save(ctx, userID, []Ref{ref}, 0, seconds, duration, ended)
}

func (s *Service) save(ctx context.Context, userID int64, refs []Ref, fileID int64, seconds, duration float64, ended bool) error {
	if duration > 0 {
		seconds = math.Min(seconds, duration)
	}
	now := db.Now()
	finished := ended || (duration > 0 && seconds >= duration*finishedPart)
	_, err := s.each(ctx, userID, refs, func(tx *sql.Tx, i int) (bool, error) {
		ref := refs[i]
		switch {
		case finished:
			wasPartWay, err := dropPosition(ctx, tx, userID, ref)
			if err != nil {
				return false, err
			}
			m, _, err := markOf(ctx, tx, userID, ref)
			// Seen again from part-way is a new viewing; sitting through the
			// credits, or skipping about in them, is not.
			if err != nil || (m.Watched && (!wasPartWay || float64(now-m.WatchedAt) < duration/2)) {
				return false, err
			}
			return true, put(ctx, tx, userID, Mark{Ref: ref, Watched: true, WatchedAt: now, Source: SourceMarrow})
		case seconds < MinPosition:
			_, err := dropPosition(ctx, tx, userID, ref)
			return false, err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO play_positions (user_id, media_item_id, episode_id, media_file_id, position_seconds, duration_seconds, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (user_id, media_item_id, COALESCE(episode_id, 0)) DO UPDATE SET media_file_id = excluded.media_file_id, position_seconds = excluded.position_seconds, duration_seconds = excluded.duration_seconds, updated_at = excluded.updated_at`,
			userID, ref.ItemID, null(ref.EpisodeID), null(fileID), seconds, duration, now)
		return false, err
	})
	return err
}

// Positions returns where a person is in one title.
func (s *Service) Positions(ctx context.Context, userID, itemID int64) ([]Position, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT media_item_id, COALESCE(episode_id, 0), COALESCE(media_file_id, 0), position_seconds, duration_seconds, updated_at FROM play_positions WHERE user_id = ? AND media_item_id = ? ORDER BY id`, userID, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Position{}
	for rows.Next() {
		var p Position
		if err := rows.Scan(&p.ItemID, &p.EpisodeID, &p.FileID, &p.Seconds, &p.Duration, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Forget drops every place a person has kept in a title. Watched marks stay.
func (s *Service) Forget(ctx context.Context, userID, itemID int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM play_positions WHERE user_id = ? AND media_item_id = ?`, userID, itemID)
	return err
}

// PartWay is a title someone can carry on with.
type PartWay struct {
	ItemID       int64   `json:"media_item_id"`
	EpisodeID    *int64  `json:"episode_id"`
	FileID       int64   `json:"file_id"`
	MediaType    string  `json:"media_type"`
	Title        string  `json:"title"`
	PosterURL    string  `json:"poster_url"`
	Season       *int64  `json:"season_number"`
	Episode      *int64  `json:"episode_number"`
	EpisodeTitle string  `json:"episode_title"`
	Position     float64 `json:"position"`
	Duration     float64 `json:"duration"`
}

// Continue lists the titles a person is part-way through, latest first: one
// entry a title, for whichever episode they last touched, and only while
// there is a file to play. An episode left unfinished drops out once a later
// one has been watched.
func (s *Service) Continue(ctx context.Context, userID int64, limit int) ([]PartWay, error) {
	rows, err := s.DB.QueryContext(ctx, `
		WITH latest AS (
			SELECT p.*, ROW_NUMBER() OVER (PARTITION BY media_item_id ORDER BY updated_at DESC, id DESC) AS n FROM play_positions p WHERE user_id = ?1
		), playable AS (
			SELECT l.*, (SELECT f.id FROM media_files f WHERE f.media_item_id = l.media_item_id AND f.episode_id IS l.episode_id AND f.trashed_at IS NULL
				ORDER BY f.id IS l.media_file_id DESC, f.storage_key, f.id LIMIT 1) AS file FROM latest l WHERE n = 1
		)
		SELECT p.media_item_id, p.episode_id, p.file, m.media_type, m.title, m.poster_url, e.season_number, e.episode_number, COALESCE(e.title, ''), p.position_seconds, p.duration_seconds
		FROM playable p JOIN media_items m ON m.id = p.media_item_id LEFT JOIN episodes e ON e.id = p.episode_id
		WHERE p.file IS NOT NULL AND NOT EXISTS (SELECT 1 FROM watched w WHERE w.user_id = ?1 AND w.media_item_id = p.media_item_id AND w.watched = 1 AND w.watched_at > p.updated_at
			AND (p.episode_id IS NULL OR EXISTS (SELECT 1 FROM episodes we WHERE we.id = w.episode_id AND (we.season_number, we.episode_number) >= (e.season_number, e.episode_number))))
		ORDER BY p.updated_at DESC, p.id DESC LIMIT ?2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PartWay{}
	for rows.Next() {
		var p PartWay
		if err := rows.Scan(&p.ItemID, &p.EpisodeID, &p.FileID, &p.MediaType, &p.Title, &p.PosterURL, &p.Season, &p.Episode, &p.EpisodeTitle, &p.Position, &p.Duration); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
