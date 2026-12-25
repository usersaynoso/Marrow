package trakt

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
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
// unmarked either when there is any doubt that Trakt's whole list arrived,
// and an episode only once the history of its series lacks it too (confirm).
//
// Nor is anything taken off Trakt that was never seen there or sent there.
// Unmarking here, or taking off there, many at once is held back until the
// person agrees to it (many, review.go). Everything else goes on meanwhile.
//
// A person can have marks go one way only. Marrow then never writes to
// Trakt, or never changes a mark here. Changing the direction later is a
// first sync again.

const (
	// readEvery is how often everything is read even if Trakt says that
	// nothing has changed: it is not documented whether taking something off
	// a history counts as a change.
	readEvery = 24 * 60 * 60
	// sameViewing is how close two dates are when they are one viewing.
	sameViewing = 60
	// batchSize is how many films and episodes go in one request.
	batchSize = 500
	// A change to more marks than this, and to more than this much of what
	// there is, is asked about first.
	manyMarks   = 20
	manyPercent = 10
	// emptyGuard: an answer with no films at all in it is asked about when
	// more than this many were there before, however few that is.
	emptyGuard = 5
	// maxChecks is how many series' histories are read in one sync.
	maxChecks = 20
	// settle is how long to wait after a change here before sending it, so
	// that a season marked at once goes at once.
	settle = 5 * time.Second
)

