package scoring

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/release"
)

func ip(n int) *int         { return &n }
func fp(f float64) *float64 { return &f }
func i64(n int64) *int64    { return &n }

func cand(title string, sizeGB float64, seeders int) *Candidate {
	return &Candidate{Title: title, Release: release.Parse(title), SizeBytes: int64(sizeGB * gib), Protocol: "torrent", Seeders: ip(seeders), Leechers: ip(seeders / 4)}
}

func flagship() *Preset { return Builtins()[0] }

// ---- CI gate 2: GB/hour cap and runtime math.

func TestMaxBytesForRate(t *testing.T) {
	cases := []struct {
		rate    float64
		runtime int
		want    int64
	}{
		{1, 3600, 1 << 30},                     // 1 GB/h for an hour
		{3, 7200, 6 << 30},                     // 3 GB/h for two hours
		{3, 5400, 4831838208},                  // 3 x 1024^3 x 1.5
		{2.5, 8160, 6084537003},                // 2.5 x 1024^3 x 8160/3600, a 2h16m film
		{1.2, 1320, 472446403},                 // a 22 minute episode, rounded
		{0.5, 45 * 60, 402653184},              // 0.5 x 1024^3 x 0.75
		{30, 3 * 3600, 90 << 30},               // remux-sized
		{3, 0, 0}, {0, 3600, 0}, {-1, 3600, 0}, // nothing to cap
		{3, 1, 894785}, // one second: 3 x 1024^3 / 3600, rounded
	}
	for _, c := range cases {
		if got := MaxBytesForRate(c.rate, c.runtime); got != c.want {
			t.Errorf("MaxBytesForRate(%v, %d) = %d, want %d", c.rate, c.runtime, got, c.want)
		}
	}
	// The formula is linear in runtime.
	if a, b := MaxBytesForRate(3, 3600), MaxBytesForRate(3, 7200); b != 2*a {
		t.Errorf("not linear: %d vs %d", a, b)
	}
}

func TestSizeLimits(t *testing.T) {
	p := &Preset{MaxGBPerHour: fp(3)}
	if lo, hi := p.SizeLimits(7200); lo != 0 || hi != 6<<30 {
		t.Errorf("rate only: %d %d", lo, hi)
	}
	// A flat maximum tighter than the rate cap wins.
	p.MaxBytes = i64(4 << 30)
	if _, hi := p.SizeLimits(7200); hi != 4<<30 {
		t.Errorf("flat max should win: %d", hi)
	}
	// A flat maximum looser than the rate cap does not loosen it.
	p.MaxBytes = i64(50 << 30)
	if _, hi := p.SizeLimits(7200); hi != 6<<30 {
		t.Errorf("rate cap should win: %d", hi)
	}
	// Flat bounds apply even when the runtime is unknown.
	p.MinBytes = i64(200 << 20)
	if lo, hi := p.SizeLimits(0); lo != 200<<20 || hi != 50<<30 {
		t.Errorf("unknown runtime: %d %d", lo, hi)
	}
	// No rate, no flat max: unbounded.
	if _, hi := (&Preset{}).SizeLimits(7200); hi != 0 {
		t.Errorf("expected no cap, got %d", hi)
	}
}

func TestSizeCapAppliedToCandidates(t *testing.T) {
	p := flagship() // 3 GB/hour
	ctx := Context{RuntimeSeconds: 2 * 3600, OriginalLanguage: "en"}
	under := Evaluate(p, cand("Film.2020.1080p.WEB-DL.x264-GRP", 5.9, 50), ctx)
	if !under.Accepted || under.MaxBytes != 6<<30 {
		t.Fatalf("5.9 GB under a 6 GB cap must pass: %+v", under)
	}
	over := Evaluate(p, cand("Film.2020.1080p.WEB-DL.x264-GRP", 6.1, 50), ctx)
	if over.Accepted || !strings.Contains(strings.Join(over.Rejections, ";"), "too large") {
		t.Fatalf("6.1 GB over a 6 GB cap must fail: %+v", over)
	}
	// The same 6.1 GB file is fine for a three hour film.
	ctx.RuntimeSeconds = 3 * 3600
	if d := Evaluate(p, cand("Film.2020.1080p.WEB-DL.x264-GRP", 6.1, 50), ctx); !d.Accepted {
		t.Fatalf("cap must scale with runtime: %+v", d)
	}
	// A season pack is judged against the summed runtime.
	ctx.RuntimeSeconds = 10 * 45 * 60
	if d := Evaluate(p, cand("Show.S01.1080p.WEB-DL.x264-GRP", 22, 50), ctx); !d.Accepted {
		t.Fatalf("22 GB for 7.5 hours is under 3 GB/hour: %+v", d)
	}
	if d := Evaluate(p, cand("Show.S01.1080p.WEB-DL.x264-GRP", 23, 50), ctx); d.Accepted {
		t.Fatalf("23 GB for 7.5 hours is over 3 GB/hour: %+v", d)
	}
	// Flat minimum.
	p.MinBytes = i64(1 << 30)
	ctx.RuntimeSeconds = 2 * 3600
	if d := Evaluate(p, cand("Film.2020.1080p.WEB-DL.x264-GRP", 0.9, 50), ctx); d.Accepted {
		t.Fatalf("under the flat minimum must fail: %+v", d)
	}
}

