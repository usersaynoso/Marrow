package trakt

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/watched"
)

// How a sync decides
//
// Three things are compared for each film and episode: the mark here, what
// Trakt has now, and what Trakt was last SEEN to have (trakt_marks.seen_at).
// Reading always comes before sending.
//
//	Watched on both sides            Nothing changes, but the later date is
//	                                 kept here. A later viewing here is sent.
//	Watched there only               Marked here, unless it was unmarked here
//	                                 after that viewing: then it is taken off
//	                                 Trakt (next line).
//	Unmarked here, still there       Taken off Trakt.
//	Seen there before, gone now      Unmarked here, unless it was marked here
//	                                 since the last reading, or that mark is
//	                                 still waiting to be sent: then it is sent.
//	Watched here only, never seen    Sent, once. If Trakt does not know the
//	there                            title it stays marked here.
//	First sync                       Whatever either side has watched, both
//	                                 end up with. Nothing is unmarked on
//	                                 either side, and what Trakt already has
//	                                 is not sent as a second viewing.
//
// Only something seen on Trakt can count as gone from it, so a title Trakt
// never took, or one just sent, is never unmarked by mistake. Nothing is
// unmarked either when there is any doubt that Trakt's whole list arrived.

const (
	// readEvery is how often everything is read even if Trakt says that
	// nothing has changed: it is not documented whether taking something off
	// a history counts as a change.
	readEvery = 24 * 60 * 60
	// overlap is how far back marks are looked at again when sending. Those
	// already sent are recognised, so it costs nothing and misses nothing.
	overlap = 60
	// sameViewing is how close two dates are when they are one viewing.
	sameViewing = 60
	// batchSize is how many films and episodes go in one request.
	batchSize = 500
	// wipeGuard: an answer with nothing at all in it is not believed when
	// more than this many films, or episodes, were there before.
	wipeGuard = 5
	// settle is how long to wait after a change here before sending it, so
	// that a season marked at once goes at once.
	settle = 5 * time.Second
)

// Task syncs everyone. It is the scheduled job.
func (s *Service) Task(ctx context.Context) error {
	if _, ok := s.App(ctx); !ok {
		return nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT l.user_id FROM trakt_links l JOIN users u ON u.id = l.user_id WHERE u.disabled = 0 AND l.needs_reconnect = 0 AND l.retry_at <= ? ORDER BY l.user_id`, db.Now())
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// One person's trouble is shown to them, and holds up nobody else.
		_ = s.Sync(ctx, id)
	}
	return nil
}

// Run sends changes made here shortly after they are made. What it misses, or
// cannot deliver, goes with the next scheduled sync.
func (s *Service) Run(ctx context.Context) {
	ch, stop := s.Hub.Subscribe(256)
	defer stop()
	due := map[int64]bool{}
	var timer <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if c, is := ev.Data.(watched.Changed); is && ev.Topic == events.TopicWatched {
				due[c.UserID] = true
				timer = time.After(settle)
			}
		case <-timer:
			timer = nil
			for id := range due {
				go s.Push(ctx, id)
			}
			clear(due)
		}
	}
}

// how much of a sync to do.
type how int

const (
	sendOnly how = iota // changes made here
	look                // and what changed on Trakt, if it says anything did
	readAll             // and everything on Trakt, whatever it says
)

// Start syncs one person in the background, reading everything. It does
// nothing if a sync of theirs is already running.
func (s *Service) Start(userID int64) {
	go func() {
		_, _ = s.hold(context.Background(), userID, false, func(ctx context.Context) error { return s.run(ctx, userID, readAll) })
	}()
}

// Sync reads what changed on Trakt, then sends what changed here.
func (s *Service) Sync(ctx context.Context, userID int64) error {
	_, err := s.hold(ctx, userID, true, func(ctx context.Context) error { return s.run(ctx, userID, look) })
	return err
}

// Push sends what changed here.
func (s *Service) Push(ctx context.Context, userID int64) error {
	_, err := s.hold(ctx, userID, true, func(ctx context.Context) error { return s.run(ctx, userID, sendOnly) })
	return err
}

func (s *Service) run(ctx context.Context, userID int64, mode how) error {
	l, err := s.link(ctx, userID)
	if errors.Is(err, ErrNotLinked) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, ok := s.App(ctx); !ok || l.reconnect || l.retryAt > db.Now() {
		return nil
	}
	asked, err := s.exchange(ctx, l, mode)
	if asked || err != nil {
		s.settleUp(ctx, userID, err)
	}
	return err
}

// settleUp records how a sync went, in words for the person whose it is.
func (s *Service) settleUp(ctx context.Context, userID int64, err error) {
	if errors.Is(err, context.Canceled) {
		return // interrupted: by a disconnection, or by Marrow closing
	}
	ctx = context.WithoutCancel(ctx)
	message, retry, reconnect := "", int64(0), false
	var w *WaitError
	switch {
	case err == nil:
	case errors.Is(err, ErrSignedOut):
		reconnect, message = true, ErrSignedOut.Error()+". Connect again to carry on"
	case errors.As(err, &w):
		retry, message = time.Now().Add(w.Wait).Unix(), w.Error()
	case errors.Is(err, context.DeadlineExceeded):
		message = "the sync took too long and will be tried again"
	default:
		message = err.Error()
		var se *storeError
		if errors.As(err, &se) {
			message = "Marrow could not save the result. The log says why"
		}
	}
	if err != nil {
		s.Log.Warn("Trakt sync failed", "user", userID, "err", err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE trakt_links SET last_error = ?, retry_at = ?, needs_reconnect = ? WHERE user_id = ?`, message, retry, reconnect, userID); err != nil {
		s.Log.Warn("Trakt sync result not saved", "user", userID, "err", err)
	}
}

