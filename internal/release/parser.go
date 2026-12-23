// Package release parses scene and P2P release titles into structured facts:
// title, year, season and episodes, resolution, source, codecs, languages,
// release group and the flags scoring needs.
package release

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Sources, ordered roughly worst to best.
const (
	SourceCam    = "cam"
	SourceTS     = "ts" // telesync and telecine
	SourceScr    = "scr"
	SourceDVD    = "dvd"
	SourceHDTV   = "hdtv"
	SourceWebRip = "webrip"
	SourceWebDL  = "webdl"
	SourceBluRay = "bluray"
	SourceRemux  = "remux"
)

// Release is everything Marrow reads out of a release title.
type Release struct {
	Raw        string   `json:"raw"`
	Title      string   `json:"title"`
	Year       int      `json:"year,omitempty"`
	Season     int      `json:"season"` // -1 when the title names no season
	Episodes   []int    `json:"episodes,omitempty"`
	Seasons    []int    `json:"seasons,omitempty"` // multi-season packs
	SeasonPack bool     `json:"season_pack,omitempty"`
	Absolute   int      `json:"absolute,omitempty"`
	AirDate    string   `json:"air_date,omitempty"` // daily shows, ISO date
	Resolution int      `json:"resolution,omitempty"`
	Source     string   `json:"source,omitempty"`
	Codec      string   `json:"codec,omitempty"`    // h264, hevc, av1, xvid, mpeg2, vc1
	Audio      string   `json:"audio,omitempty"`    // aac, ac3, eac3, dts, dtshd, truehd, opus, flac, mp3, pcm
	Channels   string   `json:"channels,omitempty"` // 2.0, 5.1, 7.1
	Atmos      bool     `json:"atmos,omitempty"`
	HDR        string   `json:"hdr,omitempty"` // hdr, hdr10plus, dv, hlg
	TenBit     bool     `json:"ten_bit,omitempty"`
	Languages  []string `json:"languages,omitempty"` // ISO 639-1
	Multi      bool     `json:"multi,omitempty"`     // MULTi or dual audio
	Dubbed     bool     `json:"dubbed,omitempty"`
	Hardsub    bool     `json:"hardsub,omitempty"`
	Group      string   `json:"group,omitempty"`
	Proper     bool     `json:"proper,omitempty"`
	Repack     bool     `json:"repack,omitempty"`
	Edition    string   `json:"edition,omitempty"`
	ThreeD     bool     `json:"three_d,omitempty"`
	Sample     bool     `json:"sample,omitempty"`
	Service    string   `json:"service,omitempty"` // streaming service tag
	Extension  string   `json:"extension,omitempty"`
}

// IsTV reports whether the title names a season, episode or air date.
func (r *Release) IsTV() bool {
	return r.Season >= 0 || len(r.Episodes) > 0 || r.AirDate != "" || r.Absolute > 0 || len(r.Seasons) > 0
}

// rule matches a token sequence inside the normalised title. Patterns are
// written against a string where every separator is one space and the whole
// thing is padded with spaces, so ` x ` is a whole-token match without the
// lookarounds Go's regexp lacks.
type rule struct {
	re  *regexp.Regexp
	val string
}

func rules(pairs ...string) []rule {
	out := make([]rule, 0, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, rule{regexp.MustCompile(` (?:` + pairs[i] + `) `), pairs[i+1]})
	}
	return out
}

