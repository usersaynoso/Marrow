// Package player serves library files to the built-in web player. A file the
// browser can read as it is, is streamed directly with range requests. A file
// whose codecs the browser can decode but whose container it cannot (most
// MKVs) is repackaged on the fly into HLS by ffmpeg, without re-encoding.
// Anything else is handed to Plex, Jellyfin or Emby: Marrow never transcodes.
package player

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/usersaynoso/marrow/internal/mediafiles"
	"github.com/usersaynoso/marrow/internal/mediainfo"
	"github.com/usersaynoso/marrow/internal/storage"
)

// Service is the player backend.
type Service struct {
	Files    *mediafiles.Service
	Log      *slog.Logger
	FFmpeg   string
	FFprobe  string
	CacheDir string // HLS segments are written here
	// Free reports the space left where dir is, and the size of that disk.
	// Nil means storage.FreeAt.
	Free func(ctx context.Context, dir string) (free, total int64, err error)

	spaceEvery time.Duration // how often a live session checks it; tests shorten it

	// stalls is set once ffmpeg has failed to start part-way through a file
	// it was reading slowly. Such starts are then made at full speed.
	stalls   atomic.Bool
	patience time.Duration // instead of stallAfter, in tests

	mu       sync.Mutex
	sessions map[string]*session
	probes   map[string]*mediainfo.Info
}

// Track is an audio track as the player sees it.
type Track struct {
	Index    int    `json:"index"`
	Codec    string `json:"codec"`
	MIME     string `json:"mime"` // "" when no browser decodes it
	Language string `json:"language"`
	Title    string `json:"title"`
	Channels int    `json:"channels"`
	Default  bool   `json:"default"`
}

// Playback tells the player what a file is and how it can be played.
type Playback struct {
	FileID    int64   `json:"file_id"`
	ItemID    int64   `json:"media_item_id"`
	Title     string  `json:"title"`
	Size      int64   `json:"size_bytes"`
	Duration  float64 `json:"duration"`
	Container string  `json:"container"`
	// DirectType is the MIME type to try for direct play, "" when the
	// container is one no browser opens.
	DirectType string  `json:"direct_type"`
	VideoCodec string  `json:"video_codec"`
	VideoMIME  string  `json:"video_mime"`
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	HDR        string  `json:"hdr"`
	Audio      []Track `json:"audio"`
	// CanRemux is false when ffmpeg is missing.
	CanRemux bool `json:"can_remux"`
	// Probed is false when ffprobe is missing: the player can only try.
	Probed    bool   `json:"probed"`
	Storage   string `json:"storage"`
	Remote    bool   `json:"remote"`
	Metered   bool   `json:"metered"`
	Encrypted bool   `json:"encrypted"`
}

