// Package mediasync keeps Plex, Jellyfin and Emby in step with the library:
// it tells them to rescan a folder when a file arrives or goes, and finds a
// title on them so a file the browser cannot play can be opened there.
package mediasync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/netguard"
	"github.com/usersaynoso/marrow/internal/secrets"
)

// Kinds lists the supported media servers.
var Kinds = []string{"plex", "jellyfin", "emby"}

// Target is one media server.
type Target struct {
	ID      int64
	Name    string
	Kind    string
	Enabled bool
	URL     string // as Marrow reaches it
	Public  string // as a browser reaches it; defaults to URL
	Token   string
	// A library path as Marrow sees it, and the same folder as the media
	// server sees it. Blank means they see the same paths.
	PathFrom string
	PathTo   string
}

// Service talks to the media servers.
type Service struct {
	DB   *db.DB
	Box  *secrets.Box
	Log  *slog.Logger
	HTTP *http.Client
}

func (s *Service) client() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return netguard.Default(netguard.LAN)
}

func cfgString(cfg map[string]any, key string) string {
	v, _ := cfg[key].(string)
	return strings.TrimSpace(v)
}

// FromConfig builds a target from stored settings.
func FromConfig(kind string, cfg map[string]any) (Target, error) {
	t := Target{Kind: kind, Enabled: true, URL: strings.TrimRight(cfgString(cfg, "url"), "/"), Public: strings.TrimRight(cfgString(cfg, "public_url"), "/"),
		Token: cfgString(cfg, "token"), PathFrom: strings.TrimRight(cfgString(cfg, "path_from"), "/"), PathTo: strings.TrimRight(cfgString(cfg, "path_to"), "/")}
	ok := false
	for _, k := range Kinds {
		ok = ok || k == kind
	}
	if !ok {
		return t, fmt.Errorf("unknown media server kind %q", kind)
	}
	u, err := url.Parse(t.URL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return t, errors.New("the address must start with http:// or https://")
	}
	if t.Token == "" {
		if kind == "plex" {
			return t, errors.New("a Plex token is required")
		}
		return t, errors.New("an API key is required")
	}
	if (t.PathFrom == "") != (t.PathTo == "") {
		return t, errors.New("fill in both halves of the path mapping, or neither")
	}
	if t.Public == "" {
		t.Public = t.URL
	}
	return t, nil
}

// Targets returns the enabled media servers.
func (s *Service) Targets(ctx context.Context) ([]Target, error) { return s.targets(ctx) }

func (s *Service) targets(ctx context.Context) ([]Target, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, name, kind, enabled, config_enc FROM sync_targets WHERE enabled = 1 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Target
	for rows.Next() {
		var id int64
		var name, kind, enc string
		var enabled bool
		if err := rows.Scan(&id, &name, &kind, &enabled, &enc); err != nil {
			return nil, err
		}
		cfg := map[string]any{}
		if enc != "" {
			if err := s.Box.DecryptJSON(enc, &cfg); err != nil {
				s.Log.Warn("media server settings cannot be read", "name", name)
				continue
			}
		}
		t, err := FromConfig(kind, cfg)
		if err != nil {
			s.Log.Warn("media server is not set up properly", "name", name, "err", err)
			continue
		}
		t.ID, t.Name = id, name
		out = append(out, t)
	}
	return out, rows.Err()
}

// mapPath translates a path Marrow sees into the one the media server sees.
func (t Target) mapPath(p string) string {
	if t.PathFrom == "" {
		return p
	}
	if p == t.PathFrom || strings.HasPrefix(p, t.PathFrom+"/") {
		return t.PathTo + strings.TrimPrefix(p, t.PathFrom)
	}
	return p
}

