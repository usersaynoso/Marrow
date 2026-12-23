package subtitles

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/settings"
)

// SettingsKey holds the stored form of Config.
const SettingsKey = "subtitles"

// Config is the subtitle policy.
type Config struct {
	Enabled         bool     `json:"enabled"`
	Languages       []string `json:"languages"` // wanted, ISO 639-1, in order of preference
	HearingImpaired bool     `json:"hearing_impaired"`
	// MinScore: downloads below this match score are left alone (0 to 100).
	MinScore int `json:"min_score"`
	// Providers maps a provider name to its settings; secrets are masked on
	// the way out and encrypted at rest.
	Providers map[string]map[string]string `json:"providers"`
}

type stored struct {
	Enabled         bool     `json:"enabled"`
	Languages       []string `json:"languages"`
	HearingImpaired bool     `json:"hearing_impaired"`
	MinScore        int      `json:"min_score"`
	ProvidersEnc    string   `json:"providers_enc"`
}

// Files is how the service reaches media files; the storage layer provides it.
type Files interface {
	// Open returns something ffmpeg can read (a path or URL), the file's
	// size, and random access for hashing (nil when unavailable).
	Open(ctx context.Context, mediaFileID int64) (src string, size int64, ra io.ReaderAt, done func(), err error)
	// WriteSidecar stores a subtitle beside the media file and returns its key.
	WriteSidecar(ctx context.Context, mediaFileID int64, suffix string, data []byte) (key string, err error)
	ReadSidecar(ctx context.Context, mediaFileID int64, key string) ([]byte, error)
	DeleteSidecar(ctx context.Context, mediaFileID int64, key string) error
}

// Service is the subtitle engine.
type Service struct {
	DB       *db.DB
	Box      *secrets.Box
	Settings *settings.Store
	Log      *slog.Logger
	Files    Files
	FFmpeg   string
	FFprobe  string
	HTTP     *http.Client // for providers; nil uses the guarded default
}

// Config reads the policy with provider secrets in clear text.
func (s *Service) Config(ctx context.Context) Config {
	var st stored
	st.MinScore = 60
	_, _ = s.Settings.Get(ctx, SettingsKey, &st)
	c := Config{Enabled: st.Enabled, Languages: st.Languages, HearingImpaired: st.HearingImpaired, MinScore: st.MinScore, Providers: map[string]map[string]string{}}
	if st.ProvidersEnc != "" {
		_ = s.Box.DecryptJSON(st.ProvidersEnc, &c.Providers)
	}
	if c.Languages == nil {
		c.Languages = []string{}
	}
	return c
}

// SaveConfig stores the policy, encrypting provider settings.
func (s *Service) SaveConfig(ctx context.Context, c Config) error {
	if c.MinScore < 0 || c.MinScore > 100 {
		return errors.New("the minimum score must be between 0 and 100")
	}
	seen := map[string]bool{}
	langs := []string{}
	for _, l := range c.Languages {
		l = strings.ToLower(strings.TrimSpace(l))
		if len(l) != 2 {
			return fmt.Errorf("%q is not a two-letter language code", l)
		}
		if !seen[l] {
			seen[l] = true
			langs = append(langs, l)
		}
	}
	for name := range c.Providers {
		if _, ok := Lookup(name); !ok {
			return fmt.Errorf("unknown subtitle provider %q", name)
		}
	}
	enc, err := s.Box.EncryptJSON(c.Providers)
	if err != nil {
		return err
	}
	return s.Settings.Set(ctx, SettingsKey, stored{Enabled: c.Enabled, Languages: langs, HearingImpaired: c.HearingImpaired, MinScore: c.MinScore, ProvidersEnc: enc})
}

// providers builds every configured provider.
func (s *Service) providers(c Config) []Provider {
	var out []Provider
	names := make([]string, 0, len(c.Providers))
	for n := range c.Providers {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		info, ok := Lookup(n)
		if !ok {
			continue
		}
		p, err := info.New(c.Providers[n], s.HTTP)
		if err != nil {
			continue
		}
		out = append(out, p)
	}
	return out
}

