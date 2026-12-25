// Package update finds out whether a newer Marrow has been released, and
// which download suits the computer this one runs on. It only looks: nothing
// is installed from here.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/config"
	"github.com/usersaynoso/marrow/internal/settings"
)

// SettingsKey is where the update settings live.
const SettingsKey = "updates"

// Repo is where releases are published.
const Repo = "usersaynoso/Marrow"

// Image is the Docker image, without a tag.
const Image = "ghcr.io/usersaynoso/marrow"

// The two channels. Stable takes only releases not marked as a pre-release;
// beta takes every release.
const (
	Stable = "stable"
	Beta   = "beta"
)

// Config holds the update settings.
type Config struct {
	Channel string `json:"channel"`
}

// Release is one published version.
type Release struct {
	Version   string `json:"version"`
	Beta      bool   `json:"beta"`
	Page      string `json:"page"`
	Published string `json:"published"`
	File      string `json:"file"`     // the download for this computer, "" when there is none
	FileURL   string `json:"file_url"` //
	FileSize  int64  `json:"file_size"`
	// DockerPull is the pull command alone, set when Marrow runs from its
	// image. How has the whole of what to do; this is kept for older readers.
	DockerPull string `json:"docker_pull"`
	How        *How   `json:"how"` // nil when the release has nothing for this computer
}

// Status is what the About page shows.
type Status struct {
	Current   string   `json:"current"`
	Channel   string   `json:"channel"`
	CheckedAt int64    `json:"checked_at"` // unix seconds, 0 before the first check
	Latest    *Release `json:"latest"`     // newest release on the channel, nil when it has none
	Available bool     `json:"available"`  // Latest is newer than Current
	Error     string   `json:"error"`
	// Notes are the release notes of every release on the channel that is
	// newer than Current, newest first. Empty when there is nothing newer.
	Notes []Note `json:"notes"`
}

// Note is what one release says about itself.
type Note struct {
	Version   string `json:"version"`
	Beta      bool   `json:"beta"`
	Published string `json:"published"`
	Page      string `json:"page"`
	Body      string `json:"body"` // Markdown, as written on the release
}

// maxNote caps one release's notes: they are shown, not stored.
const maxNote = 20000

// Service checks for releases.
type Service struct {
	Settings *settings.Store
	Runtime  config.Runtime
	// API is the GitHub API address; tests point it at their own server.
	API    string
	Client *http.Client

	mu     sync.Mutex
	status Status
}

// Config returns the update settings.
func (s *Service) Config(ctx context.Context) Config {
	// Beta until someone chooses otherwise: while every release is marked a
	// pre-release, the stable channel has nothing in it, and a new install
	// would never hear of an update.
	c := Config{Channel: Beta}
	_, _ = s.Settings.Get(ctx, SettingsKey, &c)
	if c.Channel != Stable {
		c.Channel = Beta
	}
	return c
}

// SaveConfig stores the update settings.
func (s *Service) SaveConfig(ctx context.Context, c Config) error {
	if c.Channel != Stable && c.Channel != Beta {
		return errors.New("the channel is stable or beta")
	}
	return s.Settings.Set(ctx, SettingsKey, c)
}

// Status returns the result of the last check without making a new one.
func (s *Service) Status(ctx context.Context) Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	st.Current, st.Channel = s.Runtime.Version, s.Config(ctx).Channel
	if st.Notes == nil {
		st.Notes = []Note{}
	}
	return st
}

type ghRelease struct {
	Tag        string    `json:"tag_name"`
	Draft      bool      `json:"draft"`
	Prerelease bool      `json:"prerelease"`
	Page       string    `json:"html_url"`
	Published  string    `json:"published_at"`
	Body       string    `json:"body"`
	Assets     []ghAsset `json:"assets"`
}

type ghAsset struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
	Size int64  `json:"size"`
}

// Check asks GitHub for the releases and remembers the answer.
func (s *Service) Check(ctx context.Context) (Status, error) {
	cfg := s.Config(ctx)
	st := Status{Current: s.Runtime.Version, Channel: cfg.Channel, CheckedAt: time.Now().Unix(), Notes: []Note{}}
	list, err := s.fetch(ctx)
	if err != nil {
		st.Error = err.Error()
	} else {
		st.Latest = s.newest(list, cfg.Channel)
		st.Available = st.Latest != nil && Newer(st.Latest.Version, st.Current)
		st.Notes = notes(list, cfg.Channel, st.Current)
	}
	s.mu.Lock()
	s.status = st
	s.mu.Unlock()
	return st, err
}

