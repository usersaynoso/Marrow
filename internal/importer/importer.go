// Package importer moves finished downloads into the library. It picks the
// real video out of whatever the download client left behind, refuses samples
// and fakes, names the file, hardlinks or uploads it into place, and retires
// the copy it replaces.
package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/mediafiles"
	"github.com/usersaynoso/marrow/internal/mediainfo"
	"github.com/usersaynoso/marrow/internal/naming"
	"github.com/usersaynoso/marrow/internal/release"
	"github.com/usersaynoso/marrow/internal/storage"
)

// Queue is the part of the download engine the importer reports to.
type Queue interface {
	Imported(ctx context.Context, queueID int64)
	FailImport(ctx context.Context, queueID int64, reason string, deleteData bool)
	History(ctx context.Context, event string, itemID int64, episodeIDs []int64, title string, size int64, details map[string]any)
}

// Subtitles is the part of the subtitle engine the importer uses.
type Subtitles interface {
	ImportSidecar(ctx context.Context, mediaFileID int64, videoStem, name string, data []byte) error
}

// Service imports downloads.
type Service struct {
	DB      *db.DB
	Log     *slog.Logger
	Hub     *events.Hub
	Store   *storage.Manager
	Files   *mediafiles.Service
	Queue   Queue
	Subs    Subtitles
	FFprobe string
	// Tier ranks a quality on an item's preset ladder.
	Tier func(ctx context.Context, presetID int64, resolution int, source string) int
	// Smaller reports whether the preset takes a copy of the same quality that
	// is fresh bytes in place of held bytes on disk. Nil means never.
	Smaller func(ctx context.Context, presetID int64, fresh, held int64) bool
	// Recompute refreshes an item's status after its files change.
	Recompute func(ctx context.Context, itemID int64)
	// AfterImport runs once a file is in the library (subtitles, media
	// server refresh). It is called on its own goroutine.
	AfterImport func(ctx context.Context, itemID int64, fileIDs []int64)
	// Probe is swappable in tests.
	Probe func(ctx context.Context, src string) (*mediainfo.Info, error)

	mu   sync.Mutex
	busy map[int64]bool
}

var (
	videoExt   = map[string]bool{".mkv": true, ".mp4": true, ".m4v": true, ".avi": true, ".mov": true, ".wmv": true, ".ts": true, ".m2ts": true, ".webm": true, ".mpg": true, ".mpeg": true, ".flv": true, ".divx": true, ".ogm": true}
	subExt     = map[string]bool{".srt": true, ".vtt": true}
	archiveExt = map[string]bool{".rar": true, ".zip": true, ".7z": true, ".r00": true, ".001": true}
	// Things no video release has any business containing.
	dangerExt = map[string]bool{".exe": true, ".scr": true, ".bat": true, ".cmd": true, ".com": true, ".lnk": true, ".msi": true, ".vbs": true, ".ps1": true, ".js": true, ".jar": true, ".apk": true, ".dmg": true}
	reSample  = regexp.MustCompile(`(?i)(^|[^a-z])sample([^a-z]|$)`)
	reTrailer = regexp.MustCompile(`(?i)(^|[^a-z])(trailer|teaser|featurette|preview)([^a-z]|$)`)
	extraDirs = map[string]bool{"sample": true, "samples": true, "extras": true, "extra": true, "featurettes": true, "behind the scenes": true, "deleted scenes": true, "interviews": true, "trailers": true, "shorts": true, "bonus": true, "proof": true, "screens": true}
)

type found struct {
	Path string // absolute
	Rel  string // relative to the download, slash separated
	Size int64
	Ext  string
}

func (f found) name() string { return filepath.Base(f.Path) }
func (f found) stem() string { return strings.TrimSuffix(f.name(), filepath.Ext(f.name())) }