// TestProvider checks one provider's settings.
func (s *Service) TestProvider(ctx context.Context, name string, set map[string]string) error {
	info, ok := Lookup(name)
	if !ok {
		return fmt.Errorf("unknown subtitle provider %q", name)
	}
	p, err := info.New(set, s.HTTP)
	if err != nil {
		return err
	}
	return p.Test(ctx)
}

// ---- embedded streams

var lang3to2 = map[string]string{
	"eng": "en", "fre": "fr", "fra": "fr", "ger": "de", "deu": "de", "spa": "es", "ita": "it", "por": "pt", "dut": "nl", "nld": "nl", "swe": "sv", "nor": "no", "nob": "no", "dan": "da", "fin": "fi",
	"pol": "pl", "rus": "ru", "ukr": "uk", "cze": "cs", "ces": "cs", "slo": "sk", "slk": "sk", "hun": "hu", "rum": "ro", "ron": "ro", "bul": "bg", "gre": "el", "ell": "el", "tur": "tr", "ara": "ar",
	"heb": "he", "hin": "hi", "jpn": "ja", "kor": "ko", "chi": "zh", "zho": "zh", "tha": "th", "vie": "vi", "ind": "id", "may": "ms", "msa": "ms", "hrv": "hr", "srp": "sr", "slv": "sl", "est": "et",
	"lav": "lv", "lit": "lt", "ice": "is", "isl": "is", "cat": "ca", "baq": "eu", "eus": "eu", "glg": "gl", "wel": "cy", "cym": "cy", "gle": "ga", "per": "fa", "fas": "fa", "ben": "bn", "tam": "ta", "tel": "te",
}

// NormaliseLanguage turns ffprobe's three-letter codes into ISO 639-1.
func NormaliseLanguage(code string) string {
	code = strings.ToLower(strings.TrimSpace(code))
	if l, ok := lang3to2[code]; ok {
		return l
	}
	if len(code) == 2 {
		return code
	}
	if i := strings.IndexAny(code, "-_"); i == 2 {
		return code[:2]
	}
	return "und"
}

// Stream is a subtitle stream inside a video file.
type Stream struct {
	Index    int
	Codec    string
	Language string
	Title    string
	Forced   bool
	SDH      bool
}

// Text reports whether the stream can be converted to WebVTT. Bitmap
// subtitles (PGS, VobSub) cannot.
func (st Stream) Text() bool {
	switch st.Codec {
	case "subrip", "ass", "ssa", "webvtt", "mov_text", "text", "srt":
		return true
	}
	return false
}

func (st Stream) format() string {
	switch st.Codec {
	case "subrip", "srt", "text", "mov_text":
		return "srt"
	case "ass", "ssa":
		return "ass"
	case "webvtt":
		return "vtt"
	case "hdmv_pgs_subtitle":
		return "pgs"
	}
	return st.Codec
}

// ErrNoFFmpeg means the ffmpeg tools are not installed where Marrow looks.
var ErrNoFFmpeg = errors.New("ffmpeg is not available - install it or set MARROW_FFMPEG and MARROW_FFPROBE")

