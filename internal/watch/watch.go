// Package watch lets a player read a film or episode while its download is
// still arriving. It works out which bytes of the video are really on disk
// and serves only those: an unwritten part of a file reads as zeros, which
// look like valid data and would wreck playback.
//
// qBittorrent and NZBGet can say what has arrived. Every other client can
// only be watched once the download has finished.
package watch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/download"
)

// Error is a refusal with the HTTP status it should be answered with.
type Error struct {
	Code int
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

func errf(code int, format string, args ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// Row is a queue row as this package needs it.
type Row struct {
	ID           int64
	Status       string // queue_items.status
	Protocol     string // torrent or usenet
	ClientID     int64
	ClientItemID string
	OutputPath   string // where the client said the finished download is
	Paused       bool
	// The row's episode when it covers exactly one, otherwise -1 and -1.
	Season, Episode int
	// Pack is set when the row covers more than one episode.
	Pack bool
}

// finished reports whether Marrow has seen the client call the download
// complete. A download that merely vanished from its client has not.
func (r *Row) finished() bool {
	return r.Status == "completed" || r.Status == "importing" || r.Status == "imported"
}

// Client is a download client with the path mappings that belong to it.
type Client struct {
	Name     string
	Kind     string
	Mappings [][2]string
	Client   download.Client
}

// LibraryFile is an imported file, read through Marrow's storage.
type LibraryFile struct {
	Name  string
	Size  int64
	R     io.ReaderAt
	Close func()
}

// Service keeps one Target per file being watched.
type Service struct {
	// Row returns a queue row, or nil when it is no longer in the queue.
	Row func(ctx context.Context, id int64) (*Row, error)
	// Client returns the row's download client, or nil when it was removed.
	Client func(ctx context.Context, id int64) (*Client, error)
	// Resume un-pauses a download through Marrow, so its own paused flag
	// stays in step with the client.
	Resume func(ctx context.Context, id int64) error
	// Library opens the imported file for a row, or returns nil.
	Library func(ctx context.Context, row *Row, season, episode int) (*LibraryFile, error)

	Now   func() time.Time
	Wait  time.Duration // how long a read waits for its first byte (15 s)
	Idle  time.Duration // an unused file is closed after this (15 min)
	Every time.Duration // the client is asked at most this often (1 s)
	Poll  time.Duration // how often a waiting read looks again (500 ms)

	// Windows cannot move or delete a file that is open, and the import
	// must win, so there a download can only be watched once finished.
	holdOpen func() bool
	// holeMap stands in for the filesystem's map of a file's holes.
	holeMap func(f *os.File, size int64) (runs []Range, block int64, err error)

	mu      sync.Mutex
	targets map[key]*Target
	chosen  map[key]string // files chosen by hand, by name
	stop    chan struct{}
}

type key struct {
	id              int64
	season, episode int
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func dur(d, fallback time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return fallback
}

func (s *Service) canHoldOpen() bool {
	if s.holdOpen != nil {
		return s.holdOpen()
	}
	return runtime.GOOS != "windows"
}

// Start begins closing files that have not been read for a while.
func (s *Service) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop != nil {
		return
	}
	s.stop = make(chan struct{})
	go func(stop chan struct{}) {
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				s.Sweep()
			}
		}
	}(s.stop)
}

// Close stops the sweeper and closes every open file.
func (s *Service) Close() {
	s.mu.Lock()
	if s.stop != nil {
		close(s.stop)
		s.stop = nil
	}
	all := s.targets
	s.targets = nil
	s.mu.Unlock()
	for _, t := range all {
		t.kill()
	}
}

// Sweep closes the files nobody has read for the idle time.
func (s *Service) Sweep() {
	cut := s.now().Add(-dur(s.Idle, 15*time.Minute))
	var idle []*Target
	s.mu.Lock()
	for k, t := range s.targets {
		if t.lastUsed().Before(cut) {
			delete(s.targets, k)
			idle = append(idle, t)
		}
	}
	s.mu.Unlock()
	for _, t := range idle {
		t.kill()
	}
}