// scan lists the files of a download, which may be one file or a folder.
func scan(root string) ([]found, error) {
	st, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return []found{{Path: root, Rel: st.Name(), Size: st.Size(), Ext: strings.ToLower(filepath.Ext(root))}}, nil
	}
	var out []found
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable corners are skipped, not fatal
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		out = append(out, found{Path: p, Rel: filepath.ToSlash(rel), Size: info.Size(), Ext: strings.ToLower(filepath.Ext(p))})
		if len(out) > 20000 {
			return errors.New("the download contains too many files")
		}
		return nil
	})
	return out, err
}

type sorted struct {
	videos   []found // real candidates, largest first
	samples  []found
	subs     []found
	archives int
	danger   []string
}

// classify separates the real videos from samples, extras and rubbish.
func classify(files []found) sorted {
	var s sorted
	var all []found
	for _, f := range files {
		switch {
		case videoExt[f.Ext]:
			all = append(all, f)
		case subExt[f.Ext]:
			s.subs = append(s.subs, f)
		case archiveExt[f.Ext]:
			s.archives++
		case dangerExt[f.Ext]:
			s.danger = append(s.danger, f.name())
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Size > all[j].Size })
	var biggest int64
	if len(all) > 0 {
		biggest = all[0].Size
	}
	for _, f := range all {
		inExtras := false
		parts := strings.Split(strings.ToLower(f.Rel), "/")
		for _, dir := range parts[:len(parts)-1] {
			if extraDirs[dir] {
				inExtras = true
			}
		}
		// A sample is small as well as named like one: "Sample" can be part
		// of a real title.
		small := f.Size < 250<<20 || f.Size*100 < biggest*15
		looksExtra := reSample.MatchString(f.stem()) || reTrailer.MatchString(f.stem())
		if inExtras || (looksExtra && small && len(all) > 1) || (reSample.MatchString(f.stem()) && f.Size < 100<<20) {
			s.samples = append(s.samples, f)
			continue
		}
		s.videos = append(s.videos, f)
	}
	return s
}

type queueRow struct {
	ID         int64
	ItemID     int64
	EpisodeIDs []int64
	Title      string
	Path       string
	Protocol   string
	Status     string
}

type item struct {
	ID        int64
	Type      string
	Title     string
	Year      int
	TmdbID    int64
	TvdbID    int64
	ImdbID    string
	Runtime   int64
	BackendID int64
	RootPath  string
	PresetID  int64
	Ordering  string
}

type episode struct {
	ID       int64
	Season   int
	Number   int
	DVDS     sql.NullInt64
	DVDE     sql.NullInt64
	Absolute sql.NullInt64
	AirDate  string
	Title    string
	Runtime  int64
	Wanted   bool // monitored
}

func (s *Service) loadQueue(ctx context.Context, id int64) (*queueRow, error) {
	var q queueRow
	var itemID sql.NullInt64
	var eps string
	err := s.DB.QueryRowContext(ctx, `SELECT id, media_item_id, episode_ids, release_title, output_path, protocol, status FROM queue_items WHERE id = ?`, id).
		Scan(&q.ID, &itemID, &eps, &q.Title, &q.Path, &q.Protocol, &q.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("that download is no longer in the queue")
	}
	if err != nil {
		return nil, err
	}
	q.ItemID = itemID.Int64
	_ = json.Unmarshal([]byte(eps), &q.EpisodeIDs)
	return &q, nil
}