// Job runs Check for the scheduler. Being unable to reach GitHub is not a
// fault worth retrying hard: the status carries the reason.
func (s *Service) Job(ctx context.Context) error {
	_, _ = s.Check(ctx)
	return nil
}

func (s *Service) fetch(ctx context.Context) ([]ghRelease, error) {
	base := s.API
	if base == "" {
		base = "https://api.github.com"
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/repos/"+Repo+"/releases?per_page=30", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Marrow")
	c := s.Client
	if c == nil {
		c = http.DefaultClient
	}
	res, err := c.Do(req)
	if err != nil {
		return nil, errors.New("could not reach GitHub to look for updates")
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusTooManyRequests:
		return nil, errors.New("GitHub is limiting requests from this address; try again in an hour")
	case res.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GitHub answered %d when asked for the releases", res.StatusCode)
	}
	var list []ghRelease
	if err := json.NewDecoder(res.Body).Decode(&list); err != nil {
		return nil, errors.New("GitHub's list of releases could not be read")
	}
	return list, nil
}

// notes collects the notes of every release on the channel newer than
// current, newest first.
func notes(list []ghRelease, channel, current string) []Note {
	out := []Note{}
	for _, r := range list {
		if r.Draft || (channel == Stable && r.Prerelease) {
			continue
		}
		if _, ok := parse(r.Tag); !ok || !Newer(r.Tag, current) {
			continue
		}
		body := strings.TrimSpace(strings.ReplaceAll(r.Body, "\r\n", "\n"))
		if len(body) > maxNote {
			body = strings.ToValidUTF8(body[:maxNote], "") + "\n\n…"
		}
		out = append(out, Note{Version: strings.TrimPrefix(r.Tag, "v"), Beta: r.Prerelease, Published: r.Published, Page: r.Page, Body: body})
	}
	sort.SliceStable(out, func(i, j int) bool { return Newer(out[i].Version, out[j].Version) })
	return out
}

// newest picks the highest version on the channel.
func (s *Service) newest(list []ghRelease, channel string) *Release {
	var best *ghRelease
	for i := range list {
		r := &list[i]
		if r.Draft || (channel == Stable && r.Prerelease) {
			continue
		}
		if _, ok := parse(r.Tag); !ok {
			continue
		}
		if best == nil || Newer(r.Tag, best.Tag) {
			best = r
		}
	}
	if best == nil {
		return nil
	}
	v := strings.TrimPrefix(best.Tag, "v")
	out := &Release{Version: v, Beta: best.Prerelease, Page: best.Page, Published: best.Published}
	has := func(file string) bool {
		return file != "" && slices.ContainsFunc(best.Assets, func(a ghAsset) bool { return a.Name == file })
	}
	out.How = howTo(v, s.Runtime, has)
	// An LXC container is a whole Linux system, with Marrow installed in it as
	// on any other. The rest run Marrow's image.
	if s.Runtime.InContainer && s.Runtime.Kind != "lxc" {
		out.DockerPull = "docker pull " + Image + ":" + v
		return out
	}
	if want := FileFor(v, s.Runtime.OS, s.Runtime.Arch); want != "" {
		for _, a := range best.Assets {
			if a.Name == want {
				out.File, out.FileURL, out.FileSize = a.Name, a.URL, a.Size
			}
		}
	}
	return out
}

// FileFor names the release file for a system, as deploy/packaging/release-files.sh
// names them. Linux gets the archive: which package suits (.deb, .rpm, .apk)
// depends on how Marrow was installed, and the release page lists them all.
func FileFor(version, goos, goarch string) string {
	p := "Marrow-" + version + "-"
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return p + "macOS-Apple-Silicon.dmg"
	case "darwin/amd64":
		return p + "macOS-Intel.dmg"
	case "windows/amd64":
		return p + "Windows-64-bit-Setup.exe"
	case "linux/amd64":
		return p + "Linux-Intel-AMD-64-bit.tar.gz"
	case "linux/arm64":
		return p + "Linux-ARM-64-bit.tar.gz"
	case "linux/arm":
		return p + "Linux-ARM-32-bit.tar.gz"
	}
	return ""
}

// parse reads the three numbers of a version. Anything after them ("-dev",
// "-leo2") is ignored: a local build of 0.1.2 counts as 0.1.2.
func parse(v string) ([3]int, bool) {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// Newer reports whether version a is later than b. A version that cannot be
// read is never newer.
func Newer(a, b string) bool {
	x, ok := parse(a)
	if !ok {
		return false
	}
	y, ok := parse(b)
	if !ok {
		return true
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}
