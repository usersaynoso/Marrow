package download

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// A qBittorrent whose two switches really are toggles, as in the real one.
func fakeQbitWatch(t *testing.T, rec *calls, seq, firstLast *bool, has bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.URL.Path {
		case "/api/v2/auth/login":
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/torrents/info":
			if r.URL.Query().Get("hashes") != "abc" {
				t.Errorf("info asked for %q", r.URL.RawQuery)
			}
			if !has {
				_, _ = w.Write([]byte("[]"))
				return
			}
			fmt.Fprintf(w, `[{"hash":"0000","state":"other"},{"hash":"ABC","state":"stalledDL","seq_dl":%v,"f_l_piece_prio":%v,"download_path":"/inc","save_path":"/done","content_path":"/inc/Pack"}]`, *seq, *firstLast)
		case "/api/v2/torrents/files":
			_, _ = w.Write([]byte(`[{"index":0,"name":"Pack/a.mkv","size":10,"progress":1},{"index":1,"name":"Pack/b.mkv","size":20,"progress":0.4}]`))
		case "/api/v2/torrents/properties":
			_, _ = w.Write([]byte(`{"piece_size":4}`))
		case "/api/v2/torrents/pieceStates":
			_, _ = w.Write([]byte(`[2,2,1,0,2]`))
		case "/api/v2/torrents/toggleSequentialDownload":
			*seq = !*seq
			rec.add("toggleSequentialDownload " + r.Form.Get("hashes"))
		case "/api/v2/torrents/toggleFirstLastPiecePrio":
			*firstLast = !*firstLast
			rec.add("toggleFirstLastPiecePrio " + r.Form.Get("hashes"))
		case "/api/v2/torrents/filePrio":
			rec.add("filePrio " + r.Form.Get("hash") + " " + r.Form.Get("id") + " " + r.Form.Get("priority"))
		default:
			t.Errorf("unexpected call %s", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestQbittorrentPreparingTwiceLeavesSequentialDownloadOn(t *testing.T) {
	rec := &calls{}
	seq, firstLast := false, true // one already on: it must be left alone
	c := client(t, "qbittorrent", fakeQbitWatch(t, rec, &seq, &firstLast, true), nil).(TorrentWatcher)
	ctx := context.Background()
	for range 3 {
		if err := c.PrepareTorrent(ctx, "ABC", 1); err != nil {
			t.Fatal(err)
		}
	}
	if !seq || !firstLast {
		t.Fatalf("after preparing three times: sequential %v, first and last pieces %v; both should be on", seq, firstLast)
	}
	same(t, rec.take(), []string{"toggleSequentialDownload abc", "filePrio abc 1 7", "filePrio abc 1 7", "filePrio abc 1 7"})
}

func TestQbittorrentWatch(t *testing.T) {
	seq, firstLast := true, false
	c := client(t, "qbittorrent", fakeQbitWatch(t, &calls{}, &seq, &firstLast, true), nil).(TorrentWatcher)
	ctx := context.Background()
	w, err := c.WatchTorrent(ctx, "ABC")
	if err != nil {
		t.Fatal(err)
	}
	want := &TorrentWatch{State: "stalledDL", Sequential: true, DownloadPath: "/inc", SavePath: "/done", ContentPath: "/inc/Pack",
		Files: []TorrentFile{{Index: 0, Name: "Pack/a.mkv", Size: 10, Progress: 1}, {Index: 1, Name: "Pack/b.mkv", Size: 20, Progress: 0.4}}}
	if !reflect.DeepEqual(w, want) {
		t.Fatalf("got %+v", w)
	}
	size, have, err := c.TorrentPieces(ctx, "abc")
	// A piece being downloaded (1) is not yet a piece that is here.
	if err != nil || size != 4 || !reflect.DeepEqual(have, []bool{true, true, false, false, true}) {
		t.Fatalf("pieces: %d %v %v", size, have, err)
	}

	gone := client(t, "qbittorrent", fakeQbitWatch(t, &calls{}, &seq, &firstLast, false), nil).(TorrentWatcher)
	if _, err := gone.WatchTorrent(ctx, "abc"); !errors.Is(err, ErrGone) {
		t.Fatalf("a torrent the client no longer has: %v", err)
	}
	if err := gone.PrepareTorrent(ctx, "abc", 0); !errors.Is(err, ErrGone) {
		t.Fatalf("preparing a torrent the client no longer has: %v", err)
	}
	// No hash, or an answer about some other torrent, is never taken as ours.
	if _, err := c.WatchTorrent(ctx, ""); !errors.Is(err, ErrGone) {
		t.Fatalf("with no hash: %v", err)
	}
}

func fakeNZBGetWatch(t *testing.T, rec *calls, groups, files, history, config string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Method string `json:"method"`
			Params []any  `json:"params"`
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &in)
		out := "[]"
		switch in.Method {
		case "listgroups":
			out = groups
		case "listfiles":
			out = files
		case "history":
			out = history
		case "config":
			out = config
		case "editqueue":
			p, _ := json.Marshal(in.Params)
			rec.add("editqueue " + string(p))
			out = "true"
		}
		fmt.Fprintf(w, `{"result":%s}`, out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestNZBGetWatch(t *testing.T) {
	groups := `[{"NZBID":3,"NZBName":"Other","DestDir":"/inter/Other","Status":"QUEUED"},
		{"NZBID":7,"NZBName":"Film.2003","Category":"Movies","DestDir":"/inter/Film.2003.#7","FinalDir":"","Status":"DOWNLOADING","FileSizeMB":3,"RemainingSizeMB":1}]`
	files := `[{"ID":40,"Filename":"abc.part01.rar","FileSizeLo":100,"FileSizeHi":0,"RemainingSizeLo":0,"RemainingSizeHi":0,"Paused":false},
		{"ID":41,"Filename":"abc.part02.rar","FileSizeLo":5,"FileSizeHi":1,"RemainingSizeLo":50,"RemainingSizeHi":0,"Paused":true},
		{"ID":42,"Filename":"abc.part10.rar","FileSizeLo":100,"RemainingSizeLo":100},
		{"ID":43,"Filename":"abc.vol00+1.par2","FileSizeLo":9,"RemainingSizeLo":9}]`
	config := `[{"Name":"DestDir","Value":"/final"},{"Name":"AppendCategoryDir","Value":"yes"},{"Name":"Category1.Name","Value":"movies"},{"Name":"Category1.DestDir","Value":""}]`
	rec := &calls{}
	c := client(t, "nzbget", fakeNZBGetWatch(t, rec, groups, files, `[]`, config), nil).(UsenetWatcher)
	ctx := context.Background()
	job, err := c.WatchUsenet(ctx, "7")
	if err != nil {
		t.Fatal(err)
	}
	// With no FinalDir yet, it is worked out from NZBGet's settings: the
	// main folder, the category's folder, the job's name.
	if !job.Queued || job.Name != "Film.2003" || job.DestDir != "/inter/Film.2003.#7" || job.FinalDir != "/final/Movies/Film.2003" ||
		job.Size != 3<<20 || job.Left != 1<<20 || job.Status != "DOWNLOADING" || len(job.Files) != 4 {
		t.Fatalf("job: %+v", job)
	}
	if f := job.Files[1]; f.ID != 41 || f.Size != 5+1<<32 || f.Remaining != 50 || !f.Paused {
		t.Fatalf("file: %+v", f)
	}
	// The job goes to the front, and the last volume to the front of its files.
	if err := c.PrepareUsenet(ctx, "7"); err != nil {
		t.Fatal(err)
	}
	same(t, rec.take(), []string{`editqueue ["GroupMoveTop","",[7]]`, `editqueue ["FileMoveTop","",[42]]`})

	if _, err := c.WatchUsenet(ctx, "99"); !errors.Is(err, ErrGone) {
		t.Fatalf("a job NZBGet has never heard of: %v", err)
	}
	if _, err := c.WatchUsenet(ctx, "not-a-number"); err == nil {
		t.Fatal("an id that is not a number was accepted")
	}

	// Finished: it is found in the history, with where it ended up.
	history := `[{"NZBID":7,"NZBName":"Film.2003","Status":"SUCCESS/ALL","DestDir":"/final/Movies/Film.2003","FinalDir":""}]`
	done := client(t, "nzbget", fakeNZBGetWatch(t, rec, `[]`, `[]`, history, config), nil).(UsenetWatcher)
	job, err = done.WatchUsenet(ctx, "7")
	if err != nil || job.Queued || job.Status != "SUCCESS/ALL" || job.FinalDir != "/final/Movies/Film.2003" {
		t.Fatalf("history: %+v %v", job, err)
	}
	if err := done.PrepareUsenet(ctx, "7"); err != nil || len(rec.take()) != 0 {
		t.Fatalf("preparing a finished job should do nothing: %v", err)
	}
}

func TestOtherClientsCannotBeWatched(t *testing.T) {
	for _, kind := range []string{"transmission", "deluge", "rtorrent", "sabnzbd"} {
		srv := httptest.NewServer(http.NotFoundHandler())
		c := client(t, kind, srv, nil)
		if _, ok := c.(TorrentWatcher); ok {
			t.Errorf("%s claims it can say which pieces are here", kind)
		}
		if _, ok := c.(UsenetWatcher); ok {
			t.Errorf("%s claims its unfinished files can be found", kind)
		}
		srv.Close()
	}
}

func TestWhereUnfinishedDownloadsGo(t *testing.T) {
	ctx := context.Background()
	prefs := `{"save_path":"/done","temp_path_enabled":true,"temp_path":"/incomplete"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			_, _ = w.Write([]byte("Ok."))
			return
		}
		if r.URL.Path != "/api/v2/app/preferences" {
			t.Errorf("unexpected call %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(prefs))
	}))
	defer srv.Close()
	q := client(t, "qbittorrent", srv, nil).(UnfinishedFolder)
	if dir, err := q.UnfinishedDir(ctx); err != nil || dir != "/incomplete" {
		t.Fatalf("qBittorrent with a folder for unfinished torrents: %q %v", dir, err)
	}
	prefs = `{"save_path":"/done","temp_path_enabled":false,"temp_path":"/incomplete"}`
	if dir, err := q.UnfinishedDir(ctx); err != nil || dir != "/done" {
		t.Fatalf("qBittorrent without one: %q %v", dir, err)
	}
	for config, want := range map[string]string{
		`[{"Name":"DestDir","Value":"/final"},{"Name":"InterDir","Value":"/inter"}]`:           "/inter",
		`[{"Name":"DestDir","Value":"/final"},{"Name":"InterDir","Value":""}]`:                 "/final",
		`[{"Name":"DestDir","Value":"/final"},{"Name":"InterDir","Value":"${MainDir}/inter"}]`: "",
	} {
		n := client(t, "nzbget", fakeNZBGetWatch(t, &calls{}, `[]`, `[]`, `[]`, config), nil).(UnfinishedFolder)
		if dir, err := n.UnfinishedDir(ctx); err != nil || dir != want {
			t.Fatalf("NZBGet %s: %q %v, want %q", config, dir, err, want)
		}
	}
}
