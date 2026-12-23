package subtitles

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/logx"
	"github.com/usersaynoso/marrow/internal/netguard"
	"github.com/usersaynoso/marrow/internal/release"
)

// Query describes the video subtitles are wanted for.
type Query struct {
	IMDBID      string // of the film, or of the series for an episode
	TMDBID      int64
	Title       string
	Year        int
	Season      int // 0 with Episode 0 for films
	Episode     int
	IsEpisode   bool
	Languages   []string // ISO 639-1
	ReleaseName string
	Hash        string // OpenSubtitles hash, when the file could be read
	SizeBytes   int64
}

// Found is one subtitle a provider offers.
type Found struct {
	Provider        string `json:"provider"`
	ID              string `json:"id"`
	Language        string `json:"language"`
	ReleaseName     string `json:"release_name"`
	HearingImpaired bool   `json:"hearing_impaired"`
	Forced          bool   `json:"forced"`
	HashMatch       bool   `json:"hash_match"`
	Trusted         bool   `json:"trusted"`
	Downloads       int    `json:"downloads"`
	Score           int    `json:"score"`
}

// Provider is a subtitle source.
type Provider interface {
	Name() string
	Search(ctx context.Context, q Query) ([]Found, error)
	Download(ctx context.Context, f Found) ([]byte, error)
	Test(ctx context.Context) error
}

// Factory builds a provider from its settings.
type Factory func(settings map[string]string, client *http.Client) (Provider, error)

// ProviderInfo describes a provider for the settings screen.
type ProviderInfo struct {
	Name   string          `json:"name"`
	Label  string          `json:"label"`
	Fields []ProviderField `json:"fields"`
	New    Factory         `json:"-"`
}

// ProviderField is one setting a provider needs.
type ProviderField struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Secret bool   `json:"secret"`
	Hint   string `json:"hint,omitempty"`
}

var (
	regMu    sync.RWMutex
	registry = map[string]ProviderInfo{}
)

// Register adds a provider to the registry. Providers register themselves
// from init, so adding one is a single file.
func Register(p ProviderInfo) {
	regMu.Lock()
	registry[p.Name] = p
	regMu.Unlock()
}