func (s *Service) loadItem(ctx context.Context, id int64) (*item, error) {
	var it item
	var tmdb, tvdb, backend, preset sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT id, media_type, title, year, tmdb_id, tvdb_id, imdb_id, runtime_seconds, storage_backend_id, root_path, preset_id, ordering_type FROM media_items WHERE id = ?`, id).
		Scan(&it.ID, &it.Type, &it.Title, &it.Year, &tmdb, &tvdb, &it.ImdbID, &it.Runtime, &backend, &it.RootPath, &preset, &it.Ordering)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("the title this download was for is no longer in the library")
	}
	it.TmdbID, it.TvdbID, it.BackendID, it.PresetID = tmdb.Int64, tvdb.Int64, backend.Int64, preset.Int64
	return &it, err
}

func (s *Service) loadEpisodes(ctx context.Context, itemID int64) ([]episode, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, season_number, episode_number, dvd_season, dvd_episode, absolute_number, air_date, title, runtime_seconds, monitored FROM episodes WHERE media_item_id = ? ORDER BY season_number, episode_number`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []episode
	for rows.Next() {
		var e episode
		if err := rows.Scan(&e.ID, &e.Season, &e.Number, &e.DVDS, &e.DVDE, &e.Absolute, &e.AirDate, &e.Title, &e.Runtime, &e.Wanted); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// matchEpisodes works out which episodes a file holds.
func matchEpisodes(p *release.Release, eps []episode, ordering string) []episode {
	var out []episode
	add := func(match func(e episode) bool) {
		for _, e := range eps {
			if match(e) {
				out = append(out, e)
			}
		}
	}
	switch {
	case p.AirDate != "":
		add(func(e episode) bool { return e.AirDate == p.AirDate })
	case p.Season >= 0 && len(p.Episodes) > 0:
		for _, n := range p.Episodes {
			if ordering == "dvd" {
				before := len(out)
				add(func(e episode) bool {
					return e.DVDS.Valid && e.DVDE.Valid && int(e.DVDS.Int64) == p.Season && int(e.DVDE.Int64) == n
				})
				if len(out) > before {
					continue
				}
			}
			add(func(e episode) bool { return e.Season == p.Season && e.Number == n })
		}
	case p.Absolute > 0:
		add(func(e episode) bool { return e.Absolute.Valid && int(e.Absolute.Int64) == p.Absolute })
	case len(p.Episodes) > 0:
		// "Show - 05": an absolute number, or the only season there is.
		for _, n := range p.Episodes {
			before := len(out)
			add(func(e episode) bool { return e.Absolute.Valid && int(e.Absolute.Int64) == n && e.Season > 0 })
			if len(out) == before {
				add(func(e episode) bool { return e.Season == 1 && e.Number == n })
			}
		}
	}
	return out
}

// unit is one file to import and what it is.
type unit struct {
	file     found
	episodes []episode
	parsed   *release.Release
	info     *mediainfo.Info
}

// splitUnmonitored sets aside the files of a download that hold only
// unmonitored episodes: a season pack brings them along with the ones that
// were wanted. A download with no monitored episode in it at all was chosen
// by hand, so everything in it is kept.
func splitUnmonitored(units []unit) (keep, unwanted []unit) {
	for _, u := range units {
		wanted := len(u.episodes) == 0 // a film
		for _, e := range u.episodes {
			wanted = wanted || e.Wanted
		}
		if wanted {
			keep = append(keep, u)
		} else {
			unwanted = append(unwanted, u)
		}
	}
	if len(keep) == 0 {
		return units, nil
	}
	return keep, unwanted
}

// outcome is how an import ended.
type outcome struct {
	imported   []int64 // new media_files ids
	upgraded   bool
	linked     bool
	skipped    []string
	notes      []string
	quarantine string // needs a person
	fail       string // bad release: blocklist and replace
}

func (s *Service) claim(id int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy == nil {
		s.busy = map[int64]bool{}
	}
	if s.busy[id] {
		return false
	}
	s.busy[id] = true
	return true
}

func (s *Service) release(id int64) {
	s.mu.Lock()
	delete(s.busy, id)
	s.mu.Unlock()
}

// OnCompleted is the engine hook: import a download as soon as it finishes.
func (s *Service) OnCompleted(_ context.Context, queueID int64) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Hour)
		defer cancel()
		if err := s.Import(ctx, queueID, false); err != nil {
			s.Log.Warn("import did not run", "queue", queueID, "err", err)
		}
	}()
}