// ProbeStreams lists the subtitle streams in a file.
func (s *Service) ProbeStreams(ctx context.Context, src string) ([]Stream, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.FFprobe, "-v", "error", "-print_format", "json", "-show_streams", "-select_streams", "s", src)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, ErrNoFFmpeg
		}
		return nil, fmt.Errorf("ffprobe failed: %s", strings.TrimSpace(firstLine(stderr.String(), err.Error())))
	}
	var doc struct {
		Streams []struct {
			Index       int               `json:"index"`
			Codec       string            `json:"codec_name"`
			Tags        map[string]string `json:"tags"`
			Disposition map[string]int    `json:"disposition"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, err
	}
	streams := make([]Stream, 0, len(doc.Streams))
	for _, st := range doc.Streams {
		tags := map[string]string{}
		for k, v := range st.Tags {
			tags[strings.ToLower(k)] = v
		}
		title := tags["title"]
		lower := strings.ToLower(title)
		streams = append(streams, Stream{Index: st.Index, Codec: st.Codec, Language: NormaliseLanguage(tags["language"]), Title: title,
			Forced: st.Disposition["forced"] == 1 || strings.Contains(lower, "forced"),
			SDH:    st.Disposition["hearing_impaired"] == 1 || strings.Contains(lower, "sdh") || strings.Contains(lower, "hearing")})
	}
	return streams, nil
}

func firstLine(s, fallback string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return fallback
	}
	if i := strings.IndexByte(s, '\n'); i > 0 {
		return s[:i]
	}
	return s
}

// ExtractVTT pulls one text subtitle stream out of a file as WebVTT.
func (s *Service) ExtractVTT(ctx context.Context, src string, streamIndex int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.FFmpeg, "-v", "error", "-nostdin", "-i", src, "-map", fmt.Sprintf("0:%d", streamIndex), "-f", "webvtt", "-")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, ErrNoFFmpeg
		}
		return nil, fmt.Errorf("could not extract the subtitle: %s", firstLine(stderr.String(), err.Error()))
	}
	return out, nil
}

// ScanEmbedded records a file's embedded subtitle streams.
func (s *Service) ScanEmbedded(ctx context.Context, mediaFileID int64) (int, error) {
	src, _, _, done, err := s.Files.Open(ctx, mediaFileID)
	if err != nil {
		return 0, err
	}
	defer done()
	streams, err := s.ProbeStreams(ctx, src)
	if err != nil {
		return 0, err
	}
	err = s.DB.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM subtitle_tracks WHERE media_file_id = ? AND origin = 'embedded'`, mediaFileID); err != nil {
			return err
		}
		for _, st := range streams {
			if _, err := tx.ExecContext(ctx, `INSERT INTO subtitle_tracks (media_file_id, language, format, forced, sdh, origin, stream_index, created_at) VALUES (?, ?, ?, ?, ?, 'embedded', ?, ?)`,
				mediaFileID, st.Language, st.format(), st.Forced, st.SDH, st.Index, db.Now()); err != nil {
				return err
			}
		}
		return nil
	})
	return len(streams), err
}

// ---- provider downloads

type fileInfo struct {
	ID        int64
	ItemID    int64
	Release   string
	Size      int64
	IMDBID    string
	TMDBID    int64
	Title     string
	Year      int
	IsEpisode bool
	Season    int
	Episode   int
}

