package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/mediainfo"
)

func TestStorageFoldersImportTrashAndPlayback(t *testing.T) {
	e := newEnv(t)
	e.setup()
	ctx := context.Background()
	// The test files are not real video, so leave ffprobe out of the import.
	e.app.Importer.Probe = func(context.Context, string) (*mediainfo.Info, error) { return nil, mediainfo.ErrNoFFprobe }
	dir := t.TempDir()

	// ---- storage: this server's disks are there from the start
	var backends []struct {
		ID     int64  `json:"id"`
		Name   string `json:"name"`
		Kind   string `json:"kind"`
		Remote bool   `json:"remote"`
	}
	e.do("GET", "/api/v1/storage-backends", nil, nil).json(t, &backends)
	if len(backends) != 1 || backends[0].Kind != "local" || backends[0].Remote {
		t.Fatalf("backends: %+v", backends)
	}
	local := backends[0].ID
	if r := e.do("POST", "/api/v1/storage-backends", map[string]any{"name": "Second disk", "kind": "local"}, nil); r.code != 400 {
		t.Errorf("a second local storage: %d %s", r.code, r.body)
	}
	if r := e.do("POST", "/api/v1/storage-backends", map[string]any{"name": "Bucket", "kind": "s3", "config": map[string]any{"bucket": "b"}}, nil); r.code != 400 {
		t.Errorf("S3 without keys: %d %s", r.code, r.body)
	}
	if r := e.do("POST", "/api/v1/storage-backends", map[string]any{"name": "X", "kind": "ftp"}, nil); r.code != 400 {
		t.Errorf("unknown kind: %d", r.code)
	}
	r := e.do("POST", "/api/v1/storage-backends", map[string]any{"name": "NAS", "kind": "webdav", "enabled": true,
		"config": map[string]any{"url": "http://127.0.0.1:1/dav", "username": "me", "password": "dav-secret-pw", "encrypt": true}}, nil)
	if r.code != 200 || strings.Contains(string(r.body), "dav-secret-pw") || strings.Contains(string(r.body), "encryption_salt") || !strings.Contains(string(r.body), `"remote":true`) {
		t.Fatalf("create webdav: %d %s", r.code, r.body)
	}
	var nas struct {
		ID int64 `json:"id"`
	}
	r.json(t, &nas)
	// The salt is created once and survives an edit that does not mention it.
	saltOf := func() string {
		var enc string
		_ = e.app.DB.QueryRowContext(ctx, `SELECT config_enc FROM storage_backends WHERE id = ?`, nas.ID).Scan(&enc)
		cfg := map[string]any{}
		_ = e.app.Box.DecryptJSON(enc, &cfg)
		s, _ := cfg["encryption_salt"].(string)
		return s
	}
	salt := saltOf()
	if salt == "" {
		t.Fatal("no encryption salt was created")
	}
	if r := e.do("PUT", fmt.Sprintf("/api/v1/storage-backends/%d", nas.ID), map[string]any{"name": "NAS 2", "config": map[string]any{"url": "http://127.0.0.1:1/dav", "username": "me", "password": "••••••••", "encrypt": true}}, nil); r.code != 200 {
		t.Fatalf("edit webdav: %d %s", r.code, r.body)
	}
	if saltOf() != salt {
		t.Error("editing the storage changed its encryption salt: every encrypted file would be lost")
	}
	if r := e.do("PUT", fmt.Sprintf("/api/v1/storage-backends/%d", nas.ID), map[string]any{"kind": "s3"}, nil); r.code != 400 {
		t.Errorf("changing a storage's kind: %d", r.code)
	}
	if r := e.do("POST", "/api/v1/storage-backends/test", map[string]any{"id": nas.ID}, nil); r.code != http.StatusBadGateway {
		t.Errorf("testing an unreachable share: %d %s", r.code, r.body)
	}
	if r := e.do("POST", "/api/v1/storage-backends/test", map[string]any{"kind": "local"}, nil); r.code != 200 {
		t.Errorf("testing local storage: %d", r.code)
	}

	// ---- library folders and naming
	films := filepath.Join(dir, "library", "Films")
	r = e.do("POST", "/api/v1/root-folders", map[string]any{"storage_backend_id": local, "path": films, "media_type": "movie", "naming_preset": "minimal"}, nil)
	if r.code != 200 || !strings.Contains(string(r.body), `"example":"The Matrix (1999)/The Matrix (1999).mkv"`) || !strings.Contains(string(r.body), "free_bytes") {
		t.Fatalf("create root folder: %d %s", r.code, r.body)
	}
	if _, err := os.Stat(films); err != nil {
		t.Errorf("the folder was not created: %v", err)
	}
	var root struct {
		ID int64 `json:"id"`
	}
	r.json(t, &root)
	for name, body := range map[string]map[string]any{
		"relative path":  {"storage_backend_id": local, "path": "Films", "media_type": "movie"},
		"no media type":  {"storage_backend_id": local, "path": filepath.Join(dir, "x")},
		"bad template":   {"storage_backend_id": local, "path": filepath.Join(dir, "y"), "media_type": "tv", "naming_template": "{Title}/{Title}"},
		"unknown token":  {"storage_backend_id": local, "path": filepath.Join(dir, "z"), "media_type": "movie", "naming_template": "{Titel}"},
		"no such store":  {"storage_backend_id": 999, "path": filepath.Join(dir, "w"), "media_type": "movie"},
		"duplicate path": {"storage_backend_id": local, "path": films, "media_type": "movie"},
	} {
		if r := e.do("POST", "/api/v1/root-folders", body, nil); r.code != 400 && r.code != 409 {
			t.Errorf("%s: %d %s", name, r.code, r.body)
		}
	}
	var nm struct {
		Presets []struct {
			ID           string `json:"id"`
			MovieExample string `json:"movie_example"`
		} `json:"presets"`
		Tokens []any `json:"tokens"`
	}
	e.do("GET", "/api/v1/naming", nil, nil).json(t, &nm)
	if len(nm.Presets) != 5 || nm.Presets[0].ID != "plex_clean" || nm.Presets[0].MovieExample == "" || len(nm.Tokens) < 15 {
		t.Errorf("naming: %+v", nm)
	}
	if r := e.do("POST", "/api/v1/naming/preview", map[string]any{"template": "{Title} ({Year})/{Title} - {Codec} {Audio}", "media_type": "movie"}, nil); !strings.Contains(string(r.body), "The Matrix (1999)/The Matrix - x265 EAC3.mkv") {
		t.Errorf("preview: %s", r.body)
	}
	if r := e.do("POST", "/api/v1/naming/preview", map[string]any{"template": "{Nope}", "media_type": "movie"}, nil); !strings.Contains(string(r.body), `"error"`) {
		t.Errorf("bad preview: %s", r.body)
	}
	var browse struct {
		Path    string `json:"path"`
		Folders []struct {
			Name string `json:"name"`
		} `json:"folders"`
	}
	e.do("GET", fmt.Sprintf("/api/v1/storage-backends/%d/browse?path=%s", local, filepath.Join(dir, "library")), nil, nil).json(t, &browse)
	if len(browse.Folders) != 1 || browse.Folders[0].Name != "Films" {
		t.Errorf("browse: %+v", browse)
	}

	// ---- a finished download is imported through the API
	res, err := e.app.DB.ExecContext(ctx, `INSERT INTO media_items (media_type, tmdb_id, title, year, storage_backend_id, root_path, added_at, updated_at) VALUES ('movie', 603, 'The Matrix', 1999, ?, ?, 1, 1)`, local, filepath.ToSlash(films))
	if err != nil {
		t.Fatal(err)
	}
	item, _ := res.LastInsertId()
	dl := filepath.Join(dir, "downloads", "The.Matrix.1999.1080p.BluRay.x264-GRP")
	_ = os.MkdirAll(dl, 0o755)
	content := []byte(strings.Repeat("0123456789", 500))
	_ = os.WriteFile(filepath.Join(dl, "The.Matrix.1999.1080p.BluRay.x264-GRP.mkv"), content, 0o644)
	res, _ = e.app.DB.ExecContext(ctx, `INSERT INTO queue_items (media_item_id, release_title, output_path, protocol, status, quarantine_reason, added_at, updated_at) VALUES (?, 'The.Matrix.1999.1080p.BluRay.x264-GRP', ?, 'torrent', 'quarantined', 'held for the test', 1, 1)`, item, dl)
	queueID, _ := res.LastInsertId()

	viewer := e.as(auth.RoleViewer)
	editor := e.as(auth.RoleEditor)
	if r := viewer.do("POST", fmt.Sprintf("/api/v1/queue/%d/import", queueID), nil, nil); r.code != http.StatusForbidden {
		t.Errorf("viewer retrying an import: %d", r.code)
	}
	if r := editor.do("POST", fmt.Sprintf("/api/v1/queue/%d/import", queueID), map[string]any{"force": false}, nil); r.code != http.StatusAccepted {
		t.Fatalf("retry import: %d %s", r.code, r.body)
	}
	var fileID int64
	for i := 0; i < 100 && fileID == 0; i++ {
		time.Sleep(50 * time.Millisecond)
		_ = e.app.DB.QueryRowContext(ctx, `SELECT id FROM media_files WHERE media_item_id = ?`, item).Scan(&fileID)
	}
	if fileID == 0 {
		var status, reason string
		_ = e.app.DB.QueryRowContext(ctx, `SELECT status, quarantine_reason FROM queue_items WHERE id = ?`, queueID).Scan(&status, &reason)
		t.Fatalf("nothing was imported: %s %s", status, reason)
	}
	lib := filepath.Join(films, "The Matrix (1999)", "The Matrix (1999).mkv")
	if _, err := os.Stat(lib); err != nil {
		t.Fatalf("the library file is missing: %v", err)
	}
	var detail struct {
		Item struct {
			Status string `json:"status"`
		} `json:"item"`
		Files []struct {
			ID int64 `json:"id"`
		} `json:"files"`
	}
	for i := 0; i < 40 && detail.Item.Status != "available"; i++ {
		time.Sleep(50 * time.Millisecond)
		e.do("GET", fmt.Sprintf("/api/v1/library/%d", item), nil, nil).json(t, &detail)
	}
	if detail.Item.Status != "available" || len(detail.Files) != 1 {
		t.Errorf("after import: %+v", detail)
	}
	if r := editor.do("POST", fmt.Sprintf("/api/v1/queue/%d/import", queueID), nil, nil); r.code != http.StatusConflict {
		t.Errorf("importing an imported download: %d", r.code)
	}

	// ---- playback: ranges for anyone signed in, nothing for anyone else
	stream := fmt.Sprintf("/api/v1/files/%d/stream", fileID)
	if r := viewer.do("GET", stream, nil, map[string]string{"Range": "bytes=10-19"}); r.code != http.StatusPartialContent || string(r.body) != "0123456789" {
		t.Errorf("range read: %d %q", r.code, r.body)
	}
	if r := viewer.do("GET", stream+"?download=1", nil, nil); r.code != 200 || len(r.body) != len(content) || !strings.Contains(r.hdr.Get("Content-Disposition"), "The Matrix (1999).mkv") {
		t.Errorf("download: %d %d bytes %q", r.code, len(r.body), r.hdr.Get("Content-Disposition"))
	}
	anon := &testEnv{t: t, app: e.app, srv: e.srv, h: e.h, remote: "203.0.113.77:1"}
	for _, p := range []string{stream, fmt.Sprintf("/api/v1/files/%d/playback", fileID), fmt.Sprintf("/api/v1/files/%d/hls/abc/index.m3u8", fileID)} {
		if r := anon.do("GET", p, nil, nil); r.code != http.StatusUnauthorized {
			t.Errorf("anonymous GET %s: %d", p, r.code)
		}
	}
	if r := viewer.do("GET", "/api/v1/files/99999/stream", nil, nil); r.code != 404 {
		t.Errorf("missing file: %d", r.code)
	}
	if r := viewer.do("GET", "/api/v1/files/99999/playback", nil, nil); r.code != 404 {
		t.Errorf("missing file playback: %d", r.code)
	}
	if r := viewer.do("GET", fmt.Sprintf("/api/v1/files/%d/hls/nosuch/index.m3u8", fileID), nil, nil); r.code != http.StatusGone {
		t.Errorf("unknown HLS session: %d", r.code)
	}
	// The address ffmpeg reads through answers nobody without a token.
	if r := e.do("GET", "/api/v1/internal/raw/"+strings.Repeat("a", 48), nil, nil); r.code != 404 {
		t.Errorf("made-up raw token: %d", r.code)
	}
	if r := viewer.do("GET", fmt.Sprintf("/api/v1/library/%d/links", item), nil, nil); r.code != 200 || strings.TrimSpace(string(r.body)) != "[]" {
		t.Errorf("links with no media servers: %d %s", r.code, r.body)
	}

	// ---- trash
	if r := viewer.do("DELETE", fmt.Sprintf("/api/v1/files/%d", fileID), nil, nil); r.code != http.StatusForbidden {
		t.Errorf("viewer deleting a file: %d", r.code)
	}
	if r := editor.do("DELETE", fmt.Sprintf("/api/v1/files/%d", fileID), nil, nil); r.code != http.StatusNoContent {
		t.Fatalf("delete file: %d %s", r.code, r.body)
	}
	if _, err := os.Stat(lib); err == nil {
		t.Error("the file is still in the library folder")
	}
	if _, err := os.Stat(filepath.Join(dl, "The.Matrix.1999.1080p.BluRay.x264-GRP.mkv")); err != nil {
		t.Error("deleting the library copy removed the seeding download")
	}
	var trash struct {
		Entries []struct {
			ID     int64  `json:"id"`
			Title  string `json:"title"`
			Reason string `json:"reason"`
		} `json:"entries"`
		Days int `json:"trash_days"`
	}
	if r := viewer.do("GET", "/api/v1/trash", nil, nil); r.code != http.StatusForbidden {
		t.Errorf("viewer reading the trash: %d", r.code)
	}
	editor.do("GET", "/api/v1/trash", nil, nil).json(t, &trash)
	if len(trash.Entries) != 1 || trash.Entries[0].Title != "The Matrix" || trash.Entries[0].Reason != "deleted" || trash.Days != 7 {
		t.Fatalf("trash: %+v", trash)
	}
	if r := editor.do("DELETE", fmt.Sprintf("/api/v1/trash/%d", trash.Entries[0].ID), nil, nil); r.code != http.StatusForbidden {
		t.Errorf("editor purging: %d", r.code)
	}
	if r := editor.do("POST", fmt.Sprintf("/api/v1/trash/%d/restore", trash.Entries[0].ID), nil, nil); r.code != 200 {
		t.Fatalf("restore: %d %s", r.code, r.body)
	}
	if _, err := os.Stat(lib); err != nil {
		t.Error("restore did not put the file back")
	}
	// Deleting the title with its files sends them to the trash too.
	if r := e.do("DELETE", fmt.Sprintf("/api/v1/library/%d?delete_files=1", item), nil, nil); r.code != http.StatusNoContent && r.code != 200 {
		t.Fatalf("delete title: %d %s", r.code, r.body)
	}
	e.do("GET", "/api/v1/trash", nil, nil).json(t, &trash)
	if len(trash.Entries) != 1 {
		t.Fatalf("trash after deleting the title: %+v", trash)
	}
	if r := e.do("POST", fmt.Sprintf("/api/v1/trash/%d/restore", trash.Entries[0].ID), nil, nil); r.code != http.StatusConflict {
		t.Errorf("restoring without the title: %d", r.code)
	}
	if r := e.do("DELETE", "/api/v1/trash", nil, nil); r.code != 200 || !strings.Contains(string(r.body), `"deleted":1`) {
		t.Errorf("empty trash: %d %s", r.code, r.body)
	}
	if r := e.do("PUT", "/api/v1/settings/files", map[string]any{"trash_days": 4000}, nil); r.code != 400 {
		t.Errorf("absurd trash period: %d", r.code)
	}
	if r := e.do("PUT", "/api/v1/settings/files", map[string]any{"trash_days": 3}, nil); r.code != 200 || !strings.Contains(string(r.body), `"trash_days":3`) {
		t.Errorf("save trash period: %d %s", r.code, r.body)
	}
	// The folder is now empty, so it can be removed.
	if r := e.do("DELETE", fmt.Sprintf("/api/v1/root-folders/%d", root.ID), nil, nil); r.code != http.StatusNoContent {
		t.Errorf("delete root folder: %d %s", r.code, r.body)
	}

	// ---- media servers
	if r := e.do("POST", "/api/v1/media-servers", map[string]any{"name": "Plex", "kind": "plex", "config": map[string]any{"url": "http://127.0.0.1:1"}}, nil); r.code != 400 {
		t.Errorf("Plex without a token: %d", r.code)
	}
	r = e.do("POST", "/api/v1/media-servers", map[string]any{"name": "Plex", "kind": "plex", "enabled": true, "config": map[string]any{"url": "http://127.0.0.1:1", "token": "plex-secret-token"}}, nil)
	if r.code != 200 || strings.Contains(string(r.body), "plex-secret-token") {
		t.Errorf("create media server: %d %s", r.code, r.body)
	}
	if r := e.do("POST", "/api/v1/media-servers/test", map[string]any{"kind": "plex", "config": map[string]any{"url": "http://127.0.0.1:1", "token": "x"}}, nil); r.code != http.StatusBadGateway {
		t.Errorf("testing an unreachable Plex: %d %s", r.code, r.body)
	}
	for _, p := range []string{"/api/v1/storage-backends", "/api/v1/media-servers", "/api/v1/settings/files"} {
		if r := editor.do("GET", p, nil, nil); r.code != http.StatusForbidden {
			t.Errorf("editor GET %s: %d", p, r.code)
		}
	}
}