var (
	// Order matters: the first rule that matches wins, so the more specific
	// (and the more damning) sources come first.
	sourceRules = rules(
		`(?:hd|hq|new)? *cam(?: *rip)?|camrip|hdcam`, SourceCam,
		`(?:hd|hq)? *ts|telesync|hd *telesync|pdvd|predvd|pre *dvd|tsrip|hdtsrip|(?:hd)? *tc|telecine|hdtc`, SourceTS,
		`(?:dvd|bd|bluray|web|hd)? *scr(?:eener)?|screener|dvdscr|bdscr|webscr|ppvrip`, SourceScr,
		`(?:bd|blu *ray|uhd)? *remux`, SourceRemux,
		`blu *ray|bluray|bdrip|brrip|bd *rip|br *rip|bdmv|bd25|bd50|bd(?: *\d{2})?|hddvd|uhd *bd`, SourceBluRay,
		`web *dl|webdl|web *hd|webhd|itunes hd|amazon hd|netflix hd|web *dl *rip`, SourceWebDL,
		`web *rip|webrip|web *cap|webcap|hdrip|vodrip`, SourceWebRip,
		`web`, SourceWebDL,
		`hdtv|pdtv|sdtv|dsr|dsrip|satrip|dthrip|dvb|tvrip|hd *tv|ahdtv|uhdtv`, SourceHDTV,
		`dvd *rip|dvdrip|dvd *r|dvdr|dvd|dvd5|dvd9|ntsc|pal|xvidvd|md`, SourceDVD,
	)
	resolutionRules = rules(
		`2160p|2160i|4k|uhd|3840x2160|3840 x 2160`, "2160",
		`1080p|1080i|fhd|1920x1080|1920 x 1080`, "1080",
		`720p|720i|1280x720|1280 x 720`, "720",
		`576p|576i`, "576",
		`480p|480i|640x480|sd`, "480",
		`360p`, "360",
	)
	codecRules = rules(
		`av1`, "av1",
		`x265|h265|h 265|hevc|hevc10`, "hevc",
		`x264|h264|h 264|avc`, "h264",
		`xvid|divx|dvix`, "xvid",
		`mpeg2|mpeg 2|mpeg-2`, "mpeg2",
		`vc1|vc 1`, "vc1",
		`vp9`, "vp9",
	)
	audioRules = rules(
		`true *hd`, "truehd",
		`dts *(?:hd|x|ma)(?: *(?:ma|hra|hr))?|dtshd|dtsx|dtsma`, "dtshd",
		`dts(?: *es)?`, "dts",
		`e *ac *3|eac3|ddp\d?|dd\+\d?|ddplus|dd *plus|dolby *digital *plus|ddp(?: *\d)?`, "eac3",
		`ac *3|ac3|dd\d?|dolby *digital|dd(?: *\d)?`, "ac3",
		`opus`, "opus",
		`flac`, "flac",
		`aac(?:\d)?|aac lc|he *aac`, "aac",
		`mp3`, "mp3",
		`l?pcm`, "pcm",
	)
	channelRules = rules(
		`7 1(?: 2| 4)?|8ch`, "7.1",
		`5 1(?: 2| 4)?|6ch|51`, "5.1",
		`2 0|2ch|stereo`, "2.0",
		`1 0|mono`, "1.0",
	)
	// Channels glued to the codec: DDP5.1 -> "ddp5 1", AAC2.0 -> "aac2 0".
	gluedChannels = regexp.MustCompile(` (?:ddp|dd\+|dd|aac|ac3|eac3|dts|flac|opus|truehd)([1257]) ([0124]) `)
	hdrRules      = rules(
		`dv|dovi|do *vi|dolby *vision`, "dv",
		`hdr10\+|hdr10plus|hdr10p|hdr10 plus`, "hdr10plus",
		`hdr10|hdr`, "hdr",
		`hlg`, "hlg",
	)
	editionRules = rules(
		`extended(?: *(?:cut|edition|version))?`, "extended",
		`directors? *cut|director s cut|dc`, "directors cut",
		`final *cut`, "final cut",
		`theatrical(?: *(?:cut|edition|version))?`, "theatrical",
		`unrated|uncut|uncensored`, "unrated",
		`imax(?: *enhanced)?`, "imax",
		`remastered|restored|4k *remaster(?:ed)?`, "remastered",
		`criterion(?: *collection)?`, "criterion",
		`open *matte`, "open matte",
		`special *edition|se`, "special edition",
	)
	serviceRules = rules(
		`amzn|amazon`, "amzn", `nf|netflix`, "nf", `dsnp|disney\+?|dsny`, "dsnp", `hmax|max`, "max",
		`atvp|aptv`, "atvp", `hulu`, "hulu", `pcok|peacock`, "pcok", `pmtp|paramount\+?`, "pmtp",
		`itunes|it`, "itunes", `stan`, "stan", `iplayer|ip`, "iplayer", `crav`, "crav", `now`, "now",
	)

	reSE        = regexp.MustCompile(` s(\d{1,2}) ?e(\d{1,3})((?:[ e]{1,2}e?\d{1,3}| ?e\d{1,3})*) `)
	reX         = regexp.MustCompile(` (\d{1,2})x(\d{2,3})((?: ?(?:\d{1,2})?x\d{2,3})*) `)
	reMultiS    = regexp.MustCompile(` s(\d{1,2}) ?s(\d{1,2}) `)
	reSeason    = regexp.MustCompile(` (?:s|season|series|saison|staffel) ?(\d{1,2}) `)
	reSeasonEp  = regexp.MustCompile(` season (\d{1,2}) episode (\d{1,3}) `)
	reDaily     = regexp.MustCompile(` ((?:19|20)\d{2}) (\d{2}) (\d{2}) `)
	reAbsolute  = regexp.MustCompile(` (?:e|ep|episode) ?(\d{1,4}) `)
	reComplete  = regexp.MustCompile(` (?:complete|integrale|full season|season pack|complete series) `)
	reEpNum     = regexp.MustCompile(`e?(\d{1,3})`)
	reProper    = regexp.MustCompile(` (?:proper|real proper) `)
	reRepack    = regexp.MustCompile(` (?:repack\d?|rerip) `)
	re3D        = regexp.MustCompile(` (?:3d|hsbs|h sbs|half sbs|hou|h ou|half ou) `)
	reSample    = regexp.MustCompile(` sample `)
	re10bit     = regexp.MustCompile(` (?:10 ?bit|hi10p?|10bits|hevc10) `)
	reAtmos     = regexp.MustCompile(` atmos `)
	reMulti     = regexp.MustCompile(` (?:multi|multilang|dual|dual audio|dl|multi\d) `)
	reDubbed    = regexp.MustCompile(` (?:dubbed|dub|dublado|dubbing|pldub|md|ld|line|mic dubbed|fandub) `)
	reHardsub   = regexp.MustCompile(` (?:hc|hardsub|hardsubs|hard sub|hardcoded|korsub|korsubs|hcsub|subbed hard) `)
	reExtension = regexp.MustCompile(`(?i)\.(mkv|mp4|avi|m4v|mov|wmv|ts|m2ts|mpg|mpeg|iso|nzb|torrent|webm|flv)$`)
	reSitePfx   = regexp.MustCompile(`(?i)^\s*(?:\[[^\]]*\]\s*|www\.[a-z0-9-]+\.[a-z]{2,6}\s*-?\s*)+`)
	reTrailTag  = regexp.MustCompile(`\s*[\[(][^\])]*[\])]\s*$`)
	reGroup     = regexp.MustCompile(`-([A-Za-z0-9][A-Za-z0-9_.&]*)$`)
)

