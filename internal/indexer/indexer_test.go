package indexer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const capsXML = `<?xml version="1.0"?><caps><searching>
<search available="yes" supportedParams="q"/>
<tv-search available="yes" supportedParams="q,season,ep,tvdbid"/>
<movie-search available="yes" supportedParams="q,imdbid"/>
</searching></caps>`

const torznabFeed = `<?xml version="1.0"?><rss xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>
<item><title>The.Matrix.1999.1080p.BluRay.x264-GRP</title><guid>g1</guid><link>%[1]s/dl/1.torrent</link>
<pubDate>Tue, 15 Dec 2026 10:00:00 +0000</pubDate><size>8000000000</size>
<enclosure url="%[1]s/dl/1.torrent" length="8000000000" type="application/x-bittorrent"/>
<torznab:attr name="seeders" value="50"/><torznab:attr name="peers" value="60"/>
<torznab:attr name="infohash" value="ABCDEF0123456789ABCDEF0123456789ABCDEF01"/>
<torznab:attr name="category" value="2040"/><torznab:attr name="imdbid" value="0133093"/>
<torznab:attr name="downloadvolumefactor" value="0"/></item>
<item><title>The.Matrix.1999.720p.WEB-DL-GRP</title><guid>g2</guid>
<enclosure url="magnet:?xt=urn:btih:abc" length="1" type="application/x-bittorrent"/>
<torznab:attr name="seeders" value="3"/><torznab:attr name="leechers" value="1"/></item>
<item><title></title><guid>empty</guid></item>
</channel></rss>`

