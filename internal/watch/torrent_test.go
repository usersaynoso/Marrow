package watch

import (
	"bytes"
	"context"
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/download"
)

func TestEpisodeFileWinsInASeasonPack(t *testing.T) {
	files := []candidate{{name: "Show.S01/Show.S01E01.mkv", size: 900}, {name: "Show.S01/Show.S01E02.mkv", size: 800}, {name: "Show.S01/sample.mkv", size: 10}}
	if c, ok := pick(files, 1, 2); !ok || c.name != "Show.S01/Show.S01E02.mkv" {
		t.Fatalf("picked %q", c.name)
	}
	// S01E02 must not be mistaken for episode 20, nor 1x02 for 11x02.
	if episodeMatch("Show.S01E20.mkv", 1, 2) || episodeMatch("Show.11x02.mkv", 1, 2) || !episodeMatch("Show.1x02.mkv", 1, 2) {
		t.Fatal("episode numbers are matched loosely")
	}
}

func TestBiggestVideoOtherwiseAndSamplesSkipped(t *testing.T) {
	files := []candidate{{name: "Film/Film.nfo", size: 5000}, {name: "Film/Sample/film-sample.mkv", size: 99999}, {name: "Film/Film.mkv", size: 1000}}
	if c, ok := pick(files, -1, -1); !ok || c.name != "Film/Film.mkv" {
		t.Fatalf("picked %q", c.name)
	}
	if _, ok := pick([]candidate{{name: "Film/Film.nfo", size: 1}}, -1, -1); ok {
		t.Fatal("picked something that is not a video")
	}
}

// pack makes a two-file torrent on disk: a.mkv is torrent bytes 0..9 and
// b.mkv 10..29, in pieces of four bytes.
func pack(t *testing.T) (dir string, ft *fakeTorrents) {
	t.Helper()
	dir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "Pack"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "Pack", "a.mkv"), make([]byte, 10), 0o644)
	os.WriteFile(filepath.Join(dir, "Pack", "b.mkv"), []byte("0123456789abcdefghij"), 0o644)
	ft = &fakeTorrents{
		watch: &download.TorrentWatch{State: "downloading", SavePath: dir, Files: []download.TorrentFile{
			{Index: 0, Name: "Pack/a.mkv", Size: 10, Progress: 1},
			{Index: 1, Name: "Pack/b.mkv", Size: 20, Progress: 0.4},
		}},
		pieceSize: 4,
		have:      []bool{true, true, true, true, false, true, true, false},
	}
	return dir, ft
}

func TestPiecesMapToFileRelativeRanges(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	st := r.state()
	// Piece 2 is torrent bytes 8..11, so file bytes 0..1; piece 3 gives
	// 2..5; pieces 5 and 6 give 10..17.
	wantRanges(t, st.ranges, Range{0, 6}, Range{10, 18})
	if st.availableFrom(3) != 6 || st.availableFrom(7) != -1 {
		t.Fatalf("availableFrom: %d, %d", st.availableFrom(3), st.availableFrom(7))
	}
	s := r.status()
	if !s.Ready || !s.TailFirst || s.Growing || s.Name != "b.mkv" || s.Size != 20 || !s.SizeKnown || s.Contiguous != 6 || s.Downloaded != 14 || len(s.Ranges) != 0 {
		t.Fatalf("status: %+v", s)
	}
}

func TestPieceRangesAtTheEdges(t *testing.T) {
	// Fewer piece states than pieces, a file inside one piece, and
	// nonsense sizes must not panic or invent bytes.
	wantRanges(t, pieceRanges(10, 20, 4, []bool{true, true, true}), Range{0, 2})
	wantRanges(t, pieceRanges(5, 2, 16, []bool{true}), Range{0, 2})
	wantRanges(t, pieceRanges(5, 2, 16, []bool{false}))
	wantRanges(t, pieceRanges(0, 0, 4, []bool{true}))
	wantRanges(t, pieceRanges(0, 8, 0, []bool{true}))
	wantRanges(t, pieceRanges(0, 8, 4, nil))
}

