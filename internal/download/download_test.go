package download

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A minimal single-file torrent. The info dict is "d6:lengthi5e4:name1:a12:piece lengthi1e6:pieces0:e".
const tinyTorrent = "d8:announce5:http:4:infod6:lengthi5e4:name1:a12:piece lengthi1e6:pieces0:ee"

const magnet = "magnet:?xt=urn:btih:ABCDEF0123456789ABCDEF0123456789ABCDEF01&dn=x"
const magnetHash = "abcdef0123456789abcdef0123456789abcdef01"

func mustHash(t *testing.T) string {
	t.Helper()
	h, err := InfoHash("", []byte(tinyTorrent))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestInfoHash(t *testing.T) {
	if h, err := InfoHash(magnet, nil); err != nil || h != magnetHash {
		t.Errorf("magnet hex: %s %v", h, err)
	}
	// Base32 form of twenty 0x00 bytes.
	if h, err := InfoHash("magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", nil); err != nil || h != strings.Repeat("0", 40) {
		t.Errorf("magnet base32: %s %v", h, err)
	}
	h := mustHash(t)
	if len(h) != 40 {
		t.Errorf("torrent hash: %s", h)
	}
	// The hash covers exactly the info dict: changing the announce must not move it.
	other := strings.Replace(tinyTorrent, "5:http:", "5:udp:/", 1)
	if h2, _ := InfoHash("", []byte(other)); h2 != h {
		t.Error("hash changed with the announce URL")
	}
	if _, err := InfoHash("", []byte("not a torrent")); err == nil {
		t.Error("garbage accepted")
	}
	if _, err := InfoHash("magnet:?dn=nohash", nil); err == nil {
		t.Error("hashless magnet accepted")
	}
}

func TestMapPath(t *testing.T) {
	m := [][2]string{{"/downloads", "/mnt/dl"}, {"/downloads/tv", "/mnt/tv/"}, {`D:\Done`, "/mnt/win"}}
	for in, want := range map[string]string{
		"/downloads/film/a.mkv": "/mnt/dl/film/a.mkv",
		"/downloads/tv/s/e.mkv": "/mnt/tv/s/e.mkv",
		"/downloadsX/a":         "/downloadsX/a",
		`D:\Done\Film\a.mkv`:    "/mnt/win/Film/a.mkv",
		"/elsewhere":            "/elsewhere",
	} {
		if got := MapPath(in, m); got != want {
			t.Errorf("MapPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func client(t *testing.T, kind string, srv *httptest.Server, extra map[string]string) Client {
	t.Helper()
	s := map[string]string{"url": srv.URL, "username": "u", "password": "p", "api_key": "key", "category": "marrow"}
	for k, v := range extra {
		s[k] = v
	}
	c, err := New(Config{Kind: kind, Settings: s, HTTP: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func find(items []Item, id string) *Item {
	for i := range items {
		if items[i].ID == id {
			return &items[i]
		}
	}
	return nil
}

func TestQBittorrent(t *testing.T) {
	logins, added, deleted := 0, "", ""
	expire := false
	mux := http.NewServeMux()
	authed := func(w http.ResponseWriter, r *http.Request) bool {
		c, err := r.Cookie("SID")
		if err != nil || c.Value != "s" || expire {
			expire = false
			w.WriteHeader(403)
			return false
		}
		return true
	}
	mux.HandleFunc("/api/v2/auth/login", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("username") != "u" || r.Form.Get("password") != "p" {
			w.Write([]byte("Fails."))
			return
		}
		logins++
		http.SetCookie(w, &http.Cookie{Name: "SID", Value: "s", Path: "/"})
		w.Write([]byte("Ok."))
	})
	mux.HandleFunc("/api/v2/app/version", func(w http.ResponseWriter, r *http.Request) {
		if authed(w, r) {
			w.Write([]byte("v5.0.0"))
		}
	})
	mux.HandleFunc("/api/v2/torrents/add", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		r.ParseMultipartForm(1 << 20)
		added = r.FormValue("urls") + "|" + r.FormValue("category") + "|" + r.FormValue("savepath")
		if f, _, err := r.FormFile("torrents"); err == nil {
			b, _ := io.ReadAll(f)
			added += "|file:" + string(b[:2])
		}
		w.Write([]byte("Ok."))
	})
	mux.HandleFunc("/api/v2/torrents/info", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		if r.URL.Query().Get("category") != "marrow" {
			w.Write([]byte("[]"))
			return
		}
		w.Write([]byte(`[
{"hash":"AAAA","name":"Done","state":"stalledUP","progress":1,"size":100,"content_path":"/downloads/Done","category":"marrow"},
{"hash":"bbbb","name":"Going","state":"downloading","progress":0.5,"size":200,"dlspeed":1000,"eta":100,"num_seeds":4,"save_path":"/downloads/","category":"marrow"},
{"hash":"cccc","name":"Stuck","state":"stalledDL","progress":0.1,"eta":8640000},
{"hash":"dddd","name":"Broken","state":"missingFiles"},
{"hash":"eeee","infohash_v1":"FFFF","infohash_v2":"eeee0000","name":"Hybrid","state":"downloading"},
{"hash":"abab","infohash_v1":"abab","infohash_v2":"","name":"Plain","state":"downloading"}]`))
	})
	mux.HandleFunc("/api/v2/torrents/delete", func(w http.ResponseWriter, r *http.Request) {
		if authed(w, r) {
			r.ParseForm()
			deleted = r.Form.Get("hashes") + "|" + r.Form.Get("deleteFiles")
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx := context.Background()

	c := client(t, "qbittorrent", srv, map[string]string{"directory": "/data"})
	if err := c.Test(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := c.Add(ctx, AddRequest{Title: "X", Magnet: magnet, Category: "marrow"})
	if err != nil || id != magnetHash || added != magnet+"|marrow|/data" {
		t.Errorf("add magnet: %s %v %q", id, err, added)
	}
	id, err = c.Add(ctx, AddRequest{Title: "X", Data: []byte(tinyTorrent), Category: "marrow"})
	if err != nil || id != mustHash(t) || !strings.HasSuffix(added, "|file:d8") {
		t.Errorf("add file: %s %v %q", id, err, added)
	}
	expire = true // the session dies: the next call must log in again
	items, err := c.Items(ctx)
	if err != nil || len(items) != 6 || logins != 2 {
		t.Fatalf("items: %v, %d items, %d logins", err, len(items), logins)
	}
	if it := find(items, "aaaa"); it == nil || it.State != StateCompleted || it.OutputPath != "/downloads/Done" {
		t.Errorf("completed: %+v", it)
	}
	if it := find(items, "bbbb"); it.State != StateDownloading || it.Stalled || it.OutputPath != "/downloads/Going" || it.Seeders != 4 {
		t.Errorf("downloading: %+v", it)
	}
	if it := find(items, "cccc"); !it.Stalled || it.ETASeconds != -1 {
		t.Errorf("stalled: %+v", it)
	}
	if it := find(items, "dddd"); it.State != StateFailed || it.Error == "" {
		t.Errorf("failed: %+v", it)
	}
	if it := find(items, "eeee"); it == nil || strings.Join(it.Aliases, ",") != "ffff,eeee0000" {
		t.Errorf("a hybrid torrent must answer to both its hashes: %+v", it)
	}
	if it := find(items, "abab"); it == nil || len(it.Aliases) != 0 {
		t.Errorf("a plain torrent has one ID: %+v", it)
	}
	if err := c.Remove(ctx, "aaaa", true); err != nil || deleted != "aaaa|true" {
		t.Errorf("remove: %v %q", err, deleted)
	}
	bad := client(t, "qbittorrent", srv, map[string]string{"password": "wrong"})
	if err := bad.Test(ctx); !errors.Is(err, ErrAuth) {
		t.Errorf("want ErrAuth, got %v", err)
	}
}

func TestTransmission(t *testing.T) {
	var last map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "u" || p != "p" {
			w.WriteHeader(401)
			return
		}
		if r.Header.Get("X-Transmission-Session-Id") != "sess" {
			w.Header().Set("X-Transmission-Session-Id", "sess")
			w.WriteHeader(409)
			return
		}
		json.NewDecoder(r.Body).Decode(&last)
		switch last["method"] {
		case "torrent-add":
			w.Write([]byte(`{"result":"success","arguments":{"torrent-added":{"hashString":"ABCD"}}}`))
		case "torrent-get":
			w.Write([]byte(`{"result":"success","arguments":{"torrents":[
{"hashString":"aa","name":"Done","status":6,"percentDone":1,"totalSize":10,"leftUntilDone":0,"downloadDir":"/dl","labels":["marrow"]},
{"hashString":"bb","name":"Stuck","status":4,"percentDone":0.2,"totalSize":10,"leftUntilDone":8,"isStalled":true,"downloadDir":"/dl/","labels":["marrow"]},
{"hashString":"cc","name":"Other","status":4,"totalSize":10,"leftUntilDone":8,"labels":["someone-else"]},
{"hashString":"dd","name":"Err","status":0,"totalSize":10,"leftUntilDone":8,"error":3,"errorString":"No data found","labels":["marrow"]}]}}`))
		default:
			w.Write([]byte(`{"result":"success","arguments":{}}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := client(t, "transmission", srv, nil)
	if err := c.Test(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := c.Add(ctx, AddRequest{Data: []byte(tinyTorrent), Category: "marrow", Dir: "/x"})
	args := last["arguments"].(map[string]any)
	if err != nil || id != "abcd" || args["metainfo"] == nil || args["download-dir"] != "/x" {
		t.Errorf("add: %s %v %v", id, err, args)
	}
	items, err := c.Items(ctx)
	if err != nil || len(items) != 3 {
		t.Fatalf("items: %v %d", err, len(items))
	}
	if it := find(items, "aa"); it.State != StateCompleted || it.OutputPath != "/dl/Done" {
		t.Errorf("done: %+v", it)
	}
	if it := find(items, "bb"); !it.Stalled || it.OutputPath != "/dl/Stuck" {
		t.Errorf("stalled: %+v", it)
	}
	if it := find(items, "dd"); it.State != StateFailed || it.Error != "No data found" {
		t.Errorf("failed: %+v", it)
	}
	if err := c.Remove(ctx, "aa", true); err != nil || last["arguments"].(map[string]any)["delete-local-data"] != true {
		t.Errorf("remove: %v %v", err, last)
	}
	if err := client(t, "transmission", srv, map[string]string{"password": "x"}).Test(ctx); !errors.Is(err, ErrAuth) {
		t.Errorf("want ErrAuth, got %v", err)
	}
}

func TestDeluge(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
			Params []any  `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		calls = append(calls, req.Method)
		_, cookieErr := r.Cookie("_session_id")
		reply := func(v string) { w.Write([]byte(`{"result":` + v + `,"error":null,"id":1}`)) }
		switch req.Method {
		case "auth.login":
			if req.Params[0] != "p" {
				reply("false")
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "_session_id", Value: "x", Path: "/"})
			reply("true")
		case "web.connected":
			reply("false")
		case "web.get_hosts":
			reply(`[["host1","127.0.0.1",58846,"localclient"]]`)
		default:
			if cookieErr != nil {
				w.Write([]byte(`{"result":null,"error":{"message":"Not authenticated","code":1},"id":1}`))
				return
			}
			switch req.Method {
			case "core.add_torrent_magnet":
				reply(`"` + strings.ToUpper(magnetHash) + `"`)
			case "label.add":
				w.Write([]byte(`{"result":null,"error":{"message":"Label already exists","code":4},"id":1}`))
			case "core.get_torrents_status":
				reply(`{"aa":{"name":"Done","state":"Seeding","progress":100,"total_size":5,"save_path":"/dl","label":"marrow","is_finished":true},
"bb":{"name":"Go","state":"Downloading","progress":40,"download_payload_rate":0,"num_seeds":0,"save_path":"/dl","label":"marrow"},
"cc":{"name":"Not ours","state":"Downloading","progress":40,"label":"other"}}`)
			case "daemon.info":
				reply(`"2.1.1"`)
			default:
				reply("null")
			}
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := client(t, "deluge", srv, nil)
	if err := c.Test(ctx); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(calls, ","); got != "auth.login,web.connected,web.get_hosts,web.connect,daemon.info" {
		t.Errorf("connect sequence: %s", got)
	}
	id, err := c.Add(ctx, AddRequest{Magnet: magnet, Category: "Marrow"})
	if err != nil || id != magnetHash {
		t.Errorf("add: %s %v", id, err)
	}
	items, err := c.Items(ctx)
	if err != nil || len(items) != 2 {
		t.Fatalf("items: %v %d", err, len(items))
	}
	if it := find(items, "aa"); it.State != StateCompleted || it.OutputPath != "/dl/Done" {
		t.Errorf("done: %+v", it)
	}
	if it := find(items, "bb"); it.Progress != 0.4 || !it.Stalled {
		t.Errorf("going: %+v", it)
	}
	if err := client(t, "deluge", srv, map[string]string{"password": "no"}).Test(ctx); !errors.Is(err, ErrAuth) {
		t.Errorf("want ErrAuth, got %v", err)
	}
}

func TestRTorrent(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		switch {
		case strings.Contains(string(b), "d.multicall2"):
			w.Write([]byte(`<?xml version="1.0"?><methodResponse><params><param><value><array><data>
<value><array><data><value><string>AA11</string></value><value><string>Done</string></value><value><i8>100</i8></value><value><i8>100</i8></value><value><i8>0</i8></value><value><i8>1</i8></value><value><i8>1</i8></value><value><string>marrow</string></value><value><string>/dl/Done</string></value><value><string></string></value><value><i8>3</i8></value><value><string>/dl</string></value></data></array></value>
<value><array><data><value>BB22</value><value>Half &amp; half</value><value><i8>100</i8></value><value><i8>50</i8></value><value><i8>10</i8></value><value><i8>0</i8></value><value><i8>1</i8></value><value><string>marrow</string></value><value><string></string></value><value><string></string></value><value><i8>2</i8></value><value><string>/dl/</string></value></data></array></value>
<value><array><data><value>CC33</value><value>Other</value><value><i8>1</i8></value><value><i8>0</i8></value><value><i8>0</i8></value><value><i8>0</i8></value><value><i8>1</i8></value><value><string>tv-sonarr</string></value><value><string></string></value><value><string></string></value><value><i8>0</i8></value><value><string>/dl</string></value></data></array></value>
</data></array></value></param></params></methodResponse>`))
		case strings.Contains(string(b), "bad.method"):
			w.Write([]byte(`<methodResponse><fault><value><struct><member><name>faultCode</name><value><i4>-506</i4></value></member><member><name>faultString</name><value><string>Method not defined</string></value></member></struct></value></fault></methodResponse>`))
		default:
			w.Write([]byte(`<methodResponse><params><param><value><i4>0</i4></value></param></params></methodResponse>`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := client(t, "rtorrent", srv, nil)
	if err := c.Test(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := c.Add(ctx, AddRequest{Data: []byte(tinyTorrent), Category: "marrow", Dir: "/x & y"})
	last := bodies[len(bodies)-1]
	if err != nil || id != mustHash(t) || !strings.Contains(last, "load.raw_start") || !strings.Contains(last, "<base64>") || !strings.Contains(last, "d.custom1.set=marrow") || !strings.Contains(last, "d.directory.set=/x &amp; y") {
		t.Errorf("add: %s %v %s", id, err, last)
	}
	items, err := c.Items(ctx)
	if err != nil || len(items) != 2 {
		t.Fatalf("items: %v %d", err, len(items))
	}
	if it := find(items, "aa11"); it.State != StateCompleted || it.OutputPath != "/dl/Done" {
		t.Errorf("done: %+v", it)
	}
	if it := find(items, "bb22"); it.Name != "Half & half" || it.Progress != 0.5 || it.ETASeconds != 5 || it.OutputPath != "/dl/Half & half" || it.State != StateDownloading {
		t.Errorf("half: %+v", it)
	}
	if _, err := c.(*rtorrent).call(ctx, "bad.method"); err == nil || !strings.Contains(err.Error(), "Method not defined") {
		t.Errorf("fault: %v", err)
	}
	if err := c.Remove(ctx, "aa11", true); err != nil || !strings.Contains(bodies[len(bodies)-1], "d.erase") || !strings.Contains(bodies[len(bodies)-1], "AA11") {
		t.Errorf("remove: %v", err)
	}
	for _, b := range bodies {
		if strings.Contains(b, "execute") {
			t.Error("rTorrent must never be asked to run a command")
		}
	}
}

func TestSABnzbd(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseMultipartForm(1 << 20)
		if r.FormValue("apikey") != "key" {
			w.Write([]byte(`{"status":false,"error":"API Key Incorrect"}`))
			return
		}
		mode := r.FormValue("mode")
		seen = append(seen, mode+":"+r.FormValue("name")+":"+r.FormValue("value")+":"+r.FormValue("del_files"))
		switch {
		case mode == "addfile" || mode == "addurl":
			w.Write([]byte(`{"status":true,"nzo_ids":["SABnzbd_nzo_1"]}`))
		case mode == "queue" && r.FormValue("name") == "":
			w.Write([]byte(`{"queue":{"kbpersec":"2048.0","slots":[{"nzo_id":"q1","filename":"Going","status":"Downloading","percentage":"25","mb":"1000.0","mbleft":"750","timeleft":"0:10:05","cat":"marrow"},{"nzo_id":"q2","filename":"Wait","status":"Queued","percentage":"0","mb":"1","timeleft":"1:00:00:00"}]}}`))
		case mode == "history" && r.FormValue("name") == "":
			w.Write([]byte(`{"history":{"slots":[{"nzo_id":"h1","name":"Done","status":"Completed","storage":"/complete/Done","bytes":500},{"nzo_id":"h2","name":"Bad","status":"Failed","fail_message":"Unpacking failed, archive requires a password"},{"nzo_id":"h3","name":"Busy","status":"Extracting"}]}}`))
		default:
			w.Write([]byte(`{"status":true}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := client(t, "sabnzbd", srv, nil)
	if err := c.Test(ctx); err != nil {
		t.Fatal(err)
	}
	if id, err := c.Add(ctx, AddRequest{Title: "A", Data: []byte("<nzb/>"), Category: "marrow"}); err != nil || id != "SABnzbd_nzo_1" {
		t.Errorf("addfile: %s %v", id, err)
	}
	if id, err := c.Add(ctx, AddRequest{Title: "A", URL: "http://x/a.nzb", Category: "marrow"}); err != nil || id != "SABnzbd_nzo_1" || !strings.Contains(seen[len(seen)-1], "addurl:http://x/a.nzb") {
		t.Errorf("addurl: %s %v %v", id, err, seen)
	}
	items, err := c.Items(ctx)
	if err != nil || len(items) != 5 {
		t.Fatalf("items: %v %d", err, len(items))
	}
	if it := find(items, "q1"); it.Progress != 0.25 || it.ETASeconds != 605 || it.SpeedBps != 2048*1024 || it.SizeBytes != 1000<<20 {
		t.Errorf("queue: %+v", it)
	}
	if it := find(items, "q2"); it.ETASeconds != 86400 || it.State != StateQueued {
		t.Errorf("day clock: %+v", it)
	}
	if it := find(items, "h1"); it.State != StateCompleted || it.OutputPath != "/complete/Done" {
		t.Errorf("history: %+v", it)
	}
	if it := find(items, "h2"); it.State != StateFailed || !strings.Contains(it.Error, "password") {
		t.Errorf("failed: %+v", it)
	}
	if it := find(items, "h3"); it.State != StateDownloading {
		t.Errorf("post-processing should not count as complete: %+v", it)
	}
	if err := c.Remove(ctx, "h1", true); err != nil || seen[len(seen)-1] != "history:delete:h1:1" {
		t.Errorf("remove: %v %v", err, seen[len(seen)-2:])
	}
	if err := client(t, "sabnzbd", srv, map[string]string{"api_key": "bad"}).Test(ctx); !errors.Is(err, ErrAuth) {
		t.Errorf("want ErrAuth, got %v", err)
	}
}

func TestNZBGet(t *testing.T) {
	var last struct {
		Method string `json:"method"`
		Params []any  `json:"params"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "u" || p != "p" {
			w.WriteHeader(401)
			return
		}
		json.NewDecoder(r.Body).Decode(&last)
		switch last.Method {
		case "version":
			w.Write([]byte(`{"result":"24.3"}`))
		case "append":
			w.Write([]byte(`{"result":42}`))
		case "listgroups":
			w.Write([]byte(`{"result":[{"NZBID":1,"NZBName":"Go","Status":"DOWNLOADING","FileSizeMB":100,"RemainingSizeMB":25,"Category":"Marrow"},{"NZBID":2,"NZBName":"Other","Status":"DOWNLOADING","Category":"tv"}]}`))
		case "history":
			w.Write([]byte(`{"result":[{"NZBID":3,"Name":"Done","Status":"SUCCESS/ALL","DestDir":"/inter/Done","FinalDir":"/final/Done","Category":"marrow"},{"NZBID":4,"Name":"Bad","Status":"FAILURE/HEALTH","Category":"marrow"}]}`))
		default:
			w.Write([]byte(`{"result":true}`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := client(t, "nzbget", srv, nil)
	if err := c.Test(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := c.Add(ctx, AddRequest{Title: "A/B", Data: []byte("<nzb/>"), Category: "marrow"})
	if err != nil || id != "42" || last.Params[0] != "A B.nzb" || last.Params[1] != "PG56Yi8+" || len(last.Params) != 10 {
		t.Errorf("append: %s %v %v", id, err, last.Params)
	}
	items, err := c.Items(ctx)
	if err != nil || len(items) != 3 {
		t.Fatalf("items: %v %d", err, len(items))
	}
	if it := find(items, "1"); it.Progress != 0.75 || it.State != StateDownloading {
		t.Errorf("group: %+v", it)
	}
	if it := find(items, "3"); it.State != StateCompleted || it.OutputPath != "/final/Done" {
		t.Errorf("history: %+v", it)
	}
	if it := find(items, "4"); it.State != StateFailed {
		t.Errorf("failed: %+v", it)
	}
	if err := c.Remove(ctx, "3", true); err != nil || last.Params[0] != "HistoryFinalDelete" {
		t.Errorf("remove: %v %v", err, last.Params)
	}
	if err := client(t, "nzbget", srv, map[string]string{"password": "x"}).Test(ctx); !errors.Is(err, ErrAuth) {
		t.Errorf("want ErrAuth, got %v", err)
	}
}

func TestBlackhole(t *testing.T) {
	watch, done := t.TempDir(), t.TempDir()
	ctx := context.Background()
	c, err := New(Config{Kind: "blackhole", Settings: map[string]string{"watch_dir": watch, "completed_dir": done, "settle_seconds": "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Test(ctx); err != nil {
		t.Fatal(err)
	}
	id, err := c.Add(ctx, AddRequest{Title: "Some.Film.2020.1080p: WEB", Data: []byte(tinyTorrent)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(watch, "Some.Film.2020.1080p WEB.torrent")); err != nil {
		t.Errorf("torrent not written: %v", err)
	}
	if _, err := c.Add(ctx, AddRequest{Title: "Mag", Magnet: magnet}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(watch, "Mag.magnet")); string(b) != magnet {
		t.Errorf("magnet file wrong: %q", b)
	}
	// The client finishes the download under a slightly different name.
	os.MkdirAll(filepath.Join(done, "Some.Film.2020.1080p.WEB"), 0o755)
	os.WriteFile(filepath.Join(done, "Some.Film.2020.1080p.WEB", "film.mkv"), []byte("12345"), 0o644)
	os.WriteFile(filepath.Join(done, "Half.Done.mkv.part"), []byte("1"), 0o644)
	items, err := c.Items(ctx)
	if err != nil || len(items) != 2 {
		t.Fatalf("items: %v %d", err, len(items))
	}
	it := find(items, id)
	if it == nil || it.State != StateCompleted || it.SizeBytes != 5 || !strings.HasSuffix(it.OutputPath, "Some.Film.2020.1080p.WEB") {
		t.Errorf("completed entry: %+v (id %s)", it, id)
	}
	for _, other := range items {
		if other.ID != id && other.State != StateDownloading {
			t.Errorf("partial file treated as complete: %+v", other)
		}
	}
	if err := c.Remove(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(done, "Some.Film.2020.1080p.WEB")); !os.IsNotExist(err) {
		t.Error("data not removed")
	}
	if _, err := os.Stat(filepath.Join(watch, "Some.Film.2020.1080p WEB.torrent")); !os.IsNotExist(err) {
		t.Error("watch file not withdrawn")
	}
	if _, err := New(Config{Kind: "blackhole", Settings: map[string]string{"watch_dir": watch}}); err == nil {
		t.Error("a blackhole without a completed folder should be refused")
	}
}