func (s *Service) fileInfo(ctx context.Context, mediaFileID int64) (*fileInfo, error) {
	var f fileInfo
	var ep sql.NullInt64
	var tmdb sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT f.id, f.media_item_id, f.release_title, f.size_bytes, f.episode_id, m.imdb_id, m.tmdb_id, m.title, m.year FROM media_files f JOIN media_items m ON m.id = f.media_item_id WHERE f.id = ? AND f.trashed_at IS NULL`, mediaFileID).
		Scan(&f.ID, &f.ItemID, &f.Release, &f.Size, &ep, &f.IMDBID, &tmdb, &f.Title, &f.Year)
	if err != nil {
		return nil, errors.New("that file is not in the library")
	}
	f.TMDBID = tmdb.Int64
	if ep.Valid {
		f.IsEpisode = true
		_ = s.DB.QueryRowContext(ctx, `SELECT season_number, episode_number FROM episodes WHERE id = ?`, ep.Int64).Scan(&f.Season, &f.Episode)
	}
	return &f, nil
}

func (s *Service) query(ctx context.Context, f *fileInfo, langs []string) Query {
	q := Query{IMDBID: f.IMDBID, TMDBID: f.TMDBID, Title: f.Title, Year: f.Year, IsEpisode: f.IsEpisode, Season: f.Season, Episode: f.Episode, Languages: langs, ReleaseName: f.Release, SizeBytes: f.Size}
	if _, size, ra, done, err := s.Files.Open(ctx, f.ID); err == nil {
		if ra != nil {
			if h, err := HashFile(ra, size); err == nil {
				q.Hash = h
			}
		}
		done()
	}
	return q
}

// Search lists what providers offer for a file, best match first.
func (s *Service) Search(ctx context.Context, mediaFileID int64, langs []string) ([]Found, []string, error) {
	c := s.Config(ctx)
	provs := s.providers(c)
	if len(provs) == 0 {
		return nil, nil, errors.New("no subtitle provider is set up - add one under Settings > Subtitles")
	}
	f, err := s.fileInfo(ctx, mediaFileID)
	if err != nil {
		return nil, nil, err
	}
	if len(langs) == 0 {
		langs = c.Languages
	}
	q := s.query(ctx, f, langs)
	var all []Found
	var warnings []string
	for _, p := range provs {
		found, err := p.Search(ctx, q)
		if err != nil {
			warnings = append(warnings, p.Name()+": "+err.Error())
			continue
		}
		for i := range found {
			found[i].Score = Score(&found[i], f.Release, c.HearingImpaired)
		}
		all = append(all, found...)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Score > all[j].Score })
	if all == nil {
		all = []Found{}
	}
	return all, warnings, nil
}

// Download fetches one offered subtitle and stores it beside the file.
func (s *Service) Download(ctx context.Context, mediaFileID int64, f Found) (int64, error) {
	c := s.Config(ctx)
	var prov Provider
	for _, p := range s.providers(c) {
		if p.Name() == f.Provider {
			prov = p
		}
	}
	if prov == nil {
		return 0, fmt.Errorf("the %s provider is not set up", f.Provider)
	}
	raw, err := prov.Download(ctx, f)
	if err != nil {
		return 0, err
	}
	cues, err := Parse(raw)
	if err != nil {
		return 0, fmt.Errorf("%s sent something that is not a subtitle", f.Provider)
	}
	suffix := f.Language
	if f.Forced {
		suffix += ".forced"
	}
	if f.HearingImpaired {
		suffix += ".sdh"
	}
	key, err := s.Files.WriteSidecar(ctx, mediaFileID, suffix+".srt", SRT(cues))
	if err != nil {
		return 0, err
	}
	// One provider subtitle per language and kind: replace the old one.
	old, _ := s.DB.Rows(ctx, `SELECT id, storage_key FROM subtitle_tracks WHERE media_file_id = ? AND origin = 'provider' AND language = ? AND forced = ? AND sdh = ?`, mediaFileID, f.Language, f.Forced, f.HearingImpaired)
	for _, o := range old {
		if k, _ := o["storage_key"].(string); k != "" && k != key {
			_ = s.Files.DeleteSidecar(ctx, mediaFileID, k)
		}
		_, _ = s.DB.ExecContext(ctx, `DELETE FROM subtitle_tracks WHERE id = ?`, o["id"])
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO subtitle_tracks (media_file_id, language, format, forced, sdh, origin, provider, storage_key, match_score, created_at) VALUES (?, ?, 'srt', ?, ?, 'provider', ?, ?, ?, ?)`,
		mediaFileID, f.Language, f.Forced, f.HearingImpaired, f.Provider, key, f.Score, db.Now())
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	return id, nil
}

