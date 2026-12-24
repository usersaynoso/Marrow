// Package metadata looks up films and series. v1 talks to TMDB (and TVDB for
// alternative episode orderings) with the user's own keys. Everything goes
// through the Provider interface so a hosted proxy can be slotted in later.
package metadata

import (
	"context"
	"errors"
)

// Attribution must be shown wherever metadata appears (About page).
const Attribution = "This product uses the TMDB API but is not endorsed or certified by TMDB. Episode ordering data may come from TheTVDB."

var (
	// ErrNoKey means no metadata key has been configured yet.
	ErrNoKey = errors.New("no TMDB API key is set - add one under Settings > Metadata")
	// ErrNotFound means the provider does not know the id.
	ErrNotFound = errors.New("not found on the metadata provider")
)

// Summary is a search result or list entry.
type Summary struct {
	MediaType     string  `json:"media_type"` // movie or tv
	TMDBID        int64   `json:"tmdb_id"`
	Title         string  `json:"title"`
	OriginalTitle string  `json:"original_title"`
	Year          int     `json:"year"`
	Overview      string  `json:"overview"`
	PosterURL     string  `json:"poster_url"`
	BackdropURL   string  `json:"backdrop_url"`
	ReleaseDate   string  `json:"release_date"`
	Popularity    float64 `json:"popularity"`
	Rating        float64 `json:"rating"`
}

// Movie is the full record for a film.
type Movie struct {
	Summary
	IMDBID           string   `json:"imdb_id"`
	OriginalLanguage string   `json:"original_language"`
	RuntimeSeconds   int      `json:"runtime_seconds"`
	DigitalDate      string   `json:"digital_date"`
	PhysicalDate     string   `json:"physical_date"`
	Aliases          []string `json:"aliases"`
	Genres           []string `json:"genres"`
	Status           string   `json:"status"`
}

// Series is the full record for a show, seasons and episodes included.
type Series struct {
	Summary
	IMDBID           string   `json:"imdb_id"`
	TVDBID           int64    `json:"tvdb_id"`
	OriginalLanguage string   `json:"original_language"`
	RuntimeSeconds   int      `json:"runtime_seconds"` // typical episode
	Status           string   `json:"status"`          // continuing or ended
	Aliases          []string `json:"aliases"`
	Genres           []string `json:"genres"`
	Seasons          []Season `json:"seasons"`
}

type Season struct {
	Number   int       `json:"number"`
	Title    string    `json:"title"`
	Episodes []Episode `json:"episodes"`
}

// Episode carries aired numbering always, and DVD and absolute numbering
// when the provider has them.
type Episode struct {
	TMDBID         int64  `json:"tmdb_id"`
	TVDBID         int64  `json:"tvdb_id,omitempty"`
	Season         int    `json:"season"`
	Number         int    `json:"number"`
	DVDSeason      *int   `json:"dvd_season,omitempty"`
	DVDEpisode     *int   `json:"dvd_episode,omitempty"`
	Absolute       *int   `json:"absolute,omitempty"`
	Title          string `json:"title"`
	Overview       string `json:"overview"`
	AirDate        string `json:"air_date"`
	RuntimeSeconds int    `json:"runtime_seconds"`
}

// Provider is the metadata seam.
type Provider interface {
	Configured() bool
	Search(ctx context.Context, mediaType, query string, year int) ([]Summary, error)
	Movie(ctx context.Context, tmdbID int64) (*Movie, error)
	Series(ctx context.Context, tmdbID int64) (*Series, error)
	// FindExternal resolves an IMDb ("imdb_id") or TVDB ("tvdb_id") id.
	FindExternal(ctx context.Context, source, id string) ([]Summary, error)
	// Browse returns the first page of a curated list: trending, popular,
	// top_rated or upcoming.
	Browse(ctx context.Context, mediaType, list string) ([]Summary, error)
	// List returns the items of a public TMDB list.
	List(ctx context.Context, listID string) ([]Summary, error)
}

// AssignAbsolute numbers every non-special episode in aired order where the
// provider gave no absolute number.
func AssignAbsolute(s *Series) {
	n := 0
	for si := range s.Seasons {
		if s.Seasons[si].Number == 0 {
			continue
		}
		for ei := range s.Seasons[si].Episodes {
			n++
			e := &s.Seasons[si].Episodes[ei]
			if e.Absolute == nil {
				v := n
				e.Absolute = &v
			} else {
				n = *e.Absolute
			}
		}
	}
}
