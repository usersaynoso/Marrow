// Package scoring decides which release candidates a preset accepts and how
// they rank: rate-based size caps, the quality ladder, audio and language
// preferences, hard blocks and composite tie-breakers.
package scoring

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/release"
)

// Audio preference modes.
const (
	AudioOriginal         = "original"          // the original-language track is required
	AudioPreferredDub     = "preferred_dub"     // the preferred language is required
	AudioMulti            = "multi_audio"       // a multi-audio release is required
	AudioFallbackOriginal = "fallback_original" // preferred language if there is one, otherwise original
)

// HardBlocks are outright rejections. All default to on; each can be
// overridden per preset.
type HardBlocks struct {
	Cam        bool `json:"cam"`
	TS         bool `json:"ts"`
	Scr        bool `json:"scr"`
	Passworded bool `json:"passworded"`
	Fakes      bool `json:"fakes"`
	Dead       bool `json:"dead"`
	Hardsub    bool `json:"hardsub"`
}

// DefaultHardBlocks has every block on.
func DefaultHardBlocks() HardBlocks {
	return HardBlocks{Cam: true, TS: true, Scr: true, Passworded: true, Fakes: true, Dead: true, Hardsub: true}
}

// TieBreakers rank candidates that pass every filter.
type TieBreakers struct {
	Size            string   `json:"size"`             // smallest, largest or none
	CodecEfficiency bool     `json:"codec_efficiency"` // favour AV1/HEVC
	AudioEfficiency bool     `json:"audio_efficiency"` // favour Opus/AAC/E-AC3
	Health          bool     `json:"health"`           // swarm or Usenet health
	TrustedGroups   []string `json:"trusted_groups"`
	AvoidGroups     []string `json:"avoid_groups"`
	// SmallerReplaces lets a search asked for by hand swap a file for a copy
	// of the same quality step that is a good deal smaller (see SmallerEnough).
	SmallerReplaces bool `json:"smaller_replaces"`
}

// smallerShare is how big a replacement may be, as a share of the file it
// replaces, to count as "a good deal smaller": at least a fifth off.
const smallerShare = 0.8

// SmallerEnough reports whether a copy of fresh bytes is enough smaller than
// the held bytes on disk to be worth fetching in its place.
func SmallerEnough(fresh, held int64) bool {
	return fresh > 0 && held > 0 && float64(fresh) <= smallerShare*float64(held)
}

// LadderStep is one rung of a preset's quality ladder. Its index in the
// ladder is its tier: 0 is the least wanted.
type LadderStep struct {
	Resolution int    `json:"resolution"` // 0 = any
	Source     string `json:"source"`     // a release source, or "any"
}

// Preset is a complete, editable grab policy.
type Preset struct {
	ID                int64        `json:"id"`
	Name              string       `json:"name"`
	Builtin           bool         `json:"is_builtin"`
	MaxGBPerHour      *float64     `json:"max_gb_per_hour"`
	MinBytes          *int64       `json:"min_bytes"`
	MaxBytes          *int64       `json:"max_bytes"`
	AudioPref         string       `json:"audio_pref"`
	PreferredLanguage string       `json:"preferred_language"`
	UpgradeEnabled    bool         `json:"upgrade_enabled"`
	UpgradeCutoffTier int          `json:"upgrade_cutoff_tier"`
	HardBlocks        HardBlocks   `json:"hard_blocks"`
	TieBreakers       TieBreakers  `json:"tie_breakers"`
	Ladder            []LadderStep `json:"ladder"`
}

// Candidate is a release offered by an indexer.
type Candidate struct {
	Title      string           `json:"title"`
	Release    *release.Release `json:"release"`
	SizeBytes  int64            `json:"size_bytes"`
	Protocol   string           `json:"protocol"` // torrent or usenet
	Seeders    *int             `json:"seeders"`
	Leechers   *int             `json:"leechers"`
	AgeHours   float64          `json:"age_hours"`
	Grabs      int              `json:"grabs"`
	Completion *float64         `json:"completion"` // Usenet, percent
	PAR2       *bool            `json:"par2"`       // Usenet, repair blocks present
	Passworded bool             `json:"passworded"`
	Verified   *bool            `json:"verified"` // indexer-verified upload, when it says
	Priority   int              `json:"priority"` // indexer priority, lower is better
}