func (s *Service) probe(ctx context.Context, l *mediafiles.Located) (*mediainfo.Info, error) {
	key := fmt.Sprintf("%d:%d:%s", l.ID, l.Size, l.Key)
	s.mu.Lock()
	info, ok := s.probes[key]
	s.mu.Unlock()
	if ok {
		return info, nil
	}
	src, done, err := s.Files.Source(ctx, l.ID)
	if err != nil {
		return nil, err
	}
	defer done()
	info, err = mediainfo.Probe(ctx, s.FFprobe, src)
	if err != nil {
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

func directType(container, ext string) string {
	switch {
	case container == "mp4" || ext == ".mp4" || ext == ".m4v" || ext == ".mov":
		return "video/mp4"
	case container == "webm" || ext == ".webm":
		return "video/webm"
	}
	return ""
}

// Info describes how a file can be played.
func (s *Service) Info(ctx context.Context, fileID int64) (*Playback, error) {
	l, err := s.Files.Locate(ctx, fileID)
	if err != nil {
		return nil, err
	}
	ext := strings.ToLower(path.Ext(l.Key))
	p := &Playback{FileID: l.ID, ItemID: l.ItemID, Title: l.Title, Size: l.Size, Container: l.Container, Audio: []Track{},
		Storage: l.Meta.Name, Remote: l.Meta.Remote, Metered: l.Meta.Metered, Encrypted: l.Meta.Encrypted}
	_, ffErr := exec.LookPath(s.FFmpeg)
	p.CanRemux = ffErr == nil
	info, err := s.probe(ctx, l)
	switch {
	case errors.Is(err, mediainfo.ErrNoFFprobe):
		p.DirectType = directType(l.Container, ext)
		return p, nil
	case err != nil:
		return nil, err
	}
	p.describe(info, ext)
	return p, nil
}

// describe fills in what a probe found.
func (p *Playback) describe(info *mediainfo.Info, ext string) {
	p.Probed = true
	p.Container, p.Duration = info.Container, info.Duration
	p.DirectType = directType(info.Container, ext)
	p.VideoCodec, p.VideoMIME = info.Video.Codec, info.Video.MIME()
	p.Width, p.Height, p.HDR = info.Video.Width, info.Video.Height, info.Video.HDR
	for _, a := range info.Audio {
		p.Audio = append(p.Audio, Track{Index: a.Index, Codec: a.Codec, MIME: a.MIME(), Language: a.Language, Title: a.Title, Channels: a.Channels, Default: a.Default})
	}
}

// Stream serves the file itself, honouring range requests. It is direct
// play, and with download set, a file download.
func (s *Service) Stream(w http.ResponseWriter, r *http.Request, fileID int64, download bool) error {
	l, err := s.Files.Locate(r.Context(), fileID)
	if err != nil {
		return err
	}
	f, err := storage.OpenFile(r.Context(), l.Backend, l.Key)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return errors.New("the file is missing from storage - it may have been moved or deleted outside Marrow")
		}
		return err
	}
	defer f.Close()
	name := path.Base(l.Key)
	ct := directType(l.Container, strings.ToLower(path.Ext(name)))
	if ct == "" {
		if ct = mime.TypeByExtension(path.Ext(name)); ct == "" {
			ct = "application/octet-stream"
		}
	}
	w.Header().Set("Content-Type", ct)
	if download {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", time.Time{}, f)
	return nil
}

// ---- HLS

type session struct {
	id      string
	key     string // file and audio track
	dir     string
	start   float64 // where in the file it begins, in seconds
	lead    float64 // see firstTime
	cmd     *exec.Cmd
	cancel  context.CancelFunc
	release func()
	done    chan struct{}
	err     error
	stderr  bytes.Buffer
	last    time.Time
	started time.Time
	// live is set when the file is still being downloaded (live.go).
	live *Feed
	// played is true once there was something to play.
	played bool
	// full is set when it was stopped to leave the disk some room.
	full atomic.Bool
}

func (se *session) finished() bool {
	select {
	case <-se.done:
		return true
	default:
		return false
	}
}

// playable reports whether there is a playlist with at least one segment.
func (se *session) playable() bool { return se.segments() > 0 }

func (se *session) segments() int {
	b, _ := os.ReadFile(filepath.Join(se.dir, "index.m3u8"))
	return bytes.Count(b, []byte(".m4s"))
}

// ErrNoFFmpeg means ffmpeg is not installed where Marrow looks.
var ErrNoFFmpeg = errors.New("ffmpeg is not available, so this file cannot be repackaged for the browser - install ffmpeg or set MARROW_FFMPEG")

const maxSessions = 4

// pickAudio returns the stream index of the audio track asked for, or with
// audio below zero the first one a browser can play. It is -1 for none.
func pickAudio(info *mediainfo.Info, audio int) (int, error) {
	for _, a := range info.Audio {
		if (audio < 0 || a.Index == audio) && a.MIME() != "" {
			return a.Index, nil
		}
	}
	if audio >= 0 {
		return -1, errors.New("that audio track cannot be played in a browser")
	}
	return -1, nil
}

// HLSStart begins (or rejoins) a remux of a file and returns its session id.
// audio is the stream index of the audio track to include, or -1 for the
// first one.
func (s *Service) HLSStart(ctx context.Context, fileID int64, audio int) (string, error) {
	id, _, err := s.HLSStartAt(ctx, fileID, audio, 0)
	return id, err
}

// HLSStartAt is HLSStart from part-way through: playback can begin at the
// given time, in seconds, without waiting for what comes before it. It also
// returns where the session really begins, at or a little before that time.
// Nothing earlier can be played from it, though its playlist still counts
// from the beginning of the file.
func (s *Service) HLSStartAt(ctx context.Context, fileID int64, audio int, at float64) (string, float64, error) {
	l, err := s.Files.Locate(ctx, fileID)
	if err != nil {
		return "", 0, err
	}
	info, err := s.probe(ctx, l)
	if err != nil {
		return "", 0, err
	}
	if info.Video.MIME() == "" {
		return "", 0, fmt.Errorf("no browser can decode %s video", info.Video.Codec)
	}
	audioIdx, err := pickAudio(info, audio)
	if err != nil {
		return "", 0, err
	}
	key := fmt.Sprintf("%d:%d:%d", fileID, l.Size, audioIdx)
	if info.Duration > 0 {
		at = min(at, info.Duration-10)
	}
	if !(at >= gapSeconds) { // so close to the beginning that skipping gains nothing
		at = 0
	}

	s.mu.Lock()
	if s.sessions == nil {
		s.sessions = map[string]*session{}
	}
	for _, se := range s.sessions {
		if se.key == key && (!se.finished() || se.err == nil) && se.covers(at) {
			se.last = time.Now()
			s.mu.Unlock()
			return se.id, se.start, s.await(ctx, se, startWait)
		}
	}
	s.mu.Unlock()

	if _, err := exec.LookPath(s.FFmpeg); err != nil {
		return "", 0, ErrNoFFmpeg
	}
	raw := make([]byte, 12)
	_, _ = rand.Read(raw)
	id := hex.EncodeToString(raw)
	dir := filepath.Join(s.CacheDir, id)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", 0, err
	}
	src, release, err := s.Files.Source(ctx, fileID)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", 0, err
	}

	start := func(throttle bool) *session {
		var input, output []string
		if throttle {
			// Read remote files only a little faster than they play, so a
			// few minutes' viewing does not download the whole film.
			input = []string{"-readrate", "4"}
		}
		if at > 0 {
			// A transport stream has no index, and a seek in one can land a
			// little late.
			seek := at
			if info.Container == "mpegts" {
				seek = max(0, at-15)
			}
			from := strconv.FormatFloat(seek, 'f', 3, 64)
			input = append(input, "-ss", from)
			// The times stay those of the whole file, and are written in the
			// segments themselves. Left to itself ffmpeg notes the offset once
			// in the header, which hls.js does not read. -copyts would keep
			// the times too, but with -readrate ffmpeg 8.0 then waits as long
			// as the part it skipped would take to play.
			output = []string{"-output_ts_offset", from, "-hls_segment_options", "movflags=+frag_discont"}
		}
		return s.launch(&session{id: id, key: key, dir: dir, release: release}, info, audioIdx, src, input, output)
	}
	restart := func(old *session) *session {
		old.cancel()
		<-old.done
		_ = os.RemoveAll(dir)
		_ = os.MkdirAll(dir, 0o750)
		return start(false)
	}

	partWay := at > 0
	throttle := l.Meta.Remote && !(partWay && s.stalls.Load())
	se := start(throttle)
	if throttle && partWay {
		// Should some ffmpeg still wait for the part it skipped, reading at
		// full speed is better than not playing.
		patience := s.patience
		if patience <= 0 {
			patience = stallAfter
		}
		if err = s.await(ctx, se, patience); errors.Is(err, errTooSlow) {
			se = restart(se)
			began := time.Now()
			err = s.await(ctx, se, startWait)
			// Slow storage is slow either way, and must not end the throttle
			// for everything that is played later.
			if err == nil && time.Since(began) < patience/2 && !s.stalls.Swap(true) {
				s.Log.Warn("this version of ffmpeg does not start when it is asked to begin part-way through a remote file and read it slowly, so Marrow will read such files at full speed until it is restarted")
			}
		}
	} else {
		err = s.await(ctx, se, startWait)
	}
	if err != nil && throttle && strings.Contains(se.stderr.String(), "readrate") {
		// An older ffmpeg without -readrate.
		se = restart(se)
		err = s.await(ctx, se, startWait)
	}
	if err == nil && at > 0 {
		se.start, se.lead, err = s.firstTime(ctx, dir)
		if err == nil && se.start > at+1 {
			err = errors.New("the file could not be opened part-way")
		}
	}
	if err != nil {
		se.cancel()
		<-se.done
		release()
		_ = os.RemoveAll(dir)
		if at > 0 && ctx.Err() == nil {
			// Not every file can be opened part-way: begin at the beginning.
			s.Log.Debug("playback could not start part-way", "file", fileID, "at", at, "err", err)
			return s.HLSStartAt(ctx, fileID, audio, 0)
		}
		return "", 0, err
	}
	s.mu.Lock()
	s.sessions[id] = se
	s.evictLocked()
	s.mu.Unlock()
	return id, se.start, nil
}