// Full names and three-letter codes are accepted anywhere after the title.
var languageWords = map[string]string{
	"english": "en", "eng": "en",
	"french": "fr", "fre": "fr", "fra": "fr", "francais": "fr", "truefrench": "fr", "vff": "fr", "vfq": "fr", "vf2": "fr", "vfi": "fr", "vostfr": "fr", "subfrench": "fr",
	"german": "de", "ger": "de", "deu": "de", "deutsch": "de",
	"spanish": "es", "spa": "es", "esp": "es", "castellano": "es", "espanol": "es", "latino": "es", "lat": "es",
	"italian": "it", "ita": "it", "italiano": "it",
	"portuguese": "pt", "por": "pt", "dublado": "pt", "brazilian": "pt", "ptbr": "pt",
	"dutch": "nl", "nld": "nl", "flemish": "nl",
	"russian": "ru", "rus": "ru",
	"japanese": "ja", "jpn": "ja", "jap": "ja",
	"korean": "ko", "kor": "ko",
	"chinese": "zh", "chi": "zh", "mandarin": "zh", "cantonese": "zh", "chs": "zh", "cht": "zh",
	"hindi": "hi", "hin": "hi", "tamil": "ta", "tam": "ta", "telugu": "te", "tel": "te",
	"polish": "pl", "pol": "pl", "pldub": "pl", "lektor": "pl",
	"swedish": "sv", "swe": "sv", "danish": "da", "dan": "da", "norwegian": "no", "nor": "no", "finnish": "fi", "fin": "fi",
	"turkish": "tr", "tur": "tr", "czech": "cs", "cze": "cs", "hungarian": "hu", "hun": "hu",
	"greek": "el", "hebrew": "he", "heb": "he", "arabic": "ar", "ara": "ar", "thai": "th", "ukrainian": "uk", "ukr": "uk",
	"vietnamese": "vi", "indonesian": "id", "romanian": "ro", "bulgarian": "bg", "icelandic": "is",
}