func TestAReadThatSpansAGapStopsAtTheGap(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	srv := r.server()
	got := get(t, srv.URL, "bytes=2-15")
	if got.code != 206 || string(got.body) != "2345" {
		t.Fatalf("got %d %q, want the four bytes before the gap", got.code, got.body)
	}
	if cr := got.header.Get("Content-Range"); cr != "bytes 2-5/20" {
		t.Fatalf("Content-Range = %q", cr)
	}
	h := got.header
	if h.Get("X-Marrow-Watch-Size") != "20" || h.Get("X-Marrow-Watch-Size-Known") != "1" || h.Get("X-Marrow-Watch-Complete") != "0" ||
		h.Get("X-Marrow-Watch-Growing") != "0" || h.Get("X-Marrow-Watch-Contiguous") != "6" || h.Get("X-Marrow-Watch-Ranges") != "" {
		t.Fatalf("headers: %v", h)
	}
	// The run after the gap is served too, from its own start.
	if got := get(t, srv.URL, "bytes=10-"); got.code != 206 || string(got.body) != "abcdefgh" {
		t.Fatalf("got %d %q", got.code, got.body)
	}
}

func TestAByteThatIsNotHereYetIsAskedForAgain(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	srv := r.server()
	began := time.Now()
	got := get(t, srv.URL, "bytes=7-9")
	if got.code != 503 || got.header.Get("Retry-After") != "1" {
		t.Fatalf("got %d, Retry-After %q", got.code, got.header.Get("Retry-After"))
	}
	if time.Since(began) < 250*time.Millisecond {
		t.Fatal("it should wait for the byte before giving up")
	}
	if got.status.Contiguous != 6 || got.status.Complete || got.header.Get("X-Marrow-Watch-Contiguous") != "6" {
		t.Fatalf("the 503 should carry the status: %+v", got.status)
	}
	// The byte arrives while a read is waiting for it.
	go func() {
		time.Sleep(50 * time.Millisecond)
		ft.set(func() { ft.have[4] = true })
	}()
	if got := get(t, srv.URL, "bytes=7-9"); got.code != 206 || string(got.body) != "789" {
		t.Fatalf("got %d %q", got.code, got.body)
	}
}

func TestWaitingStopsWhenTheCallerGoesAway(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	r.svc.Wait = time.Minute
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer close(done)
		req, _ := newRequest(ctx, "bytes=7-9")
		_ = r.svc.Stream(discard{}, req, 5, -1, -1)
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("still waiting after the caller disconnected")
	}
}

func TestBadRangesAndTheEndOfAFinishedFile(t *testing.T) {
	_, ft := pack(t)
	ft.watch.Files[1].Progress = 1
	r := newRig(t, "torrent", ft)
	srv := r.server()
	for _, bad := range []string{"bytes=-5", "bytes=5-2", "bytes=a-b", "items=0-1", "bytes=0-1,4-5"} {
		if got := get(t, srv.URL, bad); got.code != 400 {
			t.Fatalf("Range %q: got %d, want 400", bad, got.code)
		}
	}
	if got := get(t, srv.URL, ""); got.code != 206 || string(got.body) != "0123456789abcdefghij" || got.header.Get("X-Marrow-Watch-Complete") != "1" {
		t.Fatalf("no Range header: %d %q", got.code, got.body)
	}
	got := get(t, srv.URL, "bytes=20-")
	if got.code != 416 || !got.status.Complete || got.header.Get("Content-Range") != "bytes */20" {
		t.Fatalf("past the end: %d %+v", got.code, got.status)
	}
	if got := get(t, srv.URL, "bytes=18-400"); got.code != 206 || string(got.body) != "ij" {
		t.Fatalf("the last bytes: %d %q", got.code, got.body)
	}
}

