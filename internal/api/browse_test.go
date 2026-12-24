package api

import (
	"net/http"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/testutil"
)

func TestBrowsingDiscover(t *testing.T) {
	e := newEnv(t)
	e.setup()
	if r := e.do("GET", "/api/v1/metadata/browse", nil, nil); r.code != http.StatusPreconditionFailed {
		t.Fatalf("browse without a key: %d %s", r.code, r.body)
	}
	f := e.withTMDB()
	type page struct {
		Results []struct {
			TMDBID    int64  `json:"tmdb_id"`
			LibraryID *int64 `json:"library_id"`
		} `json:"results"`
		Page       int `json:"page"`
		TotalPages int `json:"total_pages"`
	}
	get := func(q string) page {
		t.Helper()
		var p page
		r := e.do("GET", "/api/v1/metadata/browse?"+q, nil, nil)
		if r.code != 200 {
			t.Fatalf("browse?%s: %d %s", q, r.code, r.body)
		}
		r.json(t, &p)
		return p
	}
	for _, list := range []string{"", "trending", "popular", "upcoming"} {
		if p := get("type=movie&list=" + list); len(p.Results) != 1 || p.Page != 1 || p.TotalPages != 1 {
			t.Errorf("%q: %+v", list, p)
		}
	}
	if r := e.do("POST", "/api/v1/library", map[string]any{"media_type": "movie", "tmdb_id": testutil.MatrixID, "search_on_add": false}, nil); r.code != 200 {
		t.Fatalf("add: %d %s", r.code, r.body)
	}
	one, two := get("list=top_rated"), get("list=top_rated&page=2")
	if one.TotalPages != 2 || one.Results[0].TMDBID != testutil.MatrixID || one.Results[0].LibraryID == nil {
		t.Errorf("page 1: %+v", one)
	}
	if two.Page != 2 || two.Results[0].TMDBID != testutil.FutureFilmID || two.Results[0].LibraryID != nil {
		t.Errorf("page 2: %+v", two)
	}
	// TMDB counts more pages than it serves.
	if p := get("list=genre&genre=28"); len(p.Results) != 1 || p.TotalPages != 500 {
		t.Errorf("genre: %+v", p)
	}
	// Hiding what is known reads on past it to find something new.
	if p := get("list=top_rated&hide_known=1"); len(p.Results) != 1 || p.Results[0].TMDBID != testutil.FutureFilmID || p.Page != 2 || p.TotalPages != 2 {
		t.Errorf("hiding what is here: %+v", p)
	}
	// It gives up after a few pages instead of reading a long list to its end.
	e.do("GET", "/api/v1/metadata/browse?list=genre&genre=28", nil, nil)
	before := f.Hits.Load()
	if p := get("list=genre&genre=28&hide_known=1"); len(p.Results) != 0 || p.Page != browseMost || f.Hits.Load()-before != browseMost-1 {
		t.Errorf("a list with nothing new: %+v after %d more reads", p, f.Hits.Load()-before)
	}
	// An excluded title is not offered. Nor, to a requester, is one already asked for.
	if p := get("list=trending&hide_known=1"); len(p.Results) != 0 {
		t.Errorf("trending: %+v", p)
	}
	if _, err := e.app.DB.Exec(`DELETE FROM media_items`); err != nil {
		t.Fatal(err)
	}
	if p := get("list=trending&hide_known=1"); len(p.Results) != 1 {
		t.Errorf("trending with an empty library: %+v", p)
	}
	if _, err := e.app.DB.Exec(`INSERT INTO media_requests (user_id, media_type, tmdb_id, title, status, created_at) VALUES (1, 'movie', ?, 'The Matrix', 'pending', 1)`, testutil.MatrixID); err != nil {
		t.Fatal(err)
	}
	if p := get("list=trending&hide_known=1"); len(p.Results) != 1 {
		t.Errorf("an editor is still shown what others asked for: %+v", p)
	}
	var asked page
	e.as(auth.RoleRequester).do("GET", "/api/v1/metadata/browse?list=trending&hide_known=1", nil, nil).json(t, &asked)
	if len(asked.Results) != 0 {
		t.Errorf("a requester was offered a title already asked for: %+v", asked)
	}
	if _, err := e.app.DB.Exec(`INSERT INTO exclusions (media_type, tmdb_id, created_at) VALUES ('movie', ?, 1)`, testutil.MatrixID); err != nil {
		t.Fatal(err)
	}
	if p := get("list=trending&hide_known=1"); len(p.Results) != 0 {
		t.Errorf("an excluded title was offered: %+v", p)
	}
	for _, q := range []string{"list=nonsense", "list=../movie/1", "type=music", "list=genre", "list=genre&genre=-1", "page=0", "page=501"} {
		if r := e.do("GET", "/api/v1/metadata/browse?"+q, nil, nil); r.code != 400 {
			t.Errorf("browse?%s: %d", q, r.code)
		}
	}
	r := e.do("GET", "/api/v1/metadata/genres?type=movie", nil, nil)
	if r.code != 200 || !strings.HasPrefix(string(r.body), `[{"id":28,"name":"Action"}`) {
		t.Errorf("genres: %d %s", r.code, r.body)
	}
	if r := e.do("GET", "/api/v1/metadata/genres?type=music", nil, nil); r.code != 400 {
		t.Errorf("genres of music: %d", r.code)
	}
	if r := e.as(auth.RoleViewer).do("GET", "/api/v1/metadata/genres", nil, nil); r.code != 403 {
		t.Errorf("a viewer read the genres: %d", r.code)
	}
}

