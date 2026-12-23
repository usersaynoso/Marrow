package arrimport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// Sonarr monitors episode by episode: a season's switch alone does not say
// which of its episodes are wanted.
func TestFetchSonarrEpisodeMonitoring(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path + "?" + r.URL.RawQuery {
		case "/api/v3/system/status?":
			w.Write([]byte(`{"appName":"Sonarr","version":"4.0.10"}`))
		case "/api/v3/qualityprofile?":
			w.Write([]byte(`[]`))
		case "/api/v3/series?":
			w.Write([]byte(`[{"id":7,"title":"Severance","tvdbId":371980,"monitored":true,"seasons":[{"seasonNumber":0,"monitored":false},{"seasonNumber":1,"monitored":true},{"seasonNumber":2,"monitored":false}]},
				{"id":8,"title":"Andor","tvdbId":393189,"monitored":true,"seasons":[{"seasonNumber":1,"monitored":true}]}]`))
		case "/api/v3/episode?seriesId=7":
			w.Write([]byte(`[{"seasonNumber":0,"episodeNumber":1,"monitored":true},
				{"seasonNumber":1,"episodeNumber":1,"monitored":true},{"seasonNumber":1,"episodeNumber":2,"monitored":false},{"seasonNumber":1,"episodeNumber":3,"monitored":false},
				{"seasonNumber":2,"episodeNumber":1,"monitored":false},{"seasonNumber":2,"episodeNumber":2,"monitored":true}]`))
		case "/api/v3/episode?seriesId=8":
			w.Write([]byte(`[{"seasonNumber":1,"episodeNumber":1,"monitored":true}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	_, titles, err := Fetch(context.Background(), Source{Kind: "sonarr", URL: srv.URL, APIKey: "good", Client: srv.Client()})
	if err != nil || len(titles) != 2 {
		t.Fatalf("%v %+v", err, titles)
	}
	if len(titles[0].Episodes) != 0 {
		t.Errorf("Andor follows its seasons: %+v", titles[0].Episodes)
	}
	want := []EpisodeFlag{{1, 2, false}, {1, 3, false}, {2, 2, true}}
	if !reflect.DeepEqual(titles[1].Episodes, want) || !reflect.DeepEqual(titles[1].Seasons, []int{1}) {
		t.Errorf("Severance: seasons %v, episodes %+v, want %+v", titles[1].Seasons, titles[1].Episodes, want)
	}
}
