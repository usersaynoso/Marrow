package release

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// TestFixtures is CI gate 1: every fixture lists an input and the fields the
// parser must get right. Fields a fixture leaves out are not checked.
func TestFixtures(t *testing.T) {
	raw, err := os.ReadFile("testdata/fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []map[string]any
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	if len(fixtures) < 60 {
		t.Fatalf("only %d fixtures", len(fixtures))
	}
	for _, f := range fixtures {
		in := f["in"].(string)
		got := Parse(in)
		b, _ := json.Marshal(got)
		var gm map[string]any
		_ = json.Unmarshal(b, &gm)
		for k, want := range f {
			if k == "in" {
				continue
			}
			have, present := gm[k]
			if !present {
				// omitempty: an absent field is its zero value.
				switch want.(type) {
				case bool:
					have = false
				case string:
					have = ""
				case float64:
					have = float64(0)
				}
			}
			if !reflect.DeepEqual(have, want) {
				t.Errorf("%q\n  %s: got %v, want %v", in, k, have, want)
			}
		}
	}
}

func TestTitleMatching(t *testing.T) {
	cases := []struct {
		parsed, candidate string
		want              bool
	}{
		{"The Matrix", "Matrix, The", false},
		{"The Matrix", "The Matrix", true},
		{"the matrix", "The Matrix", true},
		{"Spider-Man No Way Home", "Spider-Man: No Way Home", true},
		{"Marvels Agents of S H I E L D", "Marvel's Agents of S.H.I.E.L.D.", true},
		{"Law and Order", "Law & Order", true},
		{"Dont Look Up", "Don't Look Up", true},
		{"Amelie", "Amélie", false},
		{"Matrix", "The Matrix", true},
		{"The Matrix Reloaded", "The Matrix", false},
	}
	for _, c := range cases {
		if got := TitleMatches(c.parsed, c.candidate); got != c.want {
			t.Errorf("TitleMatches(%q, %q) = %v", c.parsed, c.candidate, got)
		}
	}
}

func TestIsTV(t *testing.T) {
	if Parse("The.Matrix.1999.1080p.BluRay.x264-SPARKS").IsTV() {
		t.Error("film detected as TV")
	}
	for _, s := range []string{"Show.S01E01.720p", "Show.S02.1080p.WEB", "The.Daily.Show.2024.05.14.720p.WEB"} {
		if !Parse(s).IsTV() {
			t.Errorf("%s not detected as TV", s)
		}
	}
}