// Context is what scoring knows about the item being searched for.
type Context struct {
	RuntimeSeconds   int    // total runtime the candidate covers (a pack: the sum)
	OriginalLanguage string // ISO 639-1
	// CurrentTier is the ladder tier of the file already on disk; nil when
	// there is none.
	CurrentTier *int
	// CurrentBytes is the size of what is on disk (a pack: the sum); 0 when unknown.
	CurrentBytes int64
	// AllowSmaller is set for a search someone asked for by hand. Only then
	// may a preset's "replace with a smaller copy" apply: left to automatic
	// searches it would fetch the library again and again.
	AllowSmaller bool
	// HomeReleaseDate is the earliest digital or physical release (ISO date).
	// A web or disc source before it is treated as a suspected fake.
	HomeReleaseDate     string
	UsenetRetentionDays int
	Now                 time.Time
}

// Part is one line of a score breakdown, shown in the candidate preview.
type Part struct {
	Label  string `json:"label"`
	Points int    `json:"points"`
}

// Decision is the verdict on one candidate.
type Decision struct {
	Accepted   bool     `json:"accepted"`
	Rejections []string `json:"rejections"`
	Tier       int      `json:"tier"` // -1 when not on the ladder
	Score      int      `json:"score"`
	Breakdown  []Part   `json:"breakdown"`
	MinBytes   int64    `json:"min_bytes"`
	MaxBytes   int64    `json:"max_bytes"` // 0 = no cap
}

const gib = 1024 * 1024 * 1024

// MaxBytesForRate is the rate-based size cap:
//
//	max_bytes = max_gb_per_hour x 1024^3 x runtime_seconds / 3600
func MaxBytesForRate(gbPerHour float64, runtimeSeconds int) int64 {
	if gbPerHour <= 0 || runtimeSeconds <= 0 {
		return 0
	}
	return int64(math.Round(gbPerHour * gib * float64(runtimeSeconds) / 3600))
}

// SizeLimits resolves a preset's size window for a runtime. The rate cap and
// the flat maximum combine to the tighter of the two; 0 means unbounded.
func (p *Preset) SizeLimits(runtimeSeconds int) (minBytes, maxBytes int64) {
	if p.MinBytes != nil && *p.MinBytes > 0 {
		minBytes = *p.MinBytes
	}
	if p.MaxGBPerHour != nil {
		maxBytes = MaxBytesForRate(*p.MaxGBPerHour, runtimeSeconds)
	}
	if p.MaxBytes != nil && *p.MaxBytes > 0 && (maxBytes == 0 || *p.MaxBytes < maxBytes) {
		maxBytes = *p.MaxBytes
	}
	return minBytes, maxBytes
}

// TierOf returns the ladder tier a release lands on, or -1.
func (p *Preset) TierOf(resolution int, source string) int {
	tier := -1
	for i, s := range p.Ladder {
		resOK := s.Resolution == 0 || s.Resolution == resolution
		srcOK := s.Source == "any" || s.Source == "" || s.Source == source
		if resOK && srcOK {
			tier = i
		}
	}
	return tier
}

func has(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}

var codecPoints = map[string]int{"av1": 300, "hevc": 260, "vp9": 200, "h264": 120, "vc1": 40, "xvid": 0, "mpeg2": 0}
var audioPoints = map[string]int{"opus": 140, "eac3": 120, "aac": 110, "ac3": 70, "dts": 40, "mp3": 30, "flac": 20, "dtshd": 10, "truehd": 10, "pcm": 0}

// suspectedFake applies cheap plausibility checks. It returns a reason, or "".
func suspectedFake(c *Candidate, ctx Context) string {
	r := c.Release
	lower := strings.ToLower(c.Title)
	for _, ext := range []string{".exe", ".scr", ".lnk", ".bat", ".cmd", ".msi", ".wmv", ".zipx", ".arj"} {
		if strings.HasSuffix(lower, ext) {
			return "the file type is not a video (" + ext + ")"
		}
	}
	if ctx.RuntimeSeconds > 0 && c.SizeBytes > 0 {
		gbh := float64(c.SizeBytes) / gib / (float64(ctx.RuntimeSeconds) / 3600)
		switch {
		case r.Source == release.SourceRemux && gbh < 4:
			return fmt.Sprintf("far too small for a remux (%.1f GB/hour)", gbh)
		case r.Resolution >= 2160 && gbh < 0.5:
			return fmt.Sprintf("far too small for 2160p (%.2f GB/hour)", gbh)
		case r.Resolution >= 1080 && gbh < 0.18:
			return fmt.Sprintf("far too small for 1080p (%.2f GB/hour)", gbh)
		case r.Resolution >= 720 && gbh < 0.1:
			return fmt.Sprintf("far too small for 720p (%.2f GB/hour)", gbh)
		}
	} else if c.SizeBytes > 0 && c.SizeBytes < 25*1024*1024 && !r.Sample {
		return "implausibly small file"
	}
	if ctx.HomeReleaseDate != "" {
		switch r.Source {
		case release.SourceWebDL, release.SourceWebRip, release.SourceBluRay, release.SourceRemux:
			now := ctx.Now
			if now.IsZero() {
				now = time.Now()
			}
			if home, err := time.Parse("2006-01-02", ctx.HomeReleaseDate); err == nil && now.Before(home.AddDate(0, 0, -21)) {
				return "claims a " + r.Source + " source before the home release on " + ctx.HomeReleaseDate
			}
		}
	}
	return ""
}

