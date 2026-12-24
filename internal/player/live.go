package player

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/mediainfo"
	"github.com/usersaynoso/marrow/internal/storage"
)

// Live is a video that is still being downloaded. ffmpeg reads it through an
// address on this server that waits, instead of ending, whenever it catches
// up with the download.
type Live struct {
	Key  string // the same key rejoins the same session
	Name string
	Size int64 // 0 until it is known
	// BothEnds is set for an MP4 whose index is at its end.
	BothEnds bool
	// Open makes an address to read it from.
	Open func() (*Feed, error)
}

// Feed is one address a Live video can be read from.
type Feed struct {
	URL  string
	Done func()
	// Err says why the feed was cut short, or returns nil.
	Err func() error
}

// ErrNoSpace means repackaging would leave Marrow's data disk too full.
var ErrNoSpace = errors.New("There is not enough free space on Marrow's data disk to repackage this. It can be watched once it has finished. To watch it sooner, free some space there.")

const spaceEvery = 5 * time.Second

// roomFor reports whether more bytes can be written to the cache and still
// leave the disk some room: a twentieth of it, but at least 2 GiB and at most
// 10. Where the free space cannot be read, it is taken to be enough.
func (s *Service) roomFor(more int64) bool {
	look := s.Free
	if look == nil {
		look = storage.FreeAt
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	free, total, err := look(ctx, s.CacheDir)
	if err != nil || total <= 0 {
		return true
	}
	return free-more >= min(max(total/20, 2<<30), 10<<30)
}

// guard stops a live session, and clears away what it wrote, if the disk
// runs low. The download itself is probably filling the same one.
func (s *Service) guard(se *session, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-se.done:
			return
		case <-tick.C:
			if s.roomFor(0) {
				continue
			}
			se.full.Store(true)
			s.discard(se)
			return
		}
	}
}

// discard ends a session, unless something else already has.
func (s *Service) discard(se *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[se.id] == se {
		delete(s.sessions, se.id)
		s.stop(se)
	}
}

// ErrNotYet means too little has arrived to say what the video is.
var ErrNotYet = errors.New("not enough of the video has arrived yet")

// liveInput says how ffmpeg should read a live source: strictly from start to
// end. Left to itself it first goes looking for tags at the end of the file,
// which may be the last part to arrive. Only an MP4 with its index at the end
// has to be read from both ends, and it is not called ready until that end is
// here.
func (l *Live) liveInput() []string {
	if l.BothEnds && l.Size > 0 {
		return nil
	}
	return []string{"-seekable", "0"}
}

func (s *Service) probeLive(ctx context.Context, l *Live) (*mediainfo.Info, error) {
	key := fmt.Sprintf("live:%s:%d:%s", l.Key, l.Size, l.Name)
	s.mu.Lock()
	info, ok := s.probes[key]
	s.mu.Unlock()
	if ok {
		return info, nil
	}
	feed, err := l.Open()
	if err != nil {
		return nil, err
	}
	defer feed.Done()
	info, err = mediainfo.Probe(ctx, s.FFprobe, feed.URL, l.liveInput()...)
	if err != nil {
		if cut := feed.Err(); cut != nil {
			return nil, cut
		}
		if ctx.Err() != nil {
			return nil, ErrNotYet
		}
		return nil, err
	}
	s.mu.Lock()
	if s.probes == nil || len(s.probes) > 500 {
		s.probes = map[string]*mediainfo.Info{}
	}
	s.probes[key] = info
	s.mu.Unlock()
	return info, nil
}

// LiveInfo describes how a video that is still arriving can be played. It
// returns ErrNotYet when ctx runs out before enough of it is here.
func (s *Service) LiveInfo(ctx context.Context, l *Live) (*Playback, error) {
	p := &Playback{Title: l.Name, Size: l.Size, Audio: []Track{}}
	_, ffErr := exec.LookPath(s.FFmpeg)
	p.CanRemux = ffErr == nil
	ext := strings.ToLower(path.Ext(l.Name))
	info, err := s.probeLive(ctx, l)
	if errors.Is(err, mediainfo.ErrNoFFprobe) {
		p.DirectType = directType("", ext)
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	p.describe(info, ext)
	return p, nil
}

// LiveHLS begins, or rejoins, the repackaging of a video that is still
// arriving. It waits a while for the first segment; when ready is false there
// is nothing to play yet and the caller should ask again.
func (s *Service) LiveHLS(ctx context.Context, l *Live, audio int, wait time.Duration) (id string, ready bool, err error) {
	if _, err := exec.LookPath(s.FFmpeg); err != nil {
		return "", false, ErrNoFFmpeg
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	info, err := s.probeLive(ctx, l)
	if errors.Is(err, ErrNotYet) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if info.Video.MIME() == "" {
		return "", false, fmt.Errorf("no browser can decode %s video", info.Video.Codec)
	}
	audioIdx, err := pickAudio(info, audio)
	if err != nil {
		return "", false, err
	}
	se, err := s.liveSession(l, info, audioIdx)
	if err != nil {
		return "", false, err
	}
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	before := 0
	for {
		// Whether it has ended is read first: it may write its last segment
		// in between.
		failure, ended := se.failure(), se.finished()
		// ffmpeg gets through what has already arrived in a moment. Given
		// that moment, the player starts with all of it and not with one
		// segment, which it would run out of before it next looked.
		n := se.segments()
		settled := ended || n >= 10 || (n > 0 && n == before)
		before = n
		if failure == nil && n > 0 && settled {
			s.mu.Lock()
			se.played, se.last = true, time.Now()
			s.mu.Unlock()
			return se.id, true, nil
		}
		if failure == nil && ended {
			failure = errors.New("ffmpeg produced nothing to play")
		}
		if failure != nil {
			s.discard(se)
			return "", false, failure
		}
		select {
		case <-ctx.Done():
			return "", false, nil
		case <-tick.C:
		}
	}
}

// liveSession finds the running session for a video, or starts one.
func (s *Service) liveSession(l *Live, info *mediainfo.Info, audioIdx int) (*session, error) {
	key := fmt.Sprintf("live:%s:%s:%d", l.Key, l.Name, audioIdx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		s.sessions = map[string]*session{}
	}
	for id, se := range s.sessions {
		if se.key != key {
			continue
		}
		if se.failure() == nil || !se.played {
			// One that failed before it ever played is handed back, so its
			// reason is heard instead of being tried for ever.
			se.last = time.Now()
			return se, nil
		}
		delete(s.sessions, id)
		s.stop(se)
	}
	_ = os.MkdirAll(s.CacheDir, 0o750) // so that its disk can be asked about
	if !s.roomFor(l.Size) {
		return nil, ErrNoSpace
	}
	raw := make([]byte, 12)
	_, _ = rand.Read(raw)
	id := hex.EncodeToString(raw)
	dir := filepath.Join(s.CacheDir, id)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	feed, err := l.Open()
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	se := s.launch(&session{id: id, key: key, dir: dir, release: feed.Done, live: feed}, info, audioIdx, feed.URL, l.liveInput(), false)
	s.sessions[id] = se
	s.evictLocked()
	every := s.spaceEvery
	if every <= 0 {
		every = spaceEvery
	}
	go s.guard(se, every)
	return se, nil
}

// failure says why a session can go no further, or returns nil. ffmpeg takes
// a cut connection for the end of the file, so the feed is asked first.
func (se *session) failure() error {
	if se.full.Load() {
		return ErrNoSpace
	}
	if se.live != nil {
		if err := se.live.Err(); err != nil {
			return err
		}
	}
	if se.finished() {
		return se.err
	}
	return nil
}