func (s *Service) drop(t *Target) {
	s.mu.Lock()
	if s.targets[t.key] == t {
		delete(s.targets, t.key)
	}
	s.mu.Unlock()
	t.kill()
}

// target finds or makes the Target for one file of one queue row. A season
// or episode below zero means "not given": the row's only episode is used.
func (s *Service) target(ctx context.Context, id int64, season, episode int) (*Target, error) {
	if season < 0 || episode < 0 {
		season, episode = -1, -1
		row, err := s.Row(ctx, id)
		if err != nil {
			return nil, err
		}
		if row == nil {
			return nil, errGone()
		}
		season, episode = row.Season, row.Episode
	}
	k := key{id, season, episode}
	s.mu.Lock()
	defer s.mu.Unlock()
	if t := s.targets[k]; t != nil {
		return t, nil
	}
	if s.targets == nil {
		s.targets = map[key]*Target{}
	}
	t := &Target{svc: s, key: k, st: state{fileIndex: -1, moovAt: -1, streamable: true}}
	t.used = s.now()
	s.targets[k] = t
	return t, nil
}

// Choose settles which file of a download an episode is, when Marrow could
// not tell. name is one of the names in Status.Files.
func (s *Service) Choose(ctx context.Context, id int64, season, episode int, name string) error {
	st, err := s.Status(ctx, id, season, episode)
	if err != nil {
		return err
	}
	if !slices.Contains(st.Files, name) {
		return errf(400, "There is no such file to choose in this download.")
	}
	t, err := s.target(ctx, id, season, episode)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.chosen == nil {
		s.chosen = map[key]string{}
	}
	s.chosen[t.key] = name
	s.mu.Unlock()
	s.drop(t) // look again, with the answer
	return nil
}

func (s *Service) chosenFile(k key) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chosen[k]
}

func errGone() *Error { return errf(404, "That download is no longer in the queue.") }

// use runs fn on the target, retrying once if the sweeper closed it in the
// instant between finding it and using it.
func (s *Service) use(ctx context.Context, id int64, season, episode int, fn func(*Target) error) error {
	for range 2 {
		t, err := s.target(ctx, id, season, episode)
		if err != nil {
			return err
		}
		err = fn(t)
		var we *Error
		if errors.As(err, &we) && we.Code == 404 {
			s.drop(t)
		}
		if !errors.Is(err, errDead) {
			return err
		}
	}
	return errf(503, "Ask again in a moment.")
}

// Status reports what can be watched right now.
func (s *Service) Status(ctx context.Context, id int64, season, episode int) (Status, error) {
	var out Status
	err := s.use(ctx, id, season, episode, func(t *Target) error {
		if err := t.refresh(ctx, false); err != nil {
			return err
		}
		out = t.snapshot().status()
		return nil
	})
	return out, err
}

// Prepare asks the download client to fetch the video in playing order,
// then reports the status. It is safe to call again and again.
func (s *Service) Prepare(ctx context.Context, id int64, season, episode int) (Status, error) {
	var out Status
	err := s.use(ctx, id, season, episode, func(t *Target) error {
		if err := t.prepare(ctx); err != nil {
			return err
		}
		out = t.snapshot().status()
		return nil
	})
	return out, err
}

// ---------------------------------------------------------------- a target

var errDead = errors.New("watch: target closed")

// volume is a finished, stored RAR volume: bytes [start, end) of the video
// sit in the file at path, beginning at offset.
type volume struct {
	start, end int64
	path       string
	offset     int64
}

