package metadata

import (
	"context"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"time"
)

// BrowseLists are the lists BrowsePage knows. "genre" also needs a genre id.
var BrowseLists = []string{"trending", "popular", "top_rated", "upcoming", "genre"}

// MaxBrowsePage is the last page TMDB will serve of any list.
const MaxBrowsePage = 500

// Page is one page of a list.
type Page struct {
	Results    []Summary
	Page       int
	TotalPages int
}

// Genre is one of TMDB's genres. Films and series have different sets.
type Genre struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Browse returns the first page of a list, trending when it is not known.
func (t *TMDB) Browse(ctx context.Context, mediaType, list string) ([]Summary, error) {
	if !slices.Contains(BrowseLists, list) || list == "genre" {
		list = "trending"
	}
	p, err := t.BrowsePage(ctx, mediaType, list, 0, 1)
	if err != nil {
		return nil, err
	}
	return p.Results, nil
}

// BrowsePage returns one page, counted from 1, of a list.
func (t *TMDB) BrowsePage(ctx context.Context, mediaType, list string, genre int64, page int) (*Page, error) {
	if mediaType != "tv" {
		mediaType = "movie"
	}
	page = min(max(page, 1), MaxBrowsePage)
	q := url.Values{}
	if page > 1 {
		q.Set("page", strconv.Itoa(page))
	}
	var path string
	switch list {
	case "popular", "top_rated":
		path = "/" + mediaType + "/" + list
	case "upcoming":
		if mediaType == "tv" {
			path = "/tv/on_the_air"
		} else {
			path = "/movie/upcoming"
			if r := t.config().Region; r != "" {
				q.Set("region", r)
			}
		}
	case "genre":
		path = "/discover/" + mediaType
		q.Set("with_genres", strconv.FormatInt(genre, 10))
		q.Set("sort_by", "popularity.desc")
		q.Set("include_adult", "false")
	default:
		path = "/trending/" + mediaType + "/week"
	}
	var res struct {
		tmdbPage
		TotalPages int `json:"total_pages"`
	}
	if err := t.get(ctx, path, q, 6*time.Hour, &res); err != nil {
		return nil, err
	}
	return &Page{Results: summaries(res.Results, mediaType), Page: page, TotalPages: min(max(res.TotalPages, page), MaxBrowsePage)}, nil
}

// Genres lists the genres for films or series, by name.
func (t *TMDB) Genres(ctx context.Context, mediaType string) ([]Genre, error) {
	if mediaType != "tv" {
		mediaType = "movie"
	}
	var res struct {
		Genres []Genre `json:"genres"`
	}
	if err := t.get(ctx, "/genre/"+mediaType+"/list", nil, 7*24*time.Hour, &res); err != nil {
		return nil, err
	}
	out := append([]Genre{}, res.Genres...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
