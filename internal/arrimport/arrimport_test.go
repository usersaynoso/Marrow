package arrimport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeArr(t *testing.T, app string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "good" || r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/base/api/v3/system/status":
			w.Write([]byte(`{"appName":"` + app + `","version":"5.1.0"}`))
		case "/base/api/v3/qualityprofile":
			w.Write([]byte(`[{"id":1,"name":"HD-1080p"},{"id":4,"name":"Ultra-HD"}]`))
		case "/base/api/v3/movie":
			w.Write([]byte(`[{"title":"The Matrix","year":1999,"tmdbId":603,"imdbId":"tt0133093","monitored":true,"path":"/movies/The Matrix (1999)","hasFile":true,"qualityProfileId":1},
				{"title":"Alien","year":1979,"tmdbId":348,"monitored":false,"path":"/movies/Alien (1979)","hasFile":false,"qualityProfileId":4}]`))
		case "/base/api/v3/series":
			w.Write([]byte(`[{"title":"Severance","year":2022,"tvdbId":371980,"tmdbId":95396,"monitored":true,"path":"/tv/Severance","qualityProfileId":1,
				"seasons":[{"seasonNumber":0,"monitored":false},{"seasonNumber":1,"monitored":false},{"seasonNumber":2,"monitored":true}],"statistics":{"episodeFileCount":9}},
				{"title":"Andor","year":2022,"tvdbId":393189,"monitored":true,"path":"/tv/Andor","qualityProfileId":4,"seasons":[{"seasonNumber":1,"monitored":true}],"statistics":{"episodeFileCount":0}}]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchRadarrAndSonarr(t *testing.T) {
	ctx := context.Background()
	radarr := fakeArr(t, "Radarr")
	info, titles, err := Fetch(ctx, Source{Kind: "radarr", URL: radarr.URL + "/base/", APIKey: " good ", Client: radarr.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if info.App != "Radarr" || len(titles) != 2 || titles[0].Title != "Alien" || titles[0].Monitored || titles[0].Profile != "Ultra-HD" ||
		titles[1].TMDBID != 603 || !titles[1].HasFiles || titles[1].MediaType != "movie" || titles[1].Path != "/movies/The Matrix (1999)" {
		t.Errorf("radarr: %+v %+v", info, titles)
	}
	sonarr := fakeArr(t, "Sonarr")
	_, titles, err = Fetch(ctx, Source{Kind: "sonarr", URL: sonarr.URL + "/base", APIKey: "good", Client: sonarr.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if len(titles) != 2 || titles[0].Title != "Andor" || titles[0].Seasons != nil || titles[0].HasFiles || titles[0].TMDBID != 0 || titles[0].TVDBID != 393189 ||
		len(titles[1].Seasons) != 1 || titles[1].Seasons[0] != 2 || !titles[1].HasFiles || titles[1].MediaType != "tv" {
		t.Errorf("sonarr: %+v", titles)
	}

	// The wrong app, a bad key, a bad address and a missing URL base all say so.
	for name, c := range map[string]struct {
		src  Source
		want string
	}{
		"wrong app": {Source{Kind: "sonarr", URL: radarr.URL + "/base", APIKey: "good", Client: radarr.Client()}, "is Radarr, not Sonarr"},
		"bad key":   {Source{Kind: "radarr", URL: radarr.URL + "/base", APIKey: "nope", Client: radarr.Client()}, "API key was refused"},
		"no base":   {Source{Kind: "radarr", URL: radarr.URL, APIKey: "good", Client: radarr.Client()}, "Include any URL base"},
		"not a url": {Source{Kind: "radarr", URL: "localhost:7878", APIKey: "good"}, "full http or https address"},
		"down":      {Source{Kind: "radarr", URL: "http://127.0.0.1:1", APIKey: "secret-key-value", Client: http.DefaultClient}, "could not reach 127.0.0.1:1"},
	} {
		_, _, err := Fetch(ctx, c.src)
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "secret-key-value") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestGuess(t *testing.T) {
	for name, want := range map[string]Folder{
		"The Matrix (1999)":                   {Title: "The Matrix", Year: 1999},
		"The Matrix (1999) {tmdb-603}":        {Title: "The Matrix", Year: 1999, TMDBID: 603},
		"Severance (2022) [tvdbid-371980]":    {Title: "Severance", Year: 2022, TVDBID: 371980},
		"Alien (1979) {imdb-tt0078748}":       {Title: "Alien", Year: 1979, IMDBID: "tt0078748"},
		"Blade Runner 2049 (2017)":            {Title: "Blade Runner 2049", Year: 2017},
		"2001 A Space Odyssey (1968)":         {Title: "2001 A Space Odyssey", Year: 1968},
		"Andor":                               {Title: "Andor"},
		"The.Thing.1982":                      {Title: "The Thing", Year: 1982},
		"Dune (2021) [tmdbid=438631] [4K]":    {Title: "Dune", Year: 2021, TMDBID: 438631},
		"Spirited Away (2001) {tmdb-129} {x}": {Title: "Spirited Away", Year: 2001, TMDBID: 129},
	} {
		var got Folder
		got.Title, got.Year, got.TMDBID, got.TVDBID, got.IMDBID = Guess(name)
		if got != want {
			t.Errorf("%q: got %+v, want %+v", name, got, want)
		}
	}
	if Norm("The Lord of the Rings: The Two Towers") != Norm("Lord of the Rings - The Two Towers") || Norm("Fast & Furious") != Norm("fast and furious") || Norm("Alien") == Norm("Aliens") {
		t.Error("Norm")
	}
	if MapPath("/movies/A (1999)", "/movies/", "/mnt/media/Films") != "/mnt/media/Films/A (1999)" || MapPath("/moviesX/A", "/movies", "/mnt") != "/moviesX/A" || MapPath(`D:\Films\A`, `D:\Films`, "/mnt/films") != "/mnt/films/A" || MapPath("/a/b", "", "") != "/a/b" {
		t.Error("MapPath")
	}
}

func TestScanFolders(t *testing.T) {
	root := t.TempDir()
	big := make([]byte, 21<<20)
	mk := func(rel string, data []byte) {
		p := filepath.Join(root, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("The Matrix (1999) {tmdb-603}/The Matrix (1999).mkv", big)
	mk("The Matrix (1999) {tmdb-603}/sample.mkv", []byte("tiny"))
	mk("Severance (2022)/Season 01/S01E01.mkv", big)
	mk("Severance (2022)/Season 01/S01E02.mkv", big)
	mk("Empty Folder/readme.txt", []byte("x"))
	mk(".hidden/film.mkv", big)
	mk("loose-file.mkv", big)
	got, err := ScanFolders(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "Severance (2022)" || got[0].Videos != 2 || got[0].Size != int64(2*len(big)) || got[1].TMDBID != 603 || got[1].Videos != 1 {
		t.Errorf("scan: %+v", got)
	}
	if _, err := ScanFolders(context.Background(), filepath.Join(root, "nope")); err == nil {
		t.Error("a missing folder was accepted")
	}
}