// ---- ranking and rules.

func TestSmallestFileWins(t *testing.T) {
	p := flagship()
	ctx := Context{RuntimeSeconds: 2 * 3600, OriginalLanguage: "en"}
	ranked := Rank(p, []*Candidate{
		cand("Film.2020.1080p.BluRay.x264.DTS-BIG", 5.8, 200),
		cand("Film.2020.1080p.WEBRip.x265.AAC-SMALL", 1.9, 200),
		cand("Film.2020.1080p.WEB-DL.x264.AC3-MID", 3.9, 200),
		cand("Film.2020.2160p.WEB-DL.x265-UHD", 5.0, 200),
		cand("Film.2020.720p.WEB-DL.x264-LOW", 1.0, 200),
		cand("Film.2020.1080p.HDCAM.x264-CAM", 1.5, 900),
	}, ctx)
	best := Best(ranked)
	if best == nil || best.Candidate.Release.Group != "SMALL" {
		t.Fatalf("smallest 1080p file should win, got %+v", best)
	}
	accepted := 0
	for _, r := range ranked {
		if r.Decision.Accepted {
			accepted++
		}
	}
	if accepted != 3 {
		t.Fatalf("expected exactly the three 1080p releases, got %d", accepted)
	}
}

func TestHardBlocks(t *testing.T) {
	ctx := Context{RuntimeSeconds: 2 * 3600, OriginalLanguage: "en"}
	blocked := map[string]*Candidate{
		"CAM":           cand("Film.2024.1080p.HDCAM.x264-GRP", 2, 100),
		"TS":            cand("Film.2024.1080p.HDTS.x264-GRP", 2, 100),
		"SCR":           cand("Film.2024.1080p.DVDSCR.x264-GRP", 2, 100),
		"dead":          cand("Film.2024.1080p.WEB-DL.x264-GRP", 2, 0),
		"fake":          cand("Film.2024.1080p.WEB-DL.x264-GRP", 0.05, 100),
		"hardcoded":     cand("Film.2024.1080p.WEBRip.HC.x264-GRP", 2, 100),
		"passworded":    {Title: "Film.2024.1080p.WEB-DL.x264-GRP", SizeBytes: 2 * gib, Protocol: "usenet", Passworded: true},
		"incomplete":    {Title: "Film.2024.1080p.WEB-DL.x264-GRP", SizeBytes: 2 * gib, Protocol: "usenet", Completion: fp(80)},
		"not a video (": {Title: "Film.2024.1080p.WEB-DL.x264-GRP.exe", SizeBytes: 2 * gib, Protocol: "torrent", Seeders: ip(50)},
	}
	any := Builtins()[4] // "Any" ladder, so only the hard block can reject
	for want, c := range blocked {
		d := Evaluate(any, c, ctx)
		if d.Accepted || !strings.Contains(strings.Join(d.Rejections, ";"), want) {
			t.Errorf("%s: expected a rejection mentioning it, got %+v", want, d.Rejections)
		}
	}
	// Every block is overridable.
	open := Builtins()[4]
	open.HardBlocks = HardBlocks{}
	for name, c := range blocked {
		if name == "not a video (" || name == "fake" {
			continue
		}
		if d := Evaluate(open, c, ctx); !d.Accepted {
			t.Errorf("%s: should pass with hard blocks off: %v", name, d.Rejections)
		}
	}
}

