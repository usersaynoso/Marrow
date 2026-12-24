package player

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// growing serves the start of a film and then holds the connection open, as
// a download that has stalled does. cut ends it as a cancelled one would.
func growing(t *testing.T) (l *Live, cut func()) {
	t.Helper()
	film, err := os.ReadFile(sample(t, "film.mkv", "-c:a", "aac", "-t", "30"))
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var failed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(film[:len(film)*2/3])
		w.(http.Flusher).Flush()
		select {
		case <-stop:
			failed.Store(true)
			panic(http.ErrAbortHandler)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	return &Live{Key: "1", Name: "film.mkv", Size: int64(len(film)), Open: func() (*Feed, error) {
		return &Feed{URL: srv.URL, Done: func() {}, Err: func() error {
			if failed.Load() {
				return errors.New("cancelled")
			}
			return nil
		}}, nil
	}}, func() { close(stop) }
}

func (e *env) watchLive(t *testing.T, l *Live) (id string, err error) {
	t.Helper()
	for range 20 {
		id, ready, err := e.svc.LiveHLS(e.ctx, l, -1, 2*time.Second)
		if err != nil || ready {
			return id, err
		}
	}
	t.Fatal("it never became ready")
	return "", nil
}

func cacheEmpties(t *testing.T, e *env) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if left, _ := os.ReadDir(e.svc.CacheDir); len(left) == 0 {
			return
		}
	}
	left, _ := os.ReadDir(e.svc.CacheDir)
	t.Fatalf("the cache folder still holds %v", left)
}

func TestALiveSessionNeedsRoomOnTheDisk(t *testing.T) {
	l, _ := growing(t)
	e := newEnv(t)
	var free atomic.Int64
	e.svc.Free = func(context.Context, string) (int64, int64, error) { return free.Load(), 40 << 30, nil }
	e.svc.spaceEvery = 20 * time.Millisecond

	// Above the floor, but not once a copy of the film is on it.
	free.Store(2<<30 + 10)
	if _, err := e.watchLive(t, l); !errors.Is(err, ErrNoSpace) || e.svc.Sessions() != 0 {
		t.Fatalf("it should not start: %v", err)
	}
	cacheEmpties(t, e)

	free.Store(20 << 30)
	id, err := e.watchLive(t, l)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.svc.CacheDir, id, "index.m3u8")); err != nil {
		t.Fatal(err)
	}
	// The disk fills while it plays: it stops, and gives back what it used.
	free.Store(1 << 30)
	cacheEmpties(t, e)
	if e.svc.Sessions() != 0 {
		t.Fatal("the session is still open")
	}
	r := get(t, func(w http.ResponseWriter, r *http.Request) { e.svc.HLSServe(w, r, id, "index.m3u8") }, "/index.m3u8", nil)
	if r.Code != http.StatusGone {
		t.Fatalf("playlist: %d", r.Code)
	}
	if _, err := e.watchLive(t, l); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("asked again it should say why: %v", err)
	}
}

func TestTheRoomKeptFree(t *testing.T) {
	var free, total int64
	var failure error
	s := &Service{Free: func(context.Context, string) (int64, int64, error) { return free, total, failure }}
	for _, c := range []struct {
		free, total int64
		ok          bool
	}{
		{3 << 30, 20 << 30, true}, {1 << 30, 20 << 30, false}, // at least 2 GiB
		{6 << 30, 100 << 30, true}, {4 << 30, 100 << 30, false}, // a twentieth
		{11 << 30, 8 << 40, true}, {9 << 30, 8 << 40, false}, // at most 10 GiB
	} {
		if free, total = c.free, c.total; s.roomFor(0) != c.ok {
			t.Errorf("%d GiB free of %d: want %v", free>>30, total>>30, c.ok)
		}
	}
	if free, failure = 0, errors.New("not reported here"); !s.roomFor(0) {
		t.Error("where free space cannot be read, playback must not be refused")
	}
}

func TestLiveSessionsLeaveNothingBehind(t *testing.T) {
	ends := map[string]func(e *env, cut func()){
		"cancelled": func(e *env, cut func()) {
			cut()
			for end := time.Now().Add(5 * time.Second); e.svc.Sessions() > 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				_ = e.svc.Reap(e.ctx) // the viewer has gone too, so nothing else asks
			}
		},
		"idle": func(e *env, _ func()) {
			e.svc.mu.Lock()
			for _, se := range e.svc.sessions {
				se.last = time.Now().Add(-4 * time.Minute)
			}
			e.svc.mu.Unlock()
			_ = e.svc.Reap(e.ctx)
		},
		"shut down": func(e *env, _ func()) { e.svc.Close() },
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			l, cut := growing(t)
			e := newEnv(t)
			if _, err := e.watchLive(t, l); err != nil {
				t.Fatal(err)
			}
			end(e, cut)
			cacheEmpties(t, e)
			if e.svc.Sessions() != 0 {
				t.Fatal("the session is still open")
			}
		})
	}
}