// Task syncs everyone. It is the scheduled job.
func (s *Service) Task(ctx context.Context) error {
	if _, ok := s.App(ctx); !ok {
		return nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT l.user_id FROM trakt_links l JOIN users u ON u.id = l.user_id WHERE u.disabled = 0 AND (l.started = 1 OR l.preview_send IS NULL) AND l.needs_reconnect = 0 AND l.retry_at <= ? ORDER BY l.user_id`, db.Now())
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
	sendOnly    how = iota // changes made here
	look                   // and what changed on Trakt, if it says anything did
	readAll                // and everything on Trakt, whatever it says
	previewOnly            // only work out what a first sync would do
)

// Start syncs one person in the background, reading everything. If a sync of
// theirs is already running it waits for that, or with wait unset, leaves it
// at that.
func (s *Service) Start(userID int64, wait bool) {
	go func() {
		_, _ = s.hold(context.Background(), userID, wait, func(ctx context.Context) error { return s.run(ctx, userID, readAll) })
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
		reconnect, message = true, again(ErrSignedOut)
	case errors.Is(err, ErrOtherApp):
		reconnect, message = true, again(ErrOtherApp)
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
	if !l.started && mode != sendOnly {
		mode = previewOnly // nothing more until the person has said which way
	}
	if mode == sendOnly {
		if any, err := s.anyWaiting(ctx, l); err != nil || !any {
			return false, stored(err)
		}
	}
	c, err := s.open(ctx, l)
	if err != nil {
		return true, err
	}
	if mode == previewOnly {
		return true, c.preview(ctx)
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
	if !l.started || l.direction == FromTrakt {
		return false, nil
	}
	here, err := s.marks(ctx, l.userID)
	if err != nil {
		return false, err
	}
	known, err := s.known(ctx, l.userID)
	if err != nil {
		return false, err
	}
	add, remove, done, ask := l.split(here, known)
	return len(add)+len(remove)+len(done)+len(ask) > 0, nil
}

// ---------------------------------------------------------- what is known here

// What known.held can be.
const (
	heldHere  = "here"  // would be unmarked here
	heldThere = "there" // would be taken off Trakt
	heldGo    = "go"    // may be taken off Trakt
)

// known is what trakt_marks holds for one film or episode.
type known struct {
	seenAt        sql.NullInt64
	sent          sql.NullBool
	sentWatchedAt sql.NullInt64
	sentUpdatedAt sql.NullInt64
	held          string
	heldUpdatedAt int64
}

// alreadySent compares a mark with what was last sent. Unmarking something
// and changing one's mind before that was sent comes to nothing.
func (k known) alreadySent(m watched.Mark) bool {
	return k.sent.Valid && k.sent.Bool == m.Watched && k.sentWatchedAt.Int64 == m.WatchedAt && (m.Watched || k.sentUpdatedAt.Int64 == m.UpdatedAt)
}

func (s *Service) known(ctx context.Context, userID int64) (map[watched.Ref]known, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT media_item_id, COALESCE(episode_id, 0), seen_at, sent_watched, sent_watched_at, sent_updated_at, held, held_updated_at FROM trakt_marks WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[watched.Ref]known{}
	for rows.Next() {
		var ref watched.Ref
		var k known
		if err := rows.Scan(&ref.ItemID, &ref.EpisodeID, &k.seenAt, &k.sent, &k.sentWatchedAt, &k.sentUpdatedAt, &k.held, &k.heldUpdatedAt); err != nil {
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
func waiting(m watched.Mark, k known) bool {
	return m.Source == watched.SourceMarrow && !k.alreadySent(m)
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

// reading is Trakt's whole answer, in the library's own terms.
type reading struct {
	began    int64
	activity Activity
	stamp    string
	lib      *library
	there    map[watched.Ref]int64 // when each was last watched
	shows    map[int64]Show        // the series in it, by the library's ids
	noFilms  bool                  // it held no films at all
	allFilms bool                  // every film there is came
	allShows bool
}

// read asks Trakt for everything that has been watched. It returns nil when
// nothing has changed since last time, unless everything is wanted anyway.
func (c *session) read(ctx context.Context, everything bool) (*reading, error) {
	s, l := c.s, c.l
	r := &reading{began: db.Now(), there: map[watched.Ref]int64{}, shows: map[int64]Show{}}
	if err := c.do(ctx, func(token string) (err error) {
		r.activity, err = s.Client.LastActivity(ctx, c.app, token)
		return err
	}); err != nil {
		return nil, err
	}
	var err error
	if r.stamp, err = s.libraryStamp(ctx); err != nil {
		return nil, stored(err)
	}
	if !everything && r.activity != (Activity{}) && r.activity == l.activity && r.stamp == l.library && r.began-l.lastRead < readEvery {
		return nil, nil
	}

	var films []Film
	var shows []Show
	if err := c.do(ctx, func(token string) (err error) {
		films, r.allFilms, err = s.Client.Films(ctx, c.app, token)
		return err
	}); err != nil {
		return nil, err
	}
	if err := c.do(ctx, func(token string) (err error) {
		shows, r.allShows, err = s.Client.Shows(ctx, c.app, token)
		return err
	}); err != nil {
		return nil, err
	}
	r.noFilms = len(films) == 0
	episodes := 0
	for _, show := range shows {
		episodes += len(show.Episodes)
	}
	if len(shows) > emptyGuard && episodes == 0 {
		// Going on would send every episode a second time.
		return nil, errors.New("Trakt did not say which episodes have been watched")
	}

	if r.lib, err = s.library(ctx); err != nil {
		return nil, stored(err)
	}
	for _, f := range films {
		if id := r.lib.find(false, f.IDs); id != 0 {
			ref := watched.Ref{ItemID: id}
			r.there[ref] = max(r.there[ref], f.At)
		}
	}
	for _, show := range shows {
		id := r.lib.find(true, show.IDs)
		if id == 0 {
			continue
		}
		r.shows[id] = show
		for _, e := range show.Episodes {
			if ep := r.lib.episodes[[3]int64{id, int64(e.Season), int64(e.Episode)}]; ep != 0 {
				ref := watched.Ref{ItemID: id, EpisodeID: ep}
				r.there[ref] = max(r.there[ref], e.At)
			}
		}
	}
	return r, nil
}

func (s *Service) marks(ctx context.Context, userID int64) (map[watched.Ref]watched.Mark, error) {
	list, err := s.Watched.ListChangedSince(ctx, userID, 0)
	if err != nil {
		return nil, err
	}
	out := make(map[watched.Ref]watched.Mark, len(list))
	for _, m := range list {
		out[m.Ref] = m
	}
	return out, nil
}

// preview works out what a first sync would do. It only reads.
func (c *session) preview(ctx context.Context) error {
	s, l := c.s, c.l
	r, err := c.read(ctx, true)
	if err != nil {
		return err
	}
	here, err := s.marks(ctx, l.userID)
	if err != nil {
		return stored(err)
	}
	send, take := 0, 0
	for ref := range r.there {
		if !here[ref].Watched {
			take++
		}
	}
	for ref, m := range here {
		if _, both := r.there[ref]; !both && m.Watched && m.Source == watched.SourceMarrow {
			if _, n := r.lib.batch([]watched.Mark{m}); n > 0 {
				send++
			}
		}
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE trakt_links SET preview_send = ?, preview_take = ? WHERE user_id = ?`, send, take, l.userID)
	return stored(err)
}