// state is everything known about the file. A refresh works on a copy and
// swaps it in whole, so readers never see it half-changed; the slices in
// it are replaced, never altered.
type state struct {
	name       string
	path       string
	size       int64 // the true size when sizeKnown, else an estimate
	sizeKnown  bool
	complete   bool
	growing    bool // NZBGet: the file fills from the start
	tailFirst  bool // torrents: the end is fetched early
	open       bool
	library    bool // served from the library, after the import
	ranges     []Range
	progress   float64
	client     string // the download client's own state
	reason     string
	streamable bool
	pack       bool     // the download covers several episodes
	unsure     bool     // which file is the episode asked for cannot be told
	byHand     bool     // it was chosen by hand
	files      []string // the names to choose from, when either is so

	fileIndex int // torrent: which file, or -1

	directWrite bool   // NZBGet wrote the video straight into one file
	nzbFileID   int64  // that file's id
	nzbName     string // and its real name, once NZBGet renames it
	nzbDone     int64  // bytes NZBGet says it has downloaded of it
	nzbSize     int64  // its size as NZBGet counts it (encoded)
	nzbLeft     int64  // and how much of that is still to come
	jobName     string
	sizeOnDisk  int64

	volumes   []volume
	moovAt    int64 // MP4 with its index last: where the index starts, or -1
	moovKnown bool
}

// Target is one file of one download, as a player sees it.
type Target struct {
	svc *Service
	key key

	// refreshMu lets one refresh run at a time and guards the fields
	// beneath it. It is never held while bytes are sent.
	refreshMu sync.Mutex
	refreshed time.Time
	lastErr   error
	rarHeads  map[string]rarSeen

	mu   sync.Mutex // st, used, dead
	st   state
	used time.Time
	dead bool

	// files is held for reading during each read from disk and for
	// writing to close, so a file cannot be closed part way through a read.
	files  sync.RWMutex
	f      io.ReaderAt
	osf    *os.File // f, when it is a file in the download folder
	closeF func()
	volMu  sync.Mutex
	vols   map[string]*os.File
}

func (t *Target) snapshot() state {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.st
}

func (t *Target) lastUsed() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.used
}

func (t *Target) touch() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.used = t.svc.now()
	return !t.dead
}

// kill closes the target for good. Whoever still holds it is told to fetch
// a fresh one.
func (t *Target) kill() {
	t.mu.Lock()
	t.dead = true
	t.st.open = false
	t.mu.Unlock()
	t.closeFiles()
}

func (t *Target) closeFiles() {
	t.files.Lock()
	defer t.files.Unlock()
	if t.closeF != nil {
		t.closeF()
	}
	t.f, t.osf, t.closeF = nil, nil, nil
	t.volMu.Lock()
	for _, f := range t.vols {
		f.Close()
	}
	t.vols = nil
	t.volMu.Unlock()
}

func (t *Target) setFile(f *os.File) {
	t.files.Lock()
	defer t.files.Unlock()
	if t.closeF != nil {
		t.closeF()
	}
	t.f, t.osf, t.closeF = f, f, func() { f.Close() }
}

// refresh asks the download client where things stand, at most once a
// second however many reads arrive.
func (t *Target) refresh(ctx context.Context, force bool) error {
	if !t.touch() {
		return errDead
	}
	t.refreshMu.Lock()
	defer t.refreshMu.Unlock()
	st := t.snapshot()
	if st.complete && st.open {
		return nil
	}
	now := t.svc.now()
	if !force && now.Sub(t.refreshed) < dur(t.svc.Every, time.Second) {
		return t.lastErr
	}
	t.refreshed = now
	err := t.load(ctx, &st)
	t.lastErr = err
	if ctx.Err() != nil {
		// Cut short because this caller went away. That is no answer for
		// the others, so the next one looks for itself.
		t.refreshed, t.lastErr = time.Time{}, nil
	}
	t.mu.Lock()
	if t.dead {
		t.mu.Unlock()
		t.closeFiles()
		return errDead
	}
	t.st = st
	t.mu.Unlock()
	return err
}

