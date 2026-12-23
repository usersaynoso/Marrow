package download

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// calls records what a fake client was asked to do, in order.
type calls struct {
	mu  sync.Mutex
	got []string
}

func (c *calls) add(s string) {
	c.mu.Lock()
	c.got = append(c.got, s)
	c.mu.Unlock()
}

func (c *calls) take() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.got
	c.got = nil
	return out
}

// run sends the four commands and returns what the client was asked.
func run(t *testing.T, c Client, id string, rec *calls) []string {
	t.Helper()
	ctl, ok := c.(Controller)
	if !ok {
		t.Fatalf("%T cannot pause, resume or reorder", c)
	}
	ctx := context.Background()
	if err := ctl.Pause(ctx, id); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if err := ctl.Resume(ctx, id); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if err := ctl.Move(ctx, id, true); err != nil {
		t.Fatalf("to the top: %v", err)
	}
	if err := ctl.Move(ctx, id, false); err != nil {
		t.Fatalf("to the bottom: %v", err)
	}
	return rec.take()
}

func same(t *testing.T, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("asked for\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// qBittorrent 5 renamed pause and resume to stop and start; version 4 only
// knows the old names.
func TestQBittorrentControl(t *testing.T) {
	for _, old := range []bool{false, true} {
		rec := &calls{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v2/auth/login" {
				_, _ = w.Write([]byte("Ok."))
				return
			}
			_ = r.ParseForm()
			name := strings.TrimPrefix(r.URL.Path, "/api/v2/torrents/")
			if old && (name == "stop" || name == "start") {
				http.NotFound(w, r)
				return
			}
			rec.add(r.Method + " " + name + " " + r.Form.Get("hashes"))
		}))
		want := []string{"POST stop abc", "POST start abc", "POST topPrio abc", "POST bottomPrio abc"}
		if old {
			want = []string{"POST pause abc", "POST resume abc", "POST topPrio abc", "POST bottomPrio abc"}
		}
		same(t, run(t, client(t, "qbittorrent", srv, nil), "abc", rec), want)
		srv.Close()
	}

	// With torrent queueing switched off there is no order to change: say so plainly.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			_, _ = w.Write([]byte("Ok."))
			return
		}
		http.Error(w, "Torrent queueing must be enabled", http.StatusConflict)
	}))
	defer srv.Close()
	err := client(t, "qbittorrent", srv, nil).(Controller).Move(context.Background(), "abc", true)
	if err == nil || !strings.Contains(err.Error(), "queueing") {
		t.Errorf("queueing off: %v", err)
	}
}

func TestTransmissionControl(t *testing.T) {
	rec := &calls{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Transmission-Session-Id") != "sid" {
			w.Header().Set("X-Transmission-Session-Id", "sid")
			w.WriteHeader(http.StatusConflict)
			return
		}
		var in struct {
			Method    string `json:"method"`
			Arguments struct {
				IDs []string `json:"ids"`
			} `json:"arguments"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		rec.add(in.Method + " " + strings.Join(in.Arguments.IDs, ","))
		_, _ = w.Write([]byte(`{"result":"success","arguments":{}}`))
	}))
	defer srv.Close()
	same(t, run(t, client(t, "transmission", srv, nil), "abc", rec),
		[]string{"torrent-stop abc", "torrent-start abc", "queue-move-top abc", "queue-move-bottom abc"})
}

func TestDelugeControl(t *testing.T) {
	rec := &calls{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Method string `json:"method"`
			Params []any  `json:"params"`
			ID     int    `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch in.Method {
		case "auth.login", "web.connected":
			_, _ = w.Write([]byte(`{"result":true,"error":null}`))
			return
		}
		p, _ := json.Marshal(in.Params)
		rec.add(in.Method + " " + string(p))
		_, _ = w.Write([]byte(`{"result":null,"error":null}`))
	}))
	defer srv.Close()
	// The ids go as a list: Deluge 1 only takes a list, and Deluge 2 takes either.
	same(t, run(t, client(t, "deluge", srv, nil), "abc", rec),
		[]string{`core.pause_torrent [["abc"]]`, `core.resume_torrent [["abc"]]`, `core.queue_top [["abc"]]`, `core.queue_bottom [["abc"]]`})
}

// rTorrent has no queue to reorder: its own priority (3 high, 1 low) is the
// nearest thing.
func TestRTorrentControl(t *testing.T) {
	rec := &calls{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s := string(b)
		method := s[strings.Index(s, "<methodName>")+12 : strings.Index(s, "</methodName>")]
		var params []string
		for _, part := range strings.Split(s, "<param><value>")[1:] {
			v := part[strings.Index(part, ">")+1:]
			params = append(params, v[:strings.Index(v, "<")])
		}
		rec.add(method + " " + strings.Join(params, " "))
		_, _ = w.Write([]byte(`<?xml version="1.0"?><methodResponse><params><param><value><i8>0</i8></value></param></params></methodResponse>`))
	}))
	defer srv.Close()
	same(t, run(t, client(t, "rtorrent", srv, nil), "abc", rec),
		[]string{"d.stop ABC", "d.start ABC", "d.priority.set ABC 3", "d.update_priorities ABC", "d.priority.set ABC 1", "d.update_priorities ABC"})
}

func TestSABnzbdControl(t *testing.T) {
	rec := &calls{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		rec.add(strings.TrimSpace(q.Get("mode") + " " + q.Get("name") + " " + q.Get("value") + " " + q.Get("value2")))
		_, _ = w.Write([]byte(`{"status":true}`))
	}))
	defer srv.Close()
	same(t, run(t, client(t, "sabnzbd", srv, nil), "SABnzbd_nzo_1", rec),
		[]string{"queue pause SABnzbd_nzo_1", "queue resume SABnzbd_nzo_1", "queue priority SABnzbd_nzo_1 1", "queue priority SABnzbd_nzo_1 -1"})
}

func TestNZBGetControl(t *testing.T) {
	rec := &calls{}
	answer := "true"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Method string `json:"method"`
			Params []any  `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		p, _ := json.Marshal(in.Params)
		rec.add(in.Method + " " + string(p))
		_, _ = w.Write([]byte(`{"result":` + answer + `}`))
	}))
	defer srv.Close()
	c := client(t, "nzbget", srv, nil)
	same(t, run(t, c, "4711", rec),
		[]string{`editqueue ["GroupPause","",[4711]]`, `editqueue ["GroupResume","",[4711]]`, `editqueue ["GroupMoveTop","",[4711]]`, `editqueue ["GroupMoveBottom","",[4711]]`})

	// NZBGet answers false when the job has already left its queue.
	answer = "false"
	if err := c.(Controller).Pause(context.Background(), "4711"); err == nil {
		t.Error("a refused command was reported as done")
	}
	if err := c.(Controller).Pause(context.Background(), "not-a-number"); err == nil {
		t.Error("a bad id was accepted")
	}
}

// A watch folder has nothing to pause.
func TestBlackholeHasNoControls(t *testing.T) {
	dir := t.TempDir()
	c, err := New(Config{Kind: "blackhole", Settings: map[string]string{"watch_dir": dir, "completed_dir": dir, "protocol": "torrent"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.(Controller); ok {
		t.Error("a watch folder claims it can pause downloads")
	}
}
