// Package arrimport reads what a Radarr or Sonarr installation already
// tracks, and what already sits in a library folder, so an existing setup can
// move to Marrow without starting again.
package arrimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/netguard"
)

// Title is something to bring into the library.
type Title struct {
	MediaType string `json:"media_type"` // movie or tv
	Title     string `json:"title"`
	Year      int    `json:"year"`
	TMDBID    int64  `json:"tmdb_id"`
	TVDBID    int64  `json:"tvdb_id"`
	IMDBID    string `json:"imdb_id"`
	Monitored bool   `json:"monitored"`
	Path      string `json:"path"`
	HasFiles  bool   `json:"has_files"`
	Profile   string `json:"profile"`
	// Seasons monitored in Sonarr; nil means all.
	Seasons []int `json:"seasons,omitempty"`
	// Episodes whose monitoring differs from their season's: Sonarr lets one
	// be switched on or off by itself.
	Episodes []EpisodeFlag `json:"episodes,omitempty"`
}

// EpisodeFlag is one episode's own monitoring.
type EpisodeFlag struct {
	Season    int  `json:"season"`
	Episode   int  `json:"episode"`
	Monitored bool `json:"monitored"`
}

// Source is a Radarr or Sonarr server.
type Source struct {
	Kind   string // radarr or sonarr
	URL    string
	APIKey string
	Client *http.Client
}

// Info identifies the server that answered.
type Info struct {
	App     string `json:"app"`
	Version string `json:"version"`
}

func (s Source) get(ctx context.Context, path string, v any) error {
	base := strings.TrimRight(strings.TrimSpace(s.URL), "/")
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("the address must be a full http or https address, such as http://localhost:7878")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return err
	}
	// The key travels in a header so it never lands in a log as part of a URL.
	req.Header.Set("X-Api-Key", strings.TrimSpace(s.APIKey))
	req.Header.Set("Accept", "application/json")
	client := s.Client
	if client == nil {
		client = netguard.Client(netguard.LAN, 60*time.Second)
	}
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("could not reach %s: %v", u.Host, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return errors.New("the API key was refused. Copy it from Settings > General in the app")
	case resp.StatusCode == http.StatusNotFound:
		return errors.New("that address answered, but not as Radarr or Sonarr. Include any URL base, such as /radarr")
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("the server answered %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<20)).Decode(v); err != nil {
		return errors.New("the server's answer could not be read. Is the address right?")
	}
	return nil
}

// Fetch lists every title the server tracks.
func Fetch(ctx context.Context, s Source) (Info, []Title, error) {
	var info Info
	var status struct {
		AppName string `json:"appName"`
		Version string `json:"version"`
	}
	if err := s.get(ctx, "/api/v3/system/status", &status); err != nil {
		return info, nil, err
	}
	info = Info{App: status.AppName, Version: status.Version}
	want := map[string]string{"radarr": "Radarr", "sonarr": "Sonarr"}[s.Kind]
	if want == "" {
		return info, nil, errors.New("choose Radarr or Sonarr")
	}
	if status.AppName != "" && !strings.EqualFold(status.AppName, want) {
		return info, nil, fmt.Errorf("that address is %s, not %s", status.AppName, want)
	}
	var profiles []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	_ = s.get(ctx, "/api/v3/qualityprofile", &profiles) // a nicety, not a need
	profile := map[int]string{}
	for _, p := range profiles {
		profile[p.ID] = p.Name
	}

	var out []Title
	if s.Kind == "radarr" {
		var movies []struct {
			Title     string `json:"title"`
			Year      int    `json:"year"`
			TMDBID    int64  `json:"tmdbId"`
			IMDBID    string `json:"imdbId"`
			Monitored bool   `json:"monitored"`
			Path      string `json:"path"`
			HasFile   bool   `json:"hasFile"`
			Profile   int    `json:"qualityProfileId"`
		}
		if err := s.get(ctx, "/api/v3/movie", &movies); err != nil {
			return info, nil, err
		}
		for _, m := range movies {
			out = append(out, Title{MediaType: "movie", Title: m.Title, Year: m.Year, TMDBID: m.TMDBID, IMDBID: m.IMDBID, Monitored: m.Monitored, Path: m.Path, HasFiles: m.HasFile, Profile: profile[m.Profile]})
		}
	} else {
		var series []struct {
			ID        int64  `json:"id"`
			Title     string `json:"title"`
			Year      int    `json:"year"`
			TVDBID    int64  `json:"tvdbId"`
			TMDBID    int64  `json:"tmdbId"`
			IMDBID    string `json:"imdbId"`
			Monitored bool   `json:"monitored"`
			Path      string `json:"path"`
			Profile   int    `json:"qualityProfileId"`
			Seasons   []struct {
				Number    int  `json:"seasonNumber"`
				Monitored bool `json:"monitored"`
			} `json:"seasons"`
			Statistics struct {
				Files int `json:"episodeFileCount"`
			} `json:"statistics"`
		}
		if err := s.get(ctx, "/api/v3/series", &series); err != nil {
			return info, nil, err
		}
		for _, m := range series {
			t := Title{MediaType: "tv", Title: m.Title, Year: m.Year, TVDBID: m.TVDBID, TMDBID: m.TMDBID, IMDBID: m.IMDBID, Monitored: m.Monitored, Path: m.Path, HasFiles: m.Statistics.Files > 0, Profile: profile[m.Profile]}
			all := true
			season := map[int]bool{}
			for _, sn := range m.Seasons {
				if sn.Number == 0 {
					continue
				}
				season[sn.Number] = sn.Monitored
				if sn.Monitored {
					t.Seasons = append(t.Seasons, sn.Number)
				} else {
					all = false
				}
			}
			if all {
				t.Seasons = nil
			}
			if m.ID > 0 {
				var eps []struct {
					Season    int  `json:"seasonNumber"`
					Number    int  `json:"episodeNumber"`
					Monitored bool `json:"monitored"`
				}
				if err := s.get(ctx, "/api/v3/episode?seriesId="+strconv.FormatInt(m.ID, 10), &eps); err != nil {
					return info, nil, fmt.Errorf("%s: its episodes could not be read: %w", m.Title, err)
				}
				for _, ep := range eps {
					if on, known := season[ep.Season]; known && on != ep.Monitored {
						t.Episodes = append(t.Episodes, EpisodeFlag{Season: ep.Season, Episode: ep.Number, Monitored: ep.Monitored})
					}
				}
				sort.Slice(t.Episodes, func(i, j int) bool {
					a, b := t.Episodes[i], t.Episodes[j]
					return a.Season < b.Season || (a.Season == b.Season && a.Episode < b.Episode)
				})
			}
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Title) < strings.ToLower(out[j].Title) })
	return info, out, nil
}

