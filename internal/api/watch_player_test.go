package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/download"
	"github.com/usersaynoso/marrow/internal/player"
)

// filmBox is a torrent client part way through one real video file.
type filmBox struct {
	remote
	mu   sync.Mutex
	dir  string
	name string
	film []byte
	have []bool
	gone bool
}

const boxPiece = 4 << 10

func (c *filmBox) Protocol() string { return "torrent" }
func (c *filmBox) WatchTorrent(context.Context, string) (*download.TorrentWatch, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gone {
		return nil, download.ErrGone
	}
	n := 0
	for _, h := range c.have {
		if h {
			n++
		}
	}
	return &download.TorrentWatch{State: "downloading", SavePath: c.dir, Files: []download.TorrentFile{{Name: c.name, Size: int64(len(c.film)), Progress: float64(n) / float64(len(c.have))}}}, nil
}
func (c *filmBox) TorrentPieces(context.Context, string) (int64, []bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return boxPiece, append([]bool{}, c.have...), nil
}
func (c *filmBox) PrepareTorrent(context.Context, string, int) error { return nil }

// arrive downloads the pieces covering a share of the file, writing them to
// disk; the rest stays zeros.
func (c *filmBox) arrive(t *testing.T, from, to float64) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	f, err := os.OpenFile(filepath.Join(c.dir, c.name), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_ = f.Truncate(int64(len(c.film)))
	for i := int(from * float64(len(c.have))); i < int(to*float64(len(c.have))); i++ {
		a := i * boxPiece
		_, _ = f.WriteAt(c.film[a:min(a+boxPiece, len(c.film))], int64(a))
		c.have[i] = true
	}
}

// watchEnv queues a one-minute film as a torrent. The server really listens,
// because ffmpeg reads the film from it.
func watchEnv(t *testing.T, name string, extra ...string) (e *testEnv, box *filmBox, base string, id int64) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	src := filepath.Join(t.TempDir(), name)
	args := append([]string{"-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=25", "-f", "lavfi", "-i", "sine=frequency=440", "-t", "60",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "50", "-c:a", "aac"}, append(extra, src)...)
	if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg could not make a test film: %v %s", err, b)
	}
	film, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	e = newEnv(t)
	e.setup()
	srv := httptest.NewServer(e.h)
	t.Cleanup(func() { e.app.Player.Close(); srv.Close() })
	e.app.Files.Loopback = srv.URL
	e.app.Watch.Every, e.app.Watch.Poll = 20*time.Millisecond, 20*time.Millisecond
	box = &filmBox{dir: t.TempDir(), name: name, film: film, have: make([]bool, (len(film)+boxPiece-1)/boxPiece)}
	e.app.Engine.NewClient = func(download.Config) (download.Client, error) { return box, nil }
	ctx := context.Background()
	res, err := e.app.DB.ExecContext(ctx, `INSERT INTO download_clients (name, kind) VALUES ('qBittorrent', 'qbittorrent')`)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := res.LastInsertId()
	res, err = e.app.DB.ExecContext(ctx, `INSERT INTO queue_items (download_client_id, client_item_id, release_title, protocol, status, added_at, updated_at) VALUES (?, 'abc', 'Film.2024', 'torrent', 'downloading', 1, 1)`, client)
	if err != nil {
		t.Fatal(err)
	}
	id, _ = res.LastInsertId()
	return e, box, "/api/v1/queue/" + strconv.FormatInt(id, 10) + "/watch", id
}

var reExtinf = regexp.MustCompile(`#EXTINF:([\d.]+)`)

func playlistSeconds(b []byte) (total float64) {
	for _, m := range reExtinf.FindAllSubmatch(b, -1) {
		n, _ := strconv.ParseFloat(string(m[1]), 64)
		total += n
	}
	return total
}

type hlsReply struct {
	Ready bool
	URL   string
}