// ImportPending picks up downloads that finished while Marrow was not
// looking, or whose import was interrupted by a restart.
func (s *Service) ImportPending(ctx context.Context) error {
	rows, err := s.DB.Rows(ctx, `SELECT id FROM queue_items WHERE status = 'completed' OR (status = 'importing' AND updated_at < ?) ORDER BY id`, db.Now()-1800)
	if err != nil {
		return err
	}
	for _, r := range rows {
		id, _ := r["id"].(int64)
		if err := s.Import(ctx, id, false); err != nil && !errors.Is(err, errBusy) {
			s.Log.Warn("import did not run", "queue", id, "err", err)
		}
	}
	return nil
}

var errBusy = errors.New("that download is already being imported")

// Import brings one finished download into the library. force skips the
// checks a person can overrule: the length check and "already have a better
// copy".
func (s *Service) Import(ctx context.Context, queueID int64, force bool) error {
	if !s.claim(queueID) {
		return errBusy
	}
	defer s.release(queueID)
	q, err := s.loadQueue(ctx, queueID)
	if err != nil {
		return err
	}
	switch q.Status {
	case "completed", "quarantined", "importing":
	default:
		return fmt.Errorf("that download is %s, so there is nothing to import yet", q.Status)
	}
	_, _ = s.DB.ExecContext(ctx, `UPDATE queue_items SET status = 'importing', updated_at = ? WHERE id = ?`, db.Now(), q.ID)
	s.Hub.Publish(events.TopicQueue, map[string]any{"op": "importing", "id": q.ID, "item": q.ItemID})

	it, err := s.loadItem(ctx, q.ItemID)
	var out outcome
	if err != nil {
		out.quarantine = err.Error()
	} else {
		out = s.run(ctx, q, it, force)
	}

	switch {
	case out.fail != "":
		s.Log.Warn("import rejected a download", "release", q.Title, "reason", out.fail)
		s.Queue.FailImport(ctx, q.ID, out.fail, true)
	case out.quarantine != "":
		s.Log.Warn("import needs attention", "release", q.Title, "reason", out.quarantine)
		_, _ = s.DB.ExecContext(ctx, `UPDATE queue_items SET status = 'quarantined', quarantine_reason = ?, updated_at = ? WHERE id = ?`, out.quarantine, db.Now(), q.ID)
		s.Queue.History(ctx, "quarantined", q.ItemID, q.EpisodeIDs, q.Title, 0, map[string]any{"reason": out.quarantine})
		s.Hub.Publish(events.TopicQueue, map[string]any{"op": "quarantined", "id": q.ID, "item": q.ItemID})
		s.Hub.Notify("failure", "A download needs a look", q.Title+": "+out.quarantine, map[string]any{"item": q.ItemID})
	default:
		s.Queue.Imported(ctx, q.ID)
		if len(out.imported) > 0 {
			kind, title := "import", "Added to the library"
			if out.upgraded {
				kind, title = "upgrade", "Upgraded"
			}
			s.Hub.Notify(kind, title, it.Title+" ("+q.Title+")", map[string]any{"item": it.ID})
			if s.AfterImport != nil {
				go func() {
					bg, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
					defer cancel()
					s.AfterImport(bg, it.ID, out.imported)
				}()
			}
		}
	}
	return nil
}

// probe reads a file's streams; a missing ffprobe is not an error.
func (s *Service) probe(ctx context.Context, src string) (*mediainfo.Info, error) {
	if s.Probe != nil {
		return s.Probe(ctx, src)
	}
	if s.FFprobe == "" {
		return nil, mediainfo.ErrNoFFprobe
	}
	return mediainfo.Probe(ctx, s.FFprobe, src)
}

func human(seconds float64) string {
	m := int(seconds+30) / 60
	if m < 1 {
		return "under a minute"
	}
	if m == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", m)
}