func TestAnAnswerIsAtMostEightMebibytes(t *testing.T) {
	dir := t.TempDir()
	film := make([]byte, 9<<20)
	rand.New(rand.NewSource(1)).Read(film)
	os.WriteFile(filepath.Join(dir, "film.mkv"), film, 0o644)
	ft := &fakeTorrents{watch: &download.TorrentWatch{SavePath: dir, Files: []download.TorrentFile{{Name: "film.mkv", Size: int64(len(film)), Progress: 1}}}}
	r := newRig(t, "torrent", ft)
	srv := r.server()
	got := get(t, srv.URL, "bytes=100-")
	if got.code != 206 || len(got.body) != 8<<20 || !bytes.Equal(got.body, film[100:100+8<<20]) {
		t.Fatalf("got %d with %d bytes", got.code, len(got.body))
	}
}

// The test that matters most: while pieces arrive in a random order, what
// is served is always the film's own bytes, never the zeros that fill the
// parts not yet written.
func TestOnlyDownloadedBytesAreEverSent(t *testing.T) {
	const pieceSize, pieces = 1000, 97
	rnd := rand.New(rand.NewSource(7))
	before := make([]byte, 333) // another file ahead of the film in the torrent
	film := make([]byte, pieceSize*pieces-len(before)-41)
	for i := range film {
		film[i] = byte(1 + rnd.Intn(255)) // never zero, so a hole shows
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "film.mkv")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.Truncate(int64(len(film)))
	ft := &fakeTorrents{pieceSize: pieceSize, have: make([]bool, pieces), watch: &download.TorrentWatch{State: "downloading", SavePath: dir,
		Files: []download.TorrentFile{{Index: 0, Name: "extras.nfo", Size: int64(len(before))}, {Index: 1, Name: "film.mkv", Size: int64(len(film))}}}}
	r := newRig(t, "torrent", ft)
	srv := r.server()
	r.svc.Wait = 20 * time.Millisecond
	got := make([]byte, len(film))
	seen := make([]bool, len(film))
	for _, i := range rnd.Perm(pieces) {
		// The piece is written to disk, then the client reports it.
		a := max(i*pieceSize-len(before), 0)
		b := min((i+1)*pieceSize-len(before), len(film))
		if b > a {
			f.WriteAt(film[a:b], int64(a))
		}
		ft.set(func() { ft.have[i] = true })
		// A player asks for somewhere at random, well beyond this piece.
		start := rnd.Intn(len(film))
		res := get(t, srv.URL, rangeOf(int64(start), int64(min(start+5000, len(film)))))
		switch res.code {
		case 206:
			if !bytes.Equal(res.body, film[start:start+len(res.body)]) {
				t.Fatalf("bytes at %d are not the film's", start)
			}
			copy(got[start:], res.body)
			for j := range res.body {
				seen[start+j] = true
			}
		case 503:
		default:
			t.Fatalf("got %d", res.code)
		}
	}
	// Everything has arrived: read it end to end and compare.
	ft.set(func() { ft.watch.Files[1].Progress = 1 })
	var all []byte
	for len(all) < len(film) {
		res := get(t, srv.URL, rangeOf(int64(len(all)), int64(len(film))))
		if res.code != 206 || len(res.body) == 0 {
			t.Fatalf("reading the finished file: %d", res.code)
		}
		all = append(all, res.body...)
	}
	if !bytes.Equal(all, film) {
		t.Fatal("the finished file read through the stream differs from the film")
	}
}

