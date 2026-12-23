package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/download"
	"github.com/usersaynoso/marrow/internal/watch"
)

// seedbox is a torrent client that can say which pieces it has.
type seedbox struct {
	remote
	dir      string
	have     []bool
	gone     bool
	prepared int
}

func (c *seedbox) Protocol() string { return "torrent" }
func (c *seedbox) WatchTorrent(context.Context, string) (*download.TorrentWatch, error) {
	if c.gone {
		return nil, download.ErrGone
	}
	return &download.TorrentWatch{State: "downloading", SavePath: c.dir, Files: []download.TorrentFile{{Index: 0, Name: "Film.2024.mkv", Size: 16, Progress: 0.5}}}, nil
}
func (c *seedbox) TorrentPieces(context.Context, string) (int64, []bool, error) {
	return 4, c.have, nil
}
func (c *seedbox) PrepareTorrent(context.Context, string, int) error {
	c.prepared++
	return nil
}

func TestWatchWhileDownloading(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx := context.Background()
	dir := t.TempDir()
	// The first half has arrived; the rest of the file is still zeros.
	if err := os.WriteFile(filepath.Join(dir, "Film.2024.mkv"), []byte("FILMfilm\x00\x00\x00\x00\x00\x00\x00\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	cl := &seedbox{dir: dir, have: []bool{true, true, false, false}}
	e.app.Engine.NewClient = func(download.Config) (download.Client, error) { return cl, nil }
	res, err := e.app.DB.ExecContext(ctx, `INSERT INTO download_clients (name, kind) VALUES ('qBittorrent', 'qbittorrent')`)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := res.LastInsertId()
	res, err = e.app.DB.ExecContext(ctx, `INSERT INTO queue_items (download_client_id, client_item_id, release_title, protocol, status, paused, added_at, updated_at) VALUES (?, 'abc', 'Film.2024', 'torrent', 'downloading', 1, 1, 1)`, client)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	base := "/api/v1/queue/" + strconv.FormatInt(id, 10) + "/watch"
	routes := [][2]string{{"POST", base}, {"GET", base}, {"GET", base + "/stream"}}

	// Only someone who may see the queue may watch from it.
	for _, role := range []auth.Role{auth.RoleViewer, auth.RoleRequester} {
		who := e.as(role)
		for _, rt := range routes {
			if r := who.do(rt[0], rt[1], nil, nil); r.code != http.StatusForbidden {
				t.Errorf("%s as %s: %d, want 403", rt[0]+" "+rt[1], role, r.code)
			}
		}
	}
	// A key without that access is refused, and so is a wrong key, even
	// from an address the home network trusts.
	var ro struct{ Key string }
	e.do("POST", "/api/v1/me/api-keys", map[string]any{"name": "ro", "scope": "read"}, nil).json(t, &ro)
	var admin struct{ Key string }
	e.do("POST", "/api/v1/me/api-keys", map[string]any{"name": "player", "scope": "admin"}, nil).json(t, &admin)
	anon := &testEnv{t: t, app: e.app, srv: e.srv, h: e.h, remote: "203.0.113.90:1000"}
	for _, rt := range routes {
		if r := anon.do(rt[0], rt[1], nil, nil); r.code != http.StatusUnauthorized {
			t.Errorf("%s with no key: %d, want 401", rt[0]+" "+rt[1], r.code)
		}
		if r := anon.do(rt[0], rt[1], nil, map[string]string{"X-Api-Key": ro.Key, "X-Requested-With": ""}); r.code != http.StatusForbidden {
			t.Errorf("%s with a read-only key: %d, want 403", rt[0]+" "+rt[1], r.code)
		}
		if r := anon.do(rt[0], rt[1], nil, map[string]string{"X-Api-Key": "mrw_" + strings.Repeat("w", 32)}); r.code != http.StatusUnauthorized {
			t.Errorf("%s with a wrong key: %d, want 401", rt[0]+" "+rt[1], r.code)
		}
	}
	if cl.prepared != 0 {
		t.Fatal("a refused caller reordered the download")
	}

	// A player with a proper key: prepare, then read.
	key := map[string]string{"X-Api-Key": admin.Key, "X-Requested-With": ""}
	var st watch.Status
	r := anon.do("POST", base, nil, key)
	if r.code != 200 {
		t.Fatalf("prepare: %d %s", r.code, r.body)
	}
	r.json(t, &st)
	if !st.Ready || !st.Streamable || st.Name != "Film.2024.mkv" || st.Size != 16 || !st.SizeKnown || st.Complete || !st.TailFirst || st.Contiguous != 8 || st.State != "downloading" {
		t.Fatalf("status: %+v", st)
	}
	if !strings.Contains(string(r.body), `"ranges":[]`) {
		t.Fatalf("ranges should be an empty list, never null: %s", r.body)
	}
	// It was paused in Marrow: preparing resumes it through Marrow's own
	// code, so the queue's paused flag is cleared too.
	if cl.prepared != 1 || len(cl.did) != 1 || cl.did[0] != "resume abc" {
		t.Fatalf("prepared %d times, client told %v", cl.prepared, cl.did)
	}
	var paused int
	_ = e.app.DB.QueryRowContext(ctx, `SELECT paused FROM queue_items WHERE id = ?`, id).Scan(&paused)
	if paused != 0 {
		t.Fatal("the queue still says paused")
	}
	anon.do("GET", base, nil, key).json(t, &st)
	if st.Contiguous != 8 {
		t.Fatalf("status: %+v", st)
	}

	// Only the half that has arrived is sent, though far more was asked for.
	r = anon.do("GET", base+"/stream", nil, map[string]string{"X-Api-Key": admin.Key, "X-Requested-With": "", "Range": "bytes=2-15"})
	if r.code != http.StatusPartialContent || string(r.body) != "LMfilm" || r.hdr.Get("Content-Range") != "bytes 2-7/16" {
		t.Fatalf("stream: %d %q %q", r.code, r.body, r.hdr.Get("Content-Range"))
	}
	if r.hdr.Get("X-Marrow-Watch-Contiguous") != "8" || r.hdr.Get("X-Marrow-Watch-Size") != "16" || r.hdr.Get("X-Marrow-Watch-Complete") != "0" {
		t.Fatalf("headers: %v", r.hdr)
	}

	// Nonsense is turned away politely.
	for path, want := range map[string]int{
		base + "?season=x&episode=1":        400,
		base + "?season=-1&episode=1":       400,
		"/api/v1/queue/999999/watch":        404,
		"/api/v1/queue/nonsense/watch":      404,
		"/api/v1/queue/999999/watch/stream": 404,
	} {
		if r := anon.do("GET", path, nil, key); r.code != want {
			t.Errorf("GET %s: %d, want %d (%s)", path, r.code, want, r.body)
		}
	}

	// Cancelled in qBittorrent: never served as if it were whole.
	cl.gone = true
	e.app.Watch.Close()
	if r := anon.do("GET", base, nil, key); r.code != http.StatusNotFound {
		t.Fatalf("status of a vanished torrent: %d %s", r.code, r.body)
	}
}

func TestAnImportedDownloadIsWatchedFromTheLibrary(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx := context.Background()
	db := e.app.DB
	var local int64
	if err := db.QueryRowContext(ctx, `SELECT id FROM storage_backends WHERE kind = 'local'`).Scan(&local); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "Films", "Film (2024)")
	_ = os.MkdirAll(root, 0o755)
	file := filepath.Join(root, "Film (2024).mkv")
	if err := os.WriteFile(file, []byte("the imported film"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := db.ExecContext(ctx, `INSERT INTO media_items (media_type, title, root_path, added_at, updated_at) VALUES ('movie', 'Film', ?, 1, 1)`, root)
	if err != nil {
		t.Fatal(err)
	}
	item, _ := res.LastInsertId()
	if _, err := db.ExecContext(ctx, `INSERT INTO media_files (media_item_id, storage_backend_id, storage_key, size_bytes, created_at) VALUES (?, ?, ?, 17, 1)`, item, local, file); err != nil {
		t.Fatal(err)
	}
	// The torrent has gone and nothing is held open, as after a restart.
	res, err = db.ExecContext(ctx, `INSERT INTO queue_items (media_item_id, client_item_id, release_title, protocol, status, added_at, updated_at) VALUES (?, 'abc', 'Film.2024', 'torrent', 'imported', 1, 1)`, item)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	base := "/api/v1/queue/" + strconv.FormatInt(id, 10) + "/watch"
	var st watch.Status
	r := e.do("GET", base, nil, nil)
	if r.code != 200 {
		t.Fatalf("status: %d %s", r.code, r.body)
	}
	r.json(t, &st)
	if !st.Ready || !st.Complete || st.Name != "Film (2024).mkv" || st.Size != 17 {
		t.Fatalf("status: %+v", st)
	}
	r = e.do("GET", base+"/stream", nil, map[string]string{"Range": "bytes=4-11"})
	if r.code != http.StatusPartialContent || string(r.body) != "imported" || r.hdr.Get("Content-Range") != "bytes 4-11/17" {
		t.Fatalf("stream: %d %q %q", r.code, r.body, r.hdr.Get("Content-Range"))
	}
	if r := e.do("GET", base+"/stream", nil, map[string]string{"Range": "bytes=17-"}); r.code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("past the end: %d", r.code)
	}
}

// folderClient says where it keeps unfinished downloads.
type folderClient struct {
	remote
	dir string
}

func (c *folderClient) UnfinishedDir(context.Context) (string, error) { return c.dir, nil }

func TestDoctorNotesAnUnfinishedFolderMarrowCannotSee(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx := context.Background()
	cl := &folderClient{dir: "/downloads/incomplete"}
	e.app.Engine.NewClient = func(download.Config) (download.Client, error) { return cl, nil }
	res, err := e.app.DB.ExecContext(ctx, `INSERT INTO download_clients (name, kind) VALUES ('NZBGet', 'nzbget')`)
	if err != nil {
		t.Fatal(err)
	}
	client, _ := res.LastInsertId()
	note := func() (status, message string) {
		for _, c := range e.app.DoctorChecks(true) {
			for _, r := range c.Run(ctx) {
				if strings.HasPrefix(r.Title, "Watching downloads") {
					return r.Status, r.Message
				}
			}
		}
		return "", ""
	}
	// A note, never a failure: everything else works without that folder.
	status, message := note()
	if status != "info" || !strings.Contains(message, "/downloads/incomplete") || !strings.Contains(message, "NZBGet") {
		t.Fatalf("doctor said %q %q", status, message)
	}
	// Mapped to a folder that is there, it has nothing to say.
	if _, err := e.app.DB.ExecContext(ctx, `INSERT INTO remote_path_mappings (download_client_id, client_path, local_path) VALUES (?, '/downloads', ?)`, client, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if status, message := note(); status != "info" {
		t.Fatalf("with the wrong subfolder it should still note it: %q %q", status, message)
	}
	cl.dir = "/downloads"
	if status, message := note(); status != "" {
		t.Fatalf("a folder Marrow can see was noted: %q %q", status, message)
	}
}