func TestFakeBeforeHomeRelease(t *testing.T) {
	p := Builtins()[4]
	now := time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)
	ctx := Context{RuntimeSeconds: 7200, OriginalLanguage: "en", HomeReleaseDate: "2025-06-01", Now: now}
	if d := Evaluate(p, cand("Film.2025.1080p.BluRay.x264-GRP", 8, 500), ctx); d.Accepted {
		t.Fatal("a BluRay three months before the home release must be a suspected fake")
	}
	ctx.Now = time.Date(2025, 6, 10, 0, 0, 0, 0, time.UTC)
	if d := Evaluate(p, cand("Film.2025.1080p.BluRay.x264-GRP", 8, 500), ctx); !d.Accepted {
		t.Fatalf("after the home release it is fine: %v", d.Rejections)
	}
}

func TestAudioPreferences(t *testing.T) {
	base := Builtins()[4]
	en := Context{RuntimeSeconds: 7200, OriginalLanguage: "en"}
	ko := Context{RuntimeSeconds: 7200, OriginalLanguage: "ko"}
	plain := "Film.2020.1080p.BluRay.x264-GRP"
	german := "Film.2020.German.1080p.BluRay.x264-GRP"
	germanDL := "Film.2020.German.DL.1080p.BluRay.x264-GRP"
	korean := "Film.2020.KOREAN.1080p.BluRay.x264-GRP"
	cases := []struct {
		pref, lang, title string
		ctx               Context
		want              bool
	}{
		{AudioOriginal, "en", plain, en, true},
		{AudioOriginal, "en", german, en, false},  // a German dub of an English film
		{AudioOriginal, "en", germanDL, en, true}, // dual language keeps the original
		{AudioOriginal, "en", korean, ko, true},
		{AudioPreferredDub, "de", german, en, true},
		{AudioPreferredDub, "de", plain, en, false},
		{AudioPreferredDub, "de", germanDL, en, true},
		{AudioMulti, "de", germanDL, en, true},
		{AudioMulti, "de", german, en, false},
		{AudioFallbackOriginal, "de", german, en, true},
		{AudioFallbackOriginal, "de", plain, en, true},   // falls back to the original
		{AudioFallbackOriginal, "de", korean, en, false}, // neither German nor English
		{AudioFallbackOriginal, "en", korean, ko, true},  // original Korean when no English dub
	}
	for _, c := range cases {
		p := *base
		p.AudioPref, p.PreferredLanguage = c.pref, c.lang
		d := Evaluate(&p, cand(c.title, 4, 50), c.ctx)
		if d.Accepted != c.want {
			t.Errorf("%s pref=%s orig=%s %q: accepted=%v %v", c.pref, c.lang, c.ctx.OriginalLanguage, c.title, d.Accepted, d.Rejections)
		}
	}
	// In fallback mode the dub outranks the original.
	p := *base
	p.AudioPref, p.PreferredLanguage = AudioFallbackOriginal, "de"
	ranked := Rank(&p, []*Candidate{cand(plain, 4, 50), cand(german, 4, 50)}, en)
	if !has(ranked[0].Candidate.Release.Languages, "de") {
		t.Fatal("the preferred dub should rank first")
	}
}

