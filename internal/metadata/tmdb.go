package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/logx"
	"github.com/usersaynoso/marrow/internal/netguard"
)

// Config is the user's metadata settings.
type Config struct {
	TMDBKey  string `json:"tmdb_api_key"`
	TVDBKey  string `json:"tvdb_api_key"`
	Language string `json:"language"` // e.g. en-GB
	Region   string `json:"region"`   // ISO 3166-1, used for release dates
	// ProxyURL is reserved for a hosted metadata proxy. When set it replaces
	// the TMDB base URL and no personal key is needed.
	ProxyURL string `json:"proxy_url"`
}

// ImagePrefix is where Marrow serves proxied artwork.
const ImagePrefix = "/api/v1/img/tmdb/"

// TMDB implements Provider against api.themoviedb.org.
type TMDB struct {
	DB      *db.DB
	HTTP    *http.Client
	BaseURL string // overridable in tests
	TVDBURL string
	config  func() Config

	mu        sync.Mutex
	tokens    float64
	lastFill  time.Time
	tvdbToken string
	tvdbUntil time.Time
}

// NewTMDB builds the provider. config is read on every call so key changes
// apply without a restart.
func NewTMDB(d *db.DB, config func() Config) *TMDB {
	return &TMDB{DB: d, HTTP: netguard.Client(netguard.Public, 20*time.Second), BaseURL: "https://api.themoviedb.org/3", TVDBURL: "https://api4.thetvdb.com/v4", config: config, tokens: 30, lastFill: time.Now()}
}

func (t *TMDB) Configured() bool {
	c := t.config()
	return c.TMDBKey != "" || c.ProxyURL != ""
}

