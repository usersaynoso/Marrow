package download

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// qBittorrent 5.2 and later answer a good login with 204 and no body.
func TestQBittorrentLoginReplies(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		ok     bool
	}{
		{"old good", 200, "Ok.", true},
		{"old bad", 200, "Fails.", false},
		{"new good", 204, "", true},
		{"new bad", 401, "", false},
		{"empty 200", 200, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			q := &qbittorrent{base: base{url: srv.URL, http: srv.Client()}}
			err := q.login(context.Background())
			if tc.ok && err != nil {
				t.Fatalf("login failed: %v", err)
			}
			if !tc.ok && !errors.Is(err, ErrAuth) {
				t.Fatalf("want ErrAuth, got %v", err)
			}
		})
	}
}