func (t *Target) load(ctx context.Context, st *state) error {
	row, err := t.svc.Row(ctx, t.key.id)
	if err != nil {
		return err
	}
	if row == nil {
		// Cancelled, or tidied away a day after its import. Either way
		// what is on disk can no longer be vouched for.
		t.forget(st)
		return errGone()
	}
	st.reason, st.streamable = "", true
	st.pack, st.unsure = row.Pack, false
	if !st.byHand {
		st.files = nil
	}
	st.tailFirst = row.Protocol == "torrent"
	if row.Status == "imported" && !st.open {
		return t.loadLibrary(ctx, st, row)
	}
	var cl *Client
	if row.ClientID > 0 {
		if cl, err = t.svc.Client(ctx, row.ClientID); err != nil {
			cl = nil
		}
	}
	if cl == nil {
		if row.finished() {
			return t.loadFinished(ctx, st, row, nil)
		}
		t.forget(st)
		return errf(409, "The download client this came from has been removed.")
	}
	if row.ClientItemID == "" && !row.finished() {
		// Not handed over yet. Asking a client about "no download in
		// particular" could be answered with somebody else's.
		st.reason = "This has not been handed to " + cl.Name + " yet."
		return nil
	}
	if !t.svc.canHoldOpen() && !row.finished() {
		st.streamable = false
		st.reason = "On Windows a download can only be watched once it has finished."
		return nil
	}
	switch c := cl.Client.(type) {
	case download.TorrentWatcher:
		err = t.loadTorrent(ctx, st, row, cl, c)
	case download.UsenetWatcher:
		err = t.loadUsenet(ctx, st, row, cl, c)
	default:
		if row.finished() {
			return t.loadFinished(ctx, st, row, cl)
		}
		st.streamable = false
		st.reason = cl.Name + " cannot say which parts of a download have arrived, so this can only be watched once it has finished."
		return nil
	}
	if err != nil {
		return err
	}
	t.openFile(st)
	if st.complete {
		st.volumes = nil
	} else if len(st.volumes) > 0 {
		all := append([]Range{}, st.ranges...)
		for _, v := range st.volumes {
			all = append(all, Range{v.start, v.end})
		}
		st.ranges = mergeRanges(all)
	}
	t.findMoov(st)
	return nil
}

// forget closes the file and stops calling it available.
func (t *Target) forget(st *state) {
	t.closeFiles()
	st.open, st.complete, st.ranges, st.volumes, st.path = false, false, nil, nil, ""
}

// whole marks the open file complete.
func whole(st *state) {
	st.complete, st.sizeKnown = true, true
	st.ranges = []Range{{0, st.size}}
	st.volumes = nil
}

// openFile opens the chosen file once it exists, and for a file that grows
// reads how far it has got.
func (t *Target) openFile(st *state) {
	if !st.open && st.path != "" {
		f, err := openRegular(st.path)
		if err == nil {
			t.setFile(f)
			st.open = true
		} else if !errors.Is(err, os.ErrNotExist) {
			st.reason = "Marrow could not open the file: " + err.Error()
		}
	}
	if !st.open || !st.growing || st.library {
		return
	}
	t.files.RLock()
	f := t.osf
	var size int64 = -1
	if f != nil {
		if fi, err := f.Stat(); err == nil {
			size = fi.Size()
		}
	}
	t.files.RUnlock()
	if size < 0 {
		return
	}
	st.sizeOnDisk = size
	if st.directWrite && !st.complete {
		// NZBGet made the file its full length at the outset; only some
		// of it has been written.
		if size > 0 {
			st.size, st.sizeKnown = size, true
		}
		st.ranges = t.writtenRanges(st, f)
		return
	}
	st.ranges = nil
	if size > 0 {
		st.ranges = []Range{{0, size}}
	}
	if st.complete {
		st.size, st.sizeKnown = size, true
	} else if size > st.size {
		st.size = size
	}
}

