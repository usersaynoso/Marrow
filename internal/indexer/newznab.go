package indexer

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/logx"
	"github.com/usersaynoso/marrow/internal/netguard"
)

// newznab speaks the Newznab API and its Torznab dialect. The two differ
// only in what an item carries (an NZB, or a torrent with swarm numbers).
type newznab struct {
	cfg     Config
	torrent bool
	http    *http.Client
	caps    *capabilities
}

type capabilities struct {
	tvIDs    map[string]bool // supported params on tvsearch: q, season, ep, tvdbid, imdbid, tmdbid
	movieIDs map[string]bool // on movie search: q, imdbid, tmdbid
	tv       bool
	movie    bool
}

func newNewznab(c Config) (*newznab, error) {
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("the indexer address must be a full http:// or https:// URL")
	}
	n := &newznab{cfg: c, torrent: c.Kind == "torznab", http: c.HTTP}
	if n.http == nil {
		// Indexers are often on the LAN (Prowlarr, Jackett, NZBHydra).
		n.http = netguard.Client(netguard.LAN, 45*time.Second)
	}
	if c.APIKey != "" {
		logx.RegisterSecret(c.APIKey)
	}
	return n, nil
}

func (n *newznab) Protocol() string {
	if n.torrent {
		return Torrent
	}
	return Usenet
}

// endpoint is the API URL: the configured address, with /api appended when
// the user gave only a site root.
func (n *newznab) endpoint() string {
	base := strings.TrimRight(n.cfg.URL, "/")
	if strings.HasSuffix(base, "/api") || strings.Contains(base, "/api/") || strings.Contains(base, "/torznab") || strings.Contains(base, "/newznab") {
		return base
	}
	return base + "/api"
}

func (n *newznab) get(ctx context.Context, params url.Values) ([]byte, error) {
	if n.cfg.APIKey != "" {
		params.Set("apikey", n.cfg.APIKey)
	}
	ep := n.endpoint()
	sep := "?"
	if strings.Contains(ep, "?") {
		sep = "&"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep+sep+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Marrow/1.0")
	resp, err := n.http.Do(req)
	if err != nil {
		return nil, errors.New(logx.Redact(err.Error()))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		if looksLikeChallenge(resp.StatusCode, body) {
			return nil, ErrChallenge
		}
		return nil, ErrAuth
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, &RateLimited{RetryAfter: retryAfter(resp)}
	case resp.StatusCode >= 300:
		return nil, fmt.Errorf("the indexer answered %d", resp.StatusCode)
	}
	// Errors arrive as 200 with an <error> document.
	var e struct {
		XMLName     xml.Name `xml:"error"`
		Code        string   `xml:"code,attr"`
		Description string   `xml:"description,attr"`
	}
	if bytes.Contains(body[:min(len(body), 512)], []byte("<error")) && xml.Unmarshal(body, &e) == nil && e.Code != "" {
		code, _ := strconv.Atoi(e.Code)
		switch {
		case code >= 100 && code <= 199:
			return nil, fmt.Errorf("%w: %s", ErrAuth, e.Description)
		case code == 500 || code == 501 || code == 429:
			return nil, &RateLimited{RetryAfter: time.Hour, Reason: e.Description}
		}
		return nil, fmt.Errorf("indexer error %s: %s", e.Code, e.Description)
	}
	return body, nil
}

// RateLimited is returned when the indexer asks Marrow to slow down.
type RateLimited struct {
	RetryAfter time.Duration
	Reason     string
}

func (r *RateLimited) Error() string {
	if r.Reason != "" {
		return "rate limited by the indexer: " + r.Reason
	}
	return "rate limited by the indexer"
}

func retryAfter(resp *http.Response) time.Duration {
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 {
		return time.Duration(min(s, 6*3600)) * time.Second
	}
	return 15 * time.Minute
}

func (n *newznab) loadCaps(ctx context.Context) (*capabilities, error) {
	if n.caps != nil {
		return n.caps, nil
	}
	body, err := n.get(ctx, url.Values{"t": {"caps"}})
	if err != nil {
		return nil, err
	}
	var doc struct {
		Searching struct {
			TV struct {
				Available string `xml:"available,attr"`
				Params    string `xml:"supportedParams,attr"`
			} `xml:"tv-search"`
			Movie struct {
				Available string `xml:"available,attr"`
				Params    string `xml:"supportedParams,attr"`
			} `xml:"movie-search"`
		} `xml:"searching"`
	}
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, errors.New("that address did not answer like a Newznab or Torznab API")
	}
	set := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, p := range strings.Split(s, ",") {
			if p = strings.TrimSpace(p); p != "" {
				m[p] = true
			}
		}
		return m
	}
	c := &capabilities{tv: doc.Searching.TV.Available == "yes", movie: doc.Searching.Movie.Available == "yes", tvIDs: set(doc.Searching.TV.Params), movieIDs: set(doc.Searching.Movie.Params)}
	n.caps = c
	return c, nil
}