// many reports whether a change to n marks out of total is large enough to
// ask about first.
func many(n, total int) bool { return n > manyMarks && n*100 > total*manyPercent }

func (c *session) pull(ctx context.Context, everything bool) error {
	s, l := c.s, c.l
	r, err := c.read(ctx, everything)
	if err != nil {
		return err
	}
	if r == nil {
		_, err := s.DB.ExecContext(ctx, `UPDATE trakt_links SET last_pull_at = ? WHERE user_id = ?`, db.Now(), l.userID)
		return stored(err)
	}
	here, err := s.marks(ctx, l.userID)
	if err != nil {
		return stored(err)
	}
	before, err := s.known(ctx, l.userID)
	if err != nil {
		return stored(err)
	}

	first := l.lastRead == 0
	takes := l.direction != ToTrakt // whether marks here may be changed
	var changes []watched.RemoteMark
	joined := map[int64][]watched.Ref{} // for the first sync, by date
	if takes {
		for ref, at := range r.there {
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
	}

	// What was there and is not now. What would be unmarked here because of it
	// is put in missing first, and only acted on once it is certain.
	total, films := 0, 0 // marks here, and films seen there before
	for _, m := range here {
		if m.Watched {
			total++
		}
	}
	kept := map[watched.Ref]bool{} // not in the answer, but not to be taken as gone
	var missing []watched.Mark
	for ref, k := range before {
		if ref.EpisodeID == 0 && k.seenAt.Valid {
			films++
		}
		if _, still := r.there[ref]; still || !k.seenAt.Valid {
			continue
		}
		m, found := here[ref]
		switch {
		case (ref.EpisodeID == 0 && !r.allFilms) || (ref.EpisodeID != 0 && !r.allShows):
			kept[ref] = true
		case !takes || !found || !m.Watched || (m.Source == watched.SourceMarrow && (m.UpdatedAt > l.lastRead || waiting(m, k))):
			// Nothing to unmark, or marked again here since.
		case k.held == heldHere && k.heldUpdatedAt == m.UpdatedAt:
			kept[ref] = true // asked about already
		default:
			missing = append(missing, m)
		}
	}
	gone, left, unsure, err := c.confirm(ctx, r, missing, kept)
	if err != nil {
		return err
	}
	// Judged by all that is missing and not known to be there after all, not
	// only by what there was time to check: a mass change must not slip
	// through a little at a time.
	hold := l.holding || many(len(gone)+unsure, total) || (r.noFilms && films > emptyGuard)
	if !hold {
		for _, m := range gone {
			// As of the mark just read: if it changes before this is applied,
			// the newer change is the one that stands.
			changes = append(changes, watched.RemoteMark{Ref: m.Ref, At: max(m.UpdatedAt, m.WatchedAt)})
		}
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
	saved := r.activity
	if !r.allFilms || !r.allShows || left {
		saved = Activity{"again", "again"}
	}
	err = s.DB.Tx(ctx, func(tx *sql.Tx) error {
		if hold {
			for _, m := range gone {
				kept[m.Ref] = true
				if err := setHeld(ctx, tx, l.userID, m, heldHere); err != nil {
					return err
				}
			}
		}
		for ref := range before {
			if _, still := r.there[ref]; still || kept[ref] {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE trakt_marks SET seen_at = NULL, held = '' WHERE user_id = ? AND media_item_id = ? AND COALESCE(episode_id, 0) = ?`, l.userID, ref.ItemID, ref.EpisodeID); err != nil {
				return err
			}
		}
		for ref, at := range r.there {
			if k, ok := before[ref]; ok && k.seenAt.Valid && k.seenAt.Int64 == at && k.held != heldHere {
				continue
			}
			if err := setSeen(ctx, tx, l.userID, ref, at); err != nil {
				return err
			}
		}
		for id, show := range r.shows {
			if show.Trakt == 0 {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO trakt_shows (user_id, media_item_id, trakt_id, partial) SELECT ?1, ?2, ?3, ?4 WHERE EXISTS (SELECT 1 FROM media_items WHERE id = ?2)
				ON CONFLICT (user_id, media_item_id) DO UPDATE SET trakt_id = excluded.trakt_id, partial = excluded.partial WHERE trakt_id != excluded.trakt_id OR partial != excluded.partial`, l.userID, id, show.Trakt, show.Partial); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE trakt_links SET movies_stamp = ?, episodes_stamp = ?, library_stamp = ?, last_read_at = ?, last_pull_at = ?, pulled = pulled + ?, holding = ? WHERE user_id = ?`,
			saved.Movies, saved.Episodes, r.stamp, r.began, r.began, came, hold && left, l.userID)
		return err
	})
	if err != nil {
		return stored(err)
	}
	l.activity, l.library, l.lastRead, l.holding = saved, r.stamp, r.began, hold && left
	return nil
}

// setSeen records that Trakt has something. The title may have left the
// library while Trakt was being read.
func setSeen(ctx context.Context, tx *sql.Tx, userID int64, ref watched.Ref, at int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO trakt_marks (user_id, media_item_id, episode_id, seen_at)
		SELECT ?1, ?2, ?3, ?4 WHERE EXISTS (SELECT 1 FROM media_items WHERE id = ?2) AND (?3 IS NULL OR EXISTS (SELECT 1 FROM episodes WHERE id = ?3))
		ON CONFLICT (user_id, media_item_id, COALESCE(episode_id, 0)) DO UPDATE SET seen_at = excluded.seen_at, held = CASE held WHEN 'here' THEN '' ELSE held END`, userID, ref.ItemID, nullable(ref.EpisodeID), at)
	return err
}

func setHeld(ctx context.Context, tx *sql.Tx, userID int64, m watched.Mark, held string) error {
	_, err := tx.ExecContext(ctx, `UPDATE trakt_marks SET held = ?, held_updated_at = ? WHERE user_id = ? AND media_item_id = ? AND COALESCE(episode_id, 0) = ?`, held, m.UpdatedAt, userID, m.ItemID, m.EpisodeID)
	return err
}

// ------------------------------------------------------------- making certain

// show is what trakt_shows holds for one series.
type show struct {
	trakt     int64
	partial   bool
	checkedAt int64
	stamp     string
}

func (s *Service) shows(ctx context.Context, userID int64) (map[int64]show, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT media_item_id, trakt_id, partial, checked_at, checked_stamp FROM trakt_shows WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]show{}
	for rows.Next() {
		var id int64
		var w show
		if err := rows.Scan(&id, &w.trakt, &w.partial, &w.checkedAt, &w.stamp); err != nil {
			return nil, err
		}
		out[id] = w
	}
	return out, rows.Err()
}

// history reads the whole history of one series, by season and episode. ok
// is false when Trakt would not say, or may not have said it all.
func (c *session) history(ctx context.Context, trakt int64) (at map[[2]int]int64, ok bool, err error) {
	c.checks++
	var list []Watched
	err = c.do(ctx, func(token string) (err error) {
		list, ok, err = c.s.Client.History(ctx, c.app, token, trakt)
		return err
	})
	if errors.Is(err, errUnreadable) || errors.Is(err, errUnexpected) {
		c.s.Log.Warn("Trakt would not give the history of a series", "user", c.l.userID, "err", err)
		return nil, false, nil
	}
	at = map[[2]int]int64{}
	for _, w := range list {
		at[[2]int{w.Season, w.Episode}] = max(at[[2]int{w.Season, w.Episode}], w.At)
	}
	return at, ok, err
}

// confirm sorts out what the watched list no longer has. A film missing from
// a complete list is gone. An episode may be missing because its season is
// hidden, because it is a special, or because the series is being watched
// afresh, so the history of its series is read, and only an episode missing
// from that too is gone. Anything else goes in kept.
//
// Only so many series are asked about in one sync: left is set when there
// are more, and unsure is how many episodes they hold.
func (c *session) confirm(ctx context.Context, r *reading, missing []watched.Mark, kept map[watched.Ref]bool) (gone []watched.Mark, left bool, unsure int, err error) {
	if len(missing) == 0 {
		return nil, false, 0, nil
	}
	shows, err := c.s.shows(ctx, c.l.userID)
	if err != nil {
		return nil, false, 0, stored(err)
	}
	by := map[int64][]watched.Mark{}
	var items []int64
	for _, m := range missing {
		if m.EpisodeID == 0 {
			gone = append(gone, m)
			continue
		}
		if by[m.ItemID] == nil {
			items = append(items, m.ItemID)
		}
		by[m.ItemID] = append(by[m.ItemID], m)
	}
	slices.SortFunc(items, func(a, b int64) int {
		return cmp.Or(cmp.Compare(shows[a].checkedAt, shows[b].checkedAt), cmp.Compare(a, b))
	})
	for _, id := range items {
		w := shows[id]
		keep := func() {
			for _, m := range by[id] {
				kept[m.Ref] = true
			}
		}
		if w.trakt == 0 || (r.activity.Episodes != "" && w.stamp == r.activity.Episodes && r.began-w.checkedAt < readEvery) {
			keep() // cannot be asked about, or was and nothing has changed since
			continue
		}
		if c.checks >= maxChecks {
			keep()
			left = true
			unsure += len(by[id])
			continue
		}
		at, ok, err := c.history(ctx, w.trakt)
		if err != nil {
			return nil, false, 0, err
		}
		// A history that lacks what the list has is not to be believed.
		for _, e := range r.shows[id].Episodes {
			ok = ok && at[[2]int{e.Season, e.Episode}] != 0
		}
		if !ok {
			keep()
		} else {
			for _, m := range by[id] {
				p := r.lib.place[m.EpisodeID]
				if at[[2]int{p.Season, p.Episode}] != 0 {
					kept[m.Ref] = true
				} else {
					gone = append(gone, m)
				}
			}
		}
		if _, err := c.s.DB.ExecContext(ctx, `UPDATE trakt_shows SET checked_at = ?, checked_stamp = ? WHERE user_id = ? AND media_item_id = ?`, r.began, r.activity.Episodes, c.l.userID, id); err != nil {
			return nil, false, 0, stored(err)
		}
	}
	return gone, left, unsure, nil
}

// unsent leaves out of what is about to be sent whatever Trakt has but its
// watched list may have left out, so that no viewing is recorded twice. That
// is worth asking about when Trakt lists the series but nothing of the
// season, which may be a hidden one. found is what is there already; what
// there was no room to ask about is in neither and stays waiting.
func (c *session) unsent(ctx context.Context, lib *library, add []watched.Mark, known map[watched.Ref]known) (send, found []watched.Mark, err error) {
	shows, err := c.s.shows(ctx, c.l.userID)
	if err != nil {
		return nil, nil, stored(err)
	}
	listed := map[[2]int64]bool{}
	for ref, k := range known {
		if k.seenAt.Valid || (k.sent.Valid && k.sent.Bool) {
			listed[[2]int64{ref.ItemID, int64(lib.place[ref.EpisodeID].Season)}] = true
		}
	}
	histories := map[int64]map[[2]int]int64{}
	for _, m := range add {
		w, p := shows[m.ItemID], lib.place[m.EpisodeID]
		if m.EpisodeID == 0 || w.trakt == 0 || known[m.Ref].seenAt.Valid || (!w.partial && listed[[2]int64{m.ItemID, int64(p.Season)}]) {
			send = append(send, m)
			continue
		}
		at, asked := histories[m.ItemID]
		if !asked {
			if c.checks >= maxChecks {
				continue
			}
			// If Trakt will not say, what is known has to do.
			if at, _, err = c.history(ctx, w.trakt); err != nil {
				return nil, nil, err
			}
			histories[m.ItemID] = at
		}
		if t := at[[2]int{p.Season, p.Episode}]; t != 0 && (t+sameViewing >= m.WatchedAt || m.UpdatedAt < c.l.linkedAt) {
			found = append(found, m)
		} else {
			send = append(send, m)
		}
	}
	return send, found, nil
}

// -------------------------------------------------------------- here to Trakt

// split sorts the marks that are waiting to be sent. done need nothing sent.
// ask are to be taken off Trakt, but only once the person has agreed.
func (l *link) split(here map[watched.Ref]watched.Mark, known map[watched.Ref]known) (add, remove, done, ask []watched.Mark) {
	if l.direction == FromTrakt {
		return nil, nil, nil, nil
	}
	seen := 0
	var fresh []watched.Mark
	for _, k := range known {
		if k.seenAt.Valid || (k.sent.Valid && k.sent.Bool) {
			seen++
		}
	}
	for ref, m := range here {
		k := known[ref]
		held := ""
		if k.heldUpdatedAt == m.UpdatedAt {
			held = k.held
		}
		there := k.seenAt.Valid || (k.sent.Valid && k.sent.Bool)
		switch {
		case !waiting(m, k):
		case m.Watched:
			// Trakt has this viewing already, or, for a mark from before it
			// was connected, has the title: that is enough.
			if k.seenAt.Valid && (k.seenAt.Int64+sameViewing >= m.WatchedAt || m.UpdatedAt < l.linkedAt) {
				done = append(done, m)
			} else {
				add = append(add, m)
			}
		case m.UpdatedAt < l.linkedAt, // unmarked before Trakt came into it
			!there,                       // never known to be on Trakt
			k.seenAt.Int64 > m.UpdatedAt: // watched there again since
			done = append(done, m)
		case held == heldGo:
			remove = append(remove, m)
		case held == heldThere: // asked about already
		default:
			fresh = append(fresh, m)
		}
	}
	if many(len(fresh), seen) {
		return add, remove, done, fresh
	}
	return add, append(remove, fresh...), done, nil
}

func (c *session) push(ctx context.Context) error {
	s, l := c.s, c.l
	here, err := s.marks(ctx, l.userID)
	if err != nil {
		return stored(err)
	}
	known, err := s.known(ctx, l.userID)
	if err != nil {
		return stored(err)
	}
	add, remove, done, ask := l.split(here, known)
	if len(ask) > 0 {
		if err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
			for _, m := range ask {
				if err := setHeld(ctx, tx, l.userID, m, heldThere); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return stored(err)
		}
	}
	var lib *library
	if len(add)+len(remove) > 0 {
		if lib, err = s.library(ctx); err != nil {
			return stored(err)
		}
		var found []watched.Mark
		if add, found, err = c.unsent(ctx, lib, add, known); err != nil {
			return err
		}
		done = append(done, found...)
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
	return stored(s.sent(ctx, l, done, 0))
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

// sent records marks as dealt with. count is how many Trakt was sent, 0 if
// they needed no sending: then what is known to be there stays so. Trakt has answered by now, so this is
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
				held = '', seen_at = CASE WHEN excluded.sent_watched OR ?7 = 0 THEN seen_at END`, l.userID, m.ItemID, nullable(m.EpisodeID), m.Watched, m.WatchedAt, m.UpdatedAt, count); err != nil {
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