// launch starts ffmpeg repackaging src into se.dir. input holds options for
// how the source is read, and output any extra ones for how it is written.
func (s *Service) launch(se *session, info *mediainfo.Info, audioIdx int, src string, input, output []string) *session {
	args := append([]string{"-nostdin", "-v", "error"}, input...)
	args = append(args, "-i", src, "-map", fmt.Sprintf("0:%d", info.Video.Index))
	if audioIdx >= 0 {
		args = append(args, "-map", fmt.Sprintf("0:%d", audioIdx))
	}
	args = append(args, "-c", "copy", "-sn", "-dn", "-map_metadata", "-1", "-map_chapters", "-1")
	if info.Container == "mpegts" && slices.ContainsFunc(info.Audio, func(a mediainfo.Audio) bool { return a.Index == audioIdx && a.Codec == "aac" }) {
		args = append(args, "-bsf:a", "aac_adtstoasc") // MP4 stores AAC without the headers a transport stream has
	}
	if info.Video.Codec == "hevc" {
		args = append(args, "-tag:v", "hvc1") // the tag Safari insists on
	}
	args = append(args, "-f", "hls", "-hls_time", "6", "-hls_list_size", "0", "-hls_playlist_type", "event",
		"-hls_segment_type", "fmp4", "-hls_fmp4_init_filename", "init.mp4", "-hls_flags", "independent_segments",
		"-hls_segment_filename", filepath.Join(se.dir, "seg%05d.m4s"))
	args = append(append(args, output...), filepath.Join(se.dir, "index.m3u8"))
	cctx, cancel := context.WithCancel(context.Background())
	se.cancel, se.done = cancel, make(chan struct{})
	se.last, se.started = time.Now(), time.Now()
	se.cmd = exec.CommandContext(cctx, s.FFmpeg, args...)
	se.cmd.Env = mediainfo.Env()
	se.cmd.Stderr = &se.stderr
	if err := se.cmd.Start(); err != nil {
		se.err = err
		close(se.done)
		return se
	}
	go func() {
		err := se.cmd.Wait()
		if err != nil && cctx.Err() == nil {
			se.err = fmt.Errorf("ffmpeg could not repackage the file: %s", firstLine(se.stderr.String(), err.Error()))
		}
		close(se.done)
	}()
	return se
}