func TestTorznabSearch(t *testing.T) {
	var got []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/dl/") {
			w.Write([]byte("d8:announce0:e"))
			return
		}
		if r.URL.Query().Get("apikey") != "k3y" {
			w.Write([]byte(`<error code="100" description="Incorrect user credentials"/>`))
			return
		}
		got = append(got, r.URL.RawQuery)
		if r.URL.Query().Get("t") == "caps" {
			w.Write([]byte(capsXML))
			return
		}
		fmt.Fprintf(w, torznabFeed, srv.URL)
	}))
	defer srv.Close()

	ix, err := New(Config{ID: 7, Name: "T", Kind: "torznab", URL: srv.URL, APIKey: "k3y", HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if err := ix.Test(context.Background()); err != nil {
		t.Fatalf("test: %v", err)
	}
	res, err := ix.Search(context.Background(), Query{MediaType: "movie", Text: "The Matrix", Year: 1999, IMDBID: "tt0133093"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 {
		t.Fatalf("want 2 results, got %d", len(res))
	}
	a := res[0]
	if a.SizeBytes != 8000000000 || *a.Seeders != 50 || *a.Leechers != 10 || a.InfoHash != "abcdef0123456789abcdef0123456789abcdef01" || a.IMDBID != "tt0133093" || a.IndexerID != 7 || a.Protocol != Torrent {
		t.Errorf("first result wrong: %+v", a)
	}
	if a.DownloadFactor == nil || *a.DownloadFactor != 0 {
		t.Errorf("freeleech factor not read")
	}
	if a.Published.IsZero() || a.Published.Day() != 15 {
		t.Errorf("date wrong: %v", a.Published)
	}
	if res[1].MagnetURL == "" || res[1].DownloadURL != "" || *res[1].Leechers != 1 {
		t.Errorf("magnet result wrong: %+v", res[1])
	}
	last := got[len(got)-1]
	if !strings.Contains(last, "t=movie") || !strings.Contains(last, "imdbid=0133093") || strings.Contains(last, "q=") || !strings.Contains(last, "cat=2000") {
		t.Errorf("movie query wrong: %s", last)
	}

	s, e := 2, 5
	if _, err := ix.Search(context.Background(), Query{MediaType: "tv", Text: "Show", TVDBID: 99, Season: &s, Episode: &e}); err != nil {
		t.Fatal(err)
	}
	last = got[len(got)-1]
	for _, want := range []string{"t=tvsearch", "tvdbid=99", "season=2", "ep=5", "cat=5000"} {
		if !strings.Contains(last, want) {
			t.Errorf("tv query missing %s: %s", want, last)
		}
	}

	body, magnet, err := ix.Download(context.Background(), a.DownloadURL)
	if err != nil || magnet != "" || !strings.HasPrefix(string(body), "d8:") {
		t.Errorf("download: %q %q %v", body, magnet, err)
	}

	bad, _ := New(Config{Kind: "torznab", URL: srv.URL, APIKey: "wrong", HTTP: srv.Client()})
	if err := bad.Test(context.Background()); !errors.Is(err, ErrAuth) {
		t.Errorf("want ErrAuth, got %v", err)
	}
}

func TestNewznabRateLimitAndPassword(t *testing.T) {
	limited := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limited {
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(429)
			return
		}
		if r.URL.Query().Get("t") == "caps" {
			w.Write([]byte(capsXML))
			return
		}
		w.Write([]byte(`<rss xmlns:newznab="x"><channel><item><title>Show.S01E01.1080p.WEB.h264-GRP</title><guid>n1</guid>
<link>http://x/get/n1.nzb</link><pubDate>Mon, 14 Dec 2026 09:00:00 +0000</pubDate>
<enclosure url="http://x/get/n1.nzb" length="1500000000" type="application/x-nzb"/>
<newznab:attr name="password" value="1"/><newznab:attr name="grabs" value="12"/></item></channel></rss>`))
	}))
	defer srv.Close()
	ix, _ := New(Config{Kind: "newznab", URL: srv.URL + "/api", HTTP: srv.Client()})
	res, err := ix.Search(context.Background(), Query{})
	if err != nil || len(res) != 1 {
		t.Fatalf("rss: %v %d", err, len(res))
	}
	if !res[0].Passworded || res[0].Grabs != 12 || res[0].Protocol != Usenet || res[0].SizeBytes != 1500000000 || res[0].Seeders != nil {
		t.Errorf("newznab result wrong: %+v", res[0])
	}
	limited = true
	_, err = ix.Search(context.Background(), Query{Text: "x"})
	var rl *RateLimited
	if !errors.As(err, &rl) || rl.RetryAfter != 2*time.Minute {
		t.Errorf("want rate limit of 2m, got %v", err)
	}
}

const htmlDef = `
id: mocktracker
name: Mock Tracker
type: private
links: ["http://placeholder/"]
caps:
  categorymappings:
    - {id: 1, cat: Movies/HD, desc: "Films"}
    - {id: 2, cat: TV/HD, desc: "Telly"}
  modes:
    search: [q]
settings:
  - {name: username, type: text, label: Username}
  - {name: password, type: password, label: Password}
  - {name: freeleech, type: checkbox, label: Freeleech only, default: false}
login:
  path: login.php
  method: form
  form: form#login
  inputs:
    user: "{{ .Config.username }}"
    pass: "{{ .Config.password }}"
  error:
    - selector: div.error
  test:
    path: index.php
    selector: a[href="logout.php"]
search:
  paths:
    - path: browse.php
  inputs:
    $raw: "{{ range .Categories }}c{{ . }}=1&{{ end }}"
    search: "{{ .Keywords }}"
    free: "{{ if .Config.freeleech }}1{{ else }}{{ end }}"
  keywordsfilters:
    - name: re_replace
      args: ["[^a-zA-Z0-9 ]+", ""]
  rows:
    selector: table#torrents > tbody > tr
  fields:
    category:
      selector: td.cat a
      attribute: href
      filters:
        - name: querystring
          args: cat
    title:
      selector: a.name
    details:
      selector: a.name
      attribute: href
    download:
      selector: a.dl
      attribute: href
    size:
      selector: td.size
    seeders:
      selector: td.s
    leechers:
      selector: td.l
    date:
      selector: td.date
      filters:
        - name: dateparse
          args: "yyyy-MM-dd HH:mm"
    downloadvolumefactor:
      case:
        img.free: 0
        "*": 1
    imdbid:
      selector: a.imdb
      attribute: href
      optional: true
`