// Two-letter codes are too easy to confuse with words, so they only count
// when written in capitals after the title.
var languageCodes = map[string]string{"FR": "fr", "DE": "de", "NL": "nl", "PL": "pl", "ES": "es", "PT": "pt", "RU": "ru", "VF": "fr", "KR": "ko", "JP": "ja"}

// Not release groups, even when they follow a hyphen.
var notGroups = map[string]bool{
	"dl": true, "hd": true, "ma": true, "rip": true, "x": true, "es": true, "hra": true, "hr": true, "ray": true, "r": true,
	"dubbed": true, "subbed": true, "remux": true, "ac3": true, "aac": true, "dts": true, "264": true, "265": true, "bit": true,
	"web": true, "cam": true, "ts": true, "scr": true, "3d": true, "audio": true, "english": true, "lc": true, "pre": true,
}

func isSep(c byte) bool {
	switch c {
	case ' ', '.', '_', '-', '(', ')', '[', ']', '{', '}', ',', '+':
		return true
	}
	return false
}

// normalise lowercases ASCII and turns every separator into exactly one space,
// byte for byte, so an index in the result maps straight back to the input.
// '+' is kept where it is part of a token (DD+, HDR10+).
func normalise(s string) string {
	b := make([]byte, len(s)+2)
	b[0] = ' '
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '+' && i > 0 && !isSep(s[i-1]):
			b[i+1] = '+'
		case isSep(c):
			b[i+1] = ' '
		case c >= 'A' && c <= 'Z':
			b[i+1] = c + 32
		case c == '\'' || c == '`':
			b[i+1] = ' '
		default:
			b[i+1] = c
		}
	}
	b[len(s)+1] = ' '
	return string(b)
}

type scan struct {
	norm  string
	first int // index in norm of the first marker; the title ends before it
}

func (sc *scan) mark(idx int) {
	if idx >= 0 && idx < sc.first {
		sc.first = idx
	}
}

// find returns the value of the first rule that matches at or after `from`.
func (sc *scan) find(rs []rule, from int) (string, int) {
	best, bestIdx := "", -1
	for _, r := range rs {
		for _, loc := range r.re.FindAllStringIndex(sc.norm[from:], -1) {
			idx := loc[0] + from
			if bestIdx == -1 {
				best, bestIdx = r.val, idx
			}
			break
		}
		if bestIdx != -1 {
			return best, bestIdx
		}
	}
	return "", -1
}

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