// A search shows what is in the library with the label the library gives it, so
// each result says all that the label is made from.
func TestSearchResultsCarryTheLibraryState(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	type row struct {
		TMDBID    int64   `json:"tmdb_id"`
		ID        *int64  `json:"library_id"`
		Status    *string `json:"library_status"`
		Monitored *bool   `json:"library_monitored"`
		Ended     *bool   `json:"library_ended"`
	}
	titles := map[string]string{"movie": "matrix", "tv": "breaking"}
	find := func(kind string, id int64) row {
		t.Helper()
		var rows []row
		r := e.do("GET", "/api/v1/metadata/search?type="+kind+"&q="+titles[kind], nil, nil)
		if r.code != 200 {
			t.Fatalf("search: %d %s", r.code, r.body)
		}
		r.json(t, &rows)
		for _, x := range rows {
			if x.TMDBID == id {
				return x
			}
		}
		t.Fatalf("%s %d not found in %s", kind, id, r.body)
		return row{}
	}
	if x := find("movie", testutil.MatrixID); x.ID != nil || x.Status != nil || x.Monitored != nil || x.Ended != nil {
		t.Errorf("not in the library: %+v", x)
	}
	for _, c := range []struct {
		kind      string
		id        int64
		status    string
		monitored bool
		series    string
	}{
		{"movie", testutil.MatrixID, "wanted", false, ""},
		{"movie", testutil.MatrixID, "downloading", true, ""},
		{"tv", testutil.BreakingBadID, "unreleased", true, "ended"},
		{"tv", testutil.BreakingBadID, "partial", false, "returning"},
	} {
		if _, err := e.app.DB.Exec(`DELETE FROM media_items`); err != nil {
			t.Fatal(err)
		}
		if _, err := e.app.DB.Exec(`INSERT INTO media_items (media_type, tmdb_id, title, sort_title, status, monitored, series_status, added_at, updated_at) VALUES (?, ?, ?, 'x', ?, ?, ?, 1, 1)`, c.kind, c.id, titles[c.kind], c.status, c.monitored, c.series); err != nil {
			t.Fatal(err)
		}
		x := find(c.kind, c.id)
		if x.ID == nil || *x.Status != c.status || *x.Monitored != c.monitored || *x.Ended != (c.series == "ended") {
			t.Errorf("%+v: got %+v", c, x)
		}
		// The search on Home and in the side menu.
		var all struct {
			Library []struct {
				Status       string `json:"status"`
				Monitored    *bool  `json:"monitored"`
				SeriesStatus string `json:"series_status"`
			} `json:"library"`
		}
		e.do("GET", "/api/v1/search?q="+titles[c.kind], nil, nil).json(t, &all)
		if len(all.Library) != 1 || all.Library[0].Status != c.status || all.Library[0].Monitored == nil || *all.Library[0].Monitored != c.monitored || all.Library[0].SeriesStatus != c.series {
			t.Errorf("%+v: the main search says %+v", c, all.Library)
		}
	}
}