// storeError is trouble with Marrow's own database, which is no business of
// the person reading about their sync.
type storeError struct{ err error }

func (e *storeError) Error() string { return e.err.Error() }
func (e *storeError) Unwrap() error { return e.err }

func stored(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	return &storeError{err}
}

// exchange does the work. asked is whether Trakt was spoken to at all: if
// not, nothing new is known about the connection.
func (s *Service) exchange(ctx context.Context, l *link, mode how) (asked bool, err error) {
	if mode == sendOnly {
		if any, err := s.anyWaiting(ctx, l); err != nil || !any {
			return false, stored(err)
		}
	}
	c, err := s.open(ctx, l)
	if err != nil {
		return true, err
	}
	// With no stamp the next reading has to come first: nothing has been read
	// yet, or something sent may or may not have arrived.
	if mode != sendOnly || l.activity == (Activity{}) {
		if err := c.pull(ctx, mode == readAll); err != nil {
			return true, err
		}
	}
	return true, c.push(ctx)
}

func (s *Service) anyWaiting(ctx context.Context, l *link) (bool, error) {
	list, err := s.Watched.ListChangedSince(ctx, l.userID, l.through-overlap)
	if err != nil {
		return false, err
	}
	known, err := s.known(ctx, l.userID)
	if err != nil {
		return false, err
	}
	for _, m := range list {
		if l.waiting(m, known[m.Ref]) {
			return true, nil
		}
	}
	return false, nil
}

// ---------------------------------------------------------- what is known here

// known is what trakt_marks holds for one film or episode.
type known struct {
	seenAt        sql.NullInt64
	sent          sql.NullBool
	sentWatchedAt sql.NullInt64
	sentUpdatedAt sql.NullInt64
}

func (k known) alreadySent(m watched.Mark) bool {
	return k.sent.Valid && k.sent.Bool == m.Watched && k.sentWatchedAt.Int64 == m.WatchedAt && k.sentUpdatedAt.Int64 == m.UpdatedAt
}

