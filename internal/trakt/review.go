package trakt

import (
	"context"
	"database/sql"
	"errors"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/watched"
)

// Which way marks go.
const (
	BothWays  = "both"
	FromTrakt = "from" // Marrow never writes to Trakt
	ToTrakt   = "to"   // Trakt never changes a mark here
)

// Preview is what a first sync would do: how many marks Trakt would be sent,
// and how many it has that would be made here.
type Preview struct {
	Send int64 `json:"send"`
	Take int64 `json:"take"`
}

// Review is a change to many marks at once that waits for the person's word.
type Review struct {
	Side   string   `json:"side"` // "here": unmark in Marrow. "there": take off Trakt
	Count  int      `json:"count"`
	Titles []string `json:"titles"` // some of what it is about
}

// sampleTitles is how many titles a review names.
const sampleTitles = 5

// heldMarks lists what a review is about. A mark that has changed since it
// was held has answered the question for itself.
const heldMarks = ` FROM trakt_marks t
	JOIN watched w ON w.user_id = t.user_id AND w.media_item_id = t.media_item_id AND COALESCE(w.episode_id, 0) = COALESCE(t.episode_id, 0)
	WHERE t.user_id = ? AND t.held = ? AND w.updated_at = t.held_updated_at AND w.watched = (t.held = 'here')`

// ErrNoReview: the question has lapsed, or was answered already.
var ErrNoReview = errors.New("there is nothing waiting to be decided")

func (s *Service) reviews(ctx context.Context, userID int64) ([]Review, error) {
	out := []Review{}
	for _, side := range []string{heldHere, heldThere} {
		r := Review{Side: side, Titles: []string{}}
		if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*)`+heldMarks, userID, side).Scan(&r.Count); err != nil {
			return nil, err
		}
		if r.Count == 0 {
			continue
		}
		rows, err := s.DB.QueryContext(ctx, `SELECT title FROM media_items WHERE id IN (SELECT t.media_item_id`+heldMarks+`) ORDER BY title LIMIT ?`, userID, side, sampleTitles)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var title string
			if err := rows.Scan(&title); err != nil {
				rows.Close()
				return nil, err
			}
			r.Titles = append(r.Titles, title)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// Decide settles a review. Going ahead unmarks here, or lets the next sync
// take off Trakt, exactly what was asked about. Keeping leaves both sides as
// they are; marks kept here that Trakt has lost are sent to it again, unless
// Marrow does not write to it.
func (s *Service) Decide(ctx context.Context, userID int64, side string, goAhead bool) error {
	_, err := s.hold(ctx, userID, true, func(ctx context.Context) error {
		if _, err := s.link(ctx, userID); err != nil {
			return err
		}
		rows, err := s.DB.QueryContext(ctx, `SELECT w.media_item_id, COALESCE(w.episode_id, 0), w.watched, w.watched_at, w.updated_at`+heldMarks, userID, side)
		if err != nil {
			return err
		}
		var marks []watched.Mark
		for rows.Next() {
			var m watched.Mark
			if err := rows.Scan(&m.ItemID, &m.EpisodeID, &m.Watched, &m.WatchedAt, &m.UpdatedAt); err != nil {
				rows.Close()
				return err
			}
			marks = append(marks, m)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(marks) == 0 {
			return ErrNoReview
		}
		// The changes to the marks come first: if Marrow stops before the rest
		// is saved, the question lapses or is asked again, and nothing is lost.
		came := 0
		switch {
		case side == heldHere && goAhead:
			changes := make([]watched.RemoteMark, len(marks))
			for i, m := range marks {
				changes[i] = watched.RemoteMark{Ref: m.Ref, At: max(m.UpdatedAt, m.WatchedAt)}
			}
			if came, err = s.Watched.SetFromRemote(ctx, userID, Source, changes); err != nil {
				return err
			}
		case side == heldHere:
			refs := make([]watched.Ref, len(marks))
			for i, m := range marks {
				refs[i] = m.Ref
			}
			if _, err := s.Watched.Reassert(ctx, userID, refs); err != nil {
				return err
			}
		}
		return s.DB.Tx(ctx, func(tx *sql.Tx) error {
			for _, m := range marks {
				// Kept there: the unmarking counts as dealt with.
				set, args := `held = '', sent_watched = 0, sent_watched_at = ?, sent_updated_at = ?`, []any{m.WatchedAt, m.UpdatedAt}
				switch {
				case side == heldHere:
					set, args = `held = '', seen_at = NULL, sent_watched = NULL`, nil
				case goAhead:
					set, args = `held = 'go'`, nil
				}
				if _, err := tx.ExecContext(ctx, `UPDATE trakt_marks SET `+set+` WHERE user_id = ? AND media_item_id = ? AND COALESCE(episode_id, 0) = ?`, append(args, userID, m.ItemID, m.EpisodeID)...); err != nil {
					return err
				}
			}
			// Read Trakt again before anything is sent because of this.
			_, err := tx.ExecContext(ctx, `UPDATE trakt_links SET movies_stamp = '', episodes_stamp = '', pulled = pulled + ? WHERE user_id = ?`, came, userID)
			return err
		})
	})
	return err
}

// Look works out afresh what a first sync would do. It changes nothing, on
// either side, and leaves any syncing under way as it is.
func (s *Service) Look(ctx context.Context, userID int64) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE trakt_links SET preview_send = NULL, preview_take = NULL WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotLinked
	}
	go func() {
		_, _ = s.hold(context.Background(), userID, true, func(ctx context.Context) error { return s.run(ctx, userID, previewOnly) })
	}()
	return nil
}

// Choose sets which way marks go. The first choice is what lets syncing
// begin. A later one that differs makes the next sync a first sync again:
// it adds, and neither unmarks nor takes off anything, whatever was done on
// either side while marks went one way only.
func (s *Service) Choose(ctx context.Context, userID int64, direction string) error {
	_, err := s.hold(ctx, userID, true, func(ctx context.Context) error {
		l, err := s.link(ctx, userID)
		if err != nil {
			return err
		}
		if l.started && l.direction == direction {
			return nil
		}
		return s.DB.Tx(ctx, func(tx *sql.Tx) error {
			for _, q := range []string{`DELETE FROM trakt_marks WHERE user_id = ?`, `DELETE FROM trakt_shows WHERE user_id = ?`} {
				if _, err := tx.ExecContext(ctx, q, userID); err != nil {
					return err
				}
			}
			_, err := tx.ExecContext(ctx, `UPDATE trakt_links SET direction = ?, started = 1, linked_at = ?, last_read_at = 0, movies_stamp = '', episodes_stamp = '', holding = 0 WHERE user_id = ?`, direction, db.Now(), userID)
			return err
		})
	})
	return err
}
