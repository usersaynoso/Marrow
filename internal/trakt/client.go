// Package trakt keeps what each person has watched in step with their own
// Trakt account, both ways.
//
// client.go speaks to Trakt, link.go connects an account and sync.go decides
// what goes where. The client follows Trakt's own description of its API
// (https://developer.trakt.tv and its openapi.json, read in December 2026).
package trakt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/internal/logx"
	"github.com/usersaynoso/marrow/internal/netguard"
)

const (
	// APIURL and AuthURL are Trakt's two hosts: signing in has its own.
	APIURL  = "https://api.trakt.tv"
	AuthURL = "https://auth.trakt.tv"
	// redirect is the redirect address Marrow's Trakt app is registered with,
	// and has to match it exactly. Signing in with a code never opens it, but
	// Trakt asks for it when a token is renewed. The page is docs/trakt.md.
	redirect = "https://usersaynoso.github.io/Marrow/trakt"
)

// App is Marrow's Trakt app. It has no client secret, which is what Trakt
// does unless it is asked, so none is ever sent.
type App struct{ ClientID string }

// Tokens are what signing in and renewing give. A refresh token works once.
type Tokens struct {
	Access    string
	Refresh   string
	ExpiresAt int64
}

// guard keeps the tokens out of anything that is ever logged.
func (t Tokens) guard() {
	logx.RegisterSecret(t.Access)
	logx.RegisterSecret(t.Refresh)
}

// Errors a caller tells apart.
var (
	// ErrPending: the code has not been approved yet.
	ErrPending = errors.New("the code has not been entered on Trakt yet")
	// ErrSlowDown: Trakt wants the code asked about less often.
	ErrSlowDown = errors.New("Trakt asked Marrow to slow down")
	// ErrDenied covers a refusal and an account the app may not serve.
	ErrDenied = errors.New("Trakt turned this down. Either it was refused on Trakt, or this Trakt account is not yet allowed to use Marrow's Trakt app")
	// ErrExpired: too late, or the code was used already.
	ErrExpired = errors.New("the code has run out. Start again to get a new one")
	// ErrSignedOut: Trakt no longer honours the tokens.
	ErrSignedOut = errors.New("Trakt no longer accepts this connection")
	// ErrOtherApp: the tokens were given to another Trakt app.
	ErrOtherApp = errors.New("this connection was made with a different Trakt app, which Marrow no longer uses")
	// ErrApp: the Trakt app itself was refused.
	ErrApp        = errors.New("Trakt refused the app Marrow connects with. Try again later, and check for a newer version of Marrow")
	errUnreadable = errors.New("Trakt sent something Marrow could not read")
	errUnexpected = errors.New("Trakt answered with something Marrow did not expect")
	// ErrUnavailable: Trakt could not be reached, or was in trouble.
	ErrUnavailable = errors.New("Trakt could not be reached")
)

// WaitError is Trakt asking to be left alone for a while.
type WaitError struct{ Wait time.Duration }

func (e *WaitError) Error() string { return "Trakt is busy and asked Marrow to wait" }

// Client makes requests to Trakt.
type Client struct {
	API  string // APIURL, unless testing
	Auth string // AuthURL, unless testing
	HTTP *http.Client
	// Gap is the pause after each change sent: Trakt allows one a second.
	Gap time.Duration
}

// NewClient returns a client for the real Trakt.
func NewClient() *Client {
	return &Client{API: APIURL, Auth: AuthURL, HTTP: guarded(netguard.Client(netguard.Public, 60*time.Second)), Gap: 1100 * time.Millisecond}
}

// guarded stops a client following redirects: Trakt's API has none, and
// following one could carry a token to another host.
func guarded(c *http.Client) *http.Client {
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}

const maxAnswer = 32 << 20

type answer struct {
	status int
	header http.Header
	body   []byte
}

// send makes one request. Errors never carry the request, only what kind of
// trouble there was.
func (c *Client) send(ctx context.Context, method, address string, app App, token string, body any) (answer, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return answer{}, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, rd)
	if err != nil {
		return answer{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Marrow/"+strings.TrimPrefix(config.Version, "v"))
	req.Header.Set("trakt-api-version", "2")
	req.Header.Set("trakt-api-key", app.ClientID)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return answer{}, ctx.Err()
		}
		return answer{}, ErrUnavailable
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil {
		return answer{}, ErrUnavailable
	}
	if len(raw) > maxAnswer {
		return answer{}, errors.New("Trakt sent more than Marrow can take in")
	}
	return answer{res.StatusCode, res.Header, raw}, nil
}

