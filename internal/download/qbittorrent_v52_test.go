package download

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// qBittorrent 5.2 and later (WebAPI 2.14): a good login is 204 with a cookie
// named after the port, a bad one is 401, and torrents/add answers in JSON
// that names a failure_count even when nothing failed.
func TestQBittorrentNewAPI(t *testing.T) {
	logins, banned := 0, false
	addCode, addBody := 200, `{"added_torrent_ids":["`+magnetHash+`"],"failure_count":0,"pending_count":0,"success_count":1}`
	mux := http.NewServeMux()
	authed := func(w http.ResponseWriter, r *http.Request) bool {
		if c, err := r.Cookie("QBT_SID_8080"); err != nil || c.Value != "s" {
			w.WriteHeader(403)
			return false
		}
		return true
	}
	mux.HandleFunc("/api/v2/auth/login", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		switch {
		case banned:
			w.WriteHeader(403)
		case r.Form.Get("username") != "u" || r.Form.Get("password") != "p":
			w.WriteHeader(401)
		default:
			logins++
			http.SetCookie(w, &http.Cookie{Name: "QBT_SID_8080", Value: "s", Path: "/", HttpOnly: true})
			w.WriteHeader(204)
		}
	})
	mux.HandleFunc("/api/v2/app/version", func(w http.ResponseWriter, r *http.Request) {
		if authed(w, r) {
			w.Write([]byte("v5.3.1"))
		}
	})
	mux.HandleFunc("/api/v2/torrents/add", func(w http.ResponseWriter, r *http.Request) {
		if authed(w, r) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(addCode)
			w.Write([]byte(addBody))
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx := context.Background()

	c := client(t, "qbittorrent", srv, nil)
	if err := c.Test(ctx); err != nil {
		t.Fatalf("the session cookie was not kept after a 204 login: %v", err)
	}
	if id, err := c.Add(ctx, AddRequest{Title: "X", Magnet: magnet, Category: "marrow"}); err != nil || id != magnetHash {
		t.Errorf("a torrent that was added was reported as refused: %q %v", id, err)
	}
	// A magnet whose metadata is still being fetched: 202, pending.
	addCode, addBody = 202, `{"added_torrent_ids":[],"failure_count":0,"pending_count":1,"success_count":0}`
	if _, err := c.Add(ctx, AddRequest{Title: "X", Magnet: magnet, Category: "marrow"}); err != nil {
		t.Errorf("a pending torrent was reported as refused: %v", err)
	}
	// Every torrent refused: 409.
	addCode, addBody = 409, `{"added_torrent_ids":[],"failure_count":1,"pending_count":0,"success_count":0}`
	if _, err := c.Add(ctx, AddRequest{Title: "X", Magnet: magnet, Category: "marrow"}); err == nil {
		t.Error("a refused torrent was reported as added")
	}
	// The same refusal, should a version send it with a 200.
	addCode = 200
	if _, err := c.Add(ctx, AddRequest{Title: "X", Magnet: magnet, Category: "marrow"}); err == nil {
		t.Error("a refused torrent (200) was reported as added")
	}
	if logins != 1 {
		t.Errorf("logged in %d times, want once", logins)
	}

	if err := client(t, "qbittorrent", srv, map[string]string{"password": "wrong"}).Test(ctx); !errors.Is(err, ErrAuth) {
		t.Errorf("wrong password: want ErrAuth, got %v", err)
	}
	banned = true
	if err := client(t, "qbittorrent", srv, nil).Test(ctx); err == nil || errors.Is(err, ErrAuth) || !strings.Contains(err.Error(), "banned") {
		t.Errorf("ban: %v", err)
	}
}