func TestACancelledDownloadIsNeverCalledComplete(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	srv := r.server()
	if got := get(t, srv.URL, "bytes=0-3"); got.code != 206 {
		t.Fatalf("got %d", got.code)
	}
	// Removed from qBittorrent while Marrow still has it as downloading.
	ft.set(func() { ft.watch = nil })
	if _, err := r.svc.Status(context.Background(), 5, -1, -1); !isCode(err, 404) {
		t.Fatalf("status after the torrent vanished: %v", err)
	}
	if got := get(t, srv.URL, "bytes=0-3"); got.code != 404 {
		t.Fatalf("a read after the torrent vanished got %d, want 404", got.code)
	}
	// And the same when Marrow's own queue row is deleted.
	_, ft2 := pack(t)
	r2 := newRig(t, "torrent", ft2)
	srv2 := r2.server()
	if got := get(t, srv2.URL, "bytes=0-3"); got.code != 206 {
		t.Fatalf("got %d", got.code)
	}
	r2.mu.Lock()
	r2.row = nil
	r2.mu.Unlock()
	if got := get(t, srv2.URL, "bytes=0-3"); got.code != 404 {
		t.Fatalf("a read after the row was deleted got %d, want 404", got.code)
	}
	if _, err := r2.svc.Status(context.Background(), 5, 1, 1); !isCode(err, 404) {
		t.Fatalf("status of a deleted row, episode named: %v", err)
	}
	// A failed download whose torrent is gone is no better.
	_, ft3 := pack(t)
	r3 := newRig(t, "torrent", ft3)
	r3.state()
	r3.setRow(func(row *Row) { row.Status = "failed" })
	ft3.set(func() { ft3.watch = nil })
	if _, err := r3.svc.Status(context.Background(), 5, -1, -1); !isCode(err, 404) {
		t.Fatalf("status of a failed, vanished torrent: %v", err)
	}
}

func TestPlaybackCarriesOnThroughTheImport(t *testing.T) {
	dir, ft := pack(t)
	ft.watch.Files[1].Progress = 1
	r := newRig(t, "torrent", ft)
	srv := r.server()
	if got := get(t, srv.URL, "bytes=0-4"); string(got.body) != "01234" {
		t.Fatalf("got %d %q", got.code, got.body)
	}
	// The import moves the file away...
	moved := filepath.Join(t.TempDir(), "b.mkv")
	if err := os.Rename(filepath.Join(dir, "Pack", "b.mkv"), moved); err != nil {
		t.Fatal(err)
	}
	r.setRow(func(row *Row) { row.Status = "imported" })
	ft.set(func() { ft.watch = nil })
	if got := get(t, srv.URL, "bytes=5-9"); string(got.body) != "56789" {
		t.Fatalf("after the move: %d %q", got.code, got.body)
	}
	// ...and later it is deleted altogether.
	if err := os.Remove(moved); err != nil {
		t.Fatal(err)
	}
	if got := get(t, srv.URL, "bytes=10-"); string(got.body) != "abcdefghij" || got.header.Get("X-Marrow-Watch-Complete") != "1" {
		t.Fatalf("after the delete: %d %q", got.code, got.body)
	}
}

// The row is read before the client is asked. A download that is imported and
// leaves its client between the two is finished, not cancelled.
func TestAnImportWhileTheClientIsBeingAsked(t *testing.T) {
	_, ft := pack(t)
	_, _, fu := inPlace(t)
	for protocol, c := range map[string]struct {
		cl    download.Client
		leave func()
	}{
		"torrent": {ft, func() { ft.set(func() { ft.watch = nil }) }},
		"usenet":  {fu, func() { fu.set(func() { fu.job = nil }) }},
	} {
		r := newRig(t, protocol, c.cl)
		if st := r.status(); st.Complete {
			t.Fatalf("%s: %+v", protocol, st)
		}
		ask := r.svc.Client
		r.svc.Client = func(ctx context.Context, id int64) (*Client, error) {
			r.setRow(func(row *Row) { row.Status = "imported" })
			c.leave()
			return ask(ctx, id)
		}
		if _, err := r.svc.Status(context.Background(), 5, -1, -1); err != nil {
			t.Errorf("%s: called cancelled: %v", protocol, err)
		}
	}
}

// Looks at the client are shared for a second. One that was cut short because
// its reader went away must not be handed to the next.
func TestAReaderThatLeavesDoesNotSpoilTheAnswerForOthers(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	r.svc.Every = time.Hour
	row := r.svc.Row
	r.svc.Row = func(ctx context.Context, id int64) (*Row, error) {
		if err := ctx.Err(); err != nil {
			return nil, err // as the database does
		}
		return row(ctx, id)
	}
	target, err := r.svc.target(context.Background(), 5, -1, -1)
	if err != nil {
		t.Fatal(err)
	}
	left, leave := context.WithCancel(context.Background())
	leave()
	if err := target.refresh(left, false); err == nil {
		t.Fatal("a reader that has gone was answered")
	}
	if err := target.refresh(context.Background(), false); err != nil {
		t.Errorf("the next reader was told: %v", err)
	}
}

