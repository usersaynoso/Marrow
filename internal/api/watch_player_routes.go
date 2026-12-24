package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/mediafiles"
	"github.com/usersaynoso/marrow/internal/player"
	"github.com/usersaynoso/marrow/internal/watch"
)

// How long a request waits for enough of the video to arrive before it is
// told to ask again. Shorter than any usual reverse proxy's patience.
const watchPatience = 12 * time.Second

// watchPlayerRoutes are what Marrow's own web player uses to play a download
// that has not finished. A browser cannot use the stream in watch_routes.go:
// it does not ask again after a 503, and it cannot open an MKV. So there are
// two ways for it to play:
//
//   - repackaged into HLS by ffmpeg, which reads the growing file through an
//     address that waits for bytes that have not arrived;
//   - an MP4 as it is, over a connection held open in the same way.
func (s *Server) watchPlayerRoutes() {
	feeds := &watchFeeds{watch: s.Watch, open: map[string]*watchFeed{}}
	// For ffmpeg on this machine only; the token is its credential.
	s.mux.HandleFunc("GET /api/v1/internal/watch/{token}", feeds.serve)

	live := func(id int64, season, episode int, st watch.Status) *player.Live {
		l := &player.Live{Key: fmt.Sprintf("%d:%d:%d", id, season, episode), Name: st.Name, BothEnds: st.IndexLast}
		if st.SizeKnown {
			l.Size = st.Size
		}
		l.Open = func() (*player.Feed, error) {
			if s.Files.Loopback == "" {
				return nil, errors.New("Marrow does not know its own address, so it cannot hand the video to ffmpeg")
			}
			return feeds.add(s.Files.Loopback, id, season, episode), nil
		}
		return l
	}

	// What a queue item is, for the page around the player.
	s.handle("GET /api/v1/queue/{id}/watch/about", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, season, episode, err := watchTarget(r)
		if err != nil {
			return err
		}
		about, err := s.watchAbout(r.Context(), id, season, episode)
		if err != nil {
			return err
		}
		return ok(w, about)
	})
	// How it can be played. playback is null while too little has arrived
	// to tell: ask again.
	s.handle("GET /api/v1/queue/{id}/watch/playback", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, season, episode, err := watchTarget(r)
		if err != nil {
			return err
		}
		st, err := s.Watch.Status(r.Context(), id, season, episode)
		if err != nil {
			return watchErr(err)
		}
		if !st.Ready {
			return ok(w, map[string]any{"playback": nil})
		}
		ctx, cancel := context.WithTimeout(r.Context(), watchPatience)
		defer cancel()
		p, err := s.Player.LiveInfo(ctx, live(id, season, episode, st))
		if errors.Is(err, player.ErrNotYet) {
			return ok(w, map[string]any{"playback": nil})
		}
		if err != nil {
			return playErr(watchErr(err))
		}
		// A browser given a file with its index at the front still reads on
		// to the end before it starts. Until all of it is here, only an MP4
		// with its index at the end (which has arrived, or it would not be
		// ready) plays as it is; the rest have to be repackaged.
		return ok(w, map[string]any{"playback": p, "direct_ready": st.Complete || st.IndexLast})
	})
	// Starts, or rejoins, repackaging. While ready is false there is
	// nothing to play yet: ask again.
	s.handle("POST /api/v1/queue/{id}/watch/hls", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, season, episode, err := watchTarget(r)
		if err != nil {
			return err
		}
		var in struct {
			Audio *int `json:"audio"`
		}
		_ = decode(r, &in)
		audio := -1
		if in.Audio != nil {
			audio = *in.Audio
		}
		st, err := s.Watch.Status(r.Context(), id, season, episode)
		if err != nil {
			return watchErr(err)
		}
		if !st.Ready {
			return ok(w, map[string]any{"ready": false, "url": ""})
		}
		session, ready, err := s.Player.LiveHLS(r.Context(), live(id, season, episode, st), audio, watchPatience)
		if errors.Is(err, player.ErrNoSpace) {
			return errf(http.StatusInsufficientStorage, "%v", err)
		}
		if err != nil {
			return playErr(watchErr(err))
		}
		url := ""
		if ready {
			url = fmt.Sprintf("/api/v1/queue/%d/watch/hls/%s/index.m3u8", id, session)
		}
		return ok(w, map[string]any{"ready": ready, "url": url})
	})
	s.handle("GET /api/v1/queue/{id}/watch/hls/{session}/{name}", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		s.Player.HLSServe(w, r, r.PathValue("session"), r.PathValue("name"))
		return nil
	})
	// The file as it is, held open while bytes are awaited.
	s.handle("GET /api/v1/queue/{id}/watch/file", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, season, episode, err := watchTarget(r)
		if err != nil {
			return err
		}
		st, err := s.Watch.Status(r.Context(), id, season, episode)
		if err != nil {
			return watchErr(err)
		}
		ct := "application/octet-stream"
		switch strings.ToLower(path.Ext(st.Name)) {
		case ".mp4", ".m4v", ".mov":
			ct = "video/mp4"
		case ".webm":
			ct = "video/webm"
		}
		w.Header().Set("Content-Type", ct)
		started, err := s.Watch.Feed(w, r, id, season, episode)
		if err != nil && started {
			panic(http.ErrAbortHandler) // cut the connection: this is not the end of the film
		}
		return watchErr(err)
	})
}

