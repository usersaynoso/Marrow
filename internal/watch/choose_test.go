package watch

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/usersaynoso/marrow/internal/download"
)

func TestSeveralEpisodesInOneFile(t *testing.T) {
	for _, c := range []struct {
		name string
		ep   int
		want bool
	}{
		{"Show.S01E01E02.mkv", 2, true}, {"Show.S01E01-E03.mkv", 2, true}, {"Show.S01E01-02.1080p.mkv", 2, true},
		{"Show.S01E01E03.mkv", 2, false}, {"Show.S01E01-1080p.mkv", 10, false}, {"Show.S01E01-10bit.mkv", 10, false}, {"Show.S02E01E02.mkv", 2, false},
	} {
		if got := episodeMatch(c.name, 1, c.ep); got != c.want {
			t.Errorf("%s as episode %d: %v", c.name, c.ep, got)
		}
	}
}

func (r *rig) episode(e int) Status {
	r.t.Helper()
	st, err := r.svc.Status(context.Background(), 5, 1, e)
	if err != nil {
		r.t.Fatal(err)
	}
	return st
}

// A different episode is never played in place of the one asked for.
func TestAnEpisodeThatCannotBeToldIsAskedAbout(t *testing.T) {
	_, ft := pack(t) // a.mkv and b.mkv, which say nothing
	r := newRig(t, "torrent", ft)
	r.setRow(func(row *Row) { row.Pack = true })
	st := r.episode(2)
	if st.Ready || !st.Unsure || len(st.Files) != 2 || st.Files[0] != "a.mkv" || st.Reason != "Marrow could not tell which file in this download is S01E02." {
		t.Fatalf("status: %+v", st)
	}
	ctx := context.Background()
	if err := r.svc.Choose(ctx, 5, 1, 2, "../a.mkv"); err == nil {
		t.Fatal("chose a file that was not offered")
	}
	for _, name := range []string{"a.mkv", "b.mkv"} { // and it can be changed
		if err := r.svc.Choose(ctx, 5, 1, 2, name); err != nil {
			t.Fatal(err)
		}
		if st := r.episode(2); !st.Ready || st.Unsure || st.Name != name || len(st.Files) != 2 {
			t.Fatalf("chosen %s: %+v", name, st)
		}
	}
	if st := r.episode(1); !st.Unsure {
		t.Fatalf("the choice was for the other episode: %+v", st)
	}
	// Asked for no episode, the biggest video is still the answer.
	if st := r.status(); !st.Ready || st.Name != "b.mkv" || st.Files != nil {
		t.Fatalf("no episode: %+v", st)
	}
}

func TestOneEpisodeUnderAnUnhelpfulNameStillPlays(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	if st := r.episode(2); !st.Ready || st.Unsure || st.Name != "b.mkv" {
		t.Fatalf("status: %+v", st)
	}
	// But not when the biggest file is plainly another episode.
	r = newRig(t, "torrent", ft)
	ft.set(func() { ft.watch.Files[0].Name, ft.watch.Files[1].Name = "Pack/x.mkv", "Pack/Show.S01E07.mkv" })
	if st := r.episode(2); st.Ready || !st.Unsure {
		t.Fatalf("status: %+v", st)
	}
}

func TestAPackBeingUnpackedWaitsForTheRightEpisode(t *testing.T) {
	dest := t.TempDir()
	dir := filepath.Join(dest, "_unpack")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "Show.S01E01.mkv"), []byte("one"), 0o644)
	fu := &fakeUsenet{job: &download.UsenetJob{ID: 1, Name: "Show.S01", Status: "DOWNLOADING", Queued: true, DestDir: dest, Size: 1000, Left: 500}}
	r := newRig(t, "usenet", fu)
	r.setRow(func(row *Row) { row.Pack = true })
	if st := r.episode(2); st.Ready || st.Unsure || st.Reason != "NZBGet has not unpacked S01E02 yet." {
		t.Fatalf("status: %+v", st)
	}
	_ = os.WriteFile(filepath.Join(dir, "Show.S01E02.mkv"), []byte("two"), 0o644)
	if st := r.episode(2); !st.Ready || st.Name != "Show.S01E02.mkv" {
		t.Fatalf("status: %+v", st)
	}
}

// NZBGet drops a file from its list once it has it.
func TestAFinishedEpisodeOfAPackStillDownloading(t *testing.T) {
	dest := t.TempDir()
	_ = os.WriteFile(filepath.Join(dest, "Show.S01E01.mkv"), []byte("whole"), 0o644)
	fu := &fakeUsenet{job: &download.UsenetJob{ID: 1, Name: "Show.S01", Status: "DOWNLOADING", Queued: true, DestDir: dest, Size: 1000, Left: 500,
		Files: []download.UsenetFile{{ID: 8, Name: "Show.S01E02.mkv", Size: 500, Remaining: 500}}}}
	r := newRig(t, "usenet", fu)
	r.setRow(func(row *Row) { row.Pack = true })
	if st := r.episode(1); !st.Ready || !st.Complete || st.Size != 5 || st.Name != "Show.S01E01.mkv" || st.Unsure {
		t.Fatalf("status: %+v", st)
	}
}
