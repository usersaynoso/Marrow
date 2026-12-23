package indexer

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestBuiltinDefinitionsLoad(t *testing.T) {
	cat := Catalogue()
	if len(cat) < 4 {
		t.Fatalf("want at least 4 built-in indexers, got %d", len(cat))
	}
	seen := map[string]bool{}
	for _, b := range cat {
		if b.ID == "" || b.Name == "" || b.Description == "" || !strings.HasPrefix(b.URL, "https://") {
			t.Errorf("%s: incomplete entry %+v", b.ID, b)
		}
		if seen[b.ID] {
			t.Errorf("duplicate id %s", b.ID)
		}
		seen[b.ID] = true
		if _, err := New(Config{Name: b.Name, Kind: "cardigann", URL: b.URL, DefinitionYAML: b.DefinitionYAML}); err != nil {
			t.Errorf("%s: %v", b.ID, err)
		}
	}
	if !seen["thepiratebay"] {
		t.Error("The Pirate Bay is missing")
	}
}

// TestBuiltinLive searches the real sites. It needs the internet and the
// sites being up, so it only runs when asked: MARROW_LIVE_INDEXERS=1.
func TestBuiltinLive(t *testing.T) {
	if os.Getenv("MARROW_LIVE_INDEXERS") == "" {
		t.Skip("set MARROW_LIVE_INDEXERS=1 to search the real sites")
	}
	queries := map[string]Query{
		"thepiratebay": {MediaType: "movie", Text: "Big Buck Bunny"},
		"yts":          {MediaType: "movie", Text: "Sintel", Year: 2010, IMDBID: "tt1727587"},
		"limetorrents": {MediaType: "movie", Text: "Big Buck Bunny"},
		"torrentscsv":  {MediaType: "movie", Text: "Big Buck Bunny"},
	}
	for _, b := range Catalogue() {
		t.Run(b.ID, func(t *testing.T) {
			ix, err := New(Config{Name: b.Name, Kind: "cardigann", URL: b.URL, DefinitionYAML: b.DefinitionYAML})
			if err != nil {
				t.Fatal(err)
			}
			for _, q := range []Query{queries[b.ID], {}} {
				kind := "search"
				if q.IsRSS() {
					kind = "latest"
				}
				ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
				res, err := ix.Search(ctx, q)
				cancel()
				if err != nil {
					t.Errorf("%s: %v", kind, err)
					continue
				}
				if len(res) == 0 {
					t.Errorf("%s: no results", kind)
					continue
				}
				good := 0
				for _, r := range res {
					if r.Title != "" && (r.MagnetURL != "" || r.DownloadURL != "") && r.SizeBytes > 0 && r.Seeders != nil {
						good++
					}
				}
				r := res[0]
				seeds := -1
				if r.Seeders != nil {
					seeds = *r.Seeders
				}
				t.Logf("%s: %d results, %d complete. First: %q size=%d seeders=%d cats=%v date=%s hash=%s magnet=%t download=%q", kind, len(res), good, r.Title, r.SizeBytes, seeds, r.Categories, r.Published.Format("2006-01-02"), r.InfoHash, r.MagnetURL != "", r.DownloadURL)
				if good < len(res)*8/10 {
					t.Errorf("%s: only %d of %d results are complete", kind, good, len(res))
				}
			}
		})
	}
}
