package api

import (
	"fmt"
	"strings"
	"testing"
)

// The calls Seerr makes that differ from the plain Radarr and Sonarr ones.
func TestCompatSeerr(t *testing.T) {
	e := newEnv(t)
	e.setup()
	e.withTMDB()
	var key struct{ Key string }
	e.do("POST", "/api/v1/me/api-keys", map[string]any{"name": "seerr", "scope": "admin"}, nil).json(t, &key)
	hdr := map[string]string{"X-Api-Key": key.Key, "X-Requested-With": ""}

	for _, p := range []string{"radarr/api/v3/qualityProfile", "sonarr/api/v3/qualityProfile", "sonarr/api/v3/rootFolder"} {
		if r := e.do("GET", "/compat/"+p, nil, hdr); r.code != 200 || !strings.HasPrefix(string(r.body), "[") {
			t.Errorf("%s: %d %.80s", p, r.code, r.body)
		}
	}
	if r := e.do("GET", "/compat/radarr/api/v3/nothing", nil, hdr); r.code != 404 {
		t.Errorf("unknown address: %d", r.code)
	}

	var movie struct{ ID int64 }
	e.do("POST", "/compat/radarr/api/v3/movie", map[string]any{"tmdbId": 603, "monitored": false}, hdr).json(t, &movie)
	if r := e.do("PUT", "/compat/radarr/api/v3/movie", map[string]any{"id": movie.ID, "monitored": true}, hdr); r.code != 202 || !strings.Contains(string(r.body), `"monitored":true`) {
		t.Errorf("film update without an id in the address: %d %s", r.code, r.body)
	}

	type season struct {
		Number    int  `json:"seasonNumber"`
		Monitored bool `json:"monitored"`
	}
	var series struct {
		ID      int64    `json:"id"`
		Seasons []season `json:"seasons"`
	}
	e.do("POST", "/compat/sonarr/api/v3/series", map[string]any{"tvdbId": 81189, "monitored": true, "seasons": []season{{1, true}, {2, false}}}, hdr).json(t, &series)
	type episode struct {
		ID        int64 `json:"id"`
		Season    int   `json:"seasonNumber"`
		Monitored bool  `json:"monitored"`
	}
	list := func() (eps []episode) {
		e.do("GET", fmt.Sprintf("/compat/sonarr/api/v3/episode?seriesId=%d", series.ID), nil, hdr).json(t, &eps)
		return eps
	}
	on := func(season int) (n, total int) {
		for _, ep := range list() {
			if ep.Season == season {
				total++
				if ep.Monitored {
					n++
				}
			}
		}
		return n, total
	}
	// One episode of season 1 switched off by hand.
	var off int64
	for _, ep := range list() {
		if ep.Season == 1 {
			off = ep.ID
			break
		}
	}
	if r := e.do("PUT", "/compat/sonarr/api/v3/episode/monitor", map[string]any{"episodeIds": []int64{off}, "monitored": false}, hdr); r.code != 202 {
		t.Fatalf("episode monitor: %d %s", r.code, r.body)
	}
	n, total := on(1)
	if total < 2 || n != total-1 {
		t.Fatalf("season 1: %d of %d monitored", n, total)
	}
	// Asking for season 2 sends season 1 back unchanged: its episode stays off.
	body := map[string]any{"id": series.ID, "monitored": true, "seasons": []season{{1, true}, {2, true}}}
	if r := e.do("PUT", "/compat/sonarr/api/v3/series", body, hdr); r.code != 202 {
		t.Fatalf("series update: %d %s", r.code, r.body)
	}
	if n2, _ := on(1); n2 != n {
		t.Errorf("season 1 changed from %d to %d monitored", n, n2)
	}
	if n, total := on(2); n != total || total == 0 {
		t.Errorf("season 2: %d of %d monitored", n, total)
	}
}
