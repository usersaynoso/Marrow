// Package lists syncs import lists (IMDb, TMDB, Trakt, Plex Watchlist, RSS)
// into the library, honouring the exclusion list.
package lists

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/library"
	"github.com/usersaynoso/marrow/internal/logx"
	"github.com/usersaynoso/marrow/internal/metadata"
	"github.com/usersaynoso/marrow/internal/netguard"
	"github.com/usersaynoso/marrow/internal/release"
	"github.com/usersaynoso/marrow/internal/secrets"
)

// Kinds of list, with the config each needs.
var Kinds = map[string][]string{
	"imdb":           {"list_id"},                       // ls012345678 or ur12345678 (watchlist)
	"tmdb":           {"source", "list_id"},             // source: list, popular, trending, upcoming
	"trakt":          {"client_id", "username", "list"}, // list: watchlist or a list slug
	"plex_watchlist": {"token"},
	"rss":            {"url"},
}

// Entry is one thing a list wants, identified as well as the source allows.
type Entry struct {
	MediaType string // movie, tv, or "" when the source does not say
	TMDBID    int64
	IMDBID    string
	TVDBID    int64
	Title     string
	Year      int
}

type Service struct {
	DB      *db.DB
	Box     *secrets.Box
	Meta    metadata.Provider
	Library *library.Service
	Log     *slog.Logger
	HTTP    *http.Client
	// Base URLs, overridable in tests.
	IMDbURL, TraktURL, PlexURL string
}

func New(d *db.DB, box *secrets.Box, meta metadata.Provider, lib *library.Service, log *slog.Logger) *Service {
	return &Service{DB: d, Box: box, Meta: meta, Library: lib, Log: log, HTTP: netguard.Client(netguard.Public, 30*time.Second),
		IMDbURL: "https://www.imdb.com", TraktURL: "https://api.trakt.tv", PlexURL: "https://discover.provider.plex.tv"}
}

func (s *Service) fetch(ctx context.Context, rawURL string, hdr map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Marrow)")
	req.Header.Set("Accept-Language", "en-GB,en;q=0.8")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return nil, errors.New(logx.Redact(err.Error()))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("the list source answered %d", resp.StatusCode)
	}
	return body, nil
}

var reIMDb = regexp.MustCompile(`tt\d{7,9}`)

func str(m map[string]any, k string) string {
	v, _ := m[k].(string)
	return strings.TrimSpace(v)
}

// Fetch reads a list's entries from its source.
func (s *Service) Fetch(ctx context.Context, kind string, cfg map[string]any, mediaType string) ([]Entry, error) {
	switch kind {
	case "imdb":
		return s.fetchIMDb(ctx, str(cfg, "list_id"))
	case "tmdb":
		return s.fetchTMDB(ctx, str(cfg, "source"), str(cfg, "list_id"), mediaType)
	case "trakt":
		return s.fetchTrakt(ctx, cfg, mediaType)
	case "plex_watchlist":
		return s.fetchPlex(ctx, str(cfg, "token"), mediaType)
	case "rss":
		return s.fetchRSS(ctx, str(cfg, "url"), mediaType)
	}
	return nil, fmt.Errorf("unknown list kind %q", kind)
}