// writtenRanges are the written parts of a file NZBGet is filling in, from
// the filesystem's own map of its holes. That map is only believed when it
// agrees with what NZBGet says it has downloaded:
//
//   - A filesystem with large blocks can hide a missing article inside
//     blocks its neighbours touched, so those are refused outright.
//   - A file with no holes at all, while NZBGet still has some of it to
//     fetch, is on a filesystem that keeps no holes.
//   - More data than NZBGet has downloaded means the same.
//
// Whenever it cannot be believed, nothing is served: zeros must never be
// sent as film.
func (t *Target) writtenRanges(st *state, f *os.File) []Range {
	const cannotTell = "Marrow cannot tell which parts NZBGet has written, so this can only be watched once it has finished."
	refuse := func() []Range {
		st.reason, st.streamable = cannotTell, false
		return nil
	}
	size := st.sizeOnDisk
	holes := t.svc.holeMap
	if holes == nil {
		holes = dataRuns
	}
	t.files.RLock()
	runs, block, err := holes(f, size)
	t.files.RUnlock()
	if err != nil || block <= 0 || block > maxHoleBlock {
		return refuse()
	}
	var total int64
	for _, r := range runs {
		if r.Start < 0 || r.End > size || r.End <= r.Start {
			return refuse()
		}
		total += r.End - r.Start
	}
	if total >= size && st.nzbLeft > 0 {
		return refuse()
	}
	// NZBGet counts bytes as they are sent (yEnc), a little more than
	// the file's own; scale to the file's real length.
	expected := st.nzbDone
	if st.nzbSize > 0 {
		expected = int64(float64(st.nzbDone) * float64(size) / float64(st.nzbSize))
	}
	if total > expected+int64(len(runs))*2*block+1<<20+size/1000 {
		return refuse()
	}
	var out []Range
	for _, r := range runs {
		a, b := r.Start, r.End
		if a != 0 {
			a += edgeTrim
		}
		if b != size {
			b -= edgeTrim
		}
		if b > a {
			out = append(out, Range{a, b})
		}
	}
	return out
}

// latest is the row as it is now, for when a client no longer has the
// download. row was read before the client was asked, and in between the
// download may have finished, been imported and left the client.
func (t *Target) latest(ctx context.Context, row *Row) *Row {
	if row.finished() {
		return row
	}
	if now, err := t.svc.Row(ctx, t.key.id); err == nil && now != nil {
		return now
	}
	return row
}

// loadFinished serves a download the client has finished, from where the
// client left it or, once imported, from the library.
func (t *Target) loadFinished(ctx context.Context, st *state, row *Row, cl *Client) error {
	if st.open {
		if st.growing {
			t.openFile(st)
		}
		whole(st)
		return nil
	}
	if row.OutputPath != "" {
		if p, name := t.findFinished(st, row.OutputPath); p != "" {
			st.path, st.name = p, name
			t.openFile(st)
			if st.open {
				if fi, err := os.Stat(p); err == nil {
					st.size = fi.Size()
				}
				st.growing, st.progress = false, 1
				whole(st)
				return nil
			}
		}
	}
	if row.Status == "imported" {
		return t.loadLibrary(ctx, st, row)
	}
	st.path = ""
	if st.unsure {
		return nil
	}
	if row.OutputPath != "" {
		st.reason = "Marrow cannot see the finished download at " + row.OutputPath + ". It can be watched once it has been imported."
	} else {
		st.reason = "This can be watched once it has been imported."
	}
	return nil
}

func (t *Target) loadLibrary(ctx context.Context, st *state, row *Row) error {
	if t.svc.Library == nil {
		return errf(404, "That download has been imported.")
	}
	lf, err := t.svc.Library(ctx, row, t.key.season, t.key.episode)
	if err != nil {
		return err
	}
	if lf == nil {
		return errf(404, "That download has been imported, but its file is not in the library.")
	}
	t.files.Lock()
	if t.closeF != nil {
		t.closeF()
	}
	t.f, t.osf, t.closeF = lf.R, nil, lf.Close
	t.files.Unlock()
	st.name, st.size, st.path = lf.Name, lf.Size, ""
	st.unsure, st.byHand, st.files = false, false, nil // the library knows which episode it is
	st.open, st.library, st.growing, st.progress, st.client = true, true, false, 1, "imported"
	whole(st)
	return nil
}

