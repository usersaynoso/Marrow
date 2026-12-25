package trakt

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/settings"
	"github.com/usersaynoso/marrow/internal/watched"
)

// Source is the name watched marks from Trakt carry.
const Source = "trakt"

// SettingsKey is where Settings is kept.
const SettingsKey = "trakt"

// Settings is what an admin can change.
type Settings struct {
	Off bool `json:"off"` // nobody may connect, and nothing is synced
}

var (
	ErrNotOffered = errors.New("Trakt is not available on this server")
	ErrNotLinked  = errors.New("no Trakt account is connected")
	// ErrNoAttempt: a sign-in that ended, was replaced, or is someone else's.
	ErrNoAttempt = errors.New("that sign-in is no longer open. Start again")
)

// Service links people to Trakt and keeps their watched marks in step.
type Service struct {
	DB       *db.DB
	Box      *secrets.Box
	Settings *settings.Store
	Watched  *watched.Service
	Hub      *events.Hub
	Log      *slog.Logger
	Client   *Client
	// BuiltIn is the client ID of Marrow's own Trakt app, the only one used.
	// It is stamped into release builds and empty in others, which therefore
	// have no Trakt.
	BuiltIn string

	mu       sync.Mutex
	attempts map[int64]*attempt // one a person
	slots    map[int64]*slot
	closed   bool
	work     sync.WaitGroup
}

// New returns a service that speaks to the real Trakt.
func New(d *db.DB, box *secrets.Box, st *settings.Store, w *watched.Service, hub *events.Hub, log *slog.Logger) *Service {
	return &Service{DB: d, Box: box, Settings: st, Watched: w, Hub: hub, Log: log, Client: NewClient(), BuiltIn: strings.TrimSpace(config.TraktClientID)}
}

// Config returns the admin's settings.
func (s *Service) Config(ctx context.Context) Settings {
	var c Settings
	_, _ = s.Settings.Get(ctx, SettingsKey, &c)
	return c
}

// App returns the app to connect with. ok is false when this build has none,
// or when an admin has switched Trakt off.
func (s *Service) App(ctx context.Context) (app App, ok bool) {
	return App{ClientID: s.BuiltIn}, s.BuiltIn != "" && !s.Config(ctx).Off
}