// watchFeeds are the addresses ffmpeg is reading unfinished downloads from.
type watchFeeds struct {
	watch *watch.Service
	mu    sync.Mutex
	open  map[string]*watchFeed
}

type watchFeed struct {
	id              int64
	season, episode int
	err             error
}

func (f *watchFeeds) add(loopback string, id int64, season, episode int) *player.Feed {
	raw := make([]byte, 24)
	_, _ = rand.Read(raw)
	token := hex.EncodeToString(raw)
	wf := &watchFeed{id: id, season: season, episode: episode}
	f.mu.Lock()
	f.open[token] = wf
	f.mu.Unlock()
	return &player.Feed{
		URL: loopback + "/api/v1/internal/watch/" + token,
		Done: func() {
			f.mu.Lock()
			delete(f.open, token)
			f.mu.Unlock()
		},
		Err: func() error {
			f.mu.Lock()
			defer f.mu.Unlock()
			return wf.err
		},
	}
}

func (f *watchFeeds) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	wf := f.open[r.PathValue("token")]
	f.mu.Unlock()
	if wf == nil || !mediafiles.SameMachine(r) || r.Header.Get("X-Forwarded-For") != "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	started, err := f.watch.Feed(w, r, wf.id, wf.season, wf.episode)
	if err == nil {
		return
	}
	code := http.StatusBadGateway
	var we *watch.Error
	if errors.As(err, &we) {
		code = we.Code
	}
	if code != http.StatusRequestedRangeNotSatisfiable {
		// Remembered before the connection is cut, because ffmpeg will take
		// the cut for the end of the file.
		f.mu.Lock()
		wf.err = err
		f.mu.Unlock()
	}
	if started {
		panic(http.ErrAbortHandler)
	}
	http.Error(w, err.Error(), code)
}

type watchEpisode struct {
	ID      int64  `json:"id"`
	Season  int    `json:"season"`
	Episode int    `json:"episode"`
	Title   string `json:"title"`
}

type watchAbout struct {
	ItemID   *int64         `json:"media_item_id"`
	Title    string         `json:"title"`
	Release  string         `json:"release_title"`
	Poster   string         `json:"poster_url"`
	Kind     string         `json:"media_type"`
	Status   string         `json:"status"`
	Episodes []watchEpisode `json:"episodes"` // what the download covers; empty for a film
	FileID   int64          `json:"file_id"`  // its file in the library once imported, else 0
}

func (s *Server) watchAbout(ctx context.Context, id int64, season, episode int) (*watchAbout, error) {
	row, found, err := s.DB.Row(ctx, `SELECT q.media_item_id, COALESCE(m.title, '') AS title, COALESCE(m.poster_url, '') AS poster_url, COALESCE(m.media_type, '') AS media_type, q.release_title, q.status, q.episode_ids FROM queue_items q LEFT JOIN media_items m ON m.id = q.media_item_id WHERE q.id = ?`, id)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errf(http.StatusNotFound, "That download is no longer in the queue.")
	}
	str := func(k string) string { v, _ := row[k].(string); return v }
	a := &watchAbout{Title: str("title"), Release: str("release_title"), Poster: str("poster_url"), Kind: str("media_type"), Status: str("status"), Episodes: []watchEpisode{}}
	if n, ok := row["media_item_id"].(int64); ok {
		a.ItemID = &n
	}
	var ids []int64
	_ = json.Unmarshal([]byte(str("episode_ids")), &ids)
	if len(ids) > 0 {
		args := make([]any, len(ids))
		for i, v := range ids {
			args[i] = v
		}
		rows, err := s.DB.QueryContext(ctx, `SELECT id, season_number, episode_number, title FROM episodes WHERE id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`) ORDER BY season_number, episode_number`, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var e watchEpisode
			if err := rows.Scan(&e.ID, &e.Season, &e.Episode, &e.Title); err != nil {
				return nil, err
			}
			a.Episodes = append(a.Episodes, e)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	// One file cannot be named for a pack until an episode is chosen.
	if len(a.Episodes) < 2 || season >= 0 {
		if a.FileID, _, err = s.WatchLibraryFile(ctx, id, season, episode); err != nil {
			return nil, err
		}
	}
	return a, nil
}
