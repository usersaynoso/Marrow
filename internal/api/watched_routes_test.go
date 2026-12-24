package api

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
)

func TestWatchedIsPerPerson(t *testing.T) {
	e := newEnv(t)
	e.setup()
	exec := func(q string) {
		t.Helper()
		if _, err := e.app.DB.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO media_items (id, media_type, title, poster_url, added_at, updated_at) VALUES (1, 'movie', 'Film', 'p.jpg', 1, 1), (2, 'tv', 'Show', '', 1, 1)`)
	exec(`INSERT INTO seasons (id, media_item_id, season_number) VALUES (1, 2, 1)`)
	exec(`INSERT INTO episodes (id, media_item_id, season_id, season_number, episode_number, title) VALUES (1, 2, 1, 1, 1, 'One'), (2, 2, 1, 1, 2, 'Two')`)
	exec(`INSERT INTO media_files (id, media_item_id, episode_id, storage_backend_id, storage_key, created_at) VALUES (1, 1, NULL, 1, '/film.mp4', 1), (2, 2, 1, 1, '/one.mp4', 1), (3, 2, 2, 1, '/two.mp4', 1)`)
	e.app.Player.FFprobe = "/nonexistent/ffprobe"
	ann, bob := e.as(auth.RoleViewer), e.as(auth.RoleRequester)

	put := func(u *testEnv, path string, body map[string]any, want int) {
		t.Helper()
		if r := u.do("PUT", "/api/v1"+path, body, nil); r.code != want {
			t.Errorf("PUT %s %v: %d %s", path, body, r.code, r.body)
		}
	}
	put(ann, "/files/1/position", map[string]any{"position": 2472.5, "duration": 6000}, 204)
	put(ann, "/files/2/position", map[string]any{"position": 1000, "duration": 1000}, 204)
	put(ann, "/files/1/position", map[string]any{"position": -4}, 400)
	put(ann, "/files/99/position", map[string]any{"position": 100}, 404)

	type state struct {
		Watched []struct {
			EpisodeID *int64 `json:"episode_id"`
		} `json:"watched"`
		Positions []struct {
			Position float64 `json:"position"`
		} `json:"positions"`
	}
	in := func(u *testEnv, item int) (s state) {
		t.Helper()
		u.do("GET", fmt.Sprintf("/api/v1/library/%d/watched", item), nil, nil).json(t, &s)
		return s
	}
	position := func(u *testEnv, file int) (out struct {
		Position *float64 `json:"position"`
		Poster   string   `json:"poster_url"`
		Next     *struct {
			FileID int64 `json:"file_id"`
		} `json:"next"`
	}) {
		t.Helper()
		u.do("GET", fmt.Sprintf("/api/v1/files/%d/playback", file), nil, nil).json(t, &out)
		return out
	}
	if s := in(ann, 1); len(s.Positions) != 1 || s.Positions[0].Position != 2472.5 {
		t.Errorf("own position: %+v", s)
	}
	// Watched while it was still downloading: kept against the episode, with no
	// file, and picked up by the library copy.
	put(ann, "/library/2/position", map[string]any{"episode_id": 2, "position": 700, "duration": 3000}, 204)
	if p := position(ann, 3); p.Position == nil || *p.Position != 700 {
		t.Errorf("position kept before the import: %+v", p)
	}
	put(ann, "/library/2/position", map[string]any{"episode_id": 2, "position": 0, "duration": 3000}, 204)
	put(ann, "/library/2/position", map[string]any{"position": 700}, 404)                  // a series needs an episode
	put(ann, "/library/1/position", map[string]any{"episode_id": 2, "position": 700}, 404) // of that series
	put(ann, "/library/99/position", map[string]any{"position": 700}, 404)
	put(ann, "/library/1/position", map[string]any{"position": -1}, 400)
	if s := in(ann, 2); len(s.Watched) != 1 || *s.Watched[0].EpisodeID != 1 {
		t.Errorf("own mark: %+v", s)
	}
	if p := position(ann, 1); p.Position == nil || *p.Position != 2472.5 || p.Poster != "p.jpg" || p.Next != nil {
		t.Errorf("playback: %+v", p)
	}
	if p := position(ann, 2); p.Position != nil || p.Next == nil || p.Next.FileID != 3 {
		t.Errorf("playback of an episode: %+v", p)
	}
	if r := ann.do("GET", "/api/v1/watched/continue", nil, nil); !strings.Contains(string(r.body), `"title":"Film"`) {
		t.Errorf("continue: %s", r.body)
	}

	// Nobody else sees any of it, an admin included, nor can they change it.
	for _, u := range []*testEnv{bob, e} {
		if s := in(u, 1); len(s.Positions) != 0 {
			t.Errorf("someone else's position: %+v", s)
		}
		if s := in(u, 2); len(s.Watched) != 0 {
			t.Errorf("someone else's mark: %+v", s)
		}
		if p := position(u, 1); p.Position != nil {
			t.Error("playback gives someone else's position")
		}
		if r := u.do("GET", "/api/v1/watched/continue", nil, nil); strings.TrimSpace(string(r.body)) != "[]" {
			t.Errorf("continue: %s", r.body)
		}
		put(u, "/library/2/watched", map[string]any{"watched": false, "episode_ids": []int{1}}, 204)
		put(u, "/files/1/position", map[string]any{"position": 5, "duration": 6000}, 204)
		if r := u.do("DELETE", "/api/v1/library/1/position", nil, nil); r.code != 204 {
			t.Errorf("forget: %d", r.code)
		}
	}
	if len(in(ann, 1).Positions) != 1 || len(in(ann, 2).Watched) != 1 {
		t.Error("someone else changed it")
	}

	// By hand, a film as a whole and episodes by name.
	put(ann, "/library/1/watched", map[string]any{"watched": true}, 204)
	put(ann, "/library/2/watched", map[string]any{"watched": true}, 404)
	put(ann, "/library/2/watched", map[string]any{"watched": true, "episode_ids": []int{0}}, 404)
	put(ann, "/library/2/watched", map[string]any{"episode_ids": []int{2}}, 400)
	put(ann, "/library/2/watched", map[string]any{"watched": true, "episode_ids": []int{1, 2}}, 204)
	if s := in(ann, 1); len(s.Watched) != 1 || s.Watched[0].EpisodeID != nil || len(s.Positions) != 0 {
		t.Errorf("film by hand: %+v", s)
	}
	put(ann, "/library/2/watched", map[string]any{"watched": false, "episode_ids": []int{2}}, 204)
	if s := in(ann, 2); len(s.Watched) != 1 {
		t.Errorf("unmarked: %+v", s)
	}
	// The usual guards apply to the player's own reports.
	if r := ann.do("PUT", "/api/v1/files/1/position", map[string]any{"position": 100}, map[string]string{"X-Requested-With": ""}); r.code != 403 {
		t.Errorf("a save without the header: %d", r.code)
	}
	anon := &testEnv{t: t, app: e.app, srv: e.srv, h: e.h, remote: "203.0.113.77:1"}
	if r := anon.do("GET", "/api/v1/watched/continue", nil, nil); r.code != 401 {
		t.Errorf("anonymous: %d", r.code)
	}
}

func TestWatchedEventsReachOnlyTheirOwner(t *testing.T) {
	e := newEnv(t)
	e.setup()
	if _, err := e.app.DB.Exec(`INSERT INTO media_items (id, media_type, title, added_at, updated_at) VALUES (1, 'movie', 'Film', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(e.h)
	t.Cleanup(srv.Close) // after the listeners have hung up
	listen := func(u *testEnv) chan string {
		req, _ := http.NewRequest("GET", srv.URL+"/api/v1/events?topics=watched", nil)
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: u.cookie})
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		sc, out := bufio.NewScanner(res.Body), make(chan string, 20)
		for sc.Scan() && !strings.Contains(sc.Text(), "connected") {
		}
		go func() {
			for sc.Scan() {
				if strings.HasPrefix(sc.Text(), "data: ") {
					out <- sc.Text()
				}
			}
		}()
		return out
	}
	ann, bob := e.as(auth.RoleViewer), e.as(auth.RoleRequester)
	forAnn, forBob := listen(ann), listen(bob)
	ann.do("PUT", "/api/v1/library/1/watched", map[string]any{"watched": true}, nil)
	select {
	case got := <-forAnn:
		if got != `data: {"media_item_id":1}` {
			t.Errorf("event: %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("no event for the person whose mark changed")
	}
	select {
	case got := <-forBob:
		t.Errorf("someone else was told: %s", got)
	case <-time.After(300 * time.Millisecond):
	}
}