// Tidy clears up after version 0.1.7, where an admin could set a Trakt app of
// their own. What was stored of it is removed, its sealed secret included, and
// connections made with another app than Marrow's are marked as needing to be
// made again: their tokens are of no use to this one. Nothing else about them
// changes. It runs at every start, and does nothing when there is nothing to do.
func (s *Service) Tidy(ctx context.Context) error {
	var stored map[string]json.RawMessage
	if _, err := s.Settings.Get(ctx, SettingsKey, &stored); err == nil {
		_, id := stored["client_id"]
		_, secret := stored["client_secret_enc"]
		_, redirect := stored["redirect_uri"]
		if id || secret || redirect {
			if err := s.Settings.Set(ctx, SettingsKey, s.Config(ctx)); err != nil {
				return err
			}
		}
	}
	if s.BuiltIn == "" {
		return nil // nothing to compare with, and nothing is synced
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE trakt_links SET needs_reconnect = 1, retry_at = 0, last_error = ? WHERE client_id != ? AND needs_reconnect = 0`, again(ErrOtherApp), s.BuiltIn)
	return err
}

// again words a lost connection for the person whose it is.
func again(err error) string { return err.Error() + ". Connect again to carry on" }

// --------------------------------------------------------------- one at a time

// slot makes sure only one thing is done with a person's link at a time: a
// refresh token works once, so two renewals at once would lose the link.
type slot struct {
	sync.Mutex
	cancel context.CancelFunc // stops what is running, guarded by Service.mu
}

func (s *Service) slot(userID int64) *slot {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.slots == nil {
		s.slots = map[int64]*slot{}
	}
	if s.slots[userID] == nil {
		s.slots[userID] = &slot{}
	}
	return s.slots[userID]
}

// hold runs fn with a person's link to itself. With wait unset it gives up
// at once, returning false, if something else has it.
func (s *Service) hold(ctx context.Context, userID int64, wait bool, fn func(ctx context.Context) error) (bool, error) {
	l := s.slot(userID)
	if wait {
		l.Lock()
	} else if !l.TryLock() {
		return false, nil
	}
	defer l.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false, context.Canceled
	}
	l.cancel = cancel
	s.work.Add(1)
	s.mu.Unlock()
	defer s.work.Done()
	defer func() {
		s.mu.Lock()
		l.cancel = nil
		s.mu.Unlock()
	}()
	return true, fn(ctx)
}

// interrupt stops whatever is being done with a person's link.
func (s *Service) interrupt(userID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.slots[userID]; l != nil && l.cancel != nil {
		l.cancel()
	}
}

func (s *Service) busy(userID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.slots[userID]
	return l != nil && l.cancel != nil
}

// Close stops every sync and waits for them to end.
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	for _, l := range s.slots {
		if l.cancel != nil {
			l.cancel()
		}
	}
	s.mu.Unlock()
	s.work.Wait()
}

// ---------------------------------------------------------------- connecting

// attempt is a sign-in under way. It lives in memory only: it is good for a
// few minutes, for the session that began it, and once.
type attempt struct {
	id      string
	session string
	app     App
	code    Code
	expires time.Time
	next    time.Time // when Trakt may be asked again
	every   time.Duration
	asking  bool
}

// Attempt is what the person signing in needs to see.
type Attempt struct {
	ID        string `json:"id"`
	Code      string `json:"user_code"`
	URL       string `json:"verification_url"`
	ExpiresIn int64  `json:"expires_in"`
	Interval  int64  `json:"interval"`
}

// Begin starts connecting a person's Trakt account. Any earlier attempt of
// theirs is dropped.
func (s *Service) Begin(ctx context.Context, userID int64, session string) (Attempt, error) {
	app, ok := s.App(ctx)
	if !ok {
		return Attempt{}, ErrNotOffered
	}
	code, err := s.Client.DeviceCode(ctx, app)
	if err != nil {
		return Attempt{}, err
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return Attempt{}, err
	}
	now := time.Now()
	every := time.Duration(code.Interval) * time.Second
	a := &attempt{id: base64.RawURLEncoding.EncodeToString(raw), session: session, app: app, code: code, expires: now.Add(time.Duration(code.ExpiresIn) * time.Second), next: now.Add(every), every: every}
	s.mu.Lock()
	if s.attempts == nil {
		s.attempts = map[int64]*attempt{}
	}
	s.attempts[userID] = a
	s.mu.Unlock()
	return Attempt{ID: a.id, Code: code.User, URL: code.URL, ExpiresIn: code.ExpiresIn, Interval: code.Interval}, nil
}

// Finish asks Trakt whether the code has been approved and, once it has,
// keeps the link. It returns ErrPending until then. Trakt is asked no more
// often than it allows, however often this is called.
func (s *Service) Finish(ctx context.Context, userID int64, session, id string) error {
	s.mu.Lock()
	a := s.attempts[userID]
	if a == nil || a.id != id || a.session != session {
		s.mu.Unlock()
		return ErrNoAttempt
	}
	now := time.Now()
	if now.After(a.expires) {
		delete(s.attempts, userID)
		s.mu.Unlock()
		return ErrExpired
	}
	if a.asking || now.Before(a.next) {
		s.mu.Unlock()
		return ErrPending
	}
	a.asking = true
	s.mu.Unlock()

	// The approval can be collected once, so a browser that goes away while
	// it is being collected must not lose it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	tokens, err := s.Client.DeviceToken(ctx, a.app, a.code.Device)
	s.mu.Lock()
	a.asking = false
	if errors.Is(err, ErrSlowDown) {
		a.every += 5 * time.Second
	}
	a.next = time.Now().Add(a.every)
	waiting := errors.Is(err, ErrPending) || errors.Is(err, ErrSlowDown) || errors.Is(err, ErrUnavailable)
	replaced := s.attempts[userID] != a
	if !waiting && !replaced {
		delete(s.attempts, userID)
	}
	s.mu.Unlock()
	if waiting {
		return ErrPending
	}
	if err != nil {
		return err
	}
	if replaced {
		_ = s.Client.Revoke(ctx, a.app, tokens.Access)
		return ErrNoAttempt
	}
	who, err := s.Client.Me(ctx, a.app, tokens.Access)
	if err != nil {
		_ = s.Client.Revoke(ctx, a.app, tokens.Access)
		return err
	}
	s.interrupt(userID)
	_, err = s.hold(ctx, userID, true, func(ctx context.Context) error { return s.keep(ctx, userID, a.app, tokens, who) })
	return err
}

// keep stores a new link. Connecting the same account again carries on from
// where it was; a different one starts afresh.
func (s *Service) keep(ctx context.Context, userID int64, app App, t Tokens, who Account) error {
	enc, err := s.Box.EncryptJSON(t)
	if err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM trakt_links WHERE user_id = ? AND account_id != ?`, userID, who.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO trakt_links (user_id, account_id, username, client_id, tokens_enc, linked_at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (user_id) DO UPDATE SET username = excluded.username, client_id = excluded.client_id, tokens_enc = excluded.tokens_enc, needs_reconnect = 0, retry_at = 0, last_error = '', movies_stamp = '', episodes_stamp = ''`,
			userID, who.ID, who.Name, app.ClientID, enc, db.Now())
		return err
	})
}

// Unlink forgets a person's Trakt account. Watched marks stay as they are.
func (s *Service) Unlink(ctx context.Context, userID int64) error {
	s.mu.Lock()
	delete(s.attempts, userID)
	s.mu.Unlock()
	s.interrupt(userID)
	_, err := s.hold(ctx, userID, true, func(ctx context.Context) error {
		l, err := s.link(ctx, userID)
		if err != nil {
			return err
		}
		if _, err := s.DB.ExecContext(ctx, `DELETE FROM trakt_links WHERE user_id = ?`, userID); err != nil {
			return err
		}
		// Telling Trakt is a courtesy: the link is gone here either way.
		if app, _ := s.App(ctx); app.ClientID == l.clientID && l.tokens.Access != "" {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := s.Client.Revoke(ctx, app, l.tokens.Access); err != nil {
				s.Log.Debug("Trakt was not told about a disconnection", "user", userID, "err", err)
			}
		}
		return nil
	})
	return err
}

// ------------------------------------------------------------------- the link

type link struct {
	userID       int64
	clientID     string
	tokens       Tokens
	linkedAt     int64
	activity     Activity
	library      string
	lastRead     int64
	started      bool
	direction    string
	holding      bool
	retryAt      int64
	reconnect    bool
	unreadTokens bool
}

func (s *Service) link(ctx context.Context, userID int64) (*link, error) {
	l := &link{userID: userID}
	var enc string
	err := s.DB.QueryRowContext(ctx, `SELECT client_id, tokens_enc, linked_at, movies_stamp, episodes_stamp, library_stamp, last_read_at, started, direction, holding, retry_at, needs_reconnect FROM trakt_links WHERE user_id = ?`, userID).
		Scan(&l.clientID, &enc, &l.linkedAt, &l.activity.Movies, &l.activity.Episodes, &l.library, &l.lastRead, &l.started, &l.direction, &l.holding, &l.retryAt, &l.reconnect)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotLinked
	}
	if err != nil {
		return nil, err
	}
	// A backup restored without its key leaves tokens nobody can read.
	l.unreadTokens = s.Box.DecryptJSON(enc, &l.tokens) != nil || l.tokens.Access == ""
	l.tokens.guard()
	return l, nil
}

// Status is a person's link as they see it.
type Status struct {
	Name           string `json:"name"`
	LinkedAt       int64  `json:"linked_at"`
	LastSyncAt     int64  `json:"last_sync_at"`
	Pulled         int64  `json:"pulled"`
	Pushed         int64  `json:"pushed"`
	NeedsReconnect bool   `json:"needs_reconnect"`
	RetryAt        int64  `json:"retry_at"`
	Error          string `json:"error"`
	Syncing        bool   `json:"syncing"`
	// Started is false until the person has chosen a direction.
	Started   bool     `json:"started"`
	Direction string   `json:"direction"`
	Preview   *Preview `json:"preview"`
	Reviews   []Review `json:"reviews"`
}

// Status returns a person's link, nil when they have none.
func (s *Service) Status(ctx context.Context, userID int64) (*Status, error) {
	st := &Status{}
	var send, take sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT username, linked_at, MAX(last_pull_at, last_push_at), pulled, pushed, needs_reconnect, retry_at, last_error, started, direction, preview_send, preview_take FROM trakt_links WHERE user_id = ?`, userID).
		Scan(&st.Name, &st.LinkedAt, &st.LastSyncAt, &st.Pulled, &st.Pushed, &st.NeedsReconnect, &st.RetryAt, &st.Error, &st.Started, &st.Direction, &send, &take)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if st.RetryAt <= db.Now() {
		st.RetryAt = 0
	}
	if send.Valid && take.Valid {
		st.Preview = &Preview{send.Int64, take.Int64}
	}
	if st.Reviews, err = s.reviews(ctx, userID); err != nil {
		return nil, err
	}
	st.Syncing = s.busy(userID)
	return st, nil
}

// session is a signed-in client for one person, renewing as it goes.
type session struct {
	s   *Service
	l   *link
	app App
	// checks counts the histories read, against maxChecks.
	checks int
}

func (s *Service) open(ctx context.Context, l *link) (*session, error) {
	app, ok := s.App(ctx)
	if !ok {
		return nil, ErrNotOffered
	}
	// Tokens belong to the app they were given to.
	if app.ClientID != l.clientID {
		return nil, ErrOtherApp
	}
	if l.reconnect || l.unreadTokens {
		return nil, ErrSignedOut
	}
	c := &session{s: s, l: l, app: app}
	if l.tokens.ExpiresAt-time.Now().Unix() < 3600 {
		return c, c.renew(ctx)
	}
	return c, nil
}

func (c *session) renew(ctx context.Context) error {
	// Once Trakt has answered, the old token is dead: the new one is kept
	// even if whoever asked has gone.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	t, err := c.s.Client.Renew(ctx, c.app, c.l.tokens.Refresh)
	if err != nil {
		return err
	}
	enc, err := c.s.Box.EncryptJSON(t)
	if err != nil {
		return err
	}
	if _, err := c.s.DB.ExecContext(ctx, `UPDATE trakt_links SET tokens_enc = ? WHERE user_id = ?`, enc, c.l.userID); err != nil {
		return err
	}
	t.guard()
	c.l.tokens = t
	return nil
}

// do makes a request, renewing the token once if Trakt has gone off it.
func (c *session) do(ctx context.Context, fn func(token string) error) error {
	err := fn(c.l.tokens.Access)
	if !errors.Is(err, ErrSignedOut) {
		return err
	}
	if err := c.renew(ctx); err != nil {
		return err
	}
	return fn(c.l.tokens.Access)
}