func (s *Service) known(ctx context.Context, userID int64) (map[watched.Ref]known, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT media_item_id, COALESCE(episode_id, 0), seen_at, sent_watched, sent_watched_at, sent_updated_at FROM trakt_marks WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[watched.Ref]known{}
	for rows.Next() {
		var ref watched.Ref
		var k known
		if err := rows.Scan(&ref.ItemID, &ref.EpisodeID, &k.seenAt, &k.sent, &k.sentWatchedAt, &k.sentUpdatedAt); err != nil {
			return nil, err
		}
		out[ref] = k
	}
	return out, rows.Err()
}

func nullable(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// waiting reports whether a mark made here has yet to be sent.
func (l *link) waiting(m watched.Mark, k known) bool {
	return m.Source == watched.SourceMarrow && m.UpdatedAt >= l.through-overlap && !k.alreadySent(m)
}

// library knows every title by the ids Trakt may use for it, and every
// episode by its place in the order it aired. The episodes table always
// numbers them that way, whatever order the series is shown and named in.
type library struct {
	ids      map[int64]IDs // of each item
	series   map[int64]bool
	place    map[int64]Watched // season and episode of each episode id
	episodes map[[3]int64]int64
	by       map[string]int64
}

func key(series bool, kind string, id any) string { return fmt.Sprint(series, kind, id) }

func (s *Service) library(ctx context.Context) (*library, error) {
	lib := &library{ids: map[int64]IDs{}, series: map[int64]bool{}, place: map[int64]Watched{}, episodes: map[[3]int64]int64{}, by: map[string]int64{}}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, media_type = 'tv', COALESCE(tmdb_id, 0), COALESCE(tvdb_id, 0), imdb_id FROM media_items WHERE media_type IN ('movie', 'tv') ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var tv bool
		var i IDs
		if err := rows.Scan(&id, &tv, &i.TMDB, &i.TVDB, &i.IMDB); err != nil {
			return nil, err
		}
		if !tv {
			i.TVDB = 0 // Trakt knows films by TMDB and IMDb only
		}
		lib.ids[id], lib.series[id] = i, tv
		if i.TMDB != 0 {
			lib.by[key(tv, "tmdb", i.TMDB)] = id
		}
		if i.TVDB != 0 {
			lib.by[key(tv, "tvdb", i.TVDB)] = id
		}
		if i.IMDB != "" {
			lib.by[key(tv, "imdb", i.IMDB)] = id
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	eps, err := s.DB.QueryContext(ctx, `SELECT id, media_item_id, season_number, episode_number FROM episodes`)
	if err != nil {
		return nil, err
	}
	defer eps.Close()
	for eps.Next() {
		var id, item int64
		var w Watched
		if err := eps.Scan(&id, &item, &w.Season, &w.Episode); err != nil {
			return nil, err
		}
		lib.place[id] = w
		lib.episodes[[3]int64{item, int64(w.Season), int64(w.Episode)}] = id
	}
	return lib, eps.Err()
}

// find returns the library's title for some ids, 0 when it has none.
func (lib *library) find(series bool, i IDs) int64 {
	if id := lib.by[key(series, "tmdb", i.TMDB)]; i.TMDB != 0 && id != 0 {
		return id
	}
	if id := lib.by[key(series, "tvdb", i.TVDB)]; i.TVDB != 0 && id != 0 {
		return id
	}
	if i.IMDB != "" {
		return lib.by[key(series, "imdb", i.IMDB)]
	}
	return 0
}

// libraryStamp changes when titles or episodes are added, so that what has
// been watched of them is looked up even if nothing happened on Trakt.
func (s *Service) libraryStamp(ctx context.Context) (stamp string, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) || '.' || COALESCE(MAX(id), 0) FROM media_items) || '/' || (SELECT COUNT(*) || '.' || COALESCE(MAX(id), 0) FROM episodes)`).Scan(&stamp)
	return stamp, err
}

// -------------------------------------------------------------- Trakt to here

func (c *session) pull(ctx context.Context, everything bool) error {
	s, l := c.s, c.l
	began := db.Now()
	var now Activity
	if err := c.do(ctx, func(token string) (err error) {
		now, err = s.Client.LastActivity(ctx, c.app, token)
		return err
	}); err != nil {
		return err
	}
	stamp, err := s.libraryStamp(ctx)
	if err != nil {
		return stored(err)
	}
	if !everything && now != (Activity{}) && now == l.activity && stamp == l.library && began-l.lastRead < readEvery {
		_, err := s.DB.ExecContext(ctx, `UPDATE trakt_links SET last_pull_at = ? WHERE user_id = ?`, began, l.userID)
		return stored(err)
	}

	var films []Film
	var shows []Show
	var allFilms, allShows bool
	if err := c.do(ctx, func(token string) (err error) {
		films, allFilms, err = s.Client.Films(ctx, c.app, token)
		return err
	}); err != nil {
		return err
	}
	if err := c.do(ctx, func(token string) (err error) {
		shows, allShows, err = s.Client.Shows(ctx, c.app, token)
		return err
	}); err != nil {
		return err
	}

	episodes := 0
	for _, show := range shows {
		episodes += len(show.Episodes)
	}
	if len(shows) > wipeGuard && episodes == 0 {
		// Going on would send every episode a second time.
		return errors.New("Trakt did not say which episodes have been watched")
	}

	lib, err := s.library(ctx)
	if err != nil {
		return stored(err)
	}
	there := map[watched.Ref]int64{} // what Trakt has now, by the library's own ids
	partial := map[int64]bool{}      // series Trakt may not have told all about
	specials := false
	for _, f := range films {
		if id := lib.find(false, f.IDs); id != 0 {
			ref := watched.Ref{ItemID: id}
			there[ref] = max(there[ref], f.At)
		}
	}
	for _, show := range shows {
		id := lib.find(true, show.IDs)
		if id != 0 && show.Partial {
			partial[id] = true
		}
		for _, e := range show.Episodes {
			specials = specials || e.Season == 0
			if ep := lib.episodes[[3]int64{id, int64(e.Season), int64(e.Episode)}]; id != 0 && ep != 0 {
				ref := watched.Ref{ItemID: id, EpisodeID: ep}
				there[ref] = max(there[ref], e.At)
			}
		}
	}

	list, err := s.Watched.ListChangedSince(ctx, l.userID, 0)
	if err != nil {
		return stored(err)
	}
	here := make(map[watched.Ref]watched.Mark, len(list))
	for _, m := range list {
		here[m.Ref] = m
	}
	before, err := s.known(ctx, l.userID)
	if err != nil {
		return stored(err)
	}

	first := l.lastRead == 0
	var changes []watched.RemoteMark
	joined := map[int64][]watched.Ref{} // for the first sync, by date
	for ref, at := range there {
		m, found := here[ref]
		switch {
		case found && m.Watched && at <= m.WatchedAt:
		case first && found && !m.Watched && at <= m.UpdatedAt && m.UpdatedAt < l.linkedAt:
			// Unmarked before Trakt came into it. On the first sync either
			// side having watched something is enough.
			joined[at] = append(joined[at], ref)
		default:
			changes = append(changes, watched.RemoteMark{Ref: ref, Watched: true, At: at})
		}
	}

	// What was there and is not now. seen counts what was there before, films
	// and episodes apart, to tell a history from an empty answer.
	seen := map[bool]int{}
	for ref, k := range before {
		if k.seenAt.Valid {
			seen[ref.EpisodeID != 0]++
		}
	}
	if (len(films) == 0 && seen[false] > wipeGuard) || (len(shows) == 0 && seen[true] > wipeGuard) {
		s.Log.Warn("Trakt sent an empty history where there was one before: nothing is unmarked", "user", l.userID)
	}
	kept := map[watched.Ref]bool{} // not in the answer, but not to be taken as gone
	for ref, k := range before {
		if _, still := there[ref]; still || !k.seenAt.Valid {
			continue
		}
		episode := ref.EpisodeID != 0
		doubt := !allFilms || (len(films) == 0 && seen[false] > wipeGuard)
		if episode {
			doubt = !allShows || partial[ref.ItemID] || (len(shows) == 0 && seen[true] > wipeGuard) ||
				// Trakt has been known to leave out specials altogether.
				(lib.place[ref.EpisodeID].Season == 0 && !specials)
		}
		if doubt {
			kept[ref] = true
			continue
		}
		m, found := here[ref]
		if !found || !m.Watched || (m.Source == watched.SourceMarrow && (m.UpdatedAt > l.lastRead || l.waiting(m, k))) {
			continue
		}
		// As of the mark just read: if it changes before this is applied, the
		// newer change is the one that stands.
		changes = append(changes, watched.RemoteMark{Ref: ref, At: max(m.UpdatedAt, m.WatchedAt)})
	}

	came := 0
	for at, refs := range joined {
		n, err := s.Watched.MarkWatched(ctx, l.userID, refs, at, Source)
		if err != nil && !errors.Is(err, watched.ErrNotFound) {
			return stored(err)
		}
		came += n
	}
	for len(changes) > 0 {
		n := min(len(changes), batchSize)
		did, err := s.Watched.SetFromRemote(ctx, l.userID, Source, changes[:n])
		if err != nil {
			return stored(err)
		}
		came += did
		changes = changes[n:]
	}

	// The stamps are the ones from before the reading, so that anything that
	// changed during it is read again. In doubt, everything is read again.
	saved := now
	if !allFilms || !allShows {
		saved = Activity{"again", "again"}
	}
	err = s.DB.Tx(ctx, func(tx *sql.Tx) error {
		for ref := range before {
			if _, still := there[ref]; still || kept[ref] {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE trakt_marks SET seen_at = NULL WHERE user_id = ? AND media_item_id = ? AND COALESCE(episode_id, 0) = ?`, l.userID, ref.ItemID, ref.EpisodeID); err != nil {
				return err
			}
		}
		for ref, at := range there {
			if k, ok := before[ref]; ok && k.seenAt.Valid && k.seenAt.Int64 == at {
				continue
			}
			// The title may have left the library while Trakt was being read.
			if _, err := tx.ExecContext(ctx, `INSERT INTO trakt_marks (user_id, media_item_id, episode_id, seen_at)
				SELECT ?1, ?2, ?3, ?4 WHERE EXISTS (SELECT 1 FROM media_items WHERE id = ?2) AND (?3 IS NULL OR EXISTS (SELECT 1 FROM episodes WHERE id = ?3))
				ON CONFLICT (user_id, media_item_id, COALESCE(episode_id, 0)) DO UPDATE SET seen_at = excluded.seen_at`, l.userID, ref.ItemID, nullable(ref.EpisodeID), at); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE trakt_links SET movies_stamp = ?, episodes_stamp = ?, library_stamp = ?, last_read_at = ?, last_pull_at = ?, pulled = pulled + ? WHERE user_id = ?`,
			saved.Movies, saved.Episodes, stamp, began, began, came, l.userID)
		return err
	})
	if err != nil {
		return stored(err)
	}
	l.activity, l.library, l.lastRead = saved, stamp, began
	return nil
}

// -------------------------------------------------------------- here to Trakt

func (c *session) push(ctx context.Context) error {
	s, l := c.s, c.l
	began := db.Now()
	list, err := s.Watched.ListChangedSince(ctx, l.userID, l.through-overlap)
	if err != nil {
		return stored(err)
	}
	if len(list) == 0 {
		return nil
	}
	known, err := s.known(ctx, l.userID)
	if err != nil {
		return stored(err)
	}
	var add, remove, skip []watched.Mark
	for _, m := range list {
		k := known[m.Ref]
		switch {
		case !l.waiting(m, k):
		case m.Watched:
			// Trakt has this viewing already, or, for a mark from before it
			// was connected, has the title: that is enough.
			if k.seenAt.Valid && (k.seenAt.Int64+sameViewing >= m.WatchedAt || m.UpdatedAt < l.linkedAt) {
				skip = append(skip, m)
			} else {
				add = append(add, m)
			}
		case m.UpdatedAt < l.linkedAt: // unmarked before Trakt came into it
			skip = append(skip, m)
		default:
			remove = append(remove, m)
		}
	}
	var lib *library
	if len(add)+len(remove) > 0 {
		if lib, err = s.library(ctx); err != nil {
			return stored(err)
		}
	}
	for _, way := range []struct {
		marks []watched.Mark
		send  func(context.Context, App, string, Batch) error
	}{{remove, s.Client.Remove}, {add, s.Client.Add}} {
		for rest := way.marks; len(rest) > 0; {
			n := min(len(rest), batchSize)
			batch, count := lib.batch(rest[:n])
			if err := c.do(ctx, func(token string) error { return way.send(ctx, c.app, token, batch) }); err != nil {
				// It may have arrived all the same. Read before sending again,
				// so that a viewing is not recorded twice.
				if _, e := s.DB.ExecContext(context.WithoutCancel(ctx), `UPDATE trakt_links SET movies_stamp = '', episodes_stamp = '' WHERE user_id = ?`, l.userID); e != nil {
					return stored(e)
				}
				return err
			}
			if err := s.sent(ctx, l, rest[:n], count); err != nil {
				return stored(err)
			}
			rest = rest[n:]
		}
	}
	if err := s.sent(ctx, l, skip, 0); err != nil {
		return stored(err)
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE trakt_links SET pushed_through = ? WHERE user_id = ?`, began, l.userID)
	return stored(err)
}