func TestCardigannHTML(t *testing.T) {
	var searchQuery string
	logins := 0
	mux := http.NewServeMux()
	authed := func(r *http.Request) bool { c, err := r.Cookie("sid"); return err == nil && c.Value == "ok" }
	mux.HandleFunc("/login.php", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Write([]byte(`<form id="login" action="takelogin.php" method="post"><input type="hidden" name="token" value="csrf1"><input name="user"><input name="pass"></form>`))
		}
	})
	mux.HandleFunc("/takelogin.php", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		logins++
		if r.Form.Get("token") != "csrf1" || r.Form.Get("user") != "bob" || r.Form.Get("pass") != "hunter2" {
			w.Write([]byte(`<div class="error">Wrong   password</div>`))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "ok", Path: "/"})
		w.Write([]byte(`<a href="logout.php">out</a>`))
	})
	mux.HandleFunc("/index.php", func(w http.ResponseWriter, r *http.Request) {
		if authed(r) {
			w.Write([]byte(`<a href="logout.php">out</a>`))
		}
	})
	mux.HandleFunc("/browse.php", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			http.Redirect(w, r, "/login.php", http.StatusFound)
			return
		}
		searchQuery = r.URL.RawQuery
		w.Write([]byte(`<table id="torrents"><tbody>
<tr><td class="cat"><a href="browse.php?cat=1">Films</a></td><td><a class="name" href="details.php?id=11">The Matrix 1999 1080p BluRay x264-GRP</a><img class="free"><a class="imdb" href="https://imdb.com/title/tt0133093/">i</a></td>
<td><a class="dl" href="download.php?id=11">dl</a></td><td class="size">7.5 GB</td><td class="s">1,204</td><td class="l">3</td><td class="date">2026-12-15 08:30</td></tr>
<tr><td class="cat"><a href="browse.php?cat=2">Telly</a></td><td><a class="name" href="details.php?id=12">Show S01E01 720p HDTV</a></td>
<td><a class="dl" href="download.php?id=12">dl</a></td><td class="size">700 MiB</td><td class="s">9</td><td class="l">0</td><td class="date">2026-12-14 20:00</td></tr>
</tbody></table>`))
	})
	mux.HandleFunc("/download.php", func(w http.ResponseWriter, r *http.Request) {
		if !authed(r) {
			w.WriteHeader(403)
			return
		}
		w.Write([]byte("d4:infoe"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cfg := Config{ID: 3, Name: "Mock", Kind: "cardigann", URL: srv.URL, DefinitionYAML: htmlDef, Settings: map[string]string{"username": "bob", "password": "hunter2"}, HTTP: srv.Client()}
	ix, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	res, err := ix.Search(context.Background(), Query{MediaType: "movie", Text: "The Matrix: Reloaded!", Year: 2003})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 {
		t.Fatalf("want 2 rows, got %d", len(res))
	}
	if !strings.Contains(searchQuery, "c1=1") || strings.Contains(searchQuery, "c2=1") {
		t.Errorf("categories not mapped: %s", searchQuery)
	}
	if !strings.Contains(searchQuery, "search=The+Matrix+Reloaded+2003") {
		t.Errorf("keywords wrong: %s", searchQuery)
	}
	if strings.Contains(searchQuery, "free=") {
		t.Errorf("empty input should be dropped: %s", searchQuery)
	}
	a := res[0]
	if a.SizeBytes != int64(7.5*(1<<30)) || *a.Seeders != 1204 || *a.Leechers != 3 || a.IMDBID != "tt0133093" || len(a.Categories) != 1 || a.Categories[0] != CatMovies {
		t.Errorf("row 1 wrong: %+v", a)
	}
	if a.DownloadURL != srv.URL+"/download.php?id=11" || a.InfoURL != srv.URL+"/details.php?id=11" {
		t.Errorf("links wrong: %s %s", a.DownloadURL, a.InfoURL)
	}
	if a.DownloadFactor == nil || *a.DownloadFactor != 0 || *res[1].DownloadFactor != 1 {
		t.Errorf("case selector wrong")
	}
	if a.Published.Hour() != 8 || a.Published.Day() != 15 || res[1].SizeBytes != 700<<20 || res[1].Categories[0] != CatTV {
		t.Errorf("date/size/cat wrong: %v %d", a.Published, res[1].SizeBytes)
	}
	if logins != 1 {
		t.Errorf("want one login, got %d", logins)
	}
	body, _, err := ix.Download(context.Background(), a.DownloadURL)
	if err != nil || string(body) != "d4:infoe" {
		t.Errorf("download with session: %q %v", body, err)
	}

	cfg.Settings = map[string]string{"username": "bob", "password": "nope"}
	bad, _ := New(cfg)
	err = bad.Test(context.Background())
	if !errors.Is(err, ErrAuth) || !strings.Contains(err.Error(), "Wrong password") {
		t.Errorf("want auth error with site message, got %v", err)
	}
}

const jsonDef = `
id: mockapi
name: Mock API
type: public
links: ["http://placeholder/"]
caps:
  categories:
    movies: Movies
    tv: TV
search:
  paths:
    - path: "api/v2/list?q={{ .Keywords }}"
      response:
        type: json
        noResultsMessage: "No results"
  rows:
    selector: data.items
    attribute: torrents
  fields:
    title:
      selector: name
    category:
      selector: ..kind
    infohash:
      selector: hash
    size:
      selector: size
    seeders:
      selector: swarm.seeds
    leechers:
      selector: swarm.peers
    date:
      selector: added
    details:
      text: "item/{{ .Result.infohash }}"
`

func TestCardigannJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "nothing" {
			w.Write([]byte(`{"status":"No results"}`))
			return
		}
		w.Write([]byte(`{"data":{"items":[{"kind":"movies","torrents":[
{"name":"Film 2020 2160p WEB-DL","hash":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA","size":12345678901,"swarm":{"seeds":40,"peers":4},"added":1797300000},
{"name":"Film 2020 1080p WEB-DL","hash":"BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB","size":"2.1 GB","swarm":{"seeds":7,"peers":0},"added":"2 hours ago"}]}]}}`))
	}))
	defer srv.Close()
	ix, err := New(Config{Name: "J", Kind: "cardigann", URL: srv.URL, DefinitionYAML: jsonDef, HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	res, err := ix.Search(context.Background(), Query{Text: "Film"})
	if err != nil || len(res) != 2 {
		t.Fatalf("json search: %v, %d rows", err, len(res))
	}
	a := res[0]
	if a.SizeBytes != 12345678901 || *a.Seeders != 40 || !strings.HasPrefix(a.MagnetURL, "magnet:?xt=urn:btih:aaaa") || a.Categories[0] != CatMovies || a.Published.Unix() != 1797300000 {
		t.Errorf("json row wrong: %+v", a)
	}
	if !strings.HasSuffix(a.InfoURL, "/item/"+strings.Repeat("A", 40)) {
		t.Errorf(".Result template wrong: %s", a.InfoURL)
	}
	if age := time.Since(res[1].Published); age < 110*time.Minute || age > 130*time.Minute {
		t.Errorf("relative date wrong: %v", age)
	}
	res, err = ix.Search(context.Background(), Query{Text: "nothing"})
	if err != nil || len(res) != 0 {
		t.Errorf("no-results message: %v %d", err, len(res))
	}
}

func TestChallengeAndFlareSolverr(t *testing.T) {
	solver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"status":"ok","solution":{"status":200,"userAgent":"SolvedUA","cookies":[{"name":"cf_clearance","value":"c"}],
"response":"{\"data\":{\"items\":[{\"kind\":\"tv\",\"torrents\":[{\"name\":\"Solved S01E01\",\"hash\":\"CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC\",\"size\":1,\"swarm\":{\"seeds\":1,\"peers\":1},\"added\":1797300000}]}]}}"}}`))
	}))
	defer solver.Close()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		w.Write([]byte(`<html><title>Just a moment...</title></html>`))
	}))
	defer site.Close()
	ix, _ := New(Config{Kind: "cardigann", URL: site.URL, DefinitionYAML: jsonDef, HTTP: site.Client()})
	if _, err := ix.Search(context.Background(), Query{Text: "x"}); !errors.Is(err, ErrChallenge) {
		t.Fatalf("want ErrChallenge, got %v", err)
	}
	ix, _ = New(Config{Kind: "cardigann", URL: site.URL, DefinitionYAML: jsonDef, HTTP: site.Client(), FlareSolverrURL: solver.URL})
	res, err := ix.Search(context.Background(), Query{Text: "x"})
	if err != nil || len(res) != 1 || res[0].Title != "Solved S01E01" {
		t.Fatalf("solver path: %v %+v", err, res)
	}
	if ix.(*cardigann).ua != "SolvedUA" {
		t.Error("user agent from the solver was not adopted")
	}
}

func TestFiltersAndHelpers(t *testing.T) {
	cases := []struct {
		in   string
		f    filterDef
		want string
	}{
		{"a-b-c", filterDef{"split", []string{"-", "1"}}, "b"},
		{"a-b-c", filterDef{"split", []string{"-", "-1"}}, "c"},
		{"Size: 12 GB", filterDef{"regexp", []string{`(\d+ \w+)`}}, "12 GB"},
		{"x.y", filterDef{"re_replace", []string{`(\w)\.(\w)`, "$2.$1"}}, "y.x"},
		{"Crème Brûlée", filterDef{"diacritics", []string{"replace"}}, "Creme Brulee"},
		{"a%20b", filterDef{"urldecode", nil}, "a b"},
		{"?id=5&x=1", filterDef{"querystring", []string{"id"}}, "5"},
		{"  hi ", filterDef{"trim", nil}, "hi"},
	}
	for _, c := range cases {
		got, err := applyFilters(c.in, []filterDef{c.f}, nil)
		if err != nil || got != c.want {
			t.Errorf("%s(%q) = %q, %v; want %q", c.f.Name, c.in, got, err, c.want)
		}
	}
	if _, err := applyFilters("x", []filterDef{{"nonsense", nil}}, nil); err == nil {
		t.Error("unknown filter should fail loudly")
	}
	for in, want := range map[string]int64{"1.5 GB": 1610612736, "700 MB": 734003200, "1,234.5 MB": 1294467072, "1,5 GiB": 1610612736, "512": 512, "2 TB": 2 << 40} {
		if got := parseSize(in); got != want {
			t.Errorf("parseSize(%q) = %d, want %d", in, got, want)
		}
	}
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	if got := timeAgo("1 day 2 hours ago", now); !got.Equal(now.Add(-26 * time.Hour)) {
		t.Errorf("timeAgo: %v", got)
	}
	if got := fuzzyTime("Yesterday 10:30", now); got.Day() != 14 || got.Hour() != 10 || got.Minute() != 30 {
		t.Errorf("fuzzyTime yesterday: %v", got)
	}
	if got := dotnetToGo("dd MMM yyyy HH:mm:ss zzz"); got != "02 Jan 2006 15:04:05 -07:00" {
		t.Errorf("dotnetToGo: %s", got)
	}
	if _, err := ParseDefinition("id: x\nlinks: [a]\n"); err == nil {
		t.Error("a definition with no search block should be refused")
	}
}