func (s *Service) run(ctx context.Context, q *queueRow, it *item, force bool) (out outcome) {
	if it.BackendID == 0 || it.RootPath == "" {
		out.quarantine = "this title has no library folder - choose one on its page, then retry the import"
		return
	}
	if q.Path == "" {
		out.quarantine = "the download client did not say where it saved the download"
		return
	}
	files, err := scan(q.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			out.quarantine = fmt.Sprintf("Marrow cannot see the download at %s. If the download client runs in Docker or on another machine, add a remote path mapping under Settings > Download clients, then retry", q.Path)
		} else {
			out.quarantine = fmt.Sprintf("could not read the download: %v", err)
		}
		return
	}
	sorted := classify(files)
	if len(sorted.videos) == 0 {
		switch {
		case len(sorted.danger) > 0:
			out.fail = fmt.Sprintf("fake release: it contains %s and no video", sorted.danger[0])
		case sorted.archives > 0:
			out.quarantine = "the download is packed in archives. Unpack it where it is (or turn on unpacking in the download client), then retry the import"
		case len(sorted.samples) > 0:
			out.fail = "the download contains only a sample"
		default:
			out.fail = "the download contains no video files"
		}
		return
	}
	if len(sorted.danger) > 0 {
		out.notes = append(out.notes, "ignored "+sorted.danger[0])
	}

	// Work out what each video is.
	relParsed := release.Parse(q.Title)
	var units, unwanted []unit
	if it.Type == "movie" {
		units = []unit{{file: sorted.videos[0], parsed: release.Parse(sorted.videos[0].name())}}
	} else {
		eps, err := s.loadEpisodes(ctx, it.ID)
		if err != nil {
			out.quarantine = err.Error()
			return
		}
		byID := map[int64]episode{}
		for _, e := range eps {
			byID[e.ID] = e
		}
		for _, f := range sorted.videos {
			p := release.Parse(f.name())
			matched := matchEpisodes(p, eps, it.Ordering)
			if len(matched) == 0 {
				// Some packs name the episode only in the folder.
				dir := path.Base(path.Dir(f.Rel))
				if dir != "." && dir != "/" {
					if dp := release.Parse(dir); len(dp.Episodes) > 0 || dp.AirDate != "" {
						matched = matchEpisodes(dp, eps, it.Ordering)
					}
				}
			}
			if len(matched) == 0 && len(sorted.videos) == 1 && len(q.EpisodeIDs) > 0 {
				// One file for the episodes that were asked for.
				for _, id := range q.EpisodeIDs {
					if e, ok := byID[id]; ok {
						matched = append(matched, e)
					}
				}
			}
			if len(matched) == 0 {
				out.skipped = append(out.skipped, f.name()+" (could not tell which episode it is)")
				continue
			}
			units = append(units, unit{file: f, episodes: matched, parsed: p})
		}
		if len(units) == 0 {
			out.quarantine = "Marrow could not tell which episodes these files are: " + strings.Join(out.skipped, "; ")
			return
		}
	}

	only := len(units) == 1
	units, unwanted = splitUnmonitored(units)
	for _, u := range unwanted {
		out.skipped = append(out.skipped, u.file.name()+" (not monitored)")
	}

	b, meta, err := s.Store.Get(ctx, it.BackendID)
	if err != nil {
		out.quarantine = err.Error()
		return
	}
	var preset, custom string
	_ = s.DB.QueryRowContext(ctx, `SELECT naming_preset, naming_template FROM root_folders WHERE storage_backend_id = ? AND path = ?`, it.BackendID, it.RootPath).Scan(&preset, &custom)
	tmpl := naming.Template(preset, custom, it.Type)

	var badFiles []string
	for _, u := range units {
		if ctx.Err() != nil {
			out.quarantine = "the import was interrupted - retry it"
			return
		}
		info, perr := s.probe(ctx, u.file.Path)
		switch {
		case errors.Is(perr, mediainfo.ErrNotMedia):
			badFiles = append(badFiles, u.file.name())
			continue
		case perr != nil && !errors.Is(perr, mediainfo.ErrNoFFprobe):
			s.Log.Warn("could not probe a file", "file", u.file.name(), "err", perr)
		}
		u.info = info

		// A file far shorter than it should be is a sample or the wrong thing.
		expected := float64(it.Runtime)
		if it.Type == "tv" {
			expected = 0
			for _, e := range u.episodes {
				expected += float64(e.Runtime)
			}
		}
		if !force && info != nil && info.Duration > 0 && expected >= 600 && info.Duration < expected*0.4 {
			out.quarantine = fmt.Sprintf("%s is %s long but should be about %s - probably a sample or the wrong file. Retry with \"import anyway\" if it is right", u.file.name(), human(info.Duration), human(expected))
			return
		}

		res, err := s.place(ctx, q, it, b, meta, tmpl, u, relParsed, force)
		if err != nil {
			out.quarantine = err.Error()
			return
		}
		if res.skip != "" {
			out.skipped = append(out.skipped, res.skip)
			continue
		}
		out.imported = append(out.imported, res.fileIDs...)
		out.upgraded = out.upgraded || res.upgraded
		out.linked = out.linked || res.linked
		s.importSubs(ctx, res.fileIDs, u, sorted, only)
	}
	if len(badFiles) > 0 && len(out.imported) == 0 && len(out.skipped) == 0 {
		out.fail = fmt.Sprintf("fake or damaged release: %s is not a playable video", badFiles[0])
		return
	}
	for _, f := range badFiles {
		out.skipped = append(out.skipped, f+" (not a playable video)")
	}
	// Nothing else needs the unmonitored files of a Usenet download. A
	// torrent keeps its own, because it is still seeding them.
	if q.Protocol != "torrent" {
		for _, u := range unwanted {
			if err := os.Remove(u.file.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				s.Log.Warn("could not delete an unmonitored episode from a download", "file", u.file.name(), "err", err)
			}
		}
	}

	if s.Recompute != nil {
		s.Recompute(ctx, it.ID)
	}
	var epIDs []int64
	for _, u := range units {
		for _, e := range u.episodes {
			epIDs = append(epIDs, e.ID)
		}
	}
	details := map[string]any{"files": len(out.imported)}
	if out.linked {
		details["hardlinked"] = true
	}
	if len(out.skipped) > 0 {
		details["skipped"] = out.skipped
	}
	switch {
	case len(out.imported) == 0:
		details["reason"] = strings.Join(out.skipped, "; ")
		s.Queue.History(ctx, "skipped", it.ID, epIDs, q.Title, 0, details)
	case out.upgraded:
		s.Queue.History(ctx, "upgraded", it.ID, epIDs, q.Title, 0, details)
	default:
		s.Queue.History(ctx, "imported", it.ID, epIDs, q.Title, 0, details)
	}
	s.Hub.Publish(events.TopicMedia, map[string]any{"op": "imported", "id": it.ID})
	return
}