// Fetch downloads the best subtitle for every wanted language a file lacks.
// It returns the languages it added.
func (s *Service) Fetch(ctx context.Context, mediaFileID int64) ([]string, error) {
	c := s.Config(ctx)
	if !c.Enabled || len(c.Languages) == 0 || len(c.Providers) == 0 {
		return nil, nil
	}
	have := map[string]bool{}
	rows, err := s.DB.Rows(ctx, `SELECT language FROM subtitle_tracks WHERE media_file_id = ? AND forced = 0 AND format != 'pgs'`, mediaFileID)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		l, _ := r["language"].(string)
		have[l] = true
	}
	var missing []string
	for _, l := range c.Languages {
		if !have[l] {
			missing = append(missing, l)
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	found, warnings, err := s.Search(ctx, mediaFileID, missing)
	if err != nil {
		return nil, err
	}
	for _, w := range warnings {
		s.Log.Warn("subtitle search", "warning", w)
	}
	var added []string
	for _, lang := range missing {
		tries := 0
		for _, f := range found { // already sorted best first
			if f.Language != lang || f.Forced || f.Score < c.MinScore {
				continue
			}
			if tries++; tries > 2 {
				break
			}
			if _, err := s.Download(ctx, mediaFileID, f); err != nil {
				s.Log.Warn("subtitle download failed", "language", lang, "err", err)
				continue
			}
			added = append(added, lang)
			break
		}
	}
	return added, nil
}

// Track is a subtitle track as the player sees it.
type Track struct {
	ID       int64  `json:"id"`
	FileID   int64  `json:"media_file_id"`
	Language string `json:"language"`
	Format   string `json:"format"`
	Forced   bool   `json:"forced"`
	SDH      bool   `json:"sdh"`
	Origin   string `json:"origin"`
	Provider string `json:"provider"`
	OffsetMS int64  `json:"offset_ms"`
	Score    int    `json:"match_score"`
	// Playable is false for bitmap subtitles, which a browser cannot show.
	Playable    bool `json:"playable"`
	streamIndex sql.NullInt64
	key         string
}

// Tracks lists a file's subtitle tracks.
func (s *Service) Tracks(ctx context.Context, mediaFileID int64) ([]Track, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, media_file_id, language, format, forced, sdh, origin, provider, offset_ms, match_score, stream_index, storage_key FROM subtitle_tracks WHERE media_file_id = ? ORDER BY origin = 'embedded' DESC, language, id`, mediaFileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Track{}
	for rows.Next() {
		var t Track
		if err := rows.Scan(&t.ID, &t.FileID, &t.Language, &t.Format, &t.Forced, &t.SDH, &t.Origin, &t.Provider, &t.OffsetMS, &t.Score, &t.streamIndex, &t.key); err != nil {
			return nil, err
		}
		t.Playable = t.Format == "srt" || t.Format == "ass" || t.Format == "vtt"
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Service) track(ctx context.Context, id int64) (*Track, error) {
	var t Track
	err := s.DB.QueryRowContext(ctx, `SELECT id, media_file_id, language, format, forced, sdh, origin, provider, offset_ms, match_score, stream_index, storage_key FROM subtitle_tracks WHERE id = ?`, id).
		Scan(&t.ID, &t.FileID, &t.Language, &t.Format, &t.Forced, &t.SDH, &t.Origin, &t.Provider, &t.OffsetMS, &t.Score, &t.streamIndex, &t.key)
	if err != nil {
		return nil, errors.New("that subtitle track no longer exists")
	}
	return &t, nil
}

// VTT renders a track as WebVTT with its offset applied.
func (s *Service) VTT(ctx context.Context, trackID int64) ([]byte, error) {
	t, err := s.track(ctx, trackID)
	if err != nil {
		return nil, err
	}
	var raw []byte
	if t.Origin == "embedded" {
		if t.Format == "pgs" || !t.streamIndex.Valid {
			return nil, errors.New("picture-based subtitles cannot be shown in the browser")
		}
		src, _, _, done, err := s.Files.Open(ctx, t.FileID)
		if err != nil {
			return nil, err
		}
		defer done()
		if raw, err = s.ExtractVTT(ctx, src, int(t.streamIndex.Int64)); err != nil {
			return nil, err
		}
	} else if raw, err = s.Files.ReadSidecar(ctx, t.FileID, t.key); err != nil {
		return nil, err
	}
	return Convert(raw, t.OffsetMS)
}

// SetOffset stores a timing correction for a track, in milliseconds.
func (s *Service) SetOffset(ctx context.Context, trackID, offsetMS int64) error {
	if offsetMS < -600000 || offsetMS > 600000 {
		return errors.New("the offset must be within ten minutes either way")
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE subtitle_tracks SET offset_ms = ? WHERE id = ?`, offsetMS, trackID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("that subtitle track no longer exists")
	}
	return nil
}

// Delete removes a downloaded or sidecar track. Embedded streams stay.
func (s *Service) Delete(ctx context.Context, trackID int64) error {
	t, err := s.track(ctx, trackID)
	if err != nil {
		return err
	}
	if t.Origin == "embedded" {
		return errors.New("embedded subtitles are part of the video file and cannot be removed")
	}
	if t.key != "" {
		_ = s.Files.DeleteSidecar(ctx, t.FileID, t.key)
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM subtitle_tracks WHERE id = ?`, trackID)
	return err
}
