package engine

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/download"
	"github.com/usersaynoso/marrow/internal/indexer"
)

// listingClient is a client that can say what is in a torrent.
type listingClient struct {
	*fakeClient
	files []download.TorrentFile
	asked int
}

func (l *listingClient) WatchTorrent(context.Context, string) (*download.TorrentWatch, error) {
	l.asked++
	return &download.TorrentWatch{Files: l.files}, nil
}
func (l *listingClient) TorrentPieces(context.Context, string) (int64, []bool, error) {
	return 0, nil, nil
}
func (l *listingClient) PrepareTorrent(context.Context, string, int) error { return nil }

func TestFakeTorrentIsDroppedBeforeItDownloads(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	cl := &listingClient{fakeClient: r.cl}
	r.e.NewClient = func(download.Config) (download.Client, error) { return cl, nil }
	id := r.movie()
	r.ix.results = []indexer.Result{res("The.Matrix.1999.1080p.WEBRip.x265-SMALL", 2.2, 40)}
	if out, err := r.e.SearchItem(ctx, id, false); err != nil || len(out.Grabbed) != 1 {
		t.Fatalf("search: %v %+v", err, out)
	}
	client := r.one(`SELECT client_item_id FROM queue_items`)

	// A magnet link starts with no file list: that is not a verdict.
	_ = r.e.PollQueue(ctx)
	if s := r.one(`SELECT status FROM queue_items`); s != "downloading" {
		t.Fatalf("with no file list yet: status %q", s)
	}

	cl.files = []download.TorrentFile{{Name: "M/readme/readme.mkv", Size: 1400 << 20}, {Name: "M/The.Matrix.exe", Size: 800 << 20}}
	_ = r.e.PollQueue(ctx)
	if s := r.one(`SELECT status FROM queue_items WHERE id = 1`); s != "failed" {
		t.Fatalf("status %q, want failed", s)
	}
	if e := r.one(`SELECT error FROM queue_items WHERE id = 1`); !strings.Contains(e, "The.Matrix.exe") {
		t.Errorf("reason %q", e)
	}
	r.cl.mu.Lock()
	removed := slices.Contains(r.cl.removed, client)
	r.cl.mu.Unlock()
	if !removed {
		t.Error("the fake was left in the client")
	}
	if n := r.one(`SELECT COUNT(*) FROM blocklist`); n != "1" {
		t.Errorf("%s blocklist entries, want 1", n)
	}
}

func TestFileListIsLookedAtOnce(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	cl := &listingClient{fakeClient: r.cl, files: []download.TorrentFile{{Name: "M/M.mkv", Size: 2000 << 20}, {Name: "M/litter.exe", Size: 10}}}
	r.e.NewClient = func(download.Config) (download.Client, error) { return cl, nil }
	id := r.movie()
	r.ix.results = []indexer.Result{res("The.Matrix.1999.1080p.WEBRip.x265-SMALL", 2.2, 40)}
	if _, err := r.e.SearchItem(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		_ = r.e.PollQueue(ctx)
	}
	if s := r.one(`SELECT status FROM queue_items`); s != "downloading" || cl.asked != 1 {
		t.Errorf("status %q after asking %d times", s, cl.asked)
	}
}

// usenetClient is a client that can say how a Usenet job is getting on.
type usenetClient struct {
	*fakeClient
	job download.UsenetJob
}

func (u *usenetClient) Protocol() string { return "usenet" }
func (u *usenetClient) WatchUsenet(context.Context, string) (*download.UsenetJob, error) {
	j := u.job
	return &j, nil
}
func (u *usenetClient) PrepareUsenet(context.Context, string) error { return nil }

func TestFakeUsenetDownloadIsDroppedEarly(t *testing.T) {
	sparse := func(p string, size int64) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := f.Truncate(size); err != nil {
			t.Fatal(err)
		}
	}
	const mb = 1 << 20
	rars := []download.UsenetFile{{Name: "film.part02.rar", Size: 100 * mb, Remaining: 100 * mb}}
	for name, c := range map[string]struct {
		files []download.UsenetFile
		disk  map[string]int64 // below the folder the client calls /downloads
		want  string           // status
	}{
		"named in the NZB":            {[]download.UsenetFile{{Name: "Film.exe", Size: 800 * mb}}, nil, "failed"},
		"unpacked in the job folder":  {rars, map[string]int64{"inter/job/_unpack/Film/Film.exe": 60 * mb}, "failed"},
		"unpacked in the final place": {rars, map[string]int64{"final/job/_unpack/Film.scr": 60 * mb}, "failed"},
		"a film with litter":          {rars, map[string]int64{"final/job/_unpack/Film.mkv": 60 * mb, "final/job/_unpack/RARBG.exe": 100}, "downloading"},
		"nothing unpacked yet":        {rars, nil, "downloading"},
		"names that say nothing":      {[]download.UsenetFile{{Name: "a8f3c1", Size: 900 * mb}, {Name: "setup.exe", Size: 100}}, nil, "downloading"},
		"another job's leftovers":     {rars, map[string]int64{"final/job/old.exe": 60 * mb}, "downloading"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			ctx := context.Background()
			dir := t.TempDir()
			r.exec(`UPDATE remote_path_mappings SET local_path = ?`, filepath.ToSlash(dir))
			for p, size := range c.disk {
				sparse(filepath.Join(dir, filepath.FromSlash(p)), size)
			}
			cl := &usenetClient{fakeClient: r.cl, job: download.UsenetJob{Queued: true, Files: c.files, DestDir: "/downloads/inter/job", FinalDir: "/downloads/final/job"}}
			r.e.NewClient = func(download.Config) (download.Client, error) { return cl, nil }
			id := r.movie()
			r.cl.items["7"] = &download.Item{ID: "7", State: download.StateDownloading, Progress: 0.1}
			q := r.exec(`INSERT INTO queue_items (media_item_id, download_client_id, client_item_id, release_title, protocol, status, added_at, updated_at) VALUES (?, 1, '7', 'Film.2020.1080p', 'usenet', 'downloading', ?, ?)`, id, r.now.Unix(), r.now.Unix())
			_ = r.e.PollQueue(ctx)
			if s := r.one(`SELECT status FROM queue_items WHERE id = ?`, q); s != c.want {
				t.Fatalf("status %q, want %q", s, c.want)
			}
			r.cl.mu.Lock()
			defer r.cl.mu.Unlock()
			if gone := slices.Contains(r.cl.removed, "7"); gone != (c.want == "failed") {
				t.Errorf("removed from the client: %v", gone)
			}
		})
	}
}