type placed struct {
	fileIDs  []int64
	upgraded bool
	linked   bool
	skip     string
}

func firstNonZero(vals ...int) int {
	for _, v := range vals {
		if v != 0 {
			return v
		}
	}
	return 0
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// place names one file, checks it against what is already there, transfers
// it and records it.
func (s *Service) place(ctx context.Context, q *queueRow, it *item, b storage.Backend, meta storage.Meta, tmpl string, u unit, rel *release.Release, force bool) (placed, error) {
	var res placed
	p := u.parsed
	resolution := firstNonZero(p.Resolution, rel.Resolution)
	source := firstNonEmpty(p.Source, rel.Source)
	codec := firstNonEmpty(p.Codec, rel.Codec)
	audio := firstNonEmpty(p.Audio, rel.Audio)
	var duration int64
	var container, languages string
	if u.info != nil {
		// What is in the file beats what the name claims.
		if u.info.Video != nil {
			if probed := u.info.Video.Resolution(); resolution == 0 || probed < resolution {
				resolution = probed
			}
			codec = u.info.Video.ShortCodec()
		}
		if len(u.info.Audio) > 0 {
			audio = u.info.Audio[0].ShortCodec()
		}
		duration = int64(u.info.Duration)
		container = u.info.Container
		languages = strings.Join(u.info.Languages(), ",")
	}
	if container == "" {
		container = strings.TrimPrefix(u.file.Ext, ".")
	}
	tier := 0
	if s.Tier != nil {
		tier = s.Tier(ctx, it.PresetID, resolution, source)
	}

	// What does the library already hold for this?
	type existing struct {
		ID   int64
		Key  string
		Tier int
		Size int64
	}
	var old []existing
	query := `SELECT id, storage_key, quality_tier, size_bytes FROM media_files WHERE media_item_id = ? AND trashed_at IS NULL AND episode_id IS NULL`
	args := []any{it.ID}
	if len(u.episodes) > 0 {
		marks := strings.TrimSuffix(strings.Repeat("?,", len(u.episodes)), ",")
		query = `SELECT id, storage_key, quality_tier, size_bytes FROM media_files WHERE media_item_id = ? AND trashed_at IS NULL AND episode_id IN (` + marks + `)`
		for _, e := range u.episodes {
			args = append(args, e.ID)
		}
	}
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var e existing
		if err := rows.Scan(&e.ID, &e.Key, &e.Tier, &e.Size); err != nil {
			rows.Close()
			return res, err
		}
		old = append(old, e)
	}
	rows.Close()

	m := &naming.Media{Type: it.Type, Title: it.Title, Year: it.Year, TmdbID: it.TmdbID, TvdbID: it.TvdbID, ImdbID: it.ImdbID,
		Resolution: resolution, Source: source, Codec: codec, Audio: audio, HDR: firstNonEmpty(p.HDR, rel.HDR), Group: firstNonEmpty(p.Group, rel.Group), Edition: firstNonEmpty(p.Edition, rel.Edition),
		Original: u.file.stem()}
	if len(u.episodes) > 0 {
		first := u.episodes[0]
		m.Season, m.AirDate = first.Season, first.AirDate
		m.Absolute = int(first.Absolute.Int64)
		var titles []string
		for _, e := range u.episodes {
			m.Episodes = append(m.Episodes, e.Number)
			if e.Title != "" {
				titles = append(titles, e.Title)
			}
		}
		m.EpisodeTitle = strings.Join(titles, " + ")
	}
	relPath, err := naming.Render(tmpl, m)
	if err != nil {
		return res, err
	}
	destKey := storage.Join(it.RootPath, relPath+u.file.Ext)

	// Why any old copy makes way, for the history.
	why := mediafiles.Removal{Reason: "upgraded"}
	if force {
		why.Why = "replaced by a copy imported by hand"
	}

	// Duplicate protection: never replace a file with one that is no better.
	if len(old) > 0 && !force {
		best := 0
		var held int64
		for _, e := range old {
			best = max(best, e.Tier)
			held += e.Size
		}
		better := tier > best || (tier == best && (p.Proper || p.Repack || rel.Proper || rel.Repack))
		// The same quality in a good deal less space, where the preset asks for that.
		if !better && tier == best && s.Smaller != nil {
			better = s.Smaller(ctx, it.PresetID, u.file.Size, held)
			why.Why = "replaced by a smaller copy of the same quality"
		}
		same := false
		if lp, ok := b.(storage.LocalPather); ok {
			for _, e := range old {
				same = same || storage.SameFile(lp.LocalPath(e.Key), u.file.Path)
			}
		}
		if same {
			res.skip = u.file.name() + " (already in the library)"
			return res, nil
		}
		if !better {
			res.skip = u.file.name() + " (the library already has a copy that is as good or better)"
			return res, nil
		}
	}

	// An old file sitting exactly where the new one goes must move first.
	var later []int64
	for _, e := range old {
		if e.Key == destKey {
			if err := s.Files.Remove(ctx, e.ID, why); err != nil && !errors.Is(err, mediafiles.ErrNoFile) {
				return res, fmt.Errorf("could not move the old copy out of the way: %w", err)
			}
		} else {
			later = append(later, e.ID)
		}
	}

	size := u.file.Size
	if lp, ok := b.(storage.LocalPather); ok {
		dst := lp.LocalPath(destKey)
		if dst == "" {
			return res, fmt.Errorf("the library folder %s is not a valid path", it.RootPath)
		}
		if q.Protocol == "torrent" {
			// Hardlink so the torrent keeps seeding from the same data.
			res.linked, err = storage.LinkOrCopy(ctx, u.file.Path, dst)
		} else {
			err = storage.MoveLocal(u.file.Path, dst)
		}
		if err != nil {
			return res, fmt.Errorf("could not put %s in the library: %w", u.file.name(), cleanErr(err))
		}
	} else {
		f, err := os.Open(u.file.Path)
		if err != nil {
			return res, fmt.Errorf("could not read %s: %w", u.file.name(), err)
		}
		err = b.Put(ctx, destKey, f, size)
		f.Close()
		if err != nil {
			return res, fmt.Errorf("could not upload %s to %s: %w", u.file.name(), meta.Name, err)
		}
		if q.Protocol != "torrent" {
			_ = os.Remove(u.file.Path)
		}
	}

	for _, id := range later {
		if err := s.Files.Remove(ctx, id, why); err != nil && !errors.Is(err, mediafiles.ErrNoFile) {
			s.Log.Warn("could not retire the old copy", "file", id, "err", err)
		}
	}
	res.upgraded = len(old) > 0

	targets := []any{nil}
	if len(u.episodes) > 0 {
		targets = targets[:0]
		for _, e := range u.episodes {
			targets = append(targets, e.ID)
		}
	}
	for _, ep := range targets {
		r, err := s.DB.ExecContext(ctx, `INSERT INTO media_files (media_item_id, episode_id, storage_backend_id, storage_key, size_bytes, container, codec, audio_codec, audio_languages, resolution, source, quality_tier, release_group, release_title, duration_seconds, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			it.ID, ep, it.BackendID, destKey, size, container, codec, audio, languages, resolution, source, tier, m.Group, q.Title, duration, db.Now())
		if err != nil {
			return res, err
		}
		id, _ := r.LastInsertId()
		res.fileIDs = append(res.fileIDs, id)
	}
	// The item's folder is the first part of the path the template produced.
	folder := path.Dir(relPath)
	if it.Type == "tv" {
		folder = strings.SplitN(relPath, "/", 2)[0]
	}
	if folder != "." {
		_, _ = s.DB.ExecContext(ctx, `UPDATE media_items SET folder = ?, updated_at = ? WHERE id = ?`, folder, db.Now(), it.ID)
	}
	return res, nil
}

func cleanErr(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("%s: %w", pe.Path, pe.Err)
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err
	}
	return err
}

// importSubs brings across subtitle files that came with the download.
func (s *Service) importSubs(ctx context.Context, fileIDs []int64, u unit, all sorted, only bool) {
	if s.Subs == nil || len(fileIDs) == 0 {
		return
	}
	stem := u.file.stem()
	dir := path.Dir(u.file.Rel)
	n := 0
	for _, sub := range all.subs {
		// Subtitles named after the video, or - when the download holds one
		// video - anything beside it or in a Subs folder.
		mine := strings.HasPrefix(sub.name(), stem+".") && path.Dir(sub.Rel) == dir
		if !mine && only {
			sd := path.Dir(sub.Rel)
			mine = sd == dir || strings.EqualFold(path.Base(sd), "subs") || strings.EqualFold(path.Base(sd), "subtitles")
		}
		if !mine || sub.Size > 8<<20 || n >= 40 {
			continue
		}
		data, err := os.ReadFile(sub.Path)
		if err != nil {
			continue
		}
		if err := s.Subs.ImportSidecar(ctx, fileIDs[0], stem, sub.name(), data); err != nil {
			s.Log.Debug("skipped a subtitle file", "file", sub.name(), "err", err)
			continue
		}
		n++
	}
}