// Providers lists the registry in name order.
func Providers() []ProviderInfo {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]ProviderInfo, 0, len(registry))
	for _, p := range registry {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Lookup finds a registered provider.
func Lookup(name string) (ProviderInfo, bool) {
	regMu.RLock()
	defer regMu.RUnlock()
	p, ok := registry[name]
	return p, ok
}

// Score rates how well a subtitle fits a release, 0 to 100. A hash match is
// near-certain sync; otherwise shared release traits are the evidence.
func Score(f *Found, releaseName string, wantHI bool) int {
	score := 40
	if f.HashMatch {
		score += 45
	}
	if releaseName != "" && f.ReleaseName != "" {
		a, b := release.Parse(releaseName), release.Parse(f.ReleaseName)
		if a.Group != "" && strings.EqualFold(a.Group, b.Group) {
			score += 25
		}
		if a.Source != "" && a.Source == b.Source {
			score += 12
		}
		if a.Resolution != 0 && a.Resolution == b.Resolution {
			score += 5
		}
		if a.Edition != b.Edition {
			score -= 10 // an extended cut will drift
		}
	}
	if f.Trusted {
		score += 5
	}
	if f.HearingImpaired != wantHI {
		score -= 5
	}
	switch {
	case f.Downloads > 10000:
		score += 5
	case f.Downloads > 1000:
		score += 3
	}
	return max(0, min(100, score))
}

// HashFile computes the OpenSubtitles hash: the file size plus the 64-bit
// sums of its first and last 64 KiB.
func HashFile(r io.ReaderAt, size int64) (string, error) {
	const chunk = 65536
	if size < chunk*2 {
		return "", errors.New("the file is too small to hash")
	}
	sum := uint64(size)
	buf := make([]byte, chunk)
	for _, off := range []int64{0, size - chunk} {
		if _, err := r.ReadAt(buf, off); err != nil && err != io.EOF {
			return "", err
		}
		for i := 0; i < chunk; i += 8 {
			sum += binary.LittleEndian.Uint64(buf[i:])
		}
	}
	return fmt.Sprintf("%016x", sum), nil
}

// ------------------------------------------------------ OpenSubtitles.com

type openSubtitles struct {
	base     string
	apiKey   string
	username string
	password string
	http     *http.Client

	mu    sync.Mutex
	token string
}

func init() {
	Register(ProviderInfo{Name: "opensubtitles", Label: "OpenSubtitles.com", New: newOpenSubtitles, Fields: []ProviderField{
		{Key: "api_key", Label: "API key", Secret: true, Hint: "Create a consumer at opensubtitles.com/consumers."},
		{Key: "username", Label: "Username"},
		{Key: "password", Label: "Password", Secret: true, Hint: "Downloads need an account; searching does not."},
	}})
}

func newOpenSubtitles(s map[string]string, client *http.Client) (Provider, error) {
	if strings.TrimSpace(s["api_key"]) == "" {
		return nil, errors.New("OpenSubtitles needs an API key")
	}
	o := &openSubtitles{base: "https://api.opensubtitles.com/api/v1", apiKey: strings.TrimSpace(s["api_key"]), username: strings.TrimSpace(s["username"]), password: s["password"], http: client}
	if b := strings.TrimRight(s["base_url"], "/"); b != "" {
		o.base = b
	}
	if o.http == nil {
		o.http = netguard.Client(netguard.Public, 30*time.Second)
	}
	logx.RegisterSecret(o.apiKey)
	if o.password != "" {
		logx.RegisterSecret(o.password)
	}
	return o, nil
}

func (o *openSubtitles) Name() string { return "opensubtitles" }

func (o *openSubtitles) do(ctx context.Context, method, path string, body any, auth bool, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, o.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Api-Key", o.apiKey)
	req.Header.Set("User-Agent", "Marrow v1.0")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth {
		o.mu.Lock()
		tok := o.token
		o.mu.Unlock()
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := o.http.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach OpenSubtitles: %s", logx.Redact(err.Error()))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errUnauthorised
	case resp.StatusCode == http.StatusForbidden:
		return errors.New("OpenSubtitles rejected the API key")
	case resp.StatusCode == http.StatusNotAcceptable:
		return errors.New("the OpenSubtitles daily download allowance is used up")
	case resp.StatusCode == http.StatusTooManyRequests:
		return errors.New("OpenSubtitles asked Marrow to slow down")
	case resp.StatusCode >= 300:
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		return fmt.Errorf("OpenSubtitles answered %d %s", resp.StatusCode, e.Message)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

var errUnauthorised = errors.New("OpenSubtitles rejected the username or password")

func (o *openSubtitles) login(ctx context.Context) error {
	if o.username == "" {
		return errors.New("downloading from OpenSubtitles needs a username and password")
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := o.do(ctx, http.MethodPost, "/login", map[string]string{"username": o.username, "password": o.password}, false, &out); err != nil {
		return err
	}
	if out.Token == "" {
		return errUnauthorised
	}
	o.mu.Lock()
	o.token = out.Token
	o.mu.Unlock()
	return nil
}

func (o *openSubtitles) Test(ctx context.Context) error {
	if o.username != "" {
		return o.login(ctx)
	}
	return o.do(ctx, http.MethodGet, "/infos/formats", nil, false, nil)
}

func imdbNumber(id string) string {
	return strings.TrimLeft(strings.TrimPrefix(id, "tt"), "0")
}

func (o *openSubtitles) Search(ctx context.Context, q Query) ([]Found, error) {
	p := url.Values{}
	if len(q.Languages) > 0 {
		langs := append([]string(nil), q.Languages...)
		sort.Strings(langs)
		p.Set("languages", strings.Join(langs, ","))
	}
	switch {
	case q.IsEpisode:
		switch {
		case q.IMDBID != "":
			p.Set("parent_imdb_id", imdbNumber(q.IMDBID))
		case q.TMDBID > 0:
			p.Set("parent_tmdb_id", strconv.FormatInt(q.TMDBID, 10))
		default:
			p.Set("query", strings.ToLower(q.Title))
		}
		p.Set("season_number", strconv.Itoa(q.Season))
		p.Set("episode_number", strconv.Itoa(q.Episode))
	case q.IMDBID != "":
		p.Set("imdb_id", imdbNumber(q.IMDBID))
	case q.TMDBID > 0:
		p.Set("tmdb_id", strconv.FormatInt(q.TMDBID, 10))
	default:
		p.Set("query", strings.ToLower(q.Title))
		if q.Year > 0 {
			p.Set("year", strconv.Itoa(q.Year))
		}
	}
	if q.Hash != "" {
		p.Set("moviehash", q.Hash)
	}
	var out struct {
		Data []struct {
			Attributes struct {
				Language      string `json:"language"`
				HI            bool   `json:"hearing_impaired"`
				ForeignOnly   bool   `json:"foreign_parts_only"`
				Release       string `json:"release"`
				Downloads     int    `json:"download_count"`
				HashMatch     bool   `json:"moviehash_match"`
				FromTrusted   bool   `json:"from_trusted"`
				AITranslated  bool   `json:"ai_translated"`
				MachineTransl bool   `json:"machine_translated"`
				Files         []struct {
					ID   int64  `json:"file_id"`
					Name string `json:"file_name"`
				} `json:"files"`
			} `json:"attributes"`
		} `json:"data"`
	}
	// The API redirects unless parameters are sorted and lower-case;
	// url.Values.Encode sorts them.
	if err := o.do(ctx, http.MethodGet, "/subtitles?"+p.Encode(), nil, false, &out); err != nil {
		return nil, err
	}
	found := []Found{}
	for _, d := range out.Data {
		a := d.Attributes
		if len(a.Files) == 0 || a.AITranslated || a.MachineTransl {
			continue
		}
		rel := a.Release
		if rel == "" {
			rel = a.Files[0].Name
		}
		found = append(found, Found{Provider: o.Name(), ID: strconv.FormatInt(a.Files[0].ID, 10), Language: strings.ToLower(a.Language), ReleaseName: rel, HearingImpaired: a.HI, Forced: a.ForeignOnly, HashMatch: a.HashMatch, Trusted: a.FromTrusted, Downloads: a.Downloads})
	}
	return found, nil
}

func (o *openSubtitles) Download(ctx context.Context, f Found) ([]byte, error) {
	id, err := strconv.ParseInt(f.ID, 10, 64)
	if err != nil {
		return nil, errors.New("not an OpenSubtitles file id")
	}
	var out struct {
		Link string `json:"link"`
	}
	for attempt := 0; attempt < 2; attempt++ {
		o.mu.Lock()
		have := o.token != ""
		o.mu.Unlock()
		if !have {
			if err := o.login(ctx); err != nil {
				return nil, err
			}
		}
		err = o.do(ctx, http.MethodPost, "/download", map[string]any{"file_id": id, "sub_format": "srt"}, true, &out)
		if errors.Is(err, errUnauthorised) && attempt == 0 {
			o.mu.Lock()
			o.token = ""
			o.mu.Unlock()
			continue
		}
		break
	}
	if err != nil {
		return nil, err
	}
	if out.Link == "" {
		return nil, errors.New("OpenSubtitles returned no download link")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, out.Link, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Marrow v1.0")
	resp, err := o.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not fetch the subtitle: %s", logx.Redact(err.Error()))
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("the subtitle download answered %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}
