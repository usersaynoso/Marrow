// Package naming turns a library item into a folder and file name. Presets
// cover the layouts media servers expect; a template of {Tokens} is there for
// anyone who wants something else.
package naming

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Media is everything a template can draw on.
type Media struct {
	Type   string // movie or tv
	Title  string
	Year   int
	TmdbID int64
	TvdbID int64
	ImdbID string

	Resolution int
	Source     string
	Codec      string
	Audio      string
	HDR        string
	Group      string
	Edition    string
	Original   string // the release name, without extension

	Season       int
	Episodes     []int
	EpisodeTitle string
	AirDate      string
	Absolute     int
}

// Preset is a named pair of templates. A template is a path relative to the
// root folder, without the file extension.
type Preset struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Note  string `json:"note"`
	Movie string `json:"movie"`
	TV    string `json:"tv"`
}

// Presets are the built-in layouts, the default first.
var Presets = []Preset{
	{ID: "plex_clean", Label: "Plex and Jellyfin (recommended)", Note: "Tidy names every media server recognises.",
		Movie: "{Title} ({Year})/{Title} ({Year}) [{Quality}]",
		TV:    "{Title} ({Year})/Season {Season:00}/{Title} ({Year}) - S{Season:00}E{Episode:00} - {EpisodeTitle} [{Quality}]"},
	{ID: "plex_ids", Label: "Plex, with IDs", Note: "Adds the TMDB or TVDB ID to the folder so Plex never mismatches a title.",
		Movie: "{Title} ({Year}) {PlexId}/{Title} ({Year}) [{Quality}]",
		TV:    "{Title} ({Year}) {PlexId}/Season {Season:00}/{Title} ({Year}) - S{Season:00}E{Episode:00} - {EpisodeTitle} [{Quality}]"},
	{ID: "jellyfin_ids", Label: "Jellyfin and Emby, with IDs", Note: "Adds the ID in the form Jellyfin and Emby read.",
		Movie: "{Title} ({Year}) {JellyfinId}/{Title} ({Year}) - {Quality}",
		TV:    "{Title} ({Year}) {JellyfinId}/Season {Season:00}/{Title} S{Season:00}E{Episode:00} {EpisodeTitle}"},
	{ID: "minimal", Label: "Minimal", Note: "Title and year only.",
		Movie: "{Title} ({Year})/{Title} ({Year})",
		TV:    "{Title}/Season {Season:00}/{Title} - S{Season:00}E{Episode:00}"},
	{ID: "original", Label: "Keep release names", Note: "Files keep the name they were released with, inside tidy folders.",
		Movie: "{Title} ({Year})/{Original}",
		TV:    "{Title} ({Year})/Season {Season:00}/{Original}"},
}

// DefaultPreset is used when a root folder names none.
const DefaultPreset = "plex_clean"

// Tokens documents every token, for the editor.
var Tokens = []struct {
	Token string `json:"token"`
	Note  string `json:"note"`
	TV    bool   `json:"tv_only"`
}{
	{"{Title}", "The film or series title", false},
	{"{Year}", "Release year, or the year a series began", false},
	{"{Quality}", "Source and resolution, e.g. Bluray-1080p", false},
	{"{Resolution}", "e.g. 1080p", false},
	{"{Source}", "e.g. WEBDL, Bluray", false},
	{"{Codec}", "Video codec, e.g. x265", false},
	{"{Audio}", "Audio codec, e.g. EAC3", false},
	{"{HDR}", "HDR format, when there is one", false},
	{"{Group}", "Release group", false},
	{"{Edition}", "e.g. Director's Cut", false},
	{"{Original}", "The release name as downloaded", false},
	{"{TmdbId}", "TMDB number", false},
	{"{TvdbId}", "TVDB number", false},
	{"{ImdbId}", "IMDb ID", false},
	{"{PlexId}", "ID tag in Plex's form: {tmdb-603}", false},
	{"{JellyfinId}", "ID tag in Jellyfin's form: [tmdbid-603]", false},
	{"{Season:00}", "Season number, padded", true},
	{"{Episode:00}", "Episode number, padded. Double episodes become 01-E02", true},
	{"{EpisodeTitle}", "Episode title", true},
	{"{AirDate}", "Air date, for daily shows", true},
	{"{Absolute:000}", "Absolute episode number, for anime", true},
}

var known = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range Tokens {
		name := strings.Trim(t.Token, "{}")
		if i := strings.Index(name, ":"); i >= 0 {
			name = name[:i]
		}
		m[strings.ToLower(name)] = true
	}
	// Friendlier spellings of the same things.
	for _, alias := range []string{"series", "seriesyear", "releasegroup"} {
		m[alias] = true
	}
	return m
}()

var reToken = regexp.MustCompile(`\{([A-Za-z]+)(?::(0+))?\}`)

