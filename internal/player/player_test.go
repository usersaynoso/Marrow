package player

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/mediafiles"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/settings"
	"github.com/usersaynoso/marrow/internal/storage"
)

// sample makes a four-second H.264/AAC file with the real ffmpeg. The tests
// that need it are skipped where ffmpeg is not installed.
func sample(t *testing.T, name string, extra ...string) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe is not installed")
	}
	out := filepath.Join(t.TempDir(), name)
	args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=25", "-f", "lavfi", "-i", "sine=frequency=440", "-t", "4",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "25"}
	args = append(args, extra...)
	args = append(args, out)
	if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg could not make a test file: %v %s", err, b)
	}
	return out
}

type env struct {
	ctx   context.Context
	db    *db.DB
	files *mediafiles.Service
	store *storage.Manager
	svc   *Service
	srv   *httptest.Server
}

func newEnv(t *testing.T) *env {
	t.Helper()
	d, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := storage.NewManager(d, secrets.NewWithKey([]byte(strings.Repeat("k", 32))))
	_ = store.EnsureLocal(ctx)
	e := &env{ctx: ctx, db: d, store: store}
	e.files = &mediafiles.Service{DB: d, Store: store, Settings: settings.New(d), Log: log, Hub: events.NewHub()}
	e.svc = &Service{Files: e.files, Log: log, FFmpeg: "ffmpeg", FFprobe: "ffprobe", CacheDir: t.TempDir()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/internal/raw/{token}", e.files.ServeRaw)
	e.srv = httptest.NewServer(mux)
	e.files.Loopback = e.srv.URL
	t.Cleanup(func() { e.svc.Close(); e.srv.Close() })
	return e
}

func (e *env) addFile(t *testing.T, backend int64, key string, size int64) int64 {
	t.Helper()
	res, err := e.db.ExecContext(e.ctx, `INSERT INTO media_items (media_type, tmdb_id, title, year, storage_backend_id, root_path, added_at, updated_at) VALUES ('movie', ?, 'Test Film', 2020, ?, '', 1, 1)`, size, backend)
	if err != nil {
		t.Fatal(err)
	}
	item, _ := res.LastInsertId()
	res, err = e.db.ExecContext(e.ctx, `INSERT INTO media_files (media_item_id, storage_backend_id, storage_key, size_bytes, created_at) VALUES (?, ?, ?, ?, 1)`, item, backend, key, size)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (e *env) localID() int64 {
	var id int64
	_ = e.db.QueryRowContext(e.ctx, `SELECT id FROM storage_backends WHERE kind = 'local'`).Scan(&id)
	return id
}

func get(t *testing.T, h http.HandlerFunc, target string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func TestInfoAndRemuxOfAnMKV(t *testing.T) {
	src := sample(t, "film.mkv", "-c:a", "aac")
	e := newEnv(t)
	st, _ := os.Stat(src)
	id := e.addFile(t, e.localID(), filepath.ToSlash(src), st.Size())

	p, err := e.svc.Info(e.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Probed || !p.CanRemux || p.Container != "matroska" || p.DirectType != "" || p.VideoCodec != "h264" || !strings.HasPrefix(p.VideoMIME, "avc1.") ||
		len(p.Audio) != 1 || p.Audio[0].MIME != "mp4a.40.2" || p.Duration < 3.5 || p.Width != 320 || p.Remote {
		t.Fatalf("info: %+v", p)
	}

	sid, err := e.svc.HLSStart(e.ctx, id, -1)
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.svc.HLSStart(e.ctx, id, -1)
	if err != nil || again != sid || e.svc.Sessions() != 1 {
		t.Errorf("a second viewer should join the same session: %q %q %v", sid, again, err)
	}
	serve := func(name string) *httptest.ResponseRecorder {
		return get(t, func(w http.ResponseWriter, r *http.Request) { e.svc.HLSServe(w, r, sid, name) }, "/"+name, nil)
	}
	pl := serve("index.m3u8")
	if pl.Code != 200 || !strings.Contains(pl.Body.String(), "#EXT-X-MAP:URI=\"init.mp4\"") || !strings.Contains(pl.Body.String(), "seg00000.m4s") {
		t.Fatalf("playlist: %d %s", pl.Code, pl.Body.String())
	}
	if init := serve("init.mp4"); init.Code != 200 || !strings.Contains(init.Body.String()[:64], "ftyp") {
		t.Errorf("init segment: %d", init.Code)
	}
	if seg := serve("seg00000.m4s"); seg.Code != 200 || seg.Body.Len() < 1000 {
		t.Errorf("first segment: %d, %d bytes", seg.Code, seg.Body.Len())
	}
	// Nothing but the session's own files can be asked for.
	for _, name := range []string{"../../etc/passwd", "index.m3u8.bak", "seg1.m4s", ""} {
		if rec := serve(name); rec.Code != http.StatusGone {
			t.Errorf("%q served with %d", name, rec.Code)
		}
	}
	if rec := get(t, func(w http.ResponseWriter, r *http.Request) { e.svc.HLSServe(w, r, "nosuchsession", "index.m3u8") }, "/", nil); rec.Code != http.StatusGone {
		t.Errorf("unknown session: %d", rec.Code)
	}
	// The repackaged stream is a copy, not a re-encode: still H.264 and AAC.
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name", "-of", "csv=p=0", filepath.Join(e.svc.CacheDir, sid, "index.m3u8")).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "h264") || !strings.Contains(string(out), "aac") {
		t.Errorf("remuxed codecs: %s %v", out, err)
	}

	e.svc.Close()
	if entries, _ := os.ReadDir(e.svc.CacheDir); len(entries) != 0 || e.svc.Sessions() != 0 {
		t.Errorf("closing left %d cache folders and %d sessions", len(entries), e.svc.Sessions())
	}
}

func TestDirectPlayStreamsRanges(t *testing.T) {
	src := sample(t, "film.mp4", "-c:a", "aac", "-movflags", "+faststart")
	e := newEnv(t)
	data, _ := os.ReadFile(src)
	id := e.addFile(t, e.localID(), filepath.ToSlash(src), int64(len(data)))
	p, err := e.svc.Info(e.ctx, id)
	if err != nil || p.DirectType != "video/mp4" || p.Container != "mp4" {
		t.Fatalf("info: %+v %v", p, err)
	}
	stream := func(headers map[string]string, download bool) *httptest.ResponseRecorder {
		return get(t, func(w http.ResponseWriter, r *http.Request) {
			if err := e.svc.Stream(w, r, id, download); err != nil {
				t.Error(err)
			}
		}, "/stream", headers)
	}
	full := stream(nil, false)
	if full.Code != 200 || full.Body.Len() != len(data) || full.Header().Get("Content-Type") != "video/mp4" || full.Header().Get("Accept-Ranges") != "bytes" {
		t.Errorf("full: %d, %d bytes, %v", full.Code, full.Body.Len(), full.Header())
	}
	part := stream(map[string]string{"Range": "bytes=100-199"}, false)
	if part.Code != 206 || part.Body.String() != string(data[100:200]) {
		t.Errorf("range: %d, %d bytes", part.Code, part.Body.Len())
	}
	tail := stream(map[string]string{"Range": "bytes=-50"}, false)
	if tail.Code != 206 || tail.Body.String() != string(data[len(data)-50:]) {
		t.Errorf("suffix range: %d", tail.Code)
	}
	dl := stream(nil, true)
	if !strings.Contains(dl.Header().Get("Content-Disposition"), "attachment") || !strings.Contains(dl.Header().Get("Content-Disposition"), "film.mp4") {
		t.Errorf("download header: %q", dl.Header().Get("Content-Disposition"))
	}
}

func TestRemoteFileIsReadThroughLoopback(t *testing.T) {
	src := sample(t, "film.mkv", "-c:a", "ac3")
	e := newEnv(t)
	data, _ := os.ReadFile(src)
	// The same file, but on encrypted "remote" storage.
	mem := storage.NewMemory()
	enc, _ := storage.Encrypted(mem, []byte(strings.Repeat("s", 32)))
	if err := enc.Put(e.ctx, "Films/film.mkv", strings.NewReader(string(data)), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	res, _ := e.db.ExecContext(e.ctx, `INSERT INTO storage_backends (name, kind, enabled, created_at) VALUES ('Bucket', 's3', 1, 1)`)
	remote, _ := res.LastInsertId()
	e.store.Override(remote, enc)
	id := e.addFile(t, remote, "Films/film.mkv", int64(len(data)))

	p, err := e.svc.Info(e.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Remote || !p.Metered || !p.Encrypted || p.Storage != "Bucket" || p.VideoCodec != "h264" || p.Audio[0].MIME != "ac-3" {
		t.Fatalf("info: %+v", p)
	}
	sid, err := e.svc.HLSStart(e.ctx, id, -1)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(e.svc.CacheDir, sid, "index.m3u8")); err != nil || !strings.Contains(string(b), ".m4s") {
		t.Errorf("playlist: %v", err)
	}
	// Direct streaming decrypts on the way out.
	rec := get(t, func(w http.ResponseWriter, r *http.Request) { _ = e.svc.Stream(w, r, id, false) }, "/", map[string]string{"Range": "bytes=10-109"})
	if rec.Code != 206 || rec.Body.String() != string(data[10:110]) {
		t.Errorf("decrypted range: %d", rec.Code)
	}

	// The loopback address answers only with a valid token, and only locally.
	raw, done, err := e.files.Source(e.ctx, id)
	if err != nil || !strings.HasPrefix(raw, e.srv.URL+"/api/v1/internal/raw/") {
		t.Fatalf("source: %q %v", raw, err)
	}
	if r, err := http.Get(raw); err != nil || r.StatusCode != 200 {
		t.Errorf("loopback read: %v", err)
	}
	if r, _ := http.Get(e.srv.URL + "/api/v1/internal/raw/" + strings.Repeat("0", 48)); r.StatusCode != 404 {
		t.Errorf("a made-up token was accepted: %d", r.StatusCode)
	}
	req, _ := http.NewRequest("GET", raw, nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	if r, _ := http.DefaultClient.Do(req); r.StatusCode != 404 {
		t.Errorf("a proxied request was answered: %d", r.StatusCode)
	}
	done()
	if r, _ := http.Get(raw); r.StatusCode != 404 {
		t.Errorf("the token outlived its use: %d", r.StatusCode)
	}
}

func TestUnplayableAndMissing(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.Info(e.ctx, 999); err == nil {
		t.Error("a file that is not in the library has info")
	}
	junk := filepath.Join(t.TempDir(), "junk.mkv")
	_ = os.WriteFile(junk, []byte("this is not a video"), 0o644)
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe is not installed")
	}
	id := e.addFile(t, e.localID(), filepath.ToSlash(junk), 19)
	if _, err := e.svc.Info(e.ctx, id); err == nil || !strings.Contains(err.Error(), "not a playable video") {
		t.Errorf("junk file: %v", err)
	}
	if _, err := e.svc.HLSStart(e.ctx, id, -1); err == nil {
		t.Error("junk was remuxed")
	}

	// Without the ffmpeg tools the player can still try direct play.
	e.svc.FFprobe, e.svc.FFmpeg = "/nonexistent/ffprobe", "/nonexistent/ffmpeg"
	mp4 := filepath.Join(t.TempDir(), "x.mp4")
	_ = os.WriteFile(mp4, []byte("x"), 0o644)
	id2 := e.addFile(t, e.localID(), filepath.ToSlash(mp4), 1)
	p, err := e.svc.Info(e.ctx, id2)
	if err != nil || p.Probed || p.CanRemux || p.DirectType != "video/mp4" {
		t.Errorf("without ffmpeg: %+v %v", p, err)
	}
}