// wait is a token bucket: 30 requests burst, refilled at 4 a second, which
// stays under TMDB's published ceiling.
func (t *TMDB) wait(ctx context.Context) error {
	for {
		t.mu.Lock()
		now := time.Now()
		t.tokens = min(30, t.tokens+now.Sub(t.lastFill).Seconds()*4)
		t.lastFill = now
		if t.tokens >= 1 {
			t.tokens--
			t.mu.Unlock()
			return nil
		}
		t.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (t *TMDB) cacheGet(ctx context.Context, key string) ([]byte, bool) {
	var body []byte
	err := t.DB.QueryRowContext(ctx, `SELECT body FROM metadata_cache WHERE key = ? AND expires_at > ?`, key, db.Now()).Scan(&body)
	return body, err == nil
}

func (t *TMDB) cachePut(ctx context.Context, key string, body []byte, ttl time.Duration) {
	_, _ = t.DB.ExecContext(ctx, `INSERT INTO metadata_cache (key, body, expires_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET body = excluded.body, expires_at = excluded.expires_at`, key, body, time.Now().Add(ttl).Unix())
}

// PurgeCache drops expired entries, or everything when all is set.
func (t *TMDB) PurgeCache(ctx context.Context, all bool) {
	if all {
		_, _ = t.DB.ExecContext(ctx, `DELETE FROM metadata_cache`)
		return
	}
	_, _ = t.DB.ExecContext(ctx, `DELETE FROM metadata_cache WHERE expires_at <= ?`, db.Now())
}

// get fetches a TMDB path with caching, rate limiting and one retry on 429.
func (t *TMDB) get(ctx context.Context, path string, q url.Values, ttl time.Duration, out any) error {
	c := t.config()
	if c.TMDBKey == "" && c.ProxyURL == "" {
		return ErrNoKey
	}
	if q == nil {
		q = url.Values{}
	}
	if c.Language != "" && q.Get("language") == "" {
		q.Set("language", c.Language)
	}
	key := "tmdb:" + path + "?" + q.Encode()
	if body, ok := t.cacheGet(ctx, key); ok {
		return json.Unmarshal(body, out)
	}
	base := t.BaseURL
	if c.ProxyURL != "" {
		base = strings.TrimRight(c.ProxyURL, "/")
	}
	bearer := len(c.TMDBKey) > 40 // v4 read tokens are JWTs; v3 keys are 32 hex
	if c.TMDBKey != "" && !bearer {
		logx.RegisterSecret(c.TMDBKey)
	}
	for attempt := 0; ; attempt++ {
		if err := t.wait(ctx); err != nil {
			return err
		}
		qq := url.Values{}
		for k, v := range q {
			qq[k] = v
		}
		if c.TMDBKey != "" && !bearer {
			qq.Set("api_key", c.TMDBKey)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path+"?"+qq.Encode(), nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		if bearer {
			req.Header.Set("Authorization", "Bearer "+c.TMDBKey)
		}
		resp, err := t.HTTP.Do(req)
		if err != nil {
			return fmt.Errorf("TMDB is unreachable: %s", logx.Redact(err.Error()))
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		switch {
		case resp.StatusCode == http.StatusTooManyRequests && attempt < 2:
			delay := 2 * time.Second
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 && s < 30 {
				delay = time.Duration(s) * time.Second
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
			continue
		case resp.StatusCode == http.StatusUnauthorized:
			return errors.New("TMDB rejected the API key - check it under Settings > Metadata")
		case resp.StatusCode == http.StatusNotFound:
			return ErrNotFound
		case resp.StatusCode >= 300:
			return fmt.Errorf("TMDB answered %d", resp.StatusCode)
		}
		t.cachePut(ctx, key, body, ttl)
		return json.Unmarshal(body, out)
	}
}

// ---- TMDB wire types.

type tmdbItem struct {
	ID               int64   `json:"id"`
	MediaType        string  `json:"media_type"`
	Title            string  `json:"title"`
	Name             string  `json:"name"`
	OriginalTitle    string  `json:"original_title"`
	OriginalName     string  `json:"original_name"`
	OriginalLanguage string  `json:"original_language"`
	Overview         string  `json:"overview"`
	PosterPath       string  `json:"poster_path"`
	BackdropPath     string  `json:"backdrop_path"`
	ReleaseDate      string  `json:"release_date"`
	FirstAirDate     string  `json:"first_air_date"`
	Popularity       float64 `json:"popularity"`
	VoteAverage      float64 `json:"vote_average"`
}

func img(size, path string) string {
	if path == "" {
		return ""
	}
	return ImagePrefix + size + path
}

func yearOf(date string) int {
	if len(date) >= 4 {
		y, _ := strconv.Atoi(date[:4])
		return y
	}
	return 0
}

func (i tmdbItem) summary(mediaType string) Summary {
	if i.MediaType == "movie" || i.MediaType == "tv" {
		mediaType = i.MediaType
	}
	s := Summary{MediaType: mediaType, TMDBID: i.ID, Overview: i.Overview, PosterURL: img("w342", i.PosterPath), BackdropURL: img("w1280", i.BackdropPath), Popularity: i.Popularity, Rating: i.VoteAverage}
	if mediaType == "tv" {
		s.Title, s.OriginalTitle, s.ReleaseDate = i.Name, i.OriginalName, i.FirstAirDate
	} else {
		s.Title, s.OriginalTitle, s.ReleaseDate = i.Title, i.OriginalTitle, i.ReleaseDate
	}
	s.Year = yearOf(s.ReleaseDate)
	return s
}

type tmdbPage struct {
	Results []tmdbItem `json:"results"`
}

func summaries(items []tmdbItem, mediaType string) []Summary {
	out := make([]Summary, 0, len(items))
	for _, i := range items {
		if i.MediaType != "" && i.MediaType != "movie" && i.MediaType != "tv" {
			continue // people
		}
		out = append(out, i.summary(mediaType))
	}
	return out
}

func (t *TMDB) Search(ctx context.Context, mediaType, query string, year int) ([]Summary, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []Summary{}, nil
	}
	// "tt1234567" and "tmdb:603" style lookups.
	if strings.HasPrefix(query, "tt") && len(query) >= 7 && strings.Trim(query[2:], "0123456789") == "" {
		return t.FindExternal(ctx, "imdb_id", query)
	}
	q := url.Values{"query": {query}, "include_adult": {"false"}}
	var page tmdbPage
	switch mediaType {
	case "movie":
		if year > 0 {
			q.Set("year", strconv.Itoa(year))
		}
		if err := t.get(ctx, "/search/movie", q, 24*time.Hour, &page); err != nil {
			return nil, err
		}
	case "tv":
		if year > 0 {
			q.Set("first_air_date_year", strconv.Itoa(year))
		}
		if err := t.get(ctx, "/search/tv", q, 24*time.Hour, &page); err != nil {
			return nil, err
		}
	default:
		if err := t.get(ctx, "/search/multi", q, 24*time.Hour, &page); err != nil {
			return nil, err
		}
	}
	return summaries(page.Results, mediaType), nil
}

func (t *TMDB) FindExternal(ctx context.Context, source, id string) ([]Summary, error) {
	var out struct {
		Movies []tmdbItem `json:"movie_results"`
		TV     []tmdbItem `json:"tv_results"`
	}
	if err := t.get(ctx, "/find/"+url.PathEscape(id), url.Values{"external_source": {source}}, 7*24*time.Hour, &out); err != nil {
		return nil, err
	}
	return append(summaries(out.Movies, "movie"), summaries(out.TV, "tv")...), nil
}

func (t *TMDB) Browse(ctx context.Context, mediaType, list string) ([]Summary, error) {
	if mediaType != "tv" {
		mediaType = "movie"
	}
	var path string
	q := url.Values{}
	switch list {
	case "popular":
		path = "/" + mediaType + "/popular"
	case "upcoming":
		if mediaType == "tv" {
			path = "/tv/on_the_air"
		} else {
			path = "/movie/upcoming"
			if r := t.config().Region; r != "" {
				q.Set("region", r)
			}
		}
	default:
		path = "/trending/" + mediaType + "/week"
	}
	var page tmdbPage
	if err := t.get(ctx, path, q, 6*time.Hour, &page); err != nil {
		return nil, err
	}
	return summaries(page.Results, mediaType), nil
}

func (t *TMDB) List(ctx context.Context, listID string) ([]Summary, error) {
	var out []Summary
	for page := 1; page <= 25; page++ {
		var res struct {
			Items      []tmdbItem `json:"items"`
			TotalPages int        `json:"total_pages"`
		}
		if err := t.get(ctx, "/list/"+url.PathEscape(listID), url.Values{"page": {strconv.Itoa(page)}}, time.Hour, &res); err != nil {
			return nil, err
		}
		out = append(out, summaries(res.Items, "movie")...)
		if len(res.Items) == 0 || page >= res.TotalPages {
			break
		}
	}
	return out, nil
}

func uniq(in []string, skip ...string) []string {
	seen := map[string]bool{}
	for _, s := range skip {
		seen[strings.ToLower(s)] = true
	}
	out := []string{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[strings.ToLower(s)] {
			continue
		}
		seen[strings.ToLower(s)] = true
		out = append(out, s)
	}
	return out
}

func (t *TMDB) Movie(ctx context.Context, id int64) (*Movie, error) {
	var d struct {
		tmdbItem
		IMDBID  string `json:"imdb_id"`
		Runtime int    `json:"runtime"`
		Status  string `json:"status"`
		Genres  []struct {
			Name string `json:"name"`
		} `json:"genres"`
		AlternativeTitles struct {
			Titles []struct {
				Title   string `json:"title"`
				Country string `json:"iso_3166_1"`
			} `json:"titles"`
		} `json:"alternative_titles"`
		ReleaseDates struct {
			Results []struct {
				Country string `json:"iso_3166_1"`
				Dates   []struct {
					Type int    `json:"type"`
					Date string `json:"release_date"`
				} `json:"release_dates"`
			} `json:"results"`
		} `json:"release_dates"`
	}
	if err := t.get(ctx, "/movie/"+strconv.FormatInt(id, 10), url.Values{"append_to_response": {"release_dates,alternative_titles"}}, 12*time.Hour, &d); err != nil {
		return nil, err
	}
	m := &Movie{Summary: d.summary("movie"), IMDBID: d.IMDBID, OriginalLanguage: d.OriginalLanguage, RuntimeSeconds: d.Runtime * 60, Status: d.Status, Genres: []string{}}
	for _, g := range d.Genres {
		m.Genres = append(m.Genres, g.Name)
	}
	var alts []string
	for _, a := range d.AlternativeTitles.Titles {
		switch a.Country {
		case "US", "GB", "CA", "AU", "":
			alts = append(alts, a.Title)
		}
	}
	m.Aliases = uniq(alts, m.Title, m.OriginalTitle)
	// Digital (4) and physical (5) dates: the user's region, then the US,
	// then the earliest anywhere.
	region := t.config().Region
	pick := func(kind int) string {
		byCountry := map[string]string{}
		earliest := ""
		for _, r := range d.ReleaseDates.Results {
			for _, rd := range r.Dates {
				if rd.Type != kind || len(rd.Date) < 10 {
					continue
				}
				day := rd.Date[:10]
				if cur, ok := byCountry[r.Country]; !ok || day < cur {
					byCountry[r.Country] = day
				}
				if earliest == "" || day < earliest {
					earliest = day
				}
			}
		}
		if v := byCountry[region]; v != "" {
			return v
		}
		if v := byCountry["US"]; v != "" {
			return v
		}
		return earliest
	}
	m.DigitalDate, m.PhysicalDate = pick(4), pick(5)
	return m, nil
}

type tmdbEpisode struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Overview      string `json:"overview"`
	AirDate       string `json:"air_date"`
	EpisodeNumber int    `json:"episode_number"`
	SeasonNumber  int    `json:"season_number"`
	Runtime       int    `json:"runtime"`
	Order         int    `json:"order"`
}

func (t *TMDB) Series(ctx context.Context, id int64) (*Series, error) {
	sid := strconv.FormatInt(id, 10)
	var d struct {
		tmdbItem
		Status         string `json:"status"`
		InProduction   bool   `json:"in_production"`
		EpisodeRunTime []int  `json:"episode_run_time"`
		Genres         []struct {
			Name string `json:"name"`
		} `json:"genres"`
		Seasons []struct {
			SeasonNumber int    `json:"season_number"`
			Name         string `json:"name"`
		} `json:"seasons"`
		ExternalIDs struct {
			IMDBID string `json:"imdb_id"`
			TVDBID int64  `json:"tvdb_id"`
		} `json:"external_ids"`
		AlternativeTitles struct {
			Results []struct {
				Title   string `json:"title"`
				Country string `json:"iso_3166_1"`
			} `json:"results"`
		} `json:"alternative_titles"`
		EpisodeGroups struct {
			Results []struct {
				ID   string `json:"id"`
				Type int    `json:"type"`
			} `json:"results"`
		} `json:"episode_groups"`
	}
	if err := t.get(ctx, "/tv/"+sid, url.Values{"append_to_response": {"external_ids,alternative_titles,episode_groups"}}, 12*time.Hour, &d); err != nil {
		return nil, err
	}
	s := &Series{Summary: d.summary("tv"), IMDBID: d.ExternalIDs.IMDBID, TVDBID: d.ExternalIDs.TVDBID, OriginalLanguage: d.OriginalLanguage, Status: "continuing", Genres: []string{}}
	if d.Status == "Ended" || d.Status == "Canceled" {
		s.Status = "ended"
	}
	if len(d.EpisodeRunTime) > 0 {
		s.RuntimeSeconds = d.EpisodeRunTime[0] * 60
	}
	for _, g := range d.Genres {
		s.Genres = append(s.Genres, g.Name)
	}
	var alts []string
	for _, a := range d.AlternativeTitles.Results {
		switch a.Country {
		case "US", "GB", "CA", "AU", "":
			alts = append(alts, a.Title)
		}
	}
	s.Aliases = uniq(alts, s.Title, s.OriginalTitle)

	sort.Slice(d.Seasons, func(i, j int) bool { return d.Seasons[i].SeasonNumber < d.Seasons[j].SeasonNumber })
	byID := map[int64]*Episode{}
	for _, ds := range d.Seasons {
		var sd struct {
			Episodes []tmdbEpisode `json:"episodes"`
		}
		if err := t.get(ctx, "/tv/"+sid+"/season/"+strconv.Itoa(ds.SeasonNumber), nil, 12*time.Hour, &sd); err != nil {
			if errors.Is(err, ErrNotFound) {
				continue
			}
			return nil, err
		}
		season := Season{Number: ds.SeasonNumber, Title: ds.Name, Episodes: make([]Episode, 0, len(sd.Episodes))}
		for _, e := range sd.Episodes {
			rt := e.Runtime * 60
			if rt == 0 {
				rt = s.RuntimeSeconds
			}
			season.Episodes = append(season.Episodes, Episode{TMDBID: e.ID, Season: ds.SeasonNumber, Number: e.EpisodeNumber, Title: e.Name, Overview: e.Overview, AirDate: e.AirDate, RuntimeSeconds: rt})
		}
		s.Seasons = append(s.Seasons, season)
	}
	for si := range s.Seasons {
		for ei := range s.Seasons[si].Episodes {
			e := &s.Seasons[si].Episodes[ei]
			byID[e.TMDBID] = e
		}
	}
	if s.RuntimeSeconds == 0 {
		// No typical runtime published: use the median episode.
		var rts []int
		for _, e := range byID {
			if e.RuntimeSeconds > 0 {
				rts = append(rts, e.RuntimeSeconds)
			}
		}
		if len(rts) > 0 {
			sort.Ints(rts)
			s.RuntimeSeconds = rts[len(rts)/2]
			for _, e := range byID {
				if e.RuntimeSeconds == 0 {
					e.RuntimeSeconds = s.RuntimeSeconds
				}
			}
		}
	}

	// Alternative orderings. TVDB is the authority when a key is set;
	// otherwise TMDB episode groups (type 2 absolute, type 3 DVD).
	usedTVDB := false
	if t.config().TVDBKey != "" && s.TVDBID > 0 {
		if err := t.applyTVDBOrders(ctx, s); err == nil {
			usedTVDB = true
		}
	}
	if !usedTVDB {
		for _, g := range d.EpisodeGroups.Results {
			if g.Type != 2 && g.Type != 3 {
				continue
			}
			var gd struct {
				Groups []struct {
					Order    int           `json:"order"`
					Episodes []tmdbEpisode `json:"episodes"`
				} `json:"groups"`
			}
			if err := t.get(ctx, "/tv/episode_group/"+url.PathEscape(g.ID), nil, 24*time.Hour, &gd); err != nil {
				continue
			}
			sort.Slice(gd.Groups, func(i, j int) bool { return gd.Groups[i].Order < gd.Groups[j].Order })
			abs := 0
			for _, grp := range gd.Groups {
				sort.Slice(grp.Episodes, func(i, j int) bool { return grp.Episodes[i].Order < grp.Episodes[j].Order })
				for _, ge := range grp.Episodes {
					e := byID[ge.ID]
					if e == nil {
						continue
					}
					if g.Type == 3 {
						ds, de := grp.Order, ge.Order+1
						e.DVDSeason, e.DVDEpisode = &ds, &de
					} else if e.Season != 0 {
						abs++
						v := abs
						e.Absolute = &v
					}
				}
			}
		}
	}
	AssignAbsolute(s)
	return s, nil
}

// ---- TVDB v4, used only for DVD and absolute episode orderings.

func (t *TMDB) tvdbLogin(ctx context.Context) (string, error) {
	t.mu.Lock()
	tok, until := t.tvdbToken, t.tvdbUntil
	t.mu.Unlock()
	if tok != "" && time.Now().Before(until) {
		return tok, nil
	}
	key := t.config().TVDBKey
	logx.RegisterSecret(key)
	body, _ := json.Marshal(map[string]string{"apikey": key})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, t.TVDBURL+"/login", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("TVDB rejected the API key (%d)", resp.StatusCode)
	}
	var out struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil || out.Data.Token == "" {
		return "", errors.New("TVDB login returned no token")
	}
	logx.RegisterSecret(out.Data.Token)
	t.mu.Lock()
	t.tvdbToken, t.tvdbUntil = out.Data.Token, time.Now().Add(20*24*time.Hour)
	t.mu.Unlock()
	return out.Data.Token, nil
}

type tvdbEpisode struct {
	ID     int64 `json:"id"`
	Season int   `json:"seasonNumber"`
	Number int   `json:"number"`
}

func (t *TMDB) tvdbEpisodes(ctx context.Context, tvdbID int64, order string) ([]tvdbEpisode, error) {
	key := fmt.Sprintf("tvdb:%d:%s", tvdbID, order)
	var all []tvdbEpisode
	if body, ok := t.cacheGet(ctx, key); ok {
		return all, json.Unmarshal(body, &all)
	}
	tok, err := t.tvdbLogin(ctx)
	if err != nil {
		return nil, err
	}
	for page := 0; page < 40; page++ {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/series/%d/episodes/%s?page=%d", t.TVDBURL, tvdbID, order, page), nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := t.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		var out struct {
			Data struct {
				Episodes []tvdbEpisode `json:"episodes"`
			} `json:"data"`
			Links struct {
				Next *string `json:"next"`
			} `json:"links"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, fmt.Errorf("TVDB answered %d", resp.StatusCode)
		}
		if err != nil {
			return nil, err
		}
		all = append(all, out.Data.Episodes...)
		if out.Links.Next == nil || *out.Links.Next == "" || len(out.Data.Episodes) == 0 {
			break
		}
	}
	if b, err := json.Marshal(all); err == nil {
		t.cachePut(ctx, key, b, 24*time.Hour)
	}
	return all, nil
}

// applyTVDBOrders joins TVDB's aired, DVD and absolute orderings on the TVDB
// episode id and maps them onto the series by aired numbering.
func (t *TMDB) applyTVDBOrders(ctx context.Context, s *Series) error {
	aired, err := t.tvdbEpisodes(ctx, s.TVDBID, "default")
	if err != nil {
		return err
	}
	type se struct{ s, e int }
	idAt := map[se]int64{}
	for _, e := range aired {
		idAt[se{e.Season, e.Number}] = e.ID
	}
	dvd := map[int64]tvdbEpisode{}
	if eps, err := t.tvdbEpisodes(ctx, s.TVDBID, "dvd"); err == nil {
		for _, e := range eps {
			dvd[e.ID] = e
		}
	}
	abs := map[int64]tvdbEpisode{}
	if eps, err := t.tvdbEpisodes(ctx, s.TVDBID, "absolute"); err == nil {
		for _, e := range eps {
			abs[e.ID] = e
		}
	}
	for si := range s.Seasons {
		for ei := range s.Seasons[si].Episodes {
			e := &s.Seasons[si].Episodes[ei]
			id, ok := idAt[se{e.Season, e.Number}]
			if !ok {
				continue
			}
			e.TVDBID = id
			if d, ok := dvd[id]; ok {
				ds, de := d.Season, d.Number
				e.DVDSeason, e.DVDEpisode = &ds, &de
			}
			if a, ok := abs[id]; ok && a.Number > 0 && e.Season != 0 {
				n := a.Number
				e.Absolute = &n
			}
		}
	}
	return nil
}

// Test checks the configured keys and reports what works.
func (t *TMDB) Test(ctx context.Context) map[string]string {
	out := map[string]string{"tmdb": "ok", "tvdb": "not set"}
	var cfg struct {
		Images any `json:"images"`
	}
	// Bypass the cache: a stale success would hide a revoked key.
	_, _ = t.DB.ExecContext(ctx, `DELETE FROM metadata_cache WHERE key LIKE 'tmdb:/configuration?%'`)
	if err := t.get(ctx, "/configuration", nil, time.Minute, &cfg); err != nil {
		out["tmdb"] = err.Error()
	}
	if t.config().TVDBKey != "" {
		t.mu.Lock()
		t.tvdbToken = ""
		t.mu.Unlock()
		if _, err := t.tvdbLogin(ctx); err != nil {
			out["tvdb"] = err.Error()
		} else {
			out["tvdb"] = "ok"
		}
	}
	return out
}