// Evaluate scores one candidate against a preset.
func Evaluate(p *Preset, c *Candidate, ctx Context) Decision {
	if c.Release == nil {
		c.Release = release.Parse(c.Title)
	}
	r := c.Release
	d := Decision{Tier: -1}
	reject := func(format string, args ...any) { d.Rejections = append(d.Rejections, fmt.Sprintf(format, args...)) }
	add := func(label string, pts int) {
		if pts != 0 {
			d.Breakdown = append(d.Breakdown, Part{label, pts})
			d.Score += pts
		}
	}

	// ---- hard blocks.
	hb := p.HardBlocks
	switch {
	case hb.Cam && r.Source == release.SourceCam:
		reject("camera recording (CAM)")
	case hb.TS && r.Source == release.SourceTS:
		reject("telesync or telecine (TS)")
	case hb.Scr && r.Source == release.SourceScr:
		reject("screener (SCR)")
	}
	if hb.Passworded && c.Passworded {
		reject("passworded archive")
	}
	if hb.Hardsub && r.Hardsub {
		reject("hardcoded subtitles")
	}
	if r.Sample {
		reject("sample file")
	}
	if hb.Fakes {
		if why := suspectedFake(c, ctx); why != "" {
			reject("suspected fake: %s", why)
		}
	}
	if hb.Dead {
		switch c.Protocol {
		case "torrent":
			if c.Seeders != nil && *c.Seeders == 0 {
				reject("dead torrent: no seeders")
			}
		case "usenet":
			if ctx.UsenetRetentionDays > 0 && c.AgeHours > float64(ctx.UsenetRetentionDays)*24 {
				reject("older than your Usenet retention (%d days)", ctx.UsenetRetentionDays)
			}
			if c.Completion != nil && *c.Completion < 97 {
				reject("incomplete on Usenet (%.0f%%)", *c.Completion)
			}
		}
		if c.Verified != nil && !*c.Verified && c.Seeders != nil && *c.Seeders < 2 {
			reject("unverified upload with almost no seeders")
		}
	}
	if has(p.TieBreakers.AvoidGroups, r.Group) && r.Group != "" {
		reject("release group %s is on the avoid list", r.Group)
	}

	// ---- ladder.
	res := r.Resolution
	d.Tier = p.TierOf(res, r.Source)
	if d.Tier < 0 {
		what := r.Source
		if what == "" {
			what = "unknown source"
		}
		if res > 0 {
			what = fmt.Sprintf("%dp %s", res, what)
		}
		reject("%s is not on this preset's ladder", what)
	}

	// ---- size window.
	d.MinBytes, d.MaxBytes = p.SizeLimits(ctx.RuntimeSeconds)
	if c.SizeBytes > 0 {
		if d.MaxBytes > 0 && c.SizeBytes > d.MaxBytes {
			reject("too large: %s is over the %s cap", HumanBytes(c.SizeBytes), HumanBytes(d.MaxBytes))
		}
		if d.MinBytes > 0 && c.SizeBytes < d.MinBytes {
			reject("too small: %s is under the %s minimum", HumanBytes(c.SizeBytes), HumanBytes(d.MinBytes))
		}
	}

	// ---- audio and language.
	orig := ctx.OriginalLanguage
	if orig == "" {
		orig = "en"
	}
	pref := p.PreferredLanguage
	if pref == "" {
		pref = orig
	}
	langs := r.Languages
	untagged := len(langs) == 0
	hasOrig := (untagged && !r.Dubbed) || has(langs, orig) || r.Multi
	hasPref := has(langs, pref) || (untagged && !r.Dubbed && pref == orig)
	switch p.AudioPref {
	case AudioPreferredDub:
		if !hasPref {
			reject("no %s audio", strings.ToUpper(pref))
		} else {
			add("preferred language", 400)
		}
	case AudioMulti:
		if !r.Multi {
			reject("not a multi-audio release")
		} else {
			add("multi-audio", 400)
		}
	case AudioFallbackOriginal:
		switch {
		case hasPref:
			add("preferred language", 400)
		case hasOrig:
			// acceptable fallback, no bonus
		default:
			reject("neither %s nor original audio", strings.ToUpper(pref))
		}
	default: // original
		if !hasOrig {
			reject("dubbed: the original %s audio is missing", strings.ToUpper(orig))
		}
	}

	// ---- upgrade rules.
	if ctx.CurrentTier != nil && d.Tier >= 0 {
		cur := *ctx.CurrentTier
		shrink := ctx.AllowSmaller && p.TieBreakers.SmallerReplaces && d.Tier == cur
		switch {
		case shrink && SmallerEnough(c.SizeBytes, ctx.CurrentBytes):
			// The same quality in a good deal less space: wanted.
		case shrink && c.SizeBytes > 0 && ctx.CurrentBytes > 0:
			reject("not at least a fifth smaller than the current file (%s)", HumanBytes(ctx.CurrentBytes))
		case !p.UpgradeEnabled:
			reject("a file already exists and upgrades are off for this preset")
		case cur >= p.UpgradeCutoffTier:
			reject("the upgrade cutoff has already been met")
		case d.Tier <= cur:
			reject("not an upgrade over the current file")
		}
	}

	// ---- ranking.
	if p.UpgradeEnabled && d.Tier >= 0 {
		t := d.Tier
		if t > p.UpgradeCutoffTier {
			t = p.UpgradeCutoffTier // nothing above the cutoff is sought
		}
		add("quality tier", t*10000)
	}
	if c.SizeBytes > 0 && ctx.RuntimeSeconds > 0 {
		ref := d.MaxBytes
		if ref == 0 {
			ref = MaxBytesForRate(8, ctx.RuntimeSeconds)
		}
		frac := math.Min(1, float64(c.SizeBytes)/float64(ref))
		switch p.TieBreakers.Size {
		case "smallest":
			add("smaller file", int(math.Round(2000*(1-frac))))
		case "largest":
			add("larger file", int(math.Round(2000*frac)))
		}
	}
	if p.TieBreakers.CodecEfficiency {
		add("codec efficiency ("+orDash(r.Codec)+")", codecPoints[r.Codec])
	}
	if p.TieBreakers.AudioEfficiency {
		add("audio efficiency ("+orDash(r.Audio)+")", audioPoints[r.Audio])
	}
	if p.TieBreakers.Health {
		add(healthLabel(c), healthPoints(c))
	}
	// Always counted, whatever the preset's tie-breakers: a swarm with many
	// leechers to each seeder is slow, and should not win on size alone.
	if pen := oldPostPenalty(c); pen < 0 {
		add("old Usenet post ("+ageWords(c.AgeHours)+")", pen)
	}
	if pen := fewSeedersPenalty(c); pen < 0 {
		n := *c.Seeders
		label := fmt.Sprintf("only %d seeders", n)
		if n == 1 {
			label = "only 1 seeder"
		}
		add(label, pen)
	}
	if pen, per := swampPenalty(c); pen < 0 {
		add(fmt.Sprintf("poor seeder ratio (%.0f leechers a seeder)", per), pen)
	}
	if r.Group != "" && has(p.TieBreakers.TrustedGroups, r.Group) {
		add("trusted group "+r.Group, 350)
	}
	if r.Proper || r.Repack {
		add("proper/repack", 60)
	}
	if c.Priority > 0 {
		add("indexer priority", max(0, 50-c.Priority))
	}

	d.Accepted = len(d.Rejections) == 0
	if d.Rejections == nil {
		d.Rejections = []string{}
	}
	if d.Breakdown == nil {
		d.Breakdown = []Part{}
	}
	return d
}