// Parse reads a release title or file name.
func Parse(raw string) *Release {
	r := &Release{Raw: raw, Season: -1}
	name := strings.TrimSpace(raw)
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	if m := reExtension.FindStringSubmatch(name); m != nil {
		// ".ts" is a container only at the very end; elsewhere it is a telesync.
		r.Extension = strings.ToLower(m[1])
		name = name[:len(name)-len(m[0])]
	}
	name = reSitePfx.ReplaceAllString(name, "")
	r.Group = findGroup(name)

	sc := &scan{norm: normalise(name)}
	sc.first = len(sc.norm)
	n := sc.norm

	// ---- season / episode. These anchor where the title ends for TV.
	tvIdx := -1
	if m := reSE.FindStringSubmatchIndex(n); m != nil {
		tvIdx = m[0]
		r.Season = atoi(n[m[2]:m[3]])
		first := atoi(n[m[4]:m[5]])
		r.Episodes = []int{first}
		if m[6] >= 0 && m[7] > m[6] {
			rest := n[m[6]:m[7]]
			nums := reEpNum.FindAllStringSubmatch(rest, -1)
			// "S01E01-E03" is a range; "S01E01E02" is a list. The raw text
			// between tells them apart.
			rawRest := name[max(0, m[6]-1):min(len(name), m[7]-1)]
			if strings.Contains(rawRest, "-") && len(nums) == 1 {
				last := atoi(nums[0][1])
				for e := first + 1; e <= last && e-first < 200; e++ {
					r.Episodes = append(r.Episodes, e)
				}
			} else {
				for _, x := range nums {
					r.Episodes = append(r.Episodes, atoi(x[1]))
				}
			}
		}
	} else if m := reSeasonEp.FindStringSubmatchIndex(n); m != nil {
		tvIdx = m[0]
		r.Season, r.Episodes = atoi(n[m[2]:m[3]]), []int{atoi(n[m[4]:m[5]])}
	} else if m := reX.FindStringSubmatchIndex(n); m != nil && !regexp.MustCompile(`^\d{3,4}x\d{3,4}$`).MatchString(strings.TrimSpace(n[m[0]:m[1]])) {
		tvIdx = m[0]
		r.Season, r.Episodes = atoi(n[m[2]:m[3]]), []int{atoi(n[m[4]:m[5]])}
		if m[6] >= 0 && m[7] > m[6] {
			for _, x := range regexp.MustCompile(`x(\d{2,3})`).FindAllStringSubmatch(n[m[6]:m[7]], -1) {
				r.Episodes = append(r.Episodes, atoi(x[1]))
			}
		}
	} else if m := reMultiS.FindStringSubmatchIndex(n); m != nil {
		tvIdx = m[0]
		from, to := atoi(n[m[2]:m[3]]), atoi(n[m[4]:m[5]])
		for s := from; s <= to && s-from < 60; s++ {
			r.Seasons = append(r.Seasons, s)
		}
		r.Season, r.SeasonPack = from, true
	} else if m := reSeason.FindStringSubmatchIndex(n); m != nil {
		tvIdx = m[0]
		r.Season, r.SeasonPack = atoi(n[m[2]:m[3]]), true
	} else if m := reDaily.FindStringSubmatchIndex(n); m != nil {
		mo, d := atoi(n[m[4]:m[5]]), atoi(n[m[6]:m[7]])
		if mo >= 1 && mo <= 12 && d >= 1 && d <= 31 {
			tvIdx = m[0]
			r.AirDate = n[m[2]:m[3]] + "-" + n[m[4]:m[5]] + "-" + n[m[6]:m[7]]
		}
	}
	if tvIdx >= 0 {
		sc.mark(tvIdx)
	}
	if r.Season >= 0 && len(r.Episodes) == 0 && reComplete.MatchString(n) {
		r.SeasonPack = true
	}

	// ---- quality markers.
	if v, i := sc.find(resolutionRules, 0); i >= 0 {
		r.Resolution = atoi(v)
		sc.mark(i)
	}
	if v, i := sc.find(codecRules, 0); i >= 0 {
		r.Codec = v
		sc.mark(i)
	}
	// A bare "ts", "md", "web", "dvd" or "bd" inside the title is a word, not
	// a source, so short ambiguous tags are only trusted once another marker
	// (resolution, codec, season or year) has been seen before them. The
	// first pass runs before the year is known, the second after.
	findSource := func() {
		from := 0
		for r.Source == "" {
			v, i := sc.find(sourceRules, from)
			if i < 0 {
				return
			}
			if sc.trustSource(v, i) {
				r.Source = v
				sc.mark(i)
				return
			}
			from = i + 2
			if from >= len(n) {
				return
			}
		}
	}
	findSource()
	if v, i := sc.find(hdrRules, 0); i >= 0 && i > sc.titleFloor() {
		r.HDR = v
	}
	r.TenBit = re10bit.MatchString(n)

	// ---- year. With two or more year tokens before the quality markers the
	// last one is the year ("Blade Runner 2049 2017"); a lone year at the
	// very start is the title itself ("1917").
	yearEnd := sc.first
	if tvIdx >= 0 && tvIdx < yearEnd {
		yearEnd = tvIdx
	}
	years := findYears(n[:min(len(n), yearEnd+1)])
	if len(years) > 0 {
		last := years[len(years)-1]
		if !(len(years) == 1 && last == 0) {
			r.Year = atoi(n[last+1 : last+5])
			sc.mark(last)
		}
	} else if tvIdx < 0 {
		// No year before the first marker: take the first one anywhere.
		if all := findYears(n); len(all) > 0 && all[0] > 0 {
			r.Year = atoi(n[all[0]+1 : all[0]+5])
			sc.mark(all[0])
		}
	}
	findSource()

	// ---- everything after the title.
	tail := n[min(sc.first, len(n)):]
	if !strings.HasPrefix(tail, " ") {
		tail = " " + tail
	}
	if v, _ := (&scan{norm: tail}).find(audioRules, 0); v != "" {
		r.Audio = v
	}
	if m := gluedChannels.FindStringSubmatch(tail); m != nil {
		r.Channels = m[1] + "." + m[2]
	} else if v, _ := (&scan{norm: tail}).find(channelRules, 0); v != "" {
		r.Channels = v
	}
	r.Atmos = reAtmos.MatchString(tail)
	if v, _ := (&scan{norm: tail}).find(editionRules, 0); v != "" {
		r.Edition = v
	} else if v, i := sc.find(editionRules[:1], 0); i >= 0 { // "Extended" often sits before the year
		r.Edition = v
	}
	r.Proper = reProper.MatchString(tail)
	r.Repack = reRepack.MatchString(tail)
	r.ThreeD = re3D.MatchString(tail)
	r.Sample = reSample.MatchString(n)
	r.Dubbed = reDubbed.MatchString(tail)
	r.Hardsub = reHardsub.MatchString(tail)
	r.Multi = reMulti.MatchString(tail)
	if v, _ := (&scan{norm: tail}).find(serviceRules, 0); v != "" {
		r.Service = v
		if r.Source == "" {
			r.Source = SourceWebDL
		}
	}
	r.Languages = findLanguages(name, sc.first)
	if r.Absolute == 0 && r.Season < 0 && r.AirDate == "" {
		if m := reAbsolute.FindStringSubmatchIndex(n); m != nil && m[0] <= sc.first {
			r.Absolute = atoi(n[m[2]:m[3]])
			sc.mark(m[0])
		}
	}
	if r.Source == SourceRemux && r.Resolution == 0 {
		r.Resolution = 1080
	}
	if r.Resolution == 0 {
		switch r.Source {
		case SourceDVD:
			r.Resolution = 480
		case SourceCam, SourceTS, SourceScr:
			r.Resolution = 480
		}
	}
	r.Title = cleanTitle(name, sc.first)
	return r
}