func startWatching(t *testing.T, e *testEnv, base string) string {
	t.Helper()
	var got hlsReply
	r := e.do("POST", base+"/hls", map[string]any{}, nil)
	if r.code != 200 {
		t.Fatalf("hls: %d %s", r.code, r.body)
	}
	r.json(t, &got)
	if !got.Ready || got.URL == "" {
		t.Fatalf("hls: %s", r.body)
	}
	return got.URL
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never happened: " + what)
}

func TestWebPlayerWatchesAnMKVWhileItDownloads(t *testing.T) {
	e, box, base, id := watchEnv(t, "Film.2024.mkv")
	box.arrive(t, 0, 0.4) // the end, where an MKV keeps its tags, is not here
	var pb struct {
		Playback *player.Playback
		Direct   bool `json:"direct_ready"`
	}
	r := e.do("GET", base+"/playback", nil, nil)
	if r.code != 200 {
		t.Fatalf("playback: %d %s", r.code, r.body)
	}
	r.json(t, &pb)
	if p := pb.Playback; p == nil || !p.Probed || !p.CanRemux || p.Container != "matroska" || p.VideoCodec != "h264" || p.Duration < 59 || p.DirectType != "" || len(p.Audio) != 1 || pb.Direct {
		t.Fatalf("playback: %s", r.body)
	}
	url := startWatching(t, e, base)
	if again := startWatching(t, e, base); again != url || e.app.Player.Sessions() != 1 {
		t.Fatalf("a second viewer should join the first: %s %s", url, again)
	}
	list := func() resp { return e.do("GET", url, nil, nil) }
	time.Sleep(500 * time.Millisecond)
	part := list()
	if secs := playlistSeconds(part.body); part.code != 200 || secs < 6 || secs > 40 || bytes.Contains(part.body, []byte("ENDLIST")) {
		t.Fatalf("with 40%% here the playlist holds %.0f seconds: %d %s", secs, part.code, part.body)
	}
	// ffmpeg has caught up with the download and waits. More arrives.
	box.arrive(t, 0.4, 0.7)
	eventually(t, "the playlist grows with the download", func() bool { return playlistSeconds(list().body) > 34 })
	if bytes.Contains(list().body, []byte("ENDLIST")) {
		t.Fatal("it called an unfinished film finished")
	}
	// It finishes, is imported and then leaves the client, in the order Marrow
	// does it: playback carries on.
	box.arrive(t, 0.7, 1)
	if err := os.Rename(filepath.Join(box.dir, box.name), filepath.Join(box.dir, "library.mkv")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.ExecContext(context.Background(), `UPDATE queue_items SET status = 'imported' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	box.mu.Lock()
	box.gone = true
	box.mu.Unlock()
	eventually(t, "the playlist is finished", func() bool { return bytes.Contains(list().body, []byte("ENDLIST")) })
	if secs := playlistSeconds(list().body); secs < 59 || secs > 61 {
		t.Fatalf("the whole film is %.1f seconds", secs)
	}
	seg := e.do("GET", strings.Replace(url, "index.m3u8", "seg00000.m4s", 1), nil, nil)
	if seg.code != 200 || len(seg.body) < 1000 {
		t.Fatalf("segment: %d, %d bytes", seg.code, len(seg.body))
	}
}

func TestWebPlayerIsToldWhenADownloadIsCancelled(t *testing.T) {
	e, box, base, _ := watchEnv(t, "Film.2024.mkv")
	box.arrive(t, 0, 0.4)
	url := startWatching(t, e, base)
	box.mu.Lock()
	box.gone = true
	box.mu.Unlock()
	eventually(t, "the session ends", func() bool {
		r := e.do("GET", url, nil, nil)
		if bytes.Contains(r.body, []byte("ENDLIST")) {
			t.Fatal("a cancelled download was passed off as the whole film")
		}
		return r.code == http.StatusGone
	})
	if r := e.do("POST", base+"/hls", map[string]any{}, nil); r.code != http.StatusNotFound {
		t.Fatalf("asking again: %d %s", r.code, r.body)
	}
}

// An MP4 whose index is at the end is read from both ends.
func TestWebPlayerWatchesAnMP4(t *testing.T) {
	e, box, base, _ := watchEnv(t, "Film.2024.mp4")
	box.arrive(t, 0, 0.5)
	var pb struct {
		Playback *player.Playback
		Direct   bool `json:"direct_ready"`
	}
	e.do("GET", base+"/playback", nil, nil).json(t, &pb)
	if pb.Playback != nil {
		t.Fatalf("its index has not arrived: %+v", pb.Playback)
	}
	var h hlsReply
	if e.do("POST", base+"/hls", map[string]any{}, nil).json(t, &h); h.Ready {
		t.Fatal("ready without its index")
	}
	box.arrive(t, 0.9, 1)
	eventually(t, "it can be played", func() bool {
		e.do("GET", base+"/playback", nil, nil).json(t, &pb)
		return pb.Playback != nil
	})
	if pb.Playback.DirectType != "video/mp4" || pb.Playback.Duration < 59 || !pb.Direct {
		t.Fatalf("playback: %+v", pb.Playback)
	}
	// As it is, over a connection that waits for the middle.
	time.AfterFunc(300*time.Millisecond, func() { box.arrive(t, 0.5, 0.9) })
	r := e.do("GET", base+"/file", nil, map[string]string{"Range": "bytes=0-"})
	if r.code != http.StatusPartialContent || r.hdr.Get("Content-Type") != "video/mp4" || !bytes.Equal(r.body, box.film) {
		t.Fatalf("file: %d %q, %d of %d bytes", r.code, r.hdr.Get("Content-Type"), len(r.body), len(box.film))
	}
	// And repackaged, for a browser that would not take it.
	url := startWatching(t, e, base)
	eventually(t, "the whole film is repackaged", func() bool {
		b := e.do("GET", url, nil, nil).body
		return bytes.Contains(b, []byte("ENDLIST")) && playlistSeconds(b) > 59
	})
}

func TestWebPlayerSaysWhenTheDiskIsTooFull(t *testing.T) {
	e, box, base, _ := watchEnv(t, "Film.2024.mkv")
	box.arrive(t, 0, 0.5)
	e.app.Player.Free = func(context.Context, string) (int64, int64, error) { return 1 << 30, 100 << 30, nil }
	r := e.do("POST", base+"/hls", map[string]any{}, nil)
	if r.code != http.StatusInsufficientStorage || !bytes.Contains(r.body, []byte("not enough free space on Marrow's data disk")) {
		t.Fatalf("hls: %d %s", r.code, r.body)
	}
}

func TestWebPlayerAsksWhichFileAnEpisodeIs(t *testing.T) {
	e, box, base, id := watchEnv(t, "Mystery.mkv")
	box.arrive(t, 0, 0.5)
	// What matters is that the download covers several episodes.
	if _, err := e.app.DB.ExecContext(context.Background(), `UPDATE queue_items SET episode_ids = '[1,2]' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	q := "?season=2&episode=5"
	r := e.do("GET", base+q, nil, nil)
	if !bytes.Contains(r.body, []byte(`"unsure":true`)) || !bytes.Contains(r.body, []byte("Marrow could not tell which file in this download is S02E05.")) {
		t.Fatalf("status: %d %s", r.code, r.body)
	}
	var h hlsReply
	if e.do("POST", base+"/hls"+q, map[string]any{}, nil).json(t, &h); h.Ready {
		t.Fatal("it played something anyway")
	}
	if r := e.do("POST", base+"/choose"+q, map[string]any{"file": "Other.mkv"}, nil); r.code != http.StatusBadRequest {
		t.Fatalf("a file that is not there: %d", r.code)
	}
	if r := e.do("POST", base+"/choose"+q, map[string]any{"file": "Mystery.mkv"}, nil); r.code != http.StatusNoContent {
		t.Fatalf("choose: %d %s", r.code, r.body)
	}
	e.do("POST", base+"/hls"+q, map[string]any{}, nil).json(t, &h)
	if !h.Ready {
		t.Fatal("not ready once chosen")
	}
}

func TestWatchPlayerRoutesNeedAnEditorAndAFeedItsToken(t *testing.T) {
	e := newEnv(t)
	e.setup()
	who := e.as(auth.RoleRequester)
	for _, rt := range [][2]string{{"GET", "/about"}, {"GET", "/playback"}, {"POST", "/hls"}, {"POST", "/choose"}, {"GET", "/file"}, {"GET", "/hls/x/index.m3u8"}} {
		if r := who.do(rt[0], "/api/v1/queue/1/watch"+rt[1], nil, nil); r.code != http.StatusForbidden {
			t.Errorf("%s as a requester: %d, want 403", rt[1], r.code)
		}
	}
	if r := e.do("GET", "/api/v1/queue/1/watch/about", nil, nil); r.code != http.StatusNotFound {
		t.Errorf("about nothing: %d", r.code)
	}
	if r := e.do("GET", "/api/v1/internal/watch/guess", nil, nil); r.code != http.StatusNotFound {
		t.Errorf("a made-up token: %d", r.code)
	}
	if r := e.do("GET", "/api/v1/queue/1/watch/hls/x/index.m3u8", nil, nil); r.code != http.StatusGone {
		t.Errorf("a made-up session: %d", r.code)
	}
}

func TestWatchAboutNamesTheEpisodesAndTheLibraryFile(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx, db := context.Background(), e.app.DB
	insert := func(q string, args ...any) int64 {
		t.Helper()
		res, err := db.ExecContext(ctx, q, args...)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	var local int64
	if err := db.QueryRowContext(ctx, `SELECT id FROM storage_backends WHERE kind = 'local'`).Scan(&local); err != nil {
		t.Fatal(err)
	}
	item := insert(`INSERT INTO media_items (media_type, title, added_at, updated_at) VALUES ('tv', 'Show', 1, 1)`)
	season := insert(`INSERT INTO seasons (media_item_id, season_number) VALUES (?, 1)`, item)
	ep := func(n int) int64 {
		return insert(`INSERT INTO episodes (media_item_id, season_id, season_number, episode_number, title) VALUES (?, ?, 1, ?, ?)`, item, season, n, "Part "+strconv.Itoa(n))
	}
	one, two := ep(1), ep(2)
	file := insert(`INSERT INTO media_files (media_item_id, episode_id, storage_backend_id, storage_key, size_bytes, created_at) VALUES (?, ?, ?, '/x/two.mkv', 17, 1)`, item, two, local)
	id := insert(`INSERT INTO queue_items (media_item_id, episode_ids, client_item_id, release_title, protocol, status, added_at, updated_at) VALUES (?, ?, 'abc', 'Show.S01', 'torrent', 'downloading', 1, 1)`, item, "["+strconv.FormatInt(one, 10)+","+strconv.FormatInt(two, 10)+"]")
	about := func(q string) (a watchAbout) {
		t.Helper()
		r := e.do("GET", "/api/v1/queue/"+strconv.FormatInt(id, 10)+"/watch/about"+q, nil, nil)
		if r.code != 200 {
			t.Fatalf("about: %d %s", r.code, r.body)
		}
		r.json(t, &a)
		return a
	}
	// While it downloads, a file already in the library is an older copy.
	a := about("?season=1&episode=2")
	if a.Title != "Show" || a.Kind != "tv" || a.ItemID == nil || *a.ItemID != item || a.FileID != 0 || len(a.Episodes) != 2 || a.Episodes[1] != (watchEpisode{two, 1, 2, "Part 2"}) {
		t.Fatalf("about: %+v", a)
	}
	insertStatus := func(s string) { _, _ = db.ExecContext(ctx, `UPDATE queue_items SET status = ? WHERE id = ?`, s, id) }
	insertStatus("imported")
	if a := about("?season=1&episode=2"); a.FileID != file {
		t.Fatalf("imported: %+v", a)
	}
	if a := about("?season=1&episode=1"); a.FileID != 0 {
		t.Fatalf("the other episode has no file: %+v", a)
	}
	if a := about(""); a.FileID != 0 {
		t.Fatalf("no episode was chosen: %+v", a)
	}
}