func TestATorrentThatFinishedAndLeftTheClientIsWhole(t *testing.T) {
	// Still downloading when first opened; then Marrow sees it finish and
	// the torrent is removed. Marrow's record is what makes it whole.
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	if st := r.state(); st.complete {
		t.Fatal("complete too soon")
	}
	r.setRow(func(row *Row) { row.Status = "importing" })
	ft.set(func() { ft.watch = nil })
	st := r.state()
	if !st.complete || !st.sizeKnown || st.size != 20 {
		t.Fatalf("state: %+v", st)
	}
	wantRanges(t, st.ranges, Range{0, 20})
}

func TestAfterARestartAnImportedItemComesFromTheLibrary(t *testing.T) {
	r := newRig(t, "torrent", &fakeTorrents{}) // the torrent is long gone
	r.setRow(func(row *Row) { row.Status = "imported" })
	closed := 0
	r.library = &LibraryFile{Name: "Film (2024).mkv", Size: 11, R: strings.NewReader("library web"), Close: func() { closed++ }}
	srv := r.server()
	got := get(t, srv.URL, "bytes=8-")
	if got.code != 206 || string(got.body) != "web" || got.header.Get("Content-Range") != "bytes 8-10/11" {
		t.Fatalf("got %d %q %q", got.code, got.body, got.header.Get("Content-Range"))
	}
	if s := r.status(); !s.Complete || !s.Ready || s.Name != "Film (2024).mkv" || s.Size != 11 {
		t.Fatalf("status: %+v", s)
	}
	r.svc.Close()
	if closed != 1 {
		t.Fatalf("the library file was closed %d times", closed)
	}
	// With no library file to be found it is a plain 404.
	r2 := newRig(t, "torrent", &fakeTorrents{})
	r2.setRow(func(row *Row) { row.Status = "imported" })
	if _, err := r2.svc.Status(context.Background(), 5, -1, -1); !isCode(err, 404) {
		t.Fatalf("err = %v", err)
	}
}

func TestNamesThatLeadOutOfTheFolderAreRefused(t *testing.T) {
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "secret.mkv"), []byte("private data"), 0o644)
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "Pack"), 0o755)
	if err := os.Symlink(filepath.Join(outside, "secret.mkv"), filepath.Join(dir, "Pack", "link.mkv")); err != nil {
		t.Skip("cannot make links here")
	}
	os.Symlink(outside, filepath.Join(dir, "Pack", "sub"))
	rel, _ := filepath.Rel(dir, filepath.Join(outside, "secret.mkv"))
	for _, name := range []string{
		filepath.ToSlash(rel),                // ../../x/secret.mkv
		"Pack/../" + filepath.ToSlash(rel),   // .. further in
		filepath.Join(outside, "secret.mkv"), // absolute
		"Pack/link.mkv",                      // a link to a file outside
		"Pack/sub/secret.mkv",                // through a linked folder
		`Pack\..\..\secret.mkv`,              // Windows separators
	} {
		ft := &fakeTorrents{pieceSize: 4, have: []bool{true, true, true}, watch: &download.TorrentWatch{SavePath: dir,
			Files: []download.TorrentFile{{Name: name, Size: 12, Progress: 1}}}}
		r := newRig(t, "torrent", ft)
		srv := r.server()
		r.svc.Wait = 20 * time.Millisecond
		got := get(t, srv.URL, "bytes=0-")
		if got.code == 206 {
			t.Fatalf("%q was served: %q", name, got.body)
		}
		if s := r.status(); s.Ready {
			t.Fatalf("%q is ready: %+v", name, s)
		}
	}
	// A link that stays inside the folder is fine.
	os.WriteFile(filepath.Join(dir, "Pack", "real.mkv"), []byte("inside"), 0o644)
	// ".." is refused even when it would end up back inside.
	if _, err := safeJoin(dir, "Pack/../Pack/real.mkv"); !errors.Is(err, errOutside) {
		t.Fatalf("a name with .. in it: %v", err)
	}
	if p, err := safeJoin(dir, "Pack/real.mkv"); err != nil || filepath.Base(p) != "real.mkv" {
		t.Fatalf("a plain name: %q %v", p, err)
	}
	os.Symlink("real.mkv", filepath.Join(dir, "Pack", "alias.mkv"))
	ft := &fakeTorrents{watch: &download.TorrentWatch{SavePath: dir, Files: []download.TorrentFile{{Name: "Pack/alias.mkv", Size: 6, Progress: 1}}}}
	if got := get(t, newRig(t, "torrent", ft).server().URL, ""); string(got.body) != "inside" {
		t.Fatalf("a link inside the folder: %d %q", got.code, got.body)
	}
}