// batch turns marks into what Trakt is sent. Titles with no id Trakt would
// know are left out; count is how many are in it.
func (lib *library) batch(marks []watched.Mark) (b Batch, count int) {
	at := map[int64]int{}
	for _, m := range marks {
		ids, ok := lib.ids[m.ItemID]
		if !ok || ids.none() {
			continue
		}
		if !lib.series[m.ItemID] {
			b.Films = append(b.Films, Film{ids, m.WatchedAt})
			count++
			continue
		}
		e, ok := lib.place[m.EpisodeID]
		if !ok {
			continue
		}
		i, ok := at[m.ItemID]
		if !ok {
			i = len(b.Shows)
			at[m.ItemID] = i
			b.Shows = append(b.Shows, Show{IDs: ids})
		}
		e.At = m.WatchedAt
		b.Shows[i].Episodes = append(b.Shows[i].Episodes, e)
		count++
	}
	return b, count
}

// sent records marks as dealt with. Trakt has answered by now, so this is
// finished even if the sync is being stopped.
func (s *Service) sent(ctx context.Context, l *link, marks []watched.Mark, count int) error {
	if len(marks) == 0 {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	return s.DB.Tx(ctx, func(tx *sql.Tx) error {
		for _, m := range marks {
			if _, err := tx.ExecContext(ctx, `INSERT INTO trakt_marks (user_id, media_item_id, episode_id, sent_watched, sent_watched_at, sent_updated_at)
				SELECT ?1, ?2, ?3, ?4, ?5, ?6 WHERE EXISTS (SELECT 1 FROM media_items WHERE id = ?2) AND (?3 IS NULL OR EXISTS (SELECT 1 FROM episodes WHERE id = ?3))
				ON CONFLICT (user_id, media_item_id, COALESCE(episode_id, 0)) DO UPDATE SET sent_watched = excluded.sent_watched, sent_watched_at = excluded.sent_watched_at, sent_updated_at = excluded.sent_updated_at,
				seen_at = CASE WHEN excluded.sent_watched THEN seen_at END`, l.userID, m.ItemID, nullable(m.EpisodeID), m.Watched, m.WatchedAt, m.UpdatedAt); err != nil {
				return err
			}
		}
		if count == 0 {
			return nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE trakt_links SET pushed = pushed + ?, last_push_at = ? WHERE user_id = ?`, count, db.Now(), l.userID)
		return err
	})
}