func (s *Service) do(ctx context.Context, t Target, method, p string, query url.Values, body any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	u := t.URL + p
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if t.Kind == "plex" {
		req.Header.Set("X-Plex-Token", t.Token)
		req.Header.Set("X-Plex-Product", "Marrow")
		req.Header.Set("X-Plex-Client-Identifier", "marrow")
	} else {
		req.Header.Set("X-Emby-Token", t.Token)
	}
	res, err := s.client().Do(req)
	if err != nil {
		return fmt.Errorf("could not reach %s: %w", firstOf(t.Name, t.URL), err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	switch {
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		if t.Kind == "plex" {
			return errors.New("Plex refused the token")
		}
		return errors.New("the server refused the API key")
	case res.StatusCode >= 300:
		return fmt.Errorf("%s answered HTTP %d", firstOf(t.Name, t.URL), res.StatusCode)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("%s sent something unexpected - is the address right?", firstOf(t.Name, t.URL))
		}
	}
	return nil
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

type plexSections struct {
	MediaContainer struct {
		Directory []struct {
			Key      string `json:"key"`
			Title    string `json:"title"`
			Type     string `json:"type"`
			Location []struct {
				Path string `json:"path"`
			} `json:"Location"`
		} `json:"Directory"`
	} `json:"MediaContainer"`
}

type plexIdentity struct {
	MediaContainer struct {
		MachineIdentifier string `json:"machineIdentifier"`
		Version           string `json:"version"`
	} `json:"MediaContainer"`
}

type embyInfo struct {
	ServerName string `json:"ServerName"`
	Version    string `json:"Version"`
	ID         string `json:"Id"`
}

// Test checks a server can be reached and signed in to. It returns a line
// describing what it found.
func (s *Service) Test(ctx context.Context, t Target) (string, error) {
	if t.Kind == "plex" {
		var id plexIdentity
		if err := s.do(ctx, t, "GET", "/identity", nil, nil, &id); err != nil {
			return "", err
		}
		if id.MediaContainer.MachineIdentifier == "" {
			return "", errors.New("that address did not answer as a Plex server")
		}
		var sec plexSections
		if err := s.do(ctx, t, "GET", "/library/sections", nil, nil, &sec); err != nil {
			return "", err
		}
		n := len(sec.MediaContainer.Directory)
		msg := fmt.Sprintf("Plex %s, %d %s", id.MediaContainer.Version, n, plural(n, "library", "libraries"))
		if t.PathFrom == "" && n > 0 {
			var paths []string
			for _, d := range sec.MediaContainer.Directory {
				for _, l := range d.Location {
					paths = append(paths, l.Path)
				}
			}
			msg += ". It reads from: " + strings.Join(paths, ", ")
		}
		return msg, nil
	}
	var info embyInfo
	if err := s.do(ctx, t, "GET", "/System/Info", nil, nil, &info); err != nil {
		return "", err
	}
	if info.ID == "" {
		return "", fmt.Errorf("that address did not answer as %s", title(t.Kind))
	}
	return fmt.Sprintf("%s %s (%s)", title(t.Kind), info.Version, info.ServerName), nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func title(kind string) string {
	switch kind {
	case "plex":
		return "Plex"
	case "jellyfin":
		return "Jellyfin"
	case "emby":
		return "Emby"
	}
	return kind
}

// Refresh tells every media server that a library folder has changed.
// localPath is the folder as Marrow sees it. Failures are logged, not
// returned: a media server being down must never hold up an import.
func (s *Service) Refresh(ctx context.Context, localPath string) {
	targets, err := s.targets(ctx)
	if err != nil {
		s.Log.Warn("could not load media servers", "err", err)
		return
	}
	for _, t := range targets {
		if err := s.refresh(ctx, t, localPath); err != nil {
			s.Log.Warn("media server refresh failed", "server", t.Name, "err", err)
		} else {
			s.Log.Debug("media server refreshed", "server", t.Name, "path", localPath)
		}
	}
}

func (s *Service) refresh(ctx context.Context, t Target, localPath string) error {
	p := t.mapPath(localPath)
	if t.Kind != "plex" {
		return s.do(ctx, t, "POST", "/Library/Media/Updated", nil, map[string]any{"Updates": []map[string]string{{"Path": p, "UpdateType": "Modified"}}}, nil)
	}
	var sec plexSections
	if err := s.do(ctx, t, "GET", "/library/sections", nil, nil, &sec); err != nil {
		return err
	}
	for _, d := range sec.MediaContainer.Directory {
		for _, l := range d.Location {
			root := strings.TrimRight(l.Path, "/")
			if p == root || strings.HasPrefix(p, root+"/") {
				// A partial scan of just this folder.
				return s.do(ctx, t, "GET", "/library/sections/"+d.Key+"/refresh", url.Values{"path": {p}}, nil, nil)
			}
		}
	}
	return fmt.Errorf("no Plex library contains %s - if Plex sees the folder under another path, add a path mapping", p)
}

// Link opens a title on a media server.
type Link struct {
	Server string `json:"server"`
	Kind   string `json:"kind"`
	URL    string `json:"url"`
}

// Links finds a title on each media server. Servers that do not have it are
// left out.
func (s *Service) Links(ctx context.Context, mediaType, name string, year int, tmdbID int64) []Link {
	targets, err := s.targets(ctx)
	if err != nil {
		return nil
	}
	out := []Link{}
	for _, t := range targets {
		u, err := s.find(ctx, t, mediaType, name, year, tmdbID)
		if err != nil {
			s.Log.Debug("media server lookup failed", "server", t.Name, "err", err)
			continue
		}
		if u != "" {
			out = append(out, Link{Server: t.Name, Kind: t.Kind, URL: u})
		}
	}
	return out
}

func (s *Service) find(ctx context.Context, t Target, mediaType, name string, year int, tmdbID int64) (string, error) {
	if t.Kind == "plex" {
		var id plexIdentity
		if err := s.do(ctx, t, "GET", "/identity", nil, nil, &id); err != nil {
			return "", err
		}
		var sec plexSections
		if err := s.do(ctx, t, "GET", "/library/sections", nil, nil, &sec); err != nil {
			return "", err
		}
		want, typ := "movie", "1"
		if mediaType == "tv" {
			want, typ = "show", "2"
		}
		for _, d := range sec.MediaContainer.Directory {
			if d.Type != want {
				continue
			}
			var res struct {
				MediaContainer struct {
					Metadata []struct {
						RatingKey string `json:"ratingKey"`
						Title     string `json:"title"`
						Year      int    `json:"year"`
					} `json:"Metadata"`
				} `json:"MediaContainer"`
			}
			if err := s.do(ctx, t, "GET", "/library/sections/"+d.Key+"/all", url.Values{"type": {typ}, "title": {name}}, nil, &res); err != nil {
				return "", err
			}
			for _, m := range res.MediaContainer.Metadata {
				if year == 0 || m.Year == 0 || abs(m.Year-year) <= 1 {
					return t.Public + "/web/index.html#!/server/" + id.MediaContainer.MachineIdentifier + "/details?key=" + url.QueryEscape("/library/metadata/"+m.RatingKey), nil
				}
			}
		}
		return "", nil
	}
	var info embyInfo
	if err := s.do(ctx, t, "GET", "/System/Info", nil, nil, &info); err != nil {
		return "", err
	}
	types := "Movie"
	if mediaType == "tv" {
		types = "Series"
	}
	var res struct {
		Items []struct {
			ID             string            `json:"Id"`
			Name           string            `json:"Name"`
			ProductionYear int               `json:"ProductionYear"`
			ProviderIDs    map[string]string `json:"ProviderIds"`
		} `json:"Items"`
	}
	if err := s.do(ctx, t, "GET", "/Items", url.Values{"Recursive": {"true"}, "IncludeItemTypes": {types}, "SearchTerm": {name}, "Fields": {"ProviderIds"}, "Limit": {"20"}}, nil, &res); err != nil {
		return "", err
	}
	pick := ""
	for _, it := range res.Items {
		for k, v := range it.ProviderIDs {
			if strings.EqualFold(k, "tmdb") && tmdbID > 0 && v == strconv.FormatInt(tmdbID, 10) {
				pick = it.ID
			}
		}
	}
	if pick == "" {
		for _, it := range res.Items {
			if strings.EqualFold(it.Name, name) && (year == 0 || it.ProductionYear == 0 || abs(it.ProductionYear-year) <= 1) {
				pick = it.ID
				break
			}
		}
	}
	if pick == "" {
		return "", nil
	}
	page := "details"
	if t.Kind == "emby" {
		page = "item"
	}
	return t.Public + "/web/index.html#!/" + page + "?id=" + url.QueryEscape(pick) + "&serverId=" + url.QueryEscape(info.ID), nil
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// Dir is the folder a media server should rescan for a file.
func Dir(fileKey string) string { return path.Dir(fileKey) }