func TestPathMappingsAndTheOtherPlacesAFileCanBe(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "incomplete"), 0o755)
	os.MkdirAll(filepath.Join(dir, "done"), 0o755)
	os.WriteFile(filepath.Join(dir, "incomplete", "film.mkv.!qB"), []byte("part"), 0o644)
	// The client calls the folder /downloads; Marrow sees it elsewhere.
	ft := &fakeTorrents{pieceSize: 4, have: []bool{true}, watch: &download.TorrentWatch{DownloadPath: "/downloads/incomplete", SavePath: "/downloads/done",
		Files: []download.TorrentFile{{Name: "film.mkv", Size: 4, Progress: 0.5}}}}
	r := newRig(t, "torrent", ft)
	r.client.Mappings = [][2]string{{"/downloads", dir}}
	if got := get(t, r.server().URL, ""); string(got.body) != "part" {
		t.Fatalf("got %d %q", got.code, got.body)
	}
	// content_path, for a torrent of one file that was renamed.
	os.WriteFile(filepath.Join(dir, "done", "renamed.mkv"), []byte("whole"), 0o644)
	ft2 := &fakeTorrents{watch: &download.TorrentWatch{SavePath: "/downloads/done", ContentPath: "/downloads/done/renamed.mkv",
		Files: []download.TorrentFile{{Name: "original.mkv", Size: 5, Progress: 1}}}}
	r2 := newRig(t, "torrent", ft2)
	r2.client.Mappings = [][2]string{{"/downloads", dir}}
	if got := get(t, r2.server().URL, ""); string(got.body) != "whole" {
		t.Fatalf("content_path: %d %q", got.code, got.body)
	}
	// content_path pointing somewhere else entirely is not followed.
	ft3 := &fakeTorrents{watch: &download.TorrentWatch{SavePath: "/downloads/done", ContentPath: "/etc/hosts",
		Files: []download.TorrentFile{{Name: "original.mkv", Size: 5, Progress: 1}}}}
	r3 := newRig(t, "torrent", ft3)
	r3.client.Mappings = [][2]string{{"/downloads", dir}}
	if s := r3.status(); s.Ready {
		t.Fatalf("a content_path outside the save folder was opened: %+v", s)
	}
}

func TestAFolderMarrowCannotSeeIsNamed(t *testing.T) {
	ft := &fakeTorrents{pieceSize: 4, have: []bool{true}, watch: &download.TorrentWatch{SavePath: "/downloads/incomplete",
		Files: []download.TorrentFile{{Name: "film.mkv", Size: 4, Progress: 0.5}}}}
	r := newRig(t, "torrent", ft)
	s := r.status()
	if s.Ready || s.Streamable || !strings.Contains(s.Reason, "/downloads/incomplete") || !strings.Contains(s.Reason, "qBittorrent") {
		t.Fatalf("status: %+v", s)
	}
	// A folder that is there, with the file not yet made, is only "not yet".
	ft.set(func() { ft.watch.SavePath = t.TempDir() })
	if s := r.status(); !s.Streamable || !strings.Contains(s.Reason, "has not created the file") {
		t.Fatalf("status: %+v", s)
	}
}