// fetchIMDb reads a public list or watchlist. IMDb has no public API, so
// this tries the CSV export and falls back to the ids embedded in the page.
func (s *Service) fetchIMDb(ctx context.Context, id string) ([]Entry, error) {
	id = strings.TrimSpace(id)
	if m := regexp.MustCompile(`(ls|ur)\d+`).FindString(id); m != "" {
		id = m
	}
	var page string
	switch {
	case strings.HasPrefix(id, "ls"):
		page = s.IMDbURL + "/list/" + id + "/"
	case strings.HasPrefix(id, "ur"):
		page = s.IMDbURL + "/user/" + id + "/watchlist/"
	default:
		return nil, errors.New("an IMDb list id looks like ls012345678, or ur12345678 for a watchlist")
	}
	var out []Entry
	seen := map[string]bool{}
	add := func(tt string) {
		if !seen[tt] {
			seen[tt] = true
			out = append(out, Entry{IMDBID: tt})
		}
	}
	if body, err := s.fetch(ctx, page+"export", nil); err == nil {
		if recs, err := csv.NewReader(strings.NewReader(string(body))).ReadAll(); err == nil && len(recs) > 1 {
			col := -1
			for i, h := range recs[0] {
				if strings.EqualFold(strings.TrimSpace(h), "Const") {
					col = i
				}
			}
			if col >= 0 {
				for _, rec := range recs[1:] {
					if col < len(rec) && reIMDb.MatchString(rec[col]) {
						add(rec[col])
					}
				}
			}
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	body, err := s.fetch(ctx, page, nil)
	if err != nil {
		return nil, fmt.Errorf("could not read the IMDb list (it must be public): %w", err)
	}
	for _, tt := range reIMDb.FindAllString(string(body), -1) {
		add(tt)
	}
	if len(out) == 0 {
		return nil, errors.New("no titles found on that IMDb list - check that it is public")
	}
	return out, nil
}

func (s *Service) fetchTMDB(ctx context.Context, source, listID, mediaType string) ([]Entry, error) {
	var sums []metadata.Summary
	var err error
	switch source {
	case "popular", "trending", "upcoming":
		sums, err = s.Meta.Browse(ctx, mediaType, source)
	default:
		if listID == "" {
			return nil, errors.New("a TMDB list id is required")
		}
		sums, err = s.Meta.List(ctx, listID)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(sums))
	for _, m := range sums {
		out = append(out, Entry{MediaType: m.MediaType, TMDBID: m.TMDBID, Title: m.Title, Year: m.Year})
	}
	return out, nil
}

func (s *Service) fetchTrakt(ctx context.Context, cfg map[string]any, mediaType string) ([]Entry, error) {
	clientID, user, list := str(cfg, "client_id"), str(cfg, "username"), str(cfg, "list")
	if clientID == "" || user == "" {
		return nil, errors.New("Trakt needs your API client id and a username")
	}
	logx.RegisterSecret(clientID)
	kind := "movies"
	if mediaType == "tv" {
		kind = "shows"
	}
	path := "/users/" + url.PathEscape(user) + "/watchlist/" + kind
	if list != "" && list != "watchlist" {
		path = "/users/" + url.PathEscape(user) + "/lists/" + url.PathEscape(list) + "/items/" + kind
	}
	var out []Entry
	for page := 1; page <= 20; page++ {
		body, err := s.fetch(ctx, fmt.Sprintf("%s%s?page=%d&limit=200", s.TraktURL, path, page), map[string]string{"trakt-api-key": clientID, "trakt-api-version": "2", "Content-Type": "application/json"})
		if err != nil {
			return nil, err
		}
		type ids struct {
			TMDB int64  `json:"tmdb"`
			IMDB string `json:"imdb"`
			TVDB int64  `json:"tvdb"`
		}
		type thing struct {
			Title string `json:"title"`
			Year  int    `json:"year"`
			IDs   ids    `json:"ids"`
		}
		var items []struct {
			Movie *thing `json:"movie"`
			Show  *thing `json:"show"`
		}
		if err := json.Unmarshal(body, &items); err != nil {
			return nil, errors.New("Trakt returned something unexpected")
		}
		for _, it := range items {
			if it.Movie != nil {
				out = append(out, Entry{MediaType: "movie", TMDBID: it.Movie.IDs.TMDB, IMDBID: it.Movie.IDs.IMDB, Title: it.Movie.Title, Year: it.Movie.Year})
			} else if it.Show != nil {
				out = append(out, Entry{MediaType: "tv", TMDBID: it.Show.IDs.TMDB, IMDBID: it.Show.IDs.IMDB, TVDBID: it.Show.IDs.TVDB, Title: it.Show.Title, Year: it.Show.Year})
			}
		}
		if len(items) < 200 {
			break
		}
	}
	return out, nil
}

func (s *Service) fetchPlex(ctx context.Context, token, mediaType string) ([]Entry, error) {
	if token == "" {
		return nil, errors.New("a Plex token is required")
	}
	logx.RegisterSecret(token)
	plexType := "1"
	if mediaType == "tv" {
		plexType = "2"
	}
	var out []Entry
	for start := 0; start < 5000; start += 100 {
		q := url.Values{"includeFields": {"title,type,year,ratingKey"}, "includeElements": {"Guid"}, "sort": {"watchlistedAt:desc"}, "type": {plexType},
			"X-Plex-Container-Start": {strconv.Itoa(start)}, "X-Plex-Container-Size": {"100"}}
		body, err := s.fetch(ctx, s.PlexURL+"/library/sections/watchlist/all?"+q.Encode(), map[string]string{"X-Plex-Token": token, "Accept": "application/json", "X-Plex-Client-Identifier": "marrow"})
		if err != nil {
			return nil, err
		}
		var res struct {
			MediaContainer struct {
				TotalSize int `json:"totalSize"`
				Metadata  []struct {
					Title string `json:"title"`
					Type  string `json:"type"`
					Year  int    `json:"year"`
					Guid  []struct {
						ID string `json:"id"`
					} `json:"Guid"`
				} `json:"Metadata"`
			} `json:"MediaContainer"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			return nil, errors.New("Plex returned something unexpected")
		}
		for _, m := range res.MediaContainer.Metadata {
			e := Entry{Title: m.Title, Year: m.Year, MediaType: "movie"}
			if m.Type == "show" {
				e.MediaType = "tv"
			}
			for _, g := range m.Guid {
				switch {
				case strings.HasPrefix(g.ID, "tmdb://"):
					e.TMDBID, _ = strconv.ParseInt(g.ID[7:], 10, 64)
				case strings.HasPrefix(g.ID, "imdb://"):
					e.IMDBID = g.ID[7:]
				case strings.HasPrefix(g.ID, "tvdb://"):
					e.TVDBID, _ = strconv.ParseInt(g.ID[7:], 10, 64)
				}
			}
			out = append(out, e)
		}
		if len(res.MediaContainer.Metadata) < 100 || start+100 >= res.MediaContainer.TotalSize {
			break
		}
	}
	return out, nil
}

// fetchRSS reads any RSS or Atom feed. An IMDb id in an item wins; failing
// that the item title is parsed like a release name.
func (s *Service) fetchRSS(ctx context.Context, feedURL, mediaType string) ([]Entry, error) {
	if err := netguard.CheckURL(feedURL, netguard.Public); err != nil {
		return nil, err
	}
	body, err := s.fetch(ctx, feedURL, nil)
	if err != nil {
		return nil, err
	}
	var feed struct {
		Items []struct {
			Title       string `xml:"title"`
			Link        string `xml:"link"`
			GUID        string `xml:"guid"`
			Description string `xml:"description"`
		} `xml:"channel>item"`
		Entries []struct {
			Title   string `xml:"title"`
			ID      string `xml:"id"`
			Summary string `xml:"summary"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, errors.New("that URL is not an RSS or Atom feed")
	}
	var out []Entry
	one := func(title, rest string) {
		if tt := reIMDb.FindString(rest); tt != "" {
			out = append(out, Entry{IMDBID: tt, MediaType: mediaType})
			return
		}
		r := release.Parse(title)
		if r.Title == "" {
			return
		}
		mt := mediaType
		if mt == "" {
			mt = "movie"
			if r.IsTV() {
				mt = "tv"
			}
		}
		out = append(out, Entry{MediaType: mt, Title: r.Title, Year: r.Year})
	}
	for _, it := range feed.Items {
		one(it.Title, it.Link+" "+it.GUID+" "+it.Description)
	}
	for _, it := range feed.Entries {
		one(it.Title, it.ID+" "+it.Summary)
	}
	return out, nil
}

// Resolve pins an entry to a TMDB id and media type.
func (s *Service) Resolve(ctx context.Context, e Entry, want string) (string, int64, bool) {
	if e.TMDBID > 0 && e.MediaType != "" {
		return e.MediaType, e.TMDBID, true
	}
	pick := func(sums []metadata.Summary) (string, int64, bool) {
		for _, m := range sums {
			if want == "" || m.MediaType == want {
				return m.MediaType, m.TMDBID, true
			}
		}
		return "", 0, false
	}
	if e.IMDBID != "" {
		if sums, err := s.Meta.FindExternal(ctx, "imdb_id", e.IMDBID); err == nil {
			if mt, id, ok := pick(sums); ok {
				return mt, id, true
			}
		}
	}
	if e.TVDBID > 0 {
		if sums, err := s.Meta.FindExternal(ctx, "tvdb_id", strconv.FormatInt(e.TVDBID, 10)); err == nil {
			if mt, id, ok := pick(sums); ok {
				return mt, id, true
			}
		}
	}
	if e.Title != "" {
		mt := e.MediaType
		if mt == "" {
			mt = want
		}
		if sums, err := s.Meta.Search(ctx, mt, e.Title, e.Year); err == nil {
			for _, m := range sums {
				if release.TitleMatches(e.Title, m.Title, m.OriginalTitle) && (e.Year == 0 || m.Year == 0 || abs(e.Year-m.Year) <= 1) && (want == "" || m.MediaType == want) {
					return m.MediaType, m.TMDBID, true
				}
			}
		}
	}
	return "", 0, false
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// Result summarises one sync.
type Result struct {
	Seen      int    `json:"seen"`
	Added     int    `json:"added"`
	Existing  int    `json:"existing"`
	Excluded  int    `json:"excluded"`
	Unmatched int    `json:"unmatched"`
	Error     string `json:"error,omitempty"`
}

// Sync pulls one list and adds what is new.
func (s *Service) Sync(ctx context.Context, listID int64) (Result, error) {
	var res Result
	row, found, err := s.DB.Row(ctx, `SELECT * FROM import_lists WHERE id = ?`, listID)
	if err != nil {
		return res, err
	}
	if !found {
		return res, errors.New("list not found")
	}
	cfg := map[string]any{}
	if enc, _ := row["config_enc"].(string); enc != "" {
		_ = s.Box.DecryptJSON(enc, &cfg)
	}
	kind, _ := row["kind"].(string)
	mediaType, _ := row["media_type"].(string)
	finish := func(err error) (Result, error) {
		msg := ""
		if err != nil {
			msg = err.Error()
			res.Error = msg
		}
		_, _ = s.DB.ExecContext(ctx, `UPDATE import_lists SET last_sync_at = ?, last_error = ?, last_added = ?, last_seen = ? WHERE id = ?`, db.Now(), msg, res.Added, res.Seen, listID)
		return res, err
	}
	entries, err := s.Fetch(ctx, kind, cfg, mediaType)
	if err != nil {
		return finish(err)
	}
	res.Seen = len(entries)
	ptr := func(v any) *int64 {
		if n, ok := v.(int64); ok && n > 0 {
			return &n
		}
		return nil
	}
	searchOnAdd := row["search_on_add"] == int64(1)
	rootPath, _ := row["root_path"].(string)
	mode, _ := row["monitor_mode"].(string)
	for _, e := range entries {
		if ctx.Err() != nil {
			return finish(ctx.Err())
		}
		mt, tmdbID, ok := s.Resolve(ctx, e, mediaType)
		if !ok {
			res.Unmatched++
			continue
		}
		_, created, err := s.Library.Add(ctx, library.AddOptions{MediaType: mt, TMDBID: tmdbID, PresetID: ptr(row["preset_id"]), StorageBackendID: ptr(row["storage_backend_id"]), RootPath: rootPath, MonitorMode: mode, SearchOnAdd: &searchOnAdd, ImportListID: listID})
		switch {
		case errors.Is(err, library.ErrExcluded):
			res.Excluded++
		case err != nil:
			s.Log.Warn("list item could not be added", "list", row["name"], "title", e.Title, "err", err)
			res.Unmatched++
		case created:
			res.Added++
		default:
			res.Existing++
		}
	}
	return finish(nil)
}

// SyncDue syncs every enabled list whose interval has elapsed.
func (s *Service) SyncDue(ctx context.Context) {
	rows, err := s.DB.Rows(ctx, `SELECT id, name FROM import_lists WHERE enabled = 1 AND (last_sync_at IS NULL OR last_sync_at + interval_minutes * 60 <= ?)`, db.Now())
	if err != nil {
		return
	}
	for _, r := range rows {
		if ctx.Err() != nil {
			return
		}
		res, err := s.Sync(ctx, r["id"].(int64))
		if err != nil {
			s.Log.Warn("import list sync failed", "list", r["name"], "err", err)
		} else if res.Added > 0 {
			s.Log.Info("import list synced", "list", r["name"], "added", res.Added, "seen", res.Seen)
		}
	}
}