// findYears returns the index of the space before every standalone 19xx or
// 20xx token. A regexp cannot do this: adjacent years share a separator.
func findYears(n string) []int {
	var out []int
	for i := 0; i+5 < len(n); i++ {
		if n[i] != ' ' || n[i+5] != ' ' {
			continue
		}
		if (n[i+1] == '1' && n[i+2] == '9') || (n[i+1] == '2' && n[i+2] == '0') {
			if n[i+3] >= '0' && n[i+3] <= '9' && n[i+4] >= '0' && n[i+4] <= '9' {
				out = append(out, i)
			}
		}
	}
	return out
}

// titleFloor is the earliest a marker may sit: a title is at least one token.
func (sc *scan) titleFloor() int {
	if i := strings.IndexByte(sc.norm[1:], ' '); i >= 0 {
		return i
	}
	return 0
}

// trustSource decides whether a matched source token is really a source.
func (sc *scan) trustSource(v string, idx int) bool {
	end := strings.IndexByte(sc.norm[idx+1:], ' ')
	tok := sc.norm[idx+1:]
	if end >= 0 {
		tok = sc.norm[idx+1 : idx+1+end]
	}
	switch tok {
	case "ts", "tc", "md", "web", "dvd", "bd", "cam", "sd", "pal", "scr", "screener":
		// Ambiguous short words: require them after the title's first token
		// and after some other marker (year, season, resolution).
		return idx > sc.titleFloor() && sc.first < idx
	}
	return idx > 0
}