func TestOtherClientsCanOnlyBeWatchedOnceFinished(t *testing.T) {
	r := newRig(t, "torrent", plain{})
	r.client.Name = "Transmission"
	s := r.status()
	if s.Streamable || s.Ready || !strings.Contains(s.Reason, "Transmission") || !strings.Contains(s.Reason, "once it has finished") {
		t.Fatalf("status: %+v", s)
	}
	// Once it has finished, the file the client left is served.
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "Film"), 0o755)
	os.WriteFile(filepath.Join(dir, "Film", "film-sample.mkv"), []byte("a much longer sample"), 0o644)
	os.WriteFile(filepath.Join(dir, "Film", "film.mkv"), []byte("finished"), 0o644)
	r.setRow(func(row *Row) { row.Status, row.OutputPath = "completed", filepath.Join(dir, "Film") })
	got := get(t, r.server().URL, "")
	if got.code != 206 || string(got.body) != "finished" || got.header.Get("X-Marrow-Watch-Complete") != "1" {
		t.Fatalf("got %d %q", got.code, got.body)
	}
}

func TestOnWindowsADownloadWaitsUntilItHasFinished(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	r.svc.holdOpen = func() bool { return false }
	s := r.status()
	if s.Streamable || s.Ready || !strings.Contains(s.Reason, "Windows") {
		t.Fatalf("status: %+v", s)
	}
	tg, _ := r.svc.target(context.Background(), 5, -1, -1)
	if tg.osf != nil {
		t.Fatal("the file was opened, which on Windows would stop the import moving it")
	}
}

func TestPrepareOrdersTheDownloadAndResumesThroughMarrow(t *testing.T) {
	_, ft := pack(t)
	ft.watch.State = "stoppedDL"
	r := newRig(t, "torrent", ft)
	r.setRow(func(row *Row) { row.Paused = true })
	for range 3 {
		if _, err := r.svc.Prepare(context.Background(), 5, -1, -1); err != nil {
			t.Fatal(err)
		}
		ft.set(func() { ft.watch.State = "downloading" })
	}
	if len(ft.prepared) != 3 || ft.prepared[0] != 1 {
		t.Fatalf("prepared with files %v, want file 1 each time", ft.prepared)
	}
	if r.resumed != 1 {
		t.Fatalf("resumed %d times through Marrow, want once", r.resumed)
	}
	// Nothing is asked of the client once the download has finished.
	ft.set(func() { ft.watch.Files[1].Progress = 1 })
	r.svc.Prepare(context.Background(), 5, -1, -1)
	if len(ft.prepared) != 3 {
		t.Fatal("a finished download was reordered")
	}
}

func TestTheClientIsAskedAtMostOnceASecond(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	now := time.Unix(1_800_000_000, 0)
	r.svc.Now = func() time.Time { return now }
	srv := r.server()
	for range 25 {
		if got := get(t, srv.URL, "bytes=0-3"); got.code != 206 {
			t.Fatalf("got %d", got.code)
		}
	}
	if ft.asked != 1 {
		t.Fatalf("asked the client %d times for 25 reads in one second", ft.asked)
	}
	now = now.Add(1100 * time.Millisecond)
	get(t, srv.URL, "bytes=0-3")
	if ft.asked != 2 {
		t.Fatalf("asked %d times after a second had passed, want 2", ft.asked)
	}
}

func TestAnUnusedFileIsClosedAfterFifteenMinutes(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	now := time.Unix(1_800_000_000, 0)
	r.svc.Now = func() time.Time { return now }
	srv := r.server()
	get(t, srv.URL, "bytes=0-3")
	tg, _ := r.svc.target(context.Background(), 5, -1, -1)
	now = now.Add(14 * time.Minute)
	r.svc.Sweep()
	if tg.osf == nil {
		t.Fatal("closed while still in use")
	}
	now = now.Add(16 * time.Minute)
	r.svc.Sweep()
	if tg.osf != nil || len(r.svc.targets) != 0 {
		t.Fatal("not closed after fifteen idle minutes")
	}
	// Whoever still held the old target is told to start again, and a new
	// read simply opens the file afresh.
	if err := tg.refresh(context.Background(), true); !errors.Is(err, errDead) {
		t.Fatalf("refresh of a closed target: %v", err)
	}
	if got := get(t, srv.URL, "bytes=0-3"); got.code != 206 || string(got.body) != "0123" {
		t.Fatalf("after the sweep: %d %q", got.code, got.body)
	}
}