func firstLine(s, fallback string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return fallback
	}
	return s
}

const (
	// startWait is how long a file may take to start.
	startWait = 45 * time.Second
	// stallAfter is how long a throttled start part-way may take before it is
	// tried again at full speed.
	stallAfter = 6 * time.Second
)

var errTooSlow = errors.New("the file took too long to start - the storage it is on may be slow or unreachable")

// await waits until the session has a playlist with at least one segment, or
// returns errTooSlow after the time given.
func (s *Service) await(ctx context.Context, se *session, limit time.Duration) error {
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if se.playable() {
			return nil
		}
		select {
		case <-se.done:
			if se.playable() {
				return nil
			}
			if se.err != nil {
				return se.err
			}
			return errors.New("ffmpeg produced nothing to play")
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errTooSlow
		case <-tick.C:
		}
	}
}

var reHLSName = regexp.MustCompile(`^(index\.m3u8|init\.mp4|seg\d{5}\.m4s)$`)

// HLSServe serves a playlist or segment of a session.
func (s *Service) HLSServe(w http.ResponseWriter, r *http.Request, id, name string) {
	s.mu.Lock()
	se, ok := s.sessions[id]
	if ok {
		se.last = time.Now()
		if se.live != nil && strings.HasSuffix(name, ".m3u8") && se.failure() != nil {
			// The download was cut off part way: what ffmpeg wrote would
			// pass for the end of the film.
			delete(s.sessions, id)
			s.stop(se)
			ok = false
		}
	}
	s.mu.Unlock()
	if !ok || !reHLSName.MatchString(name) {
		// 410 tells the player the session is gone and to start a new one.
		http.Error(w, "this playback session has ended", http.StatusGone)
		return
	}
	switch {
	case strings.HasSuffix(name, ".m3u8"):
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		if se.start > 0 {
			b, err := os.ReadFile(filepath.Join(se.dir, name))
			if err != nil {
				http.Error(w, "this playback session has ended", http.StatusGone)
				return
			}
			_, _ = w.Write(withGap(b, se.start, se.lead))
			return
		}
	case strings.HasSuffix(name, ".mp4"):
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "private, max-age=3600")
	default:
		w.Header().Set("Content-Type", "video/iso.segment")
		w.Header().Set("Cache-Control", "private, max-age=3600")
	}
	http.ServeFile(w, r, filepath.Join(se.dir, name))
}