func orDash(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func healthLabel(c *Candidate) string {
	if c.Protocol == "usenet" {
		return "Usenet health (posted " + ageWords(c.AgeHours) + " ago)"
	}
	return "swarm health"
}

// ageWords puts an age in hours the way the release list shows it.
func ageWords(hours float64) string {
	plural := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	days := hours / 24
	switch {
	case days < 1:
		return "less than a day"
	case days < 60:
		return plural(int(days), "day")
	case days < 730:
		return plural(int(days/30.44), "month")
	}
	return plural(int(days/365.25), "year")
}

// oldPostPenalty takes points off a Usenet post more than five years old:
// 100 for each year past five, up to 500.
func oldPostPenalty(c *Candidate) int {
	if c.Protocol != "usenet" {
		return 0
	}
	years := c.AgeHours / 24 / 365.25
	if years <= 5 {
		return 0
	}
	return -int(math.Round(math.Min(500, 100*(years-5))))
}

// swampPenalty takes points off a torrent with more than two leechers to
// each seeder: 300 for every leecher a seeder past two, up to 1,500. A third
// of that when there are 200 seeders or more, which is quick regardless.
func swampPenalty(c *Candidate) (points int, leechersPerSeeder float64) {
	if c.Protocol == "usenet" || c.Seeders == nil || c.Leechers == nil || *c.Seeders <= 0 {
		return 0, 0
	}
	per := float64(*c.Leechers) / float64(*c.Seeders)
	if per <= 2 {
		return 0, per
	}
	pen := math.Min(1500, 300*(per-2))
	if *c.Seeders >= 200 {
		pen /= 3
	}
	return -int(math.Round(pen)), per
}

// fewSeedersPenalty takes points off a torrent that only a handful of people
// are seeding: it may stall, or vanish before it finishes.
func fewSeedersPenalty(c *Candidate) int {
	if c.Protocol == "usenet" || c.Seeders == nil {
		return 0
	}
	switch s := *c.Seeders; {
	case s <= 1:
		return -1200
	case s == 2:
		return -800
	case s == 3:
		return -500
	case s == 4:
		return -300
	case s < 10:
		return -150
	}
	return 0
}

// healthPoints is 0-1000. Torrents: seeders on a log scale, weighed by how
// many of the swarm are seeders. A release with far more leechers than
// seeders downloads slowly however many seeders it has, so it loses most of
// its points. Usenet: freshness, completion and repair blocks.
func healthPoints(c *Candidate) int {
	if c.Protocol == "usenet" {
		// Age carries most of it: a new post scores 700 for freshness, a
		// year-old one about 480, four years 260, ten years nothing. Old
		// posts are the ones with articles missing or taken down.
		days := math.Max(0, c.AgeHours/24)
		pts := 100 + 700*math.Max(0, 1-math.Sqrt(days/3650))
		if c.Completion != nil {
			pts += 120 * math.Max(0, (*c.Completion-97)/3)
		}
		if c.PAR2 != nil && *c.PAR2 {
			pts += 80
		}
		return int(math.Round(math.Min(1000, pts)))
	}
	if c.Seeders == nil {
		return 300 // unknown: neither rewarded nor punished much
	}
	s := float64(*c.Seeders)
	pts := 750 * math.Min(1, math.Log10(s+1)/2.5) // about 300 seeders saturates
	if s <= 0 {
		return 0
	}
	if c.Leechers == nil {
		return int(math.Round(pts + 125)) // ratio unknown: the middle of the range
	}
	share := s / (s + float64(*c.Leechers)) // 1 = all seeders, 0.5 = one leecher each
	if share < 0.5 {
		pts *= 0.4 + 1.2*share // swamped: down to 40% of the seeder points
	}
	return int(math.Round(pts + 250*share))
}

// Ranked pairs a candidate with its decision.
type Ranked struct {
	Candidate *Candidate `json:"candidate"`
	Decision  Decision   `json:"decision"`
}

// Rank evaluates every candidate and orders them: accepted first, by score,
// then by smaller size so equal scores are stable.
func Rank(p *Preset, cands []*Candidate, ctx Context) []Ranked {
	out := make([]Ranked, len(cands))
	for i, c := range cands {
		out[i] = Ranked{c, Evaluate(p, c, ctx)}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Decision.Accepted != b.Decision.Accepted {
			return a.Decision.Accepted
		}
		if a.Decision.Score != b.Decision.Score {
			return a.Decision.Score > b.Decision.Score
		}
		return a.Candidate.SizeBytes < b.Candidate.SizeBytes
	})
	return out
}

// Best returns the top accepted candidate, or nil.
func Best(ranked []Ranked) *Ranked {
	if len(ranked) > 0 && ranked[0].Decision.Accepted {
		return &ranked[0]
	}
	return nil
}

// CutoffMet reports whether a file at tier needs no further upgrades.
func (p *Preset) CutoffMet(tier int) bool {
	return !p.UpgradeEnabled || tier >= p.UpgradeCutoffTier
}

// HumanBytes formats a size for messages.
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := float64(unit), 0
	for x := float64(n) / unit; x >= unit && exp < 3; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/div, "KMGT"[exp])
}