func TestUpgradeLadder(t *testing.T) {
	p := Builtins()[1] // Balanced: 720 webdl, 1080 hdtv, 1080 webrip, 1080 webdl, 1080 bluray; cutoff tier 3
	ctx := Context{RuntimeSeconds: 7200, OriginalLanguage: "en"}
	webrip, webdl, bluray := cand("F.2020.1080p.WEBRip.x264-A", 4, 50), cand("F.2020.1080p.WEB-DL.x264-B", 5, 50), cand("F.2020.1080p.BluRay.x264-C", 9, 50)

	// Nothing on disk: the higher tier wins, capped at the cutoff, so WEB-DL
	// and BluRay tie on tier and the rest of the score decides.
	ranked := Rank(p, []*Candidate{webrip, webdl, bluray}, ctx)
	if ranked[0].Candidate == webrip {
		t.Fatal("a higher tier should outrank WEBRip")
	}
	if ranked[0].Decision.Tier < 3 {
		t.Fatalf("expected tier >= cutoff first, got %d", ranked[0].Decision.Tier)
	}
	// Holding WEBRip (tier 2): WEB-DL is an upgrade, another WEBRip is not.
	ctx.CurrentTier = ip(2)
	if d := Evaluate(p, webdl, ctx); !d.Accepted {
		t.Fatalf("WEB-DL should upgrade WEBRip: %v", d.Rejections)
	}
	if d := Evaluate(p, webrip, ctx); d.Accepted {
		t.Fatal("same tier is not an upgrade")
	}
	// Holding WEB-DL (tier 3 = cutoff): stop.
	ctx.CurrentTier = ip(3)
	if d := Evaluate(p, bluray, ctx); d.Accepted {
		t.Fatal("cutoff met: no further upgrades")
	}
	if !p.CutoffMet(3) || p.CutoffMet(2) {
		t.Fatal("CutoffMet wrong")
	}
	// Stop-on-match presets never upgrade.
	stop := flagship()
	ctx.CurrentTier = ip(0)
	if d := Evaluate(stop, bluray, Context{RuntimeSeconds: 7200 * 2, OriginalLanguage: "en", CurrentTier: ip(0)}); d.Accepted {
		t.Fatal("stop-on-match preset upgraded")
	}
	if !stop.CutoffMet(0) {
		t.Fatal("stop-on-match is always at cutoff")
	}
}

func TestTieBreakers(t *testing.T) {
	p := Builtins()[4]
	p.TieBreakers = TieBreakers{Size: "none", CodecEfficiency: true, AudioEfficiency: true, Health: true, TrustedGroups: []string{"GOOD"}, AvoidGroups: []string{"BAD"}}
	ctx := Context{RuntimeSeconds: 7200, OriginalLanguage: "en"}
	score := func(title string, seeders int) int { return Evaluate(p, cand(title, 4, seeders), ctx).Score }
	if !(score("F.2020.1080p.WEB-DL.AV1.Opus-X", 50) > score("F.2020.1080p.WEB-DL.x265.AAC-X", 50) && score("F.2020.1080p.WEB-DL.x265.AAC-X", 50) > score("F.2020.1080p.WEB-DL.x264.DTS-X", 50)) {
		t.Error("codec/audio efficiency ordering wrong")
	}
	if !(score("F.2020.1080p.WEB-DL.x264-X", 500) > score("F.2020.1080p.WEB-DL.x264-X", 3)) {
		t.Error("more seeders should score higher")
	}
	// Seeders against leechers: a swamped swarm is worth less than a small healthy one.
	swarm := func(seeders, leechers int) int {
		c := cand("F.2020.1080p.WEB-DL.x264-X", 4, seeders)
		c.Leechers = ip(leechers)
		return Evaluate(p, c, ctx).Score
	}
	if !(swarm(500, 50) > swarm(500, 5000)) {
		t.Error("the same seeders with far more leechers should score lower")
	}
	if !(swarm(30, 2) > swarm(500, 5000)) {
		t.Error("a small healthy swarm should beat a large swamped one")
	}
	if !(swarm(500, 50) > swarm(30, 2)) {
		t.Error("with a good ratio on both, more seeders should still win")
	}
	// The penalty counts even when a preset prefers small files and ignores health.
	small := Builtins()[0]
	small.TieBreakers = TieBreakers{Size: "smallest"}
	sized := func(gb float64, seeders, leechers int) int {
		c := cand("F.2020.1080p.WEB-DL.x264-X", gb, seeders)
		c.Leechers = ip(leechers)
		return Evaluate(small, c, ctx).Score
	}
	if !(sized(3, 40, 10) > sized(2, 5, 60)) {
		t.Errorf("a slightly smaller file with 12 leechers a seeder should not win: %d vs %d", sized(3, 40, 10), sized(2, 5, 60))
	}
	// The Terminator, as the indexers returned it on the 23rd of December 2026:
	// a 1.88 GB file with one seeder ranked just under a 2.04 GB one with 39.
	if d := sized(2.04, 39, 1) - sized(1.88, 1, 0); d < 1000 {
		t.Errorf("one seeder should cost well over 1,000 points against 39: the gap is %d", d)
	}
	// And 11 seeders beat 119 on a slightly smaller file.
	small.TieBreakers.Health = true // as the built-in "Smallest File" presets have it
	if !(sized(1.67, 119, 8) > sized(1.47, 11, 0)) {
		t.Errorf("119 seeders should beat 11 on a file 0.2 GB larger: %d vs %d", sized(1.67, 119, 8), sized(1.47, 11, 0))
	}
	if !(swarm(40, 40) > swarm(40, 400)) {
		t.Error("ten leechers a seeder should score below one each")
	}
	if !(score("F.2020.1080p.WEB-DL.x264-GOOD", 50) > score("F.2020.1080p.WEB-DL.x264-X", 50)) {
		t.Error("trusted group should score higher")
	}
	if d := Evaluate(p, cand("F.2020.1080p.WEB-DL.x264-BAD", 4, 50), ctx); d.Accepted {
		t.Error("avoided group accepted")
	}
	// Usenet health: fresher and complete beats old.
	fresh := &Candidate{Title: "F.2020.1080p.WEB-DL.x264-X", SizeBytes: 4 * gib, Protocol: "usenet", AgeHours: 24, Completion: fp(100), PAR2: func() *bool { b := true; return &b }()}
	old := &Candidate{Title: "F.2020.1080p.WEB-DL.x264-X", SizeBytes: 4 * gib, Protocol: "usenet", AgeHours: 24 * 1400}
	if Evaluate(p, fresh, ctx).Score <= Evaluate(p, old, ctx).Score {
		t.Error("fresh complete Usenet post should outrank an old one")
	}
	// Age alone orders otherwise identical posts, newest first.
	nzb := func(days float64) int {
		return Evaluate(p, &Candidate{Title: "F.2020.1080p.WEB-DL.x264-X", SizeBytes: 4 * gib, Protocol: "usenet", AgeHours: 24 * days}, ctx).Score
	}
	ages := []float64{1, 30, 365, 1460, 2555, 3650}
	for i := 1; i < len(ages); i++ {
		if !(nzb(ages[i-1]) > nzb(ages[i])) {
			t.Errorf("a %v-day-old post (%d) should outscore a %v-day-old one (%d)", ages[i-1], nzb(ages[i-1]), ages[i], nzb(ages[i]))
		}
	}
	if d := nzb(1) - nzb(365); d < 150 {
		t.Errorf("a year of age should cost at least 150 points: it costs %d", d)
	}
	if d := nzb(1) - nzb(3650); d < 1000 {
		t.Errorf("ten years of age should cost at least 1,000 points: it costs %d", d)
	}
	ctx.UsenetRetentionDays = 1000
	if d := Evaluate(p, old, ctx); d.Accepted {
		t.Error("post beyond retention accepted")
	}
}