// pread reads up to len(p) bytes of the video at pos: from the file, or
// past the end of a file still being unpacked, from a finished RAR volume.
func (t *Target) pread(st state, p []byte, pos int64) (int, error) {
	t.files.RLock()
	defer t.files.RUnlock()
	if t.f == nil {
		return 0, errDead
	}
	if len(st.volumes) == 0 || pos < st.sizeOnDisk {
		if len(st.volumes) > 0 && int64(len(p)) > st.sizeOnDisk-pos {
			p = p[:st.sizeOnDisk-pos]
		}
		n, err := t.f.ReadAt(p, pos)
		if n > 0 {
			err = nil
		}
		return n, err
	}
	for _, v := range st.volumes {
		if v.start <= pos && pos < v.end {
			f, err := t.volume(v.path)
			if err != nil {
				return 0, err
			}
			if int64(len(p)) > v.end-pos {
				p = p[:v.end-pos]
			}
			n, err := f.ReadAt(p, v.offset+pos-v.start)
			if n > 0 {
				err = nil
			}
			return n, err
		}
	}
	return 0, io.EOF
}

// volume opens a RAR volume once and keeps it. Callers hold files for
// reading, so it cannot be closed under them.
func (t *Target) volume(path string) (*os.File, error) {
	t.volMu.Lock()
	defer t.volMu.Unlock()
	if f := t.vols[path]; f != nil {
		return f, nil
	}
	f, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	if t.vols == nil {
		t.vols = map[string]*os.File{}
	}
	t.vols[path] = f
	return f, nil
}

// findMoov works out, for an MP4 whose index (moov) comes after its media
// (mdat), where that index starts: it cannot play until that end of the
// file has arrived.
func (t *Target) findMoov(st *state) {
	if st.moovKnown || !st.open {
		return
	}
	have := st.contiguous()
	var pos int64
	h := make([]byte, 16)
	for range 32 {
		if pos+16 > have {
			return // cannot tell yet
		}
		n, err := t.pread(*st, h, pos)
		if err != nil && n < 16 {
			return
		}
		if n < 16 || (pos == 0 && string(h[4:8]) != "ftyp") {
			break
		}
		size := int64(be32(h[:4]))
		kind := string(h[4:8])
		if size == 1 {
			u := uint64(be32(h[8:12]))<<32 | uint64(be32(h[12:16]))
			if u > 1<<62 {
				break
			}
			size = int64(u)
		}
		if kind == "moov" || size == 0 {
			break
		}
		if kind == "mdat" {
			if pos+size < st.size {
				st.moovAt = pos + size
			}
			break
		}
		if size < 8 {
			break
		}
		pos += size
	}
	st.moovKnown = true
}

func be32(b []byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

// prepare puts the download into a watchable order.
func (t *Target) prepare(ctx context.Context) error {
	if err := t.refresh(ctx, true); err != nil {
		return err
	}
	row, err := t.svc.Row(ctx, t.key.id)
	if err != nil {
		return err
	}
	if row == nil {
		return errGone()
	}
	st := t.snapshot()
	if st.complete || row.finished() || row.ClientID == 0 || row.ClientItemID == "" {
		return nil
	}
	cl, err := t.svc.Client(ctx, row.ClientID)
	if err != nil || cl == nil {
		return nil
	}
	resume := row.Paused
	switch c := cl.Client.(type) {
	case download.TorrentWatcher:
		if err := c.PrepareTorrent(ctx, row.ClientItemID, st.fileIndex); err != nil {
			if errors.Is(err, download.ErrGone) {
				return errf(404, "%s does not have that download.", cl.Name)
			}
			return errf(502, "%s: %v", cl.Name, err)
		}
		if hasAnyPrefix(st.client, "paused", "stopped") {
			resume = true
		}
	case download.UsenetWatcher:
		// It still plays if this fails, it just does not jump the queue.
		_ = c.PrepareUsenet(ctx, row.ClientItemID)
	default:
		return nil
	}
	if resume && t.svc.Resume != nil {
		// If it will not resume, what has arrived can still be watched,
		// and the status goes on showing the client's paused state.
		_ = t.svc.Resume(ctx, row.ID)
	}
	return t.refresh(ctx, true)
}