// MapPath rewrites a path as the other app sees it into the path Marrow
// sees, for setups where the two run in different containers.
func MapPath(p, from, to string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	from, to = strings.TrimRight(strings.ReplaceAll(from, `\`, "/"), "/"), strings.TrimRight(to, "/")
	if from == "" || to == "" {
		return p
	}
	if p == from {
		return to
	}
	if strings.HasPrefix(p, from+"/") {
		return to + p[len(from):]
	}
	return p
}

// ------------------------------------------------------------- folder scan

// Folder is one title's folder found in a library folder.
type Folder struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Title  string `json:"title"`
	Year   int    `json:"year"`
	TMDBID int64  `json:"tmdb_id"`
	TVDBID int64  `json:"tvdb_id"`
	IMDBID string `json:"imdb_id"`
	Videos int    `json:"videos"`
	Size   int64  `json:"size_bytes"`
}

var (
	reID     = regexp.MustCompile(`(?i)[\[{(]\s*(tmdb|tmdbid|tvdb|tvdbid|imdb|imdbid)\s*[-=: ]\s*(tt\d+|\d+)\s*[\]})]`)
	reYear   = regexp.MustCompile(`[\[(]\s*((?:19|20)\d{2})\s*[\])]|[ ._]((?:19|20)\d{2})$`)
	reBraces = regexp.MustCompile(`\s*[\[{][^\]}]*[\]}]`)
	videoExt = map[string]bool{".mkv": true, ".mp4": true, ".m4v": true, ".avi": true, ".mov": true, ".wmv": true, ".ts": true, ".m2ts": true, ".webm": true, ".mpg": true, ".mpeg": true, ".flv": true}
)

// Guess reads a title, year and any ids out of a folder name such as
// "The Matrix (1999) {tmdb-603}".
func Guess(name string) (title string, year int, tmdb, tvdb int64, imdb string) {
	for _, m := range reID.FindAllStringSubmatch(name, -1) {
		switch strings.ToLower(m[1])[:4] {
		case "tmdb":
			tmdb, _ = strconv.ParseInt(m[2], 10, 64)
		case "tvdb":
			tvdb, _ = strconv.ParseInt(m[2], 10, 64)
		case "imdb":
			if strings.HasPrefix(m[2], "tt") {
				imdb = m[2]
			}
		}
	}
	title = reID.ReplaceAllString(name, "")
	if m := reYear.FindStringSubmatchIndex(title); m != nil {
		y := title[m[0]:m[1]]
		year, _ = strconv.Atoi(strings.Trim(y, "[]() ._"))
		title = title[:m[0]] + title[m[1]:]
	}
	title = reBraces.ReplaceAllString(title, "")
	if !strings.Contains(title, " ") {
		title = strings.NewReplacer(".", " ", "_", " ").Replace(title)
	}
	title = strings.Join(strings.Fields(strings.Trim(title, " -._")), " ")
	return title, year, tmdb, tvdb, imdb
}

// ScanFolders lists the title folders directly inside root. Folders with no
// video in them are left out.
func ScanFolders(ctx context.Context, root string) ([]Folder, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", root, errors.Unwrap(err))
	}
	var out []Folder
	for _, e := range entries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "@") || e.Name() == "lost+found" {
			continue
		}
		f := Folder{Name: e.Name(), Path: filepath.Join(root, e.Name())}
		_ = filepath.WalkDir(f.Path, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if strings.HasPrefix(d.Name(), ".") && p != f.Path {
					return filepath.SkipDir
				}
				return nil
			}
			if videoExt[strings.ToLower(filepath.Ext(d.Name()))] {
				if fi, err := d.Info(); err == nil && fi.Size() > 20<<20 {
					f.Videos++
					f.Size += fi.Size()
				}
			}
			return nil
		})
		if f.Videos == 0 {
			continue
		}
		f.Title, f.Year, f.TMDBID, f.TVDBID, f.IMDBID = Guess(e.Name())
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// Norm reduces a title for comparison: lower case, letters and digits only,
// leading articles dropped.
func Norm(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r > 127:
			b.WriteRune(r)
		case r == '&':
			b.WriteString("and")
		default:
			b.WriteByte(' ')
		}
	}
	f := strings.Fields(b.String())
	if len(f) > 1 && (f[0] == "the" || f[0] == "a" || f[0] == "an") {
		f = f[1:]
	}
	return strings.Join(f, "")
}
