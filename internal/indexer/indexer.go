// Package indexer searches release indexers: Torznab and Newznab endpoints
// and Cardigann v11 YAML definitions.
package indexer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Protocols.
const (
	Torrent = "torrent"
	Usenet  = "usenet"
)

// Standard Newznab/Torznab category roots.
const (
	CatMovies = 2000
	CatTV     = 5000
)

// Query is one search. An empty Text with no ids is an RSS (latest) query.
type Query struct {
	MediaType string // movie, tv or ""
	Text      string
	Year      int
	Season    *int
	Episode   *int
	IMDBID    string // tt1234567
	TMDBID    int64
	TVDBID    int64
	Limit     int
}

// IsRSS reports whether the query just asks for the latest releases.
func (q Query) IsRSS() bool {
	return q.Text == "" && q.IMDBID == "" && q.TMDBID == 0 && q.TVDBID == 0
}

// Result is one release offered by an indexer.
type Result struct {
	IndexerID   int64     `json:"indexer_id"`
	Indexer     string    `json:"indexer"`
	Priority    int       `json:"priority"`
	Protocol    string    `json:"protocol"`
	Title       string    `json:"title"`
	GUID        string    `json:"guid"`
	DownloadURL string    `json:"download_url"`
	MagnetURL   string    `json:"magnet_url,omitempty"`
	InfoURL     string    `json:"info_url,omitempty"`
	InfoHash    string    `json:"info_hash,omitempty"`
	SizeBytes   int64     `json:"size_bytes"`
	Seeders     *int      `json:"seeders"`
	Leechers    *int      `json:"leechers"`
	Grabs       int       `json:"grabs"`
	Published   time.Time `json:"published"`
	Categories  []int     `json:"categories,omitempty"`
	IMDBID      string    `json:"imdb_id,omitempty"`
	Passworded  bool      `json:"passworded,omitempty"`
	// Freeleech and similar: fraction of the download that counts.
	DownloadFactor *float64 `json:"download_factor,omitempty"`
}

// AgeHours is how long ago the release was published.
func (r *Result) AgeHours(now time.Time) float64 {
	if r.Published.IsZero() {
		return 0
	}
	return now.Sub(r.Published).Hours()
}

// Indexer is anything that can be searched.
type Indexer interface {
	Protocol() string
	Search(ctx context.Context, q Query) ([]Result, error)
	// Test proves the configuration works: reachable, authenticated.
	Test(ctx context.Context) error
	// Download fetches a result's torrent or NZB. Indexers that need a
	// session (Cardigann) must do this themselves; others may use plain HTTP.
	Download(ctx context.Context, link string) (body []byte, redirect string, err error)
}

// Config is an indexer's stored settings.
type Config struct {
	ID              int64
	Name            string
	Kind            string // torznab, newznab, cardigann
	URL             string
	APIKey          string
	Categories      []int
	Priority        int
	DefinitionYAML  string
	Settings        map[string]string // Cardigann user settings
	FlareSolverrURL string
	HTTP            *http.Client // overridable in tests
}

// New builds an indexer from its config.
func New(c Config) (Indexer, error) {
	switch c.Kind {
	case "torznab", "newznab":
		return newNewznab(c)
	case "cardigann":
		return newCardigann(c)
	}
	return nil, fmt.Errorf("unknown indexer kind %q", c.Kind)
}

// ErrAuth means the indexer rejected the credentials.
var ErrAuth = errors.New("the indexer rejected the credentials")

// ErrChallenge means an anti-bot page was served and no solver is set.
var ErrChallenge = errors.New("the indexer is behind an anti-bot challenge - set a FlareSolverr address for it")

// ParseCategories reads "2000, 5000,5040".
func ParseCategories(s string) []int {
	var out []int
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		var n int
		if _, err := fmt.Sscanf(part, "%d", &n); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	return out
}

func looksLikeChallenge(status int, body []byte) bool {
	if status != http.StatusForbidden && status != http.StatusServiceUnavailable {
		return false
	}
	s := strings.ToLower(string(body[:min(len(body), 4096)]))
	return strings.Contains(s, "just a moment") || strings.Contains(s, "cf-browser-verification") || strings.Contains(s, "challenge-platform") || strings.Contains(s, "ddos-guard") || strings.Contains(s, "attention required")
}

var reIMDbID = regexp.MustCompile(`tt\d{7,9}`)