// Template returns the template for a preset and media type; custom wins.
func Template(preset, custom, mediaType string) string {
	if strings.TrimSpace(custom) != "" {
		return strings.TrimSpace(custom)
	}
	for _, p := range Presets {
		if p.ID == preset {
			if mediaType == "tv" {
				return p.TV
			}
			return p.Movie
		}
	}
	return Template(DefaultPreset, "", mediaType)
}

// Validate checks a custom template before it is saved.
func Validate(tmpl, mediaType string) error {
	tmpl = strings.TrimSpace(tmpl)
	if tmpl == "" {
		return nil
	}
	used := map[string]bool{}
	for _, m := range reToken.FindAllStringSubmatch(tmpl, -1) {
		name := strings.ToLower(m[1])
		if !known[name] {
			return fmt.Errorf("{%s} is not a token Marrow knows", m[1])
		}
		used[name] = true
	}
	rest := reToken.ReplaceAllString(tmpl, "")
	if strings.ContainsAny(rest, "{}") {
		return fmt.Errorf("the template has a stray { or } - tokens look like {Title} or {Season:00}")
	}
	if strings.Contains(tmpl, "..") || strings.HasPrefix(tmpl, "/") || strings.Contains(tmpl, "\\") {
		return fmt.Errorf("the template must be a path inside the root folder, with / between folders")
	}
	if !used["title"] && !used["series"] && !used["original"] {
		return fmt.Errorf("the template needs {Title} or {Original}, or every file would get the same name")
	}
	if mediaType == "tv" {
		if !used["original"] && !(used["season"] && used["episode"]) && !used["airdate"] && !used["absolute"] {
			return fmt.Errorf("a series template needs {Season:00} and {Episode:00} (or {AirDate}, {Absolute:000} or {Original}), or episodes would overwrite each other")
		}
	}
	return nil
}

var sourceLabels = map[string]string{
	"remux": "Remux", "bluray": "Bluray", "webdl": "WEBDL", "webrip": "WEBRip", "hdtv": "HDTV", "dvd": "DVD", "sdtv": "SDTV",
	"cam": "CAM", "ts": "TS", "tc": "TC", "scr": "SCR", "bdrip": "BDRip", "hdrip": "HDRip",
}

var codecLabels = map[string]string{"h264": "x264", "hevc": "x265", "av1": "AV1", "xvid": "XviD", "mpeg2": "MPEG2", "vc1": "VC1", "vp9": "VP9"}

var audioLabels = map[string]string{"aac": "AAC", "ac3": "AC3", "eac3": "EAC3", "dts": "DTS", "dtshd": "DTS-HD", "truehd": "TrueHD", "opus": "Opus", "flac": "FLAC", "mp3": "MP3", "pcm": "PCM"}

var hdrLabels = map[string]string{"hdr": "HDR", "hdr10plus": "HDR10+", "dv": "DV", "hlg": "HLG"}

func label(m map[string]string, v string) string {
	if l, ok := m[strings.ToLower(v)]; ok {
		return l
	}
	return v
}

func pad(n int, zeros string) string {
	if zeros == "" {
		return strconv.Itoa(n)
	}
	return fmt.Sprintf("%0*d", len(zeros), n)
}

func (m *Media) value(name, zeros string) string {
	res := ""
	if m.Resolution > 0 {
		res = strconv.Itoa(m.Resolution) + "p"
	}
	switch name {
	case "title", "series":
		return m.Title
	case "year", "seriesyear":
		if m.Year > 0 {
			return strconv.Itoa(m.Year)
		}
	case "quality":
		src := label(sourceLabels, m.Source)
		switch {
		case src != "" && res != "":
			return src + "-" + res
		case src != "":
			return src
		}
		return res
	case "resolution":
		return res
	case "source":
		return label(sourceLabels, m.Source)
	case "codec":
		return label(codecLabels, m.Codec)
	case "audio":
		return label(audioLabels, m.Audio)
	case "hdr":
		return label(hdrLabels, m.HDR)
	case "group", "releasegroup":
		return m.Group
	case "edition":
		return m.Edition
	case "original":
		return m.Original
	case "tmdbid":
		if m.TmdbID > 0 {
			return strconv.FormatInt(m.TmdbID, 10)
		}
	case "tvdbid":
		if m.TvdbID > 0 {
			return strconv.FormatInt(m.TvdbID, 10)
		}
	case "imdbid":
		return m.ImdbID
	case "plexid":
		switch {
		case m.Type == "tv" && m.TvdbID > 0:
			return fmt.Sprintf("{tvdb-%d}", m.TvdbID)
		case m.TmdbID > 0:
			return fmt.Sprintf("{tmdb-%d}", m.TmdbID)
		case m.ImdbID != "":
			return "{imdb-" + m.ImdbID + "}"
		}
	case "jellyfinid":
		switch {
		case m.Type == "tv" && m.TvdbID > 0:
			return fmt.Sprintf("[tvdbid-%d]", m.TvdbID)
		case m.TmdbID > 0:
			return fmt.Sprintf("[tmdbid-%d]", m.TmdbID)
		case m.ImdbID != "":
			return "[imdbid-" + m.ImdbID + "]"
		}
	case "season":
		return pad(m.Season, zeros)
	case "episode":
		eps := append([]int(nil), m.Episodes...)
		sort.Ints(eps)
		parts := make([]string, len(eps))
		for i, e := range eps {
			parts[i] = pad(e, zeros)
		}
		// S01E01-E02 is the form Plex, Jellyfin and Kodi all read.
		return strings.Join(parts, "-E")
	case "episodetitle":
		return m.EpisodeTitle
	case "airdate":
		return m.AirDate
	case "absolute":
		if m.Absolute > 0 {
			return pad(m.Absolute, zeros)
		}
	}
	return ""
}