func findGroup(name string) string {
	s := name
	trailing := ""
	for {
		m := reTrailTag.FindString(s)
		if m == "" {
			break
		}
		if trailing == "" {
			trailing = strings.Trim(strings.TrimSpace(m), "[](){}")
		}
		s = s[:len(s)-len(m)]
	}
	if m := reGroup.FindStringSubmatch(s); m != nil {
		g := m[1]
		lg := strings.ToLower(g)
		digits := strings.Trim(lg, "0123456789") == ""
		if !notGroups[lg] && !digits && len(g) <= 24 && !regexp.MustCompile(`^(?:\d{3,4}p|[hx]26[45]|\d\.\d)$`).MatchString(lg) {
			return g
		}
	}
	if trailing != "" && !regexp.MustCompile(`(?i)^(?:\d{3,4}p|bluray|web|webrip|web-dl|5\.1|\d{4}|x26[45]|hevc|aac|eng|multi)$`).MatchString(trailing) && !strings.ContainsAny(trailing, " ") {
		return trailing
	}
	if m := regexp.MustCompile(`^\[([^\]]+)\]`).FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return ""
}

func findLanguages(name string, titleEnd int) []string {
	if titleEnd > len(name) {
		titleEnd = len(name)
	}
	if titleEnd < 1 {
		titleEnd = 1
	}
	tail := name[titleEnd-1:]
	seen := map[string]bool{}
	var out []string
	add := func(code string) {
		if !seen[code] {
			seen[code] = true
			out = append(out, code)
		}
	}
	for _, tok := range strings.FieldsFunc(tail, func(r rune) bool { return r < 128 && isSep(byte(r)) }) {
		if code, ok := languageWords[strings.ToLower(tok)]; ok {
			add(code)
		} else if code, ok := languageCodes[tok]; ok {
			add(code)
		} else if strings.EqualFold(tok, "nordic") {
			add("da")
			add("fi")
			add("no")
			add("sv")
		}
	}
	sort.Strings(out)
	return out
}

var (
	reSpaces    = regexp.MustCompile(`\s+`)
	reTitleTrim = regexp.MustCompile(`[\s\-\(\[\{:,]+$`)
)

func cleanTitle(name string, end int) string {
	end-- // norm is offset by its leading space
	if end > len(name) {
		end = len(name)
	}
	if end < 0 {
		end = 0
	}
	t := name[:end]
	t = strings.NewReplacer(".", " ", "_", " ").Replace(t)
	t = regexp.MustCompile(`\[[^\]]*\]`).ReplaceAllString(t, " ")
	t = reTitleTrim.ReplaceAllString(t, "")
	t = strings.TrimLeft(t, " -)]")
	t = reSpaces.ReplaceAllString(t, " ")
	return strings.TrimSpace(t)
}

// NormaliseTitle reduces a title to comparable form: lowercase, no
// punctuation, no leading article, "&" as "and".
func NormaliseTitle(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "&", " and ")
	var b strings.Builder
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c > 127:
			b.WriteRune(c)
		case c == '\'' || c == '’':
			// drop apostrophes: "don't" == "dont"
		default:
			b.WriteByte(' ')
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	for _, art := range []string{"the ", "a ", "an "} {
		if strings.HasPrefix(out, art) && len(out) > len(art) {
			out = out[len(art):]
			break
		}
	}
	return out
}

// TitleMatches reports whether a parsed release title refers to any of the
// candidate titles (main title, original title, aliases).
func TitleMatches(parsed string, candidates ...string) bool {
	p := NormaliseTitle(parsed)
	if p == "" {
		return false
	}
	for _, c := range candidates {
		if c != "" && NormaliseTitle(c) == p {
			return true
		}
	}
	return false
}
