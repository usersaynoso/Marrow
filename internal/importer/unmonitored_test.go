package importer

import (
	"path/filepath"
	"strings"
	"testing"
)

// A season pack fetched for the monitored episodes does not bring the others
// into the library.
func TestSeasonPackLeavesOutUnmonitoredEpisodes(t *testing.T) {
	for _, protocol := range []string{"torrent", "usenet"} {
		e := newEnv(t)
		id, eps := e.series("Fargo", 2014, map[int][]string{1: {"One", "Two", "Three", "Four"}})
		e.exec(`UPDATE episodes SET monitored = 0 WHERE id IN (?, ?, ?)`, eps[[2]int{1, 1}], eps[[2]int{1, 2}], eps[[2]int{1, 3}])
		const pack = "Fargo.S01.1080p.BluRay.x265-GRP"
		file := func(ep string) string { return "Fargo." + ep + ".1080p.BluRay.x265-GRP.mkv" }
		dl := e.download(pack, map[string]int{
			file("S01E01"): 1000, file("S01E02"): 1000,
			file("S01E03E04"): 2000, // half monitored: the file is wanted
			"Fargo.S01E01.1080p.BluRay.x265-GRP.en.srt": 0,
		})
		q := e.enqueue(id, pack, dl, protocol, "")
		if err := e.svc.Import(e.ctx, q, false); err != nil {
			t.Fatal(err)
		}
		for _, k := range e.keys(id) {
			if !strings.Contains(k, "S01E03-E04") {
				t.Errorf("%s: imported %s", protocol, k)
			}
		}
		if got := e.keys(id); len(got) != 2 {
			t.Errorf("%s: library rows %v", protocol, got)
		}
		var subs int
		_ = e.db.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM subtitle_tracks`).Scan(&subs)
		if subs != 0 {
			t.Errorf("%s: episode 1's subtitles were given to another episode", protocol)
		}
		// A torrent goes on seeding its files; a Usenet download has no use for them.
		if left := exists(filepath.Join(dl, file("S01E01"))); left != (protocol == "torrent") {
			t.Errorf("%s: unmonitored file still in the download folder: %v", protocol, left)
		}
	}
}

// Choosing a release for episodes that are not monitored is a choice made by
// hand, so they are imported.
func TestDownloadOfOnlyUnmonitoredEpisodesIsImported(t *testing.T) {
	e := newEnv(t)
	id, _ := e.series("Fargo", 2014, map[int][]string{1: {"One", "Two"}})
	e.exec(`UPDATE episodes SET monitored = 0`)
	dl := e.download("Fargo.S01.1080p.BluRay-GRP", map[string]int{"Fargo.S01E01.1080p.mkv": 1000, "Fargo.S01E02.1080p.mkv": 1000})
	q := e.enqueue(id, "Fargo.S01.1080p.BluRay-GRP", dl, "torrent", "")
	if err := e.svc.Import(e.ctx, q, false); err != nil {
		t.Fatal(err)
	}
	if got := e.keys(id); len(got) != 2 {
		t.Errorf("imported %v", got)
	}
}