var (
	reEmptyBrackets = regexp.MustCompile(`\(\s*\)|\[\s*\]`)
	reDangling      = regexp.MustCompile(`(\s+-)+\s*$|^\s*(-\s+)+`)
	reDoubleDash    = regexp.MustCompile(`(\s-){2,}\s`)
	reSpaces        = regexp.MustCompile(`\s{2,}`)
	reBeforeBracket = regexp.MustCompile(`\s+-\s+(\[|\()`)
)

// illegal holds characters that cannot appear in a file name on Windows,
// SMB shares or (for the slash) anywhere.
var illegal = strings.NewReplacer(
	": ", " - ", ":", "-", "/", "-", "\\", "-", "?", "", "*", "", "\"", "'", "<", "", ">", "", "|", "-",
	"\x00", "", "\n", " ", "\r", " ", "\t", " ",
)

// Clean makes one path segment safe on every filesystem Marrow writes to.
func Clean(segment string) string {
	s := illegal.Replace(segment)
	s = reEmptyBrackets.ReplaceAllString(s, "")
	s = reBeforeBracket.ReplaceAllString(s, " $1")
	s = reDoubleDash.ReplaceAllString(s, " - ")
	s = reSpaces.ReplaceAllString(s, " ")
	s = reDangling.ReplaceAllString(strings.TrimSpace(s), "")
	// Windows drops trailing dots and spaces, which then never match.
	// A separator left hanging by an empty token goes as well.
	s = strings.TrimRight(strings.TrimSpace(s), ".- ")
	s = strings.TrimLeft(s, " ")
	// Leave room for an extension and a language suffix within 255 bytes.
	const maxLen = 200
	for len(s) > maxLen {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return strings.TrimRight(s, ". ")
}

// Render fills a template and returns the relative path, without extension.
func Render(tmpl string, m *Media) (string, error) {
	parts := strings.Split(tmpl, "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		// Token values are cleaned on their own so a slash inside a title
		// can never become a folder.
		filled := reToken.ReplaceAllStringFunc(part, func(tok string) string {
			sub := reToken.FindStringSubmatch(tok)
			v := m.value(strings.ToLower(sub[1]), sub[2])
			name := strings.ToLower(sub[1])
			if name == "plexid" || name == "jellyfinid" {
				return v
			}
			return illegal.Replace(v)
		})
		seg := cleanKeepingIDs(filled)
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		out = append(out, seg)
	}
	if len(out) == 0 {
		return "", fmt.Errorf("the naming template produced an empty name")
	}
	return strings.Join(out, "/"), nil
}

var reIDTag = regexp.MustCompile(`\{(tmdb|tvdb|imdb)-[A-Za-z0-9]+\}`)

// cleanKeepingIDs cleans a segment but leaves Plex's {tmdb-1} tags intact.
func cleanKeepingIDs(s string) string {
	tags := reIDTag.FindAllString(s, -1)
	s = reIDTag.ReplaceAllString(s, "\x01")
	s = strings.NewReplacer("{", "", "}", "").Replace(s)
	s = Clean(s)
	for _, t := range tags {
		s = strings.Replace(s, "\x01", t, 1)
	}
	return strings.ReplaceAll(s, "\x01", "")
}

// Example renders a template with sample data, for the settings preview.
func Example(tmpl, mediaType string) (string, error) {
	m := &Media{Type: mediaType, Title: "The Matrix", Year: 1999, TmdbID: 603, ImdbID: "tt0133093", Resolution: 1080, Source: "bluray", Codec: "hevc", Audio: "eac3", Group: "MARROW", Original: "The.Matrix.1999.1080p.BluRay.x265-MARROW"}
	ext := ".mkv"
	if mediaType == "tv" {
		m = &Media{Type: "tv", Title: "Severance", Year: 2022, TmdbID: 95396, TvdbID: 371980, ImdbID: "tt11280740", Resolution: 2160, Source: "webdl", Codec: "hevc", Audio: "eac3", HDR: "dv", Group: "MARROW",
			Season: 1, Episodes: []int{2}, EpisodeTitle: "Half Loop", AirDate: "2022-02-18", Absolute: 2, Original: "Severance.S01E02.2160p.WEB-DL.DV.x265-MARROW"}
	}
	p, err := Render(tmpl, m)
	return p + ext, err
}