func TestSeasonPacksAndTheRowsOwnEpisode(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "Show.S01"), 0o755)
	os.WriteFile(filepath.Join(dir, "Show.S01", "Show.S01E01.mkv"), []byte("episode one, the long one"), 0o644)
	os.WriteFile(filepath.Join(dir, "Show.S01", "Show.S01E02.mkv"), []byte("episode two"), 0o644)
	ft := &fakeTorrents{watch: &download.TorrentWatch{SavePath: dir, Files: []download.TorrentFile{
		{Index: 0, Name: "Show.S01/Show.S01E01.mkv", Size: 25, Progress: 1}, {Index: 1, Name: "Show.S01/Show.S01E02.mkv", Size: 11, Progress: 1}}}}
	r := newRig(t, "torrent", ft)
	ctx := context.Background()
	if s, err := r.svc.Status(ctx, 5, 1, 2); err != nil || s.Name != "Show.S01E02.mkv" {
		t.Fatalf("asked for S01E02, got %q (%v)", s.Name, err)
	}
	if s, err := r.svc.Status(ctx, 5, -1, -1); err != nil || s.Name != "Show.S01E01.mkv" {
		t.Fatalf("with no episode named, got %q (%v), want the biggest", s.Name, err)
	}
	// A row for exactly one episode uses that one when none is named.
	r.svc.Close()
	r.setRow(func(row *Row) { row.Season, row.Episode = 1, 2 })
	if s, err := r.svc.Status(ctx, 5, -1, -1); err != nil || s.Name != "Show.S01E02.mkv" {
		t.Fatalf("the row's own episode: got %q (%v)", s.Name, err)
	}
}

func TestManyReadersAndASweepAtOnce(t *testing.T) {
	_, ft := pack(t)
	ft.watch.Files[1].Progress = 1
	r := newRig(t, "torrent", ft)
	srv := r.server()
	done := make(chan struct{})
	for range 8 {
		go func() {
			defer func() { done <- struct{}{} }()
			for range 40 {
				got := get(t, srv.URL, "bytes=0-")
				if got.code == 206 && !strings.HasPrefix("0123456789abcdefghij", string(got.body)) {
					t.Errorf("wrong bytes: %q", got.body)
				}
			}
		}()
	}
	for range 40 {
		r.svc.Close() // closes every file under the readers
		time.Sleep(time.Millisecond)
	}
	for range 8 {
		<-done
	}
}

func isCode(err error, code int) bool {
	var we *Error
	return errors.As(err, &we) && we.Code == code
}

func TestADownloadNotYetHandedOverAsksTheClientNothing(t *testing.T) {
	_, ft := pack(t)
	r := newRig(t, "torrent", ft)
	r.setRow(func(row *Row) { row.ClientItemID, row.Status = "", "queued" })
	s := r.status()
	if s.Ready || ft.asked != 0 || !strings.Contains(s.Reason, "not been handed") {
		t.Fatalf("status %+v, client asked %d times", s, ft.asked)
	}
}

func TestAFinishedTorrentMarrowHasAlreadyMovedIsFoundWhereMarrowPutIt(t *testing.T) {
	// The client says it is whole, but under a folder Marrow cannot see.
	done := t.TempDir()
	os.WriteFile(filepath.Join(done, "film.mkv"), []byte("moved"), 0o644)
	ft := &fakeTorrents{watch: &download.TorrentWatch{SavePath: "/somewhere/else", Files: []download.TorrentFile{{Name: "film.mkv", Size: 5, Progress: 1}}}}
	r := newRig(t, "torrent", ft)
	r.setRow(func(row *Row) { row.Status, row.OutputPath = "completed", done })
	if got := get(t, r.server().URL, ""); got.code != 206 || string(got.body) != "moved" {
		t.Fatalf("got %d %q", got.code, got.body)
	}
}