func (s *Service) stop(se *session) {
	se.cancel()
	go func() {
		<-se.done
		se.release()
		_ = os.RemoveAll(se.dir)
	}()
}

// evictLocked keeps the number of sessions, and so the disk they use, bounded.
func (s *Service) evictLocked() {
	if len(s.sessions) <= maxSessions {
		return
	}
	list := make([]*session, 0, len(s.sessions))
	for _, se := range s.sessions {
		list = append(list, se)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].last.Before(list[j].last) })
	for _, se := range list[:len(list)-maxSessions] {
		delete(s.sessions, se.id)
		s.stop(se)
	}
}

// Reap ends sessions nobody is watching. A running remux is polled by its
// player every few seconds, so silence means the tab has gone; a finished one
// costs only disk and is kept longer so a paused film can resume.
func (s *Service) Reap(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, se := range s.sessions {
		idle := now.Sub(se.last)
		// One whose download was cancelled has nothing to come back to.
		dead := se.live != nil && se.failure() != nil
		if dead || (se.finished() && idle > 45*time.Minute) || (!se.finished() && idle > 3*time.Minute) {
			delete(s.sessions, id)
			s.stop(se)
		}
	}
	return nil
}

// Sessions reports how many remux sessions are open.
func (s *Service) Sessions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

// Close ends every session and clears the cache. It runs at start-up too,
// to clear segments left by a crash.
func (s *Service) Close() {
	s.mu.Lock()
	for id, se := range s.sessions {
		delete(s.sessions, id)
		se.cancel()
		<-se.done
		se.release()
	}
	s.mu.Unlock()
	if s.CacheDir != "" {
		entries, _ := os.ReadDir(s.CacheDir)
		for _, e := range entries {
			_ = os.RemoveAll(filepath.Join(s.CacheDir, e.Name()))
		}
	}
}