func (n *newznab) Test(ctx context.Context) error {
	n.caps = nil
	if _, err := n.loadCaps(ctx); err != nil {
		return err
	}
	// Caps are often public: a real query proves the key.
	_, err := n.get(ctx, url.Values{"t": {"search"}, "limit": {"1"}})
	return err
}

func (n *newznab) Search(ctx context.Context, q Query) ([]Result, error) {
	caps, err := n.loadCaps(ctx)
	if err != nil {
		// Some minimal implementations have no caps: carry on with plain
		// text search rather than refusing to work.
		var rl *RateLimited
		if errors.Is(err, ErrAuth) || errors.As(err, &rl) || errors.Is(err, ErrChallenge) {
			return nil, err
		}
		caps = &capabilities{tvIDs: map[string]bool{}, movieIDs: map[string]bool{}}
	}
	p := url.Values{"extended": {"1"}}
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	p.Set("limit", strconv.Itoa(limit))
	cats := n.cfg.Categories
	if len(cats) == 0 {
		switch q.MediaType {
		case "movie":
			cats = []int{CatMovies}
		case "tv":
			cats = []int{CatTV}
		default:
			cats = []int{CatMovies, CatTV}
		}
	} else if q.MediaType != "" {
		// Keep only the configured categories for this media type.
		root := CatMovies
		if q.MediaType == "tv" {
			root = CatTV
		}
		var keep []int
		for _, c := range cats {
			if c/1000*1000 == root || c >= 100000 {
				keep = append(keep, c)
			}
		}
		if len(keep) > 0 {
			cats = keep
		}
	}
	strs := make([]string, len(cats))
	for i, c := range cats {
		strs[i] = strconv.Itoa(c)
	}
	p.Set("cat", strings.Join(strs, ","))

	text := q.Text
	switch {
	case q.IsRSS():
		p.Set("t", "search")
	case q.MediaType == "tv" && caps.tv:
		p.Set("t", "tvsearch")
		switch {
		case q.TVDBID > 0 && caps.tvIDs["tvdbid"]:
			p.Set("tvdbid", strconv.FormatInt(q.TVDBID, 10))
			text = ""
		case q.IMDBID != "" && caps.tvIDs["imdbid"]:
			p.Set("imdbid", strings.TrimPrefix(q.IMDBID, "tt"))
			text = ""
		case q.TMDBID > 0 && caps.tvIDs["tmdbid"]:
			p.Set("tmdbid", strconv.FormatInt(q.TMDBID, 10))
			text = ""
		}
		if q.Season != nil {
			p.Set("season", strconv.Itoa(*q.Season))
			if q.Episode != nil {
				p.Set("ep", strconv.Itoa(*q.Episode))
			}
		}
	case q.MediaType == "movie" && caps.movie:
		p.Set("t", "movie")
		switch {
		case q.IMDBID != "" && caps.movieIDs["imdbid"]:
			p.Set("imdbid", strings.TrimPrefix(q.IMDBID, "tt"))
			text = ""
		case q.TMDBID > 0 && caps.movieIDs["tmdbid"]:
			p.Set("tmdbid", strconv.FormatInt(q.TMDBID, 10))
			text = ""
		}
	default:
		p.Set("t", "search")
		// Plain text search: fold season and episode into the words.
		if q.Season != nil {
			if q.Episode != nil {
				text = fmt.Sprintf("%s S%02dE%02d", text, *q.Season, *q.Episode)
			} else {
				text = fmt.Sprintf("%s S%02d", text, *q.Season)
			}
		} else if q.MediaType == "movie" && q.Year > 0 {
			text = fmt.Sprintf("%s %d", text, q.Year)
		}
	}
	if text != "" {
		p.Set("q", strings.TrimSpace(text))
	}
	body, err := n.get(ctx, p)
	if err != nil {
		return nil, err
	}
	return n.parse(body)
}

type nzItem struct {
	Title     string `xml:"title"`
	GUID      string `xml:"guid"`
	Link      string `xml:"link"`
	Comments  string `xml:"comments"`
	PubDate   string `xml:"pubDate"`
	Size      int64  `xml:"size"`
	Enclosure struct {
		URL    string `xml:"url,attr"`
		Length int64  `xml:"length,attr"`
		Type   string `xml:"type,attr"`
	} `xml:"enclosure"`
	Attrs []struct {
		Name  string `xml:"name,attr"`
		Value string `xml:"value,attr"`
	} `xml:"attr"`
}

var dateLayouts = []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST", time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"}