// failure turns a status into an error, nil when it was a success.
func (a answer) failure() error {
	switch {
	case a.status >= 200 && a.status < 300:
		return nil
	case a.status == http.StatusUnauthorized:
		return ErrSignedOut
	case a.status == http.StatusForbidden:
		return ErrApp
	case a.status == http.StatusTooManyRequests:
		return &WaitError{retryAfter(a.header)}
	case a.status == http.StatusLocked:
		return errors.New("Trakt has locked this account. Trakt's support can say why")
	case a.status == 420:
		return errors.New("this Trakt account has reached a limit")
	case a.status >= 500:
		return ErrUnavailable
	}
	return fmt.Errorf("%w (%d)", errUnexpected, a.status)
}

// retryAfter reads how long to wait. Trakt may leave it out.
func retryAfter(h http.Header) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After")))
	if err != nil || n < 0 {
		return 5 * time.Minute
	}
	return min(max(time.Duration(n)*time.Second, time.Second), 24*time.Hour)
}

func pause(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// call makes a request for a signed-in person. It sits out one short wait;
// a longer one is the caller's to schedule.
func (c *Client) call(ctx context.Context, method, path string, app App, token string, body, out any) (http.Header, error) {
	for try := 0; ; try++ {
		a, err := c.send(ctx, method, c.API+path, app, token, body)
		if err != nil {
			return nil, err
		}
		err = a.failure()
		var w *WaitError
		if errors.As(err, &w) && try == 0 && w.Wait <= 10*time.Second {
			if err := pause(ctx, w.Wait); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if out != nil {
			if err := json.Unmarshal(a.body, out); err != nil {
				return nil, errUnreadable
			}
		}
		return a.header, nil
	}
}

// --------------------------------------------------------------- signing in

// Code is what someone types in on Trakt to let Marrow in. Device is Marrow's
// half and is never shown.
type Code struct {
	Device    string `json:"device_code"`
	User      string `json:"user_code"`
	URL       string `json:"verification_url"`
	ExpiresIn int64  `json:"expires_in"`
	Interval  int64  `json:"interval"`
}

// withApp adds the app to a request body.
func withApp(app App, body map[string]string) map[string]string {
	body["client_id"] = app.ClientID
	return body
}

// DeviceCode begins a sign-in. Trakt's documentation asks for the client ID
// alone here: no secret and no PKCE challenge.
func (c *Client) DeviceCode(ctx context.Context, app App) (Code, error) {
	var code Code
	a, err := c.send(ctx, "POST", c.Auth+"/oauth/device/code", app, "", map[string]string{"client_id": app.ClientID})
	if err != nil {
		return code, err
	}
	if a.status == http.StatusBadRequest || a.status == http.StatusUnauthorized || a.status == http.StatusNotFound {
		return code, ErrApp
	}
	if err := a.failure(); err != nil {
		return code, err
	}
	if json.Unmarshal(a.body, &code) != nil || code.Device == "" || code.User == "" || len(code.User) > 32 {
		return code, errors.New("Trakt sent something Marrow could not read")
	}
	code.ExpiresIn = min(max(code.ExpiresIn, 60), 3600)
	code.Interval = min(max(code.Interval, 1), 60)
	code.URL = safePage(code.URL)
	return code, nil
}

// safePage keeps a page Trakt names only if it is one of Trakt's own.
func safePage(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && u.Scheme == "https" && u.User == nil && (u.Host == "trakt.tv" || strings.HasSuffix(u.Host, ".trakt.tv")) {
		return raw
	}
	return AuthURL + "/activate"
}

// DeviceToken asks whether a code has been approved.
func (c *Client) DeviceToken(ctx context.Context, app App, device string) (Tokens, error) {
	a, err := c.send(ctx, "POST", c.Auth+"/oauth/device/token", app, "", withApp(app, map[string]string{"code": device}))
	if err != nil {
		return Tokens{}, err
	}
	switch a.status {
	case http.StatusBadRequest:
		return Tokens{}, ErrPending
	case http.StatusNotFound, http.StatusConflict, http.StatusGone:
		return Tokens{}, ErrExpired
	case http.StatusTeapot:
		return Tokens{}, ErrDenied
	case http.StatusTooManyRequests:
		return Tokens{}, ErrSlowDown
	case http.StatusUnauthorized:
		return Tokens{}, ErrApp
	}
	if err := a.failure(); err != nil {
		return Tokens{}, err
	}
	return readTokens(a.body)
}

// Renew swaps a refresh token for a new pair. The old one stops working, so
// the answer has to be kept before anything else is done.
func (c *Client) Renew(ctx context.Context, app App, refresh string) (Tokens, error) {
	a, err := c.send(ctx, "POST", c.Auth+"/oauth/token", app, "", withApp(app, map[string]string{
		"grant_type": "refresh_token", "refresh_token": refresh, "redirect_uri": redirect,
	}))
	if err != nil {
		return Tokens{}, err
	}
	if a.status == http.StatusBadRequest || a.status == http.StatusUnauthorized {
		var why struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(a.body, &why)
		if why.Error == "invalid_client" || why.Error == "unauthorized_client" {
			return Tokens{}, ErrApp
		}
		return Tokens{}, ErrSignedOut
	}
	if err := a.failure(); err != nil {
		return Tokens{}, err
	}
	return readTokens(a.body)
}

func readTokens(body []byte) (Tokens, error) {
	var t struct {
		Access    string `json:"access_token"`
		Refresh   string `json:"refresh_token"`
		ExpiresIn int64  `json:"expires_in"`
	}
	if json.Unmarshal(body, &t) != nil || t.Access == "" || t.Refresh == "" {
		return Tokens{}, errors.New("Trakt sent something Marrow could not read")
	}
	// Reckoned on this machine's clock, which is the one it is checked by.
	return Tokens{Access: t.Access, Refresh: t.Refresh, ExpiresAt: time.Now().Unix() + min(max(t.ExpiresIn, 60), 365*24*3600)}, nil
}

// Revoke tells Trakt that Marrow is done with a token.
func (c *Client) Revoke(ctx context.Context, app App, token string) error {
	a, err := c.send(ctx, "POST", c.Auth+"/oauth/revoke", app, "", withApp(app, map[string]string{"token": token}))
	if err != nil {
		return err
	}
	return a.failure()
}

// Account is who signed in.
type Account struct {
	ID   string
	Name string
}

// Me returns whose token it is.
func (c *Client) Me(ctx context.Context, app App, token string) (Account, error) {
	var s struct {
		User struct {
			Username string `json:"username"`
			IDs      struct {
				Slug string `json:"slug"`
				UUID string `json:"uuid"`
			} `json:"ids"`
		} `json:"user"`
	}
	if _, err := c.call(ctx, "GET", "/users/settings", app, token, nil, &s); err != nil {
		return Account{}, err
	}
	a := Account{ID: s.User.IDs.UUID, Name: s.User.Username}
	if a.ID == "" {
		a.ID = s.User.IDs.Slug
	}
	if a.ID == "" || len(a.ID) > 200 || len(a.Name) > 200 {
		return Account{}, errors.New("Trakt sent something Marrow could not read")
	}
	return a, nil
}

// ------------------------------------------------------------------ history

// IDs name a film or series.
type IDs struct {
	TMDB int64  `json:"tmdb,omitempty"`
	TVDB int64  `json:"tvdb,omitempty"`
	IMDB string `json:"imdb,omitempty"`
}

func (i IDs) none() bool { return i.TMDB == 0 && i.TVDB == 0 && i.IMDB == "" }

// Activity is when each kind of history last changed, in Trakt's own words.
type Activity struct{ Movies, Episodes string }

// LastActivity is the cheap question to ask before reading everything.
func (c *Client) LastActivity(ctx context.Context, app App, token string) (Activity, error) {
	var a struct {
		Movies struct {
			WatchedAt string `json:"watched_at"`
		} `json:"movies"`
		Episodes struct {
			WatchedAt string `json:"watched_at"`
		} `json:"episodes"`
	}
	_, err := c.call(ctx, "GET", "/sync/last_activities", app, token, nil, &a)
	return Activity{a.Movies.WatchedAt, a.Episodes.WatchedAt}, err
}

// Film is a film someone has watched.
type Film struct {
	IDs IDs
	At  int64
}

// Show is a series someone has watched some of.
type Show struct {
	IDs      IDs
	Trakt    int64 // Trakt's own number for it
	Episodes []Watched
	// Partial is set when Trakt did not say, or may not have said, everything
	// that has been watched.
	Partial bool
}

// Watched is an episode, by its place in the order it aired.
type Watched struct {
	Season, Episode int
	At              int64
}

// remoteIDs is IDs as Trakt sends them, with nulls.
type remoteIDs struct {
	Trakt int64   `json:"trakt"`
	TMDB  *int64  `json:"tmdb"`
	TVDB  *int64  `json:"tvdb"`
	IMDB  *string `json:"imdb"`
}

func (r remoteIDs) plain() (i IDs) {
	if r.TMDB != nil {
		i.TMDB = *r.TMDB
	}
	if r.TVDB != nil {
		i.TVDB = *r.TVDB
	}
	if r.IMDB != nil {
		i.IMDB = *r.IMDB
	}
	return i
}

// when reads one of Trakt's times. Something watched on an unknown date is
// put at the very beginning, and so is one put in the future by mistake.
func when(s string) int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil || time.Until(t) > 24*time.Hour {
		return 1
	}
	return max(t.Unix(), 1)
}

const maxPages = 1000

// pages reads a list to its end. add takes one page and returns the Trakt id
// of each entry. whole is false when there is any doubt that all of it came.
func (c *Client) pages(ctx context.Context, app App, token, path string, limit int, add func([]byte) ([]int64, error)) (whole bool, err error) {
	seen := map[int64]bool{}
	for page := 1; page <= maxPages; page++ {
		var raw json.RawMessage
		h, err := c.call(ctx, "GET", fmt.Sprintf("%spage=%d&limit=%d", path, page, limit), app, token, nil, &raw)
		if err != nil {
			return false, err
		}
		ids, err := add(raw)
		if err != nil {
			return false, errUnreadable
		}
		fresh := false
		for _, id := range ids {
			fresh = fresh || !seen[id]
			seen[id] = true
		}
		last, noLast := strconv.Atoi(h.Get("X-Pagination-Page-Count"))
		total, noTotal := strconv.Atoi(h.Get("X-Pagination-Item-Count"))
		switch {
		case noLast == nil && page >= last, len(ids) == 0:
			// An entry that moved between pages while they were read leaves the
			// count short. Without a count, only an empty page after others proves
			// the end: nothing at all may be a fault.
			if noTotal == nil {
				return len(seen) >= total, nil
			}
			return len(ids) == 0 && page > 1, nil
		case !fresh:
			// Past its last page Trakt has been known to repeat itself.
			return false, nil
		}
	}
	return false, nil
}

// Films lists every film someone has watched.
func (c *Client) Films(ctx context.Context, app App, token string) (out []Film, whole bool, err error) {
	whole, err = c.pages(ctx, app, token, "/sync/watched/movies?", 250, func(raw []byte) ([]int64, error) {
		var list []struct {
			At    string `json:"last_watched_at"`
			Movie struct {
				IDs remoteIDs `json:"ids"`
			} `json:"movie"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
		ids := make([]int64, len(list))
		for i, m := range list {
			ids[i] = m.Movie.IDs.Trakt
			out = append(out, Film{m.Movie.IDs.plain(), when(m.At)})
		}
		return ids, nil
	})
	return out, whole, err
}

// Shows lists every series someone has watched, episode by episode. Trakt
// leaves the episodes out unless "progress" is asked for, and then sends at
// most 100 series a page. Hidden seasons and specials are asked for too, so
// that hiding one there does not look like never having watched it; Trakt
// documents those two only for the same list under /users.
func (c *Client) Shows(ctx context.Context, app App, token string) (out []Show, whole bool, err error) {
	whole, err = c.pages(ctx, app, token, "/sync/watched/shows?extended=progress&hidden=true&specials=true&", 100, func(raw []byte) ([]int64, error) {
		var list []struct {
			ResetAt *string `json:"reset_at"`
			Show    struct {
				IDs remoteIDs `json:"ids"`
			} `json:"show"`
			Seasons []struct {
				Number   int `json:"number"`
				Episodes []struct {
					Number int    `json:"number"`
					At     string `json:"last_watched_at"`
				} `json:"episodes"`
			} `json:"seasons"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
		ids := make([]int64, len(list))
		for i, s := range list {
			ids[i] = s.Show.IDs.Trakt
			show := Show{IDs: s.Show.IDs.plain(), Trakt: s.Show.IDs.Trakt}
			for _, season := range s.Seasons {
				for _, e := range season.Episodes {
					show.Episodes = append(show.Episodes, Watched{season.Number, e.Number, when(e.At)})
				}
			}
			// Someone watching a series afresh may be shown only this time round.
			show.Partial = len(show.Episodes) == 0 || s.ResetAt != nil
			out = append(out, show)
		}
		return ids, nil
	})
	return out, whole, err
}

// History lists every viewing Trakt has of one series, whether or not any of
// it is hidden in the person's lists. Unlike the watched list it leaves
// nothing out, so an episode missing from the whole of it is not there.
func (c *Client) History(ctx context.Context, app App, token string, show int64) (out []Watched, whole bool, err error) {
	whole, err = c.pages(ctx, app, token, fmt.Sprintf("/sync/history/shows/%d?", show), 250, func(raw []byte) ([]int64, error) {
		var list []struct {
			ID      int64  `json:"id"`
			At      string `json:"watched_at"`
			Episode *struct {
				Season *int `json:"season"`
				Number *int `json:"number"`
			} `json:"episode"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
		ids := make([]int64, len(list))
		for i, v := range list {
			if v.Episode == nil || v.Episode.Season == nil || v.Episode.Number == nil {
				return nil, errors.New("a viewing of no known episode")
			}
			ids[i] = v.ID
			out = append(out, Watched{*v.Episode.Season, *v.Episode.Number, when(v.At)})
		}
		return ids, nil
	})
	return out, whole, err
}

// Batch is a set of films and episodes to add to, or take off, a history.
type Batch struct {
	Films []Film
	Shows []Show
}

type sentEpisode struct {
	Number    int    `json:"number"`
	WatchedAt string `json:"watched_at,omitempty"`
}
type sentSeason struct {
	Number   int           `json:"number"`
	Episodes []sentEpisode `json:"episodes"`
}
type sentTitle struct {
	IDs       IDs          `json:"ids"`
	WatchedAt string       `json:"watched_at,omitempty"`
	Seasons   []sentSeason `json:"seasons,omitempty"`
}

// body writes a batch the way Trakt wants it. A series, or a season, sent
// with no episodes would mean all of them, so neither is ever sent.
func (b Batch) body(dated bool) map[string][]sentTitle {
	date := func(at int64) string {
		if !dated {
			return ""
		}
		return time.Unix(at, 0).UTC().Format("2006-01-02T15:04:05.000Z")
	}
	out := map[string][]sentTitle{}
	for _, f := range b.Films {
		if !f.IDs.none() {
			out["movies"] = append(out["movies"], sentTitle{IDs: f.IDs, WatchedAt: date(f.At)})
		}
	}
	for _, s := range b.Shows {
		if s.IDs.none() || len(s.Episodes) == 0 {
			continue
		}
		t := sentTitle{IDs: s.IDs}
		at := map[int]int{}
		for _, e := range s.Episodes {
			i, ok := at[e.Season]
			if !ok {
				i = len(t.Seasons)
				at[e.Season] = i
				t.Seasons = append(t.Seasons, sentSeason{Number: e.Season})
			}
			t.Seasons[i].Episodes = append(t.Seasons[i].Episodes, sentEpisode{e.Episode, date(e.At)})
		}
		out["shows"] = append(out["shows"], t)
	}
	return out
}

// Add records viewings, each on the day it happened.
func (c *Client) Add(ctx context.Context, app App, token string, b Batch) error {
	return c.change(ctx, app, token, "/sync/history", b.body(true))
}

// Remove takes every viewing of these titles off the history.
func (c *Client) Remove(ctx context.Context, app App, token string, b Batch) error {
	return c.change(ctx, app, token, "/sync/history/remove", b.body(false))
}

func (c *Client) change(ctx context.Context, app App, token, path string, body map[string][]sentTitle) error {
	if len(body) == 0 {
		return nil
	}
	if _, err := c.call(ctx, "POST", path, app, token, body, nil); err != nil {
		return err
	}
	return pause(ctx, c.Gap)
}