func TestStoreRoundTrip(t *testing.T) {
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := &Store{DB: d}
	ctx := context.Background()
	if err := s.EnsureBuiltins(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureBuiltins(ctx); err != nil { // idempotent
		t.Fatal(err)
	}
	list, err := s.List(ctx)
	if err != nil || len(list) != len(Builtins()) {
		t.Fatalf("list: %d %v", len(list), err)
	}
	if list[0].Name != "1080p - Smallest File" || !list[0].Builtin || len(list[0].Ladder) != 3 || *list[0].MaxGBPerHour != 3 {
		t.Fatalf("flagship wrong: %+v", list[0])
	}
	// Built-ins are editable.
	list[0].MaxGBPerHour = fp(2)
	list[0].TieBreakers.TrustedGroups = []string{"FLUX"}
	if err := s.Save(ctx, list[0]); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, list[0].ID)
	if *got.MaxGBPerHour != 2 || got.TieBreakers.TrustedGroups[0] != "FLUX" || !got.Builtin {
		t.Fatalf("edit lost: %+v", got)
	}
	// And clonable.
	c, err := s.Clone(ctx, got.ID, "")
	if err != nil || c.Builtin || c.Name != "1080p - Smallest File (copy)" || len(c.Ladder) != 3 {
		t.Fatalf("clone: %+v %v", c, err)
	}
	if err := s.Delete(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, c.ID); err != ErrNotFound {
		t.Fatalf("deleted preset still there: %v", err)
	}
	if err := (&Preset{Name: "x"}).Validate(); err == nil {
		t.Fatal("empty ladder accepted")
	}
}
