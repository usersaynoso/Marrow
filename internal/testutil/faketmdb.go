// Package testutil holds fakes shared by tests.
package testutil

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// FakeTMDB is a tiny TMDB v3 lookalike with one film and one series.
type FakeTMDB struct {
	*httptest.Server
	Hits atomic.Int64
}

const (
	MatrixID      = 603
	BreakingBadID = 1396
	FutureFilmID  = 9001
)

// NewFakeTMDB starts the fake. The series has a specials season, a complete
// first season of three episodes and a second season whose last episode has
// not aired yet.
func NewFakeTMDB(t *testing.T) *FakeTMDB {
	f := &FakeTMDB{}
	future := time.Now().AddDate(0, 2, 0).Format("2006-01-02")
	movie := map[string]any{"id": MatrixID, "title": "The Matrix", "original_title": "The Matrix", "original_language": "en", "overview": "A hacker learns the truth.", "poster_path": "/matrix.jpg", "backdrop_path": "/matrixbg.jpg", "release_date": "1999-03-31", "runtime": 136, "imdb_id": "tt0133093", "status": "Released",
		"genres":             []map[string]any{{"name": "Action"}, {"name": "Science Fiction"}},
		"alternative_titles": map[string]any{"titles": []map[string]any{{"title": "Matrix", "iso_3166_1": "US"}, {"title": "Die Matrix", "iso_3166_1": "DE"}}},
		"release_dates": map[string]any{"results": []map[string]any{
			{"iso_3166_1": "US", "release_dates": []map[string]any{{"type": 3, "release_date": "1999-03-31T00:00:00.000Z"}, {"type": 5, "release_date": "1999-09-21T00:00:00.000Z"}}},
			{"iso_3166_1": "GB", "release_dates": []map[string]any{{"type": 4, "release_date": "1999-11-01T00:00:00.000Z"}}},
		}}}
	futureFilm := map[string]any{"id": FutureFilmID, "title": "Not Out Yet", "original_title": "Not Out Yet", "original_language": "en", "release_date": future, "runtime": 100, "imdb_id": "tt9999999"}
	show := map[string]any{"id": BreakingBadID, "name": "Breaking Bad", "original_name": "Breaking Bad", "original_language": "en", "overview": "A teacher breaks bad.", "poster_path": "/bb.jpg", "first_air_date": "2008-01-20", "status": "Returning Series", "episode_run_time": []int{47},
		"seasons":            []map[string]any{{"season_number": 0, "name": "Specials"}, {"season_number": 1, "name": "Season 1"}, {"season_number": 2, "name": "Season 2"}},
		"external_ids":       map[string]any{"imdb_id": "tt0903747", "tvdb_id": 81189},
		"alternative_titles": map[string]any{"results": []map[string]any{{"title": "BrBa", "iso_3166_1": "US"}}},
		"episode_groups":     map[string]any{"results": []map[string]any{{"id": "dvdgroup", "type": 3}}}}
	ep := func(id, season, num int, air string) map[string]any {
		return map[string]any{"id": id, "name": fmt.Sprintf("Episode %d", num), "season_number": season, "episode_number": num, "air_date": air, "runtime": 47}
	}
	seasons := map[string][]map[string]any{
		"0": {ep(100, 0, 1, "2009-02-17")},
		"1": {ep(101, 1, 1, "2008-01-20"), ep(102, 1, 2, "2008-01-27"), ep(103, 1, 3, "2008-02-10")},
		"2": {ep(201, 2, 1, "2009-03-08"), ep(202, 2, 2, future)},
	}
	// A DVD ordering that swaps the first two episodes of season 1.
	dvd := map[string]any{"groups": []map[string]any{{"order": 1, "episodes": []map[string]any{{"id": 102, "order": 0}, {"id": 101, "order": 1}, {"id": 103, "order": 2}}}}}

	asResult := func(m map[string]any, mediaType string) map[string]any {
		out := map[string]any{"media_type": mediaType}
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	mux := http.NewServeMux()
	send := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.Hits.Add(1)
		if r.URL.Query().Get("api_key") != "testkey" && r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		p := r.URL.Path
		q := strings.ToLower(r.URL.Query().Get("query"))
		switch {
		case p == "/configuration":
			send(w, map[string]any{"images": map[string]any{}})
		case p == "/search/movie", p == "/search/tv", p == "/search/multi":
			res := []map[string]any{}
			if p != "/search/tv" && strings.Contains("the matrix", q) {
				res = append(res, asResult(movie, "movie"))
			}
			if p != "/search/tv" && strings.Contains("not out yet", q) {
				res = append(res, asResult(futureFilm, "movie"))
			}
			if p != "/search/movie" && strings.Contains("breaking bad", q) {
				res = append(res, asResult(show, "tv"))
			}
			send(w, map[string]any{"results": res})
		case p == fmt.Sprintf("/movie/%d", MatrixID):
			send(w, movie)
		case p == fmt.Sprintf("/movie/%d", FutureFilmID):
			send(w, futureFilm)
		case p == fmt.Sprintf("/tv/%d", BreakingBadID):
			send(w, show)
		case strings.HasPrefix(p, fmt.Sprintf("/tv/%d/season/", BreakingBadID)):
			eps, ok := seasons[strings.TrimPrefix(p, fmt.Sprintf("/tv/%d/season/", BreakingBadID))]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			send(w, map[string]any{"episodes": eps})
		case p == "/tv/episode_group/dvdgroup":
			send(w, dvd)
		case strings.HasPrefix(p, "/find/"):
			switch strings.TrimPrefix(p, "/find/") {
			case "tt0133093":
				send(w, map[string]any{"movie_results": []any{movie}, "tv_results": []any{}})
			case "tt0903747", "81189":
				send(w, map[string]any{"movie_results": []any{}, "tv_results": []any{show}})
			default:
				send(w, map[string]any{"movie_results": []any{}, "tv_results": []any{}})
			}
		case p == "/list/42":
			send(w, map[string]any{"items": []any{asResult(movie, "movie"), asResult(futureFilm, "movie")}, "total_pages": 1})
		case p == "/genre/movie/list":
			send(w, map[string]any{"genres": []map[string]any{{"id": 878, "name": "Science Fiction"}, {"id": 28, "name": "Action"}}})
		case p == "/movie/top_rated":
			// Two pages, one film on each.
			if r.URL.Query().Get("page") == "2" {
				send(w, map[string]any{"results": []any{futureFilm}, "page": 2, "total_pages": 2})
				return
			}
			send(w, map[string]any{"results": []any{movie}, "page": 1, "total_pages": 2})
		case p == "/discover/movie" && r.URL.Query().Get("with_genres") == "28":
			send(w, map[string]any{"results": []any{movie}, "page": 1, "total_pages": 9999})
		case strings.HasPrefix(p, "/trending/"), strings.HasSuffix(p, "/popular"), strings.HasSuffix(p, "/upcoming"):
			send(w, map[string]any{"results": []any{movie}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}