func parseDate(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, l := range dateLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func (n *newznab) parse(body []byte) ([]Result, error) {
	var doc struct {
		Items []nzItem `xml:"channel>item"`
	}
	if err := xml.Unmarshal(body, &doc); err != nil {
		return nil, errors.New("the indexer returned something that is not a results feed")
	}
	out := make([]Result, 0, len(doc.Items))
	for _, it := range doc.Items {
		r := Result{IndexerID: n.cfg.ID, Indexer: n.cfg.Name, Priority: n.cfg.Priority, Protocol: n.Protocol(), Title: strings.TrimSpace(it.Title), GUID: strings.TrimSpace(it.GUID), InfoURL: it.Comments, Published: parseDate(it.PubDate)}
		r.DownloadURL = it.Enclosure.URL
		if r.DownloadURL == "" {
			r.DownloadURL = it.Link
		}
		r.SizeBytes = it.Size
		if r.SizeBytes == 0 {
			r.SizeBytes = it.Enclosure.Length
		}
		for _, a := range it.Attrs {
			v := strings.TrimSpace(a.Value)
			switch strings.ToLower(a.Name) {
			case "size":
				if s, err := strconv.ParseInt(v, 10, 64); err == nil && s > 0 {
					r.SizeBytes = s
				}
			case "seeders":
				if s, err := strconv.Atoi(v); err == nil {
					r.Seeders = &s
				}
			case "peers":
				// Torznab "peers" is seeders plus leechers.
				if p, err := strconv.Atoi(v); err == nil {
					r.Leechers = &p
				}
			case "leechers":
				if l, err := strconv.Atoi(v); err == nil {
					r.Leechers = &l
				}
			case "grabs":
				r.Grabs, _ = strconv.Atoi(v)
			case "infohash":
				r.InfoHash = strings.ToLower(v)
			case "magneturl":
				r.MagnetURL = v
			case "category":
				if c, err := strconv.Atoi(v); err == nil {
					r.Categories = append(r.Categories, c)
				}
			case "imdb", "imdbid":
				if v != "" && v != "0" {
					r.IMDBID = "tt" + strings.TrimPrefix(v, "tt")
				}
			case "password":
				r.Passworded = v != "" && v != "0" && !strings.EqualFold(v, "false")
			case "usenetdate":
				if t := parseDate(v); !t.IsZero() {
					r.Published = t
				}
			case "downloadvolumefactor":
				if f, err := strconv.ParseFloat(v, 64); err == nil {
					r.DownloadFactor = &f
				}
			}
		}
		// "peers" came in as leechers-inclusive: make it leechers proper.
		hasPeers := false
		for _, a := range it.Attrs {
			if strings.EqualFold(a.Name, "peers") {
				hasPeers = true
			}
			if strings.EqualFold(a.Name, "leechers") {
				hasPeers = false
				break
			}
		}
		if hasPeers && r.Leechers != nil && r.Seeders != nil {
			l := max(0, *r.Leechers-*r.Seeders)
			r.Leechers = &l
		}
		if strings.HasPrefix(r.DownloadURL, "magnet:") {
			r.MagnetURL, r.DownloadURL = r.DownloadURL, ""
		}
		if r.GUID == "" {
			r.GUID = r.DownloadURL + r.MagnetURL
		}
		if r.Title == "" || (r.DownloadURL == "" && r.MagnetURL == "") {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

func (n *newznab) Download(ctx context.Context, link string) ([]byte, string, error) {
	return fetchRelease(ctx, n.http, link, nil)
}

// fetchRelease downloads a .torrent or .nzb. A redirect to a magnet link is
// returned rather than followed.
func fetchRelease(ctx context.Context, client *http.Client, link string, hdr http.Header) ([]byte, string, error) {
	if strings.HasPrefix(link, "magnet:") {
		return nil, link, nil
	}
	c := *client
	var magnet string
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme == "magnet" {
			magnet = req.URL.String()
			return http.ErrUseLastResponse
		}
		if len(via) >= 8 {
			return errors.New("too many redirects")
		}
		if client.CheckRedirect != nil {
			return client.CheckRedirect(req, via)
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Marrow/1.0")
	for k, v := range hdr {
		req.Header[k] = v
	}
	resp, err := c.Do(req)
	if err != nil {
		if magnet != "" {
			return nil, magnet, nil
		}
		return nil, "", errors.New(logx.Redact(err.Error()))
	}
	defer resp.Body.Close()
	if loc := resp.Header.Get("Location"); strings.HasPrefix(loc, "magnet:") {
		return nil, loc, nil
	}
	if magnet != "" {
		return nil, magnet, nil
	}
	if resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("the indexer answered %d for the download", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, "", err
	}
	if len(body) == 0 {
		return nil, "", errors.New("the indexer sent an empty file")
	}
	return body, "", nil
}
