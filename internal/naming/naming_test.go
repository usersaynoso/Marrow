package naming

import (
	"strings"
	"testing"
)

func TestPresets(t *testing.T) {
	movie := &Media{Type: "movie", Title: "Mission: Impossible - Fallout", Year: 2018, TmdbID: 353081, Resolution: 2160, Source: "remux", Original: "Mission.Impossible.Fallout.2018.2160p.Remux-GRP"}
	tv := &Media{Type: "tv", Title: "Doctor Who", Year: 2005, TmdbID: 57243, TvdbID: 78804, Resolution: 1080, Source: "webdl", Season: 4, Episodes: []int{13, 12}, EpisodeTitle: "The Stolen Earth / Journey's End?", Original: "Doctor.Who.2005.S04E12E13.1080p.WEB-DL-GRP"}
	want := map[string][2]string{
		"plex_clean":   {"Mission - Impossible - Fallout (2018)/Mission - Impossible - Fallout (2018) [Remux-2160p]", "Doctor Who (2005)/Season 04/Doctor Who (2005) - S04E12-E13 - The Stolen Earth - Journey's End [WEBDL-1080p]"},
		"plex_ids":     {"Mission - Impossible - Fallout (2018) {tmdb-353081}/Mission - Impossible - Fallout (2018) [Remux-2160p]", "Doctor Who (2005) {tvdb-78804}/Season 04/Doctor Who (2005) - S04E12-E13 - The Stolen Earth - Journey's End [WEBDL-1080p]"},
		"jellyfin_ids": {"Mission - Impossible - Fallout (2018) [tmdbid-353081]/Mission - Impossible - Fallout (2018) - Remux-2160p", "Doctor Who (2005) [tvdbid-78804]/Season 04/Doctor Who S04E12-E13 The Stolen Earth - Journey's End"},
		"minimal":      {"Mission - Impossible - Fallout (2018)/Mission - Impossible - Fallout (2018)", "Doctor Who/Season 04/Doctor Who - S04E12-E13"},
		"original":     {"Mission - Impossible - Fallout (2018)/Mission.Impossible.Fallout.2018.2160p.Remux-GRP", "Doctor Who (2005)/Season 04/Doctor.Who.2005.S04E12E13.1080p.WEB-DL-GRP"},
	}
	for _, p := range Presets {
		w, ok := want[p.ID]
		if !ok {
			t.Errorf("no expectation for preset %s", p.ID)
			continue
		}
		if got, err := Render(Template(p.ID, "", "movie"), movie); err != nil || got != w[0] {
			t.Errorf("%s movie:\n got %q (%v)\nwant %q", p.ID, got, err, w[0])
		}
		if got, err := Render(Template(p.ID, "", "tv"), tv); err != nil || got != w[1] {
			t.Errorf("%s tv:\n got %q (%v)\nwant %q", p.ID, got, err, w[1])
		}
		if err := Validate(p.Movie, "movie"); err != nil {
			t.Errorf("%s movie template is invalid: %v", p.ID, err)
		}
		if err := Validate(p.TV, "tv"); err != nil {
			t.Errorf("%s tv template is invalid: %v", p.ID, err)
		}
		if _, err := Example(p.TV, "tv"); err != nil {
			t.Errorf("%s example: %v", p.ID, err)
		}
	}
}

func TestMissingValuesLeaveNoDebris(t *testing.T) {
	// No year, no quality, no episode title: brackets and dashes go too.
	got, _ := Render(Template("plex_clean", "", "tv"), &Media{Type: "tv", Title: "Show", Season: 1, Episodes: []int{3}})
	if got != "Show/Season 01/Show - S01E03" {
		t.Errorf("got %q", got)
	}
	got, _ = Render(Template("plex_clean", "", "movie"), &Media{Type: "movie", Title: "Film"})
	if got != "Film/Film" {
		t.Errorf("got %q", got)
	}
	got, _ = Render("{Title} ({Year}) {PlexId}/{Title} {Edition} [{Quality}][{HDR}][{Audio}]-{Group}", &Media{Title: "Film", Year: 2020, Audio: "truehd"})
	if got != "Film (2020)/Film [TrueHD]" {
		t.Errorf("got %q", got)
	}
}

func TestHostileTitles(t *testing.T) {
	cases := map[string]string{
		"../../etc/passwd":   "..-..-etc-passwd",
		`What/If...?`:        "What-If",
		"AC/DC: Live":        "AC-DC - Live",
		`"Weird" <Al> | *`:   "'Weird' Al",
		"Trailing dots...":   "Trailing dots",
		"  spaced   out  ":   "spaced out",
		"{Year}":             "Year",
		"tab\there\nnewline": "tab here newline",
	}
	for title, want := range cases {
		got, err := Render("{Title}/{Title}", &Media{Title: title})
		if err != nil {
			t.Errorf("%q: %v", title, err)
			continue
		}
		parts := strings.Split(got, "/")
		if len(parts) != 2 || parts[0] != want || parts[1] != want {
			t.Errorf("%q rendered as %q, want %q twice", title, got, want)
		}
		for _, p := range parts {
			if p == ".." || p == "." || strings.ContainsAny(p, `/\:*?"<>|`) {
				t.Errorf("%q produced an unsafe segment %q", title, p)
			}
		}
	}
	if _, err := Render("{Title}", &Media{Title: "???"}); err == nil {
		t.Error("a title that cleans to nothing should be an error")
	}
	long, _ := Render("{Title}", &Media{Title: strings.Repeat("é", 300)})
	if len(long) > 200 || !strings.HasPrefix(long, "é") || strings.ContainsRune(long, '\uFFFD') {
		t.Errorf("long title is %d bytes or was cut mid-character", len(long))
	}
}

func TestValidate(t *testing.T) {
	bad := map[string]string{
		"{Titel} ({Year})":              "movie",
		"{Title}/{Year":                 "movie",
		"{Year}/{Quality}":              "movie",
		"/abs/{Title}":                  "movie",
		"../{Title}":                    "movie",
		"{Title}/Season {Season:00}/x":  "tv",
		"{Title}/{Title} E{Episode:00}": "tv",
	}
	for tmpl, typ := range bad {
		if err := Validate(tmpl, typ); err == nil {
			t.Errorf("%q (%s) was accepted", tmpl, typ)
		}
	}
	good := map[string]string{
		"":                                 "movie",
		"{Title} ({Year})/{Original}":      "movie",
		"{Series}/{Series} - {AirDate}":    "tv",
		"{Title}/{Title} - {Absolute:000}": "tv",
		"{Title}/S{Season}/E{Episode:000}": "tv",
		"{title}/{TITLE} {releasegroup}":   "movie",
	}
	for tmpl, typ := range good {
		if err := Validate(tmpl, typ); err != nil {
			t.Errorf("%q (%s): %v", tmpl, typ, err)
		}
	}
	if got := Template("nonsense", "", "movie"); got != Presets[0].Movie {
		t.Errorf("an unknown preset should fall back to the default, got %q", got)
	}
	if got := Template("minimal", " {Title}/x{Title} ", "movie"); got != "{Title}/x{Title}" {
		t.Errorf("a custom template should win, got %q", got)
	}
	if got, _ := Render("{Title}/{Title} - {Absolute:000} - S{Season}E{Episode:000}", &Media{Title: "A", Absolute: 7, Season: 2, Episodes: []int{5}}); got != "A/A - 007 - S2E005" {
		t.Errorf("padding: %q", got)
	}
}
