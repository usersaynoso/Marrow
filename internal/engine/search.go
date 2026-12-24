package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/download"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/indexer"
	"github.com/usersaynoso/marrow/internal/release"
	"github.com/usersaynoso/marrow/internal/scoring"
)

// item is the slice of a media item the engine needs.
type item struct {
	ID           int64
	MediaType    string
	Title        string
	Original     string
	Aliases      []string
	Year         int
	IMDBID       string
	TMDBID       int64
	TVDBID       int64
	Runtime      int
	Language     string
	HomeDate     string
	Ordering     string
	PacksFirst   bool
	Monitored    bool
	PresetID     int64
	Status       string
	LastSearchAt int64
}

type episode struct {
	ID        int64
	Season    int
	Number    int
	DVDSeason sql.NullInt64
	DVDNumber sql.NullInt64
	Absolute  sql.NullInt64
	AirDate   string
	Runtime   int
	Monitored bool
	Status    string
	Tier      *int  // tier of the file on disk
	Size      int64 // bytes on disk, all its files together
	InQueue   bool
}

func (e *Engine) loadItem(ctx context.Context, id int64) (*item, error) {
	var it item
	var tmdb, tvdb, preset sql.NullInt64
	var last sql.NullInt64
	var aliases, digital, physical string
	err := e.DB.QueryRowContext(ctx, `SELECT id, media_type, title, original_title, aliases_json, year, imdb_id, tmdb_id, tvdb_id, runtime_seconds, original_language, digital_date, physical_date, ordering_type, season_packs_first, monitored, preset_id, status, last_search_at FROM media_items WHERE id = ?`, id).
		Scan(&it.ID, &it.MediaType, &it.Title, &it.Original, &aliases, &it.Year, &it.IMDBID, &tmdb, &tvdb, &it.Runtime, &it.Language, &digital, &physical, &it.Ordering, &it.PacksFirst, &it.Monitored, &preset, &it.Status, &last)
	if err != nil {
		return nil, errors.New("that title is not in the library")
	}
	it.TMDBID, it.TVDBID, it.PresetID, it.LastSearchAt = tmdb.Int64, tvdb.Int64, preset.Int64, last.Int64
	_ = json.Unmarshal([]byte(aliases), &it.Aliases)
	for _, d := range []string{digital, physical} {
		if d != "" && (it.HomeDate == "" || d < it.HomeDate) {
			it.HomeDate = d
		}
	}
	return &it, nil
}

func (e *Engine) preset(ctx context.Context, it *item) (*scoring.Preset, error) {
	if it.PresetID > 0 {
		if p, err := e.Presets.Get(ctx, it.PresetID); err == nil {
			return p, nil
		}
	}
	list, err := e.Presets.List(ctx)
	if err != nil || len(list) == 0 {
		return nil, errors.New("no quality preset is available")
	}
	return list[0], nil
}

func (e *Engine) loadEpisodes(ctx context.Context, itemID int64) ([]*episode, error) {
	rows, err := e.DB.QueryContext(ctx, `SELECT e.id, e.season_number, e.episode_number, e.dvd_season, e.dvd_episode, e.absolute_number, e.air_date, e.runtime_seconds, e.monitored, e.status,
		(SELECT MAX(f.quality_tier) FROM media_files f WHERE f.episode_id = e.id AND f.trashed_at IS NULL),
		(SELECT COALESCE(SUM(f.size_bytes), 0) FROM media_files f WHERE f.episode_id = e.id AND f.trashed_at IS NULL)
		FROM episodes e WHERE e.media_item_id = ? ORDER BY e.season_number, e.episode_number`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*episode
	byID := map[int64]*episode{}
	for rows.Next() {
		ep := &episode{}
		var tier sql.NullInt64
		if err := rows.Scan(&ep.ID, &ep.Season, &ep.Number, &ep.DVDSeason, &ep.DVDNumber, &ep.Absolute, &ep.AirDate, &ep.Runtime, &ep.Monitored, &ep.Status, &tier, &ep.Size); err != nil {
			return nil, err
		}
		if tier.Valid {
			t := int(tier.Int64)
			ep.Tier = &t
		}
		out = append(out, ep)
		byID[ep.ID] = ep
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	q, err := e.DB.Rows(ctx, `SELECT episode_ids FROM queue_items WHERE media_item_id = ? AND status IN ('queued','downloading','completed','importing','stalled')`, itemID)
	if err != nil {
		return nil, err
	}
	for _, r := range q {
		for _, id := range parseIDs(str(r["episode_ids"])) {
			if ep := byID[id]; ep != nil {
				ep.InQueue = true
			}
		}
	}
	return out, nil
}

// Target is what one search is for.
type Target struct {
	ItemID  int64 `json:"item_id"`
	Season  *int  `json:"season,omitempty"`  // TV: with Episode nil, the whole season
	Episode *int  `json:"episode,omitempty"` // TV: one episode (aired numbering)
}

// Candidate is one release with its verdict, as shown in interactive search.
type Candidate struct {
	indexer.Result
	Parsed     *release.Release `json:"parsed"`
	Decision   scoring.Decision `json:"decision"`
	EpisodeIDs []int64          `json:"episode_ids"`
	Blocked    bool             `json:"blocked"`
	Token      string           `json:"token,omitempty"`
}

// seasonOf returns the numbering an item's releases use for an episode.
func (it *item) numbering(ep *episode) (season, number int) {
	if it.Ordering == "dvd" && ep.DVDSeason.Valid && ep.DVDNumber.Valid {
		return int(ep.DVDSeason.Int64), int(ep.DVDNumber.Int64)
	}
	return ep.Season, ep.Number
}

// titleOK reports whether a parsed release title names this item.
func (it *item) titleOK(rel *release.Release) bool {
	names := append([]string{it.Title, it.Original}, it.Aliases...)
	if release.TitleMatches(rel.Title, names...) {
		return true
	}
	// "Title 2019" style series names: the year is part of how it is released.
	if it.Year > 0 && rel.Year == 0 {
		withYear := make([]string, 0, len(names))
		for _, n := range names {
			if n != "" {
				withYear = append(withYear, fmt.Sprintf("%s %d", n, it.Year))
			}
		}
		return release.TitleMatches(rel.Title, withYear...)
	}
	return false
}

// episodesFor maps a parsed release onto the item's episodes. It returns nil
// when the release is not for this item, or names episodes that do not exist.
func (it *item) episodesFor(rel *release.Release, eps []*episode) []*episode {
	var out []*episode
	switch {
	case rel.AirDate != "":
		for _, ep := range eps {
			if ep.AirDate == rel.AirDate {
				out = append(out, ep)
			}
		}
	case rel.Season >= 0 && len(rel.Episodes) > 0:
		for _, n := range rel.Episodes {
			var hit *episode
			for _, ep := range eps {
				if s, x := it.numbering(ep); s == rel.Season && x == n {
					hit = ep
					break
				}
			}
			if hit == nil {
				return nil
			}
			out = append(out, hit)
		}
	case rel.SeasonPack && (rel.Season >= 0 || len(rel.Seasons) > 0):
		seasons := map[int]bool{}
		if rel.Season >= 0 {
			seasons[rel.Season] = true
		}
		for _, s := range rel.Seasons {
			seasons[s] = true
		}
		for _, ep := range eps {
			if s, _ := it.numbering(ep); seasons[s] {
				out = append(out, ep)
			}
		}
	case rel.Absolute > 0:
		for _, ep := range eps {
			if ep.Absolute.Valid && int(ep.Absolute.Int64) == rel.Absolute && ep.Season > 0 {
				out = append(out, ep)
			}
		}
	}
	return out
}

func (e *Engine) blockset(ctx context.Context, itemID int64) (map[string]bool, error) {
	rows, err := e.DB.Rows(ctx, `SELECT release_title, guid FROM blocklist WHERE media_item_id = ? OR media_item_id IS NULL`, itemID)
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, r := range rows {
		set["t:"+strings.ToLower(str(r["release_title"]))] = true
		if g := str(r["guid"]); g != "" {
			set["g:"+g] = true
		}
	}
	return set, nil
}

func blocked(set map[string]bool, r *indexer.Result) bool {
	return set["t:"+strings.ToLower(r.Title)] || (r.GUID != "" && set["g:"+r.GUID])
}

// evaluate turns raw results into candidates for a movie, or for the given
// TV episodes (want). Results for other things are dropped.
func (e *Engine) evaluate(ctx context.Context, it *item, p *scoring.Preset, eps []*episode, want map[int64]bool, results []indexer.Result, cfg Config) ([]Candidate, error) {
	blocks, err := e.blockset(ctx, it.ID)
	if err != nil {
		return nil, err
	}
	now := e.Now()
	var movieTier *int
	var movieBytes int64
	if it.MediaType == "movie" {
		var t sql.NullInt64
		_ = e.DB.QueryRowContext(ctx, `SELECT MAX(quality_tier), COALESCE(SUM(size_bytes), 0) FROM media_files WHERE media_item_id = ? AND trashed_at IS NULL`, it.ID).Scan(&t, &movieBytes)
		if t.Valid {
			v := int(t.Int64)
			movieTier = &v
		}
	}
	seen := map[string]bool{}
	out := make([]Candidate, 0, len(results))
	for _, r := range results {
		key := r.Indexer + "|" + r.GUID
		if seen[key] {
			continue
		}
		seen[key] = true
		rel := release.Parse(r.Title)
		if !it.titleOK(rel) {
			continue
		}
		sctx := scoring.Context{OriginalLanguage: it.Language, HomeReleaseDate: it.HomeDate, UsenetRetentionDays: cfg.UsenetRetentionDays, Now: now}
		c := Candidate{Result: r, Parsed: rel, EpisodeIDs: []int64{}}
		var extra []string
		if it.MediaType == "movie" {
			if rel.IsTV() {
				continue
			}
			if rel.Year > 0 && it.Year > 0 && (rel.Year < it.Year-1 || rel.Year > it.Year+1) {
				continue
			}
			if r.IMDBID != "" && it.IMDBID != "" && r.IMDBID != it.IMDBID {
				continue
			}
			sctx.RuntimeSeconds, sctx.CurrentTier, sctx.CurrentBytes = it.Runtime, movieTier, movieBytes
		} else {
			matched := it.episodesFor(rel, eps)
			if len(matched) == 0 {
				continue
			}
			wanted := 0
			var minTier *int
			var held int64
			wantedRun := 0
			allHave := true
			for _, ep := range matched {
				c.EpisodeIDs = append(c.EpisodeIDs, ep.ID)
				run := ep.Runtime
				if run == 0 {
					run = it.Runtime
				}
				if run == 0 {
					run = 45 * 60
				}
				sctx.RuntimeSeconds += run
				if ep.InQueue {
					extra = append(extra, "one of its episodes is already downloading")
				}
				// Only the episodes that are wanted say whether the release
				// is worth having. The others in a pack are not imported.
				if want != nil && !want[ep.ID] {
					continue
				}
				wanted++
				wantedRun += run
				held += ep.Size
				if ep.Tier == nil {
					allHave = false
				} else if minTier == nil || *ep.Tier < *minTier {
					minTier = ep.Tier
				}
			}
			if wanted == 0 {
				continue
			}
			if allHave {
				// The release's size is for everything in it, so what is held
				// is scaled up to the same running time before they are compared.
				sctx.CurrentTier = minTier
				sctx.CurrentBytes = int64(float64(held) * float64(sctx.RuntimeSeconds) / float64(wantedRun))
			}
		}
		sc := &scoring.Candidate{Title: r.Title, Release: rel, SizeBytes: r.SizeBytes, Protocol: r.Protocol, Seeders: r.Seeders, Leechers: r.Leechers, AgeHours: r.AgeHours(now), Grabs: r.Grabs, Passworded: r.Passworded, Priority: r.Priority}
		c.Decision = scoring.Evaluate(p, sc, sctx)
		if r.Protocol == indexer.Torrent && cfg.MinSeeders > 0 && r.Seeders != nil && *r.Seeders < cfg.MinSeeders && *r.Seeders > 0 {
			extra = append(extra, fmt.Sprintf("fewer than %d seeders", cfg.MinSeeders))
		}
		if blocked(blocks, &r) {
			c.Blocked = true
			extra = append(extra, "on the blocklist")
		}
		if len(extra) > 0 {
			c.Decision.Accepted = false
			c.Decision.Rejections = append(c.Decision.Rejections, dedupe(extra)...)
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Decision, out[j].Decision
		if a.Accepted != b.Accepted {
			return a.Accepted
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return out[i].SizeBytes < out[j].SizeBytes
	})
	return out, nil
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func (it *item) query(season, ep *int) indexer.Query {
	q := indexer.Query{MediaType: it.MediaType, Text: it.Title, Year: it.Year, IMDBID: it.IMDBID, TMDBID: it.TMDBID, TVDBID: it.TVDBID, Season: season, Episode: ep}
	return q
}

// Candidates runs an interactive search: every matching release with its
// verdict, best first. Nothing is grabbed.
func (e *Engine) Candidates(ctx context.Context, t Target) ([]Candidate, []string, error) {
	it, err := e.loadItem(ctx, t.ItemID)
	if err != nil {
		return nil, nil, err
	}
	p, err := e.preset(ctx, it)
	if err != nil {
		return nil, nil, err
	}
	cfg := e.Config(ctx)
	var eps []*episode
	var want map[int64]bool
	q := it.query(nil, nil)
	if it.MediaType == "tv" {
		if eps, err = e.loadEpisodes(ctx, it.ID); err != nil {
			return nil, nil, err
		}
		if t.Season != nil {
			want = map[int64]bool{}
			var relSeason, relEp *int
			for _, ep := range eps {
				if ep.Season != *t.Season || (t.Episode != nil && ep.Number != *t.Episode) {
					continue
				}
				want[ep.ID] = true
				s, n := it.numbering(ep)
				relSeason = &s
				if t.Episode != nil {
					relEp = &n
				}
			}
			if len(want) == 0 {
				return nil, nil, errors.New("that season or episode is not in the library")
			}
			q = it.query(relSeason, relEp)
		}
	}
	results, warnings, err := e.searchAll(ctx, q)
	if err != nil {
		return nil, warnings, err
	}
	cands, err := e.evaluate(ctx, it, p, eps, want, results, cfg)
	return cands, warnings, err
}

// GrabError explains a grab that could not be handed to a client.
type GrabError struct{ Reason string }

func (g *GrabError) Error() string { return g.Reason }

// Grab sends a release to a download client and records it in the queue.
// It works for automatic picks and for a manual choice from interactive
// search (force skips nothing here: the caller decides what to pass).
func (e *Engine) Grab(ctx context.Context, itemID int64, c Candidate) (queueID int64, err error) {
	cl, cr, err := e.pickClient(ctx, c.Protocol)
	if err != nil {
		return 0, err
	}
	req := download.AddRequest{Title: c.Title, Category: cr.Category}
	switch {
	case c.Protocol == indexer.Torrent && c.DownloadURL == "" && c.MagnetURL != "":
		req.Magnet = c.MagnetURL
	default:
		ix, _, ierr := e.IndexerByID(ctx, c.IndexerID)
		if ierr != nil {
			return 0, ierr
		}
		dctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		data, magnet, derr := ix.Download(dctx, c.DownloadURL)
		cancel()
		switch {
		case derr != nil && c.MagnetURL != "":
			req.Magnet = c.MagnetURL // the file failed, the magnet may still work
		case derr != nil:
			return 0, &GrabError{"could not fetch the release from " + c.Indexer + ": " + derr.Error()}
		case magnet != "":
			req.Magnet = magnet
		default:
			req.Data = data
		}
		if c.Protocol == indexer.Usenet && !looksLikeNZB(req.Data) {
			return 0, &GrabError{c.Indexer + " did not return an NZB file (it may have hit a download limit)"}
		}
		if c.Protocol == indexer.Torrent && req.Magnet == "" {
			if _, herr := download.InfoHash("", req.Data); herr != nil {
				return 0, &GrabError{c.Indexer + " did not return a valid torrent file"}
			}
		}
	}
	actx, cancel := context.WithTimeout(ctx, 60*time.Second)
	clientItem, err := cl.Add(actx, req)
	cancel()
	if err != nil {
		return 0, &GrabError{cr.Name + ": " + err.Error()}
	}
	now := db.Now()
	res, err := e.DB.ExecContext(ctx, `INSERT INTO queue_items (media_item_id, episode_ids, download_client_id, indexer_id, client_item_id, release_title, guid, protocol, size_bytes, score, quality_tier, status, added_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?, ?)`,
		itemID, jsonIDs(c.EpisodeIDs), cr.ID, c.IndexerID, clientItem, c.Title, c.GUID, c.Protocol, c.SizeBytes, c.Decision.Score, c.Decision.Tier, now, now)
	if err != nil {
		return 0, err
	}
	queueID, _ = res.LastInsertId()
	e.history(ctx, "grabbed", itemID, c.EpisodeIDs, c.IndexerID, cr.ID, c.Title, c.GUID, c.SizeBytes, c.Decision.Score, map[string]any{"indexer": c.Indexer, "client": cr.Name, "tier": c.Decision.Tier, "breakdown": c.Decision.Breakdown})
	_ = e.Library.RecomputeStatus(ctx, itemID)
	e.Hub.Publish(events.TopicQueue, map[string]any{"op": "added", "id": queueID, "item": itemID})
	e.Hub.Notify("grab", "Release grabbed", c.Title, map[string]any{"item": itemID, "indexer": c.Indexer, "size": scoring.HumanBytes(c.SizeBytes)})
	e.Log.Info("grabbed", "release", c.Title, "indexer", c.Indexer, "client", cr.Name, "score", c.Decision.Score)
	return queueID, nil
}

func looksLikeNZB(b []byte) bool {
	head := strings.ToLower(string(b[:min(len(b), 2048)]))
	return strings.Contains(head, "<nzb") || strings.HasPrefix(head, "\x1f\x8b") // gzipped NZBs are accepted by both clients
}

// Outcome reports what an automatic search did.
type Outcome struct {
	Grabbed  []string `json:"grabbed"`
	Searched int      `json:"searched"`
	Warnings []string `json:"warnings"`
	Note     string   `json:"note,omitempty"`
}

func (o *Outcome) warn(w ...string) { o.Warnings = append(o.Warnings, w...) }

// grabBest grabs the first accepted candidate, falling through to the next
// when a grab fails for a reason specific to that release.
func (e *Engine) grabBest(ctx context.Context, itemID int64, cands []Candidate, out *Outcome) (bool, error) {
	tries := 0
	for _, c := range cands {
		if !c.Decision.Accepted {
			break
		}
		if tries >= 3 {
			break
		}
		tries++
		_, err := e.Grab(ctx, itemID, c)
		if err == nil {
			out.Grabbed = append(out.Grabbed, c.Title)
			return true, nil
		}
		var ge *GrabError
		if errors.As(err, &ge) {
			out.warn(c.Title + ": " + ge.Reason)
			continue
		}
		return false, err
	}
	return false, nil
}

const maxEpisodeSearches = 40

// SearchItem searches for everything an item still wants and grabs the best
// release for each piece. upgrades also looks for better copies of what is
// already there.
func (e *Engine) SearchItem(ctx context.Context, itemID int64, upgrades bool) (*Outcome, error) {
	return e.searchItem(ctx, itemID, upgrades)
}

// SearchForBetter is SearchItem with upgrades: where the title's preset
// allows, a much smaller copy of the same quality also counts as better.
func (e *Engine) SearchForBetter(ctx context.Context, itemID int64) (*Outcome, error) {
	return e.searchItem(ctx, itemID, true)
}

func (e *Engine) searchItem(ctx context.Context, itemID int64, upgrades bool) (*Outcome, error) {
	unlock := e.lockItem(itemID)
	defer unlock()
	out := &Outcome{Grabbed: []string{}, Warnings: []string{}}
	it, err := e.loadItem(ctx, itemID)
	if err != nil {
		return nil, err
	}
	p, err := e.preset(ctx, it)
	if err != nil {
		return nil, err
	}
	cfg := e.Config(ctx)
	defer func() {
		_, _ = e.DB.ExecContext(ctx, `UPDATE media_items SET last_search_at = ? WHERE id = ?`, db.Now(), itemID)
	}()

	if it.MediaType == "movie" {
		var active, files int
		_ = e.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM queue_items WHERE media_item_id = ? AND status IN ('queued','downloading','completed','importing','stalled')`, itemID).Scan(&active)
		_ = e.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_files WHERE media_item_id = ? AND trashed_at IS NULL`, itemID).Scan(&files)
		switch {
		case active > 0:
			out.Note = "already downloading"
			return out, nil
		case files > 0 && !upgrades:
			out.Note = "already in the library"
			return out, nil
		case it.Status == "unreleased" && files == 0:
			out.Note = "not released yet"
			return out, nil
		}
		results, warnings, err := e.searchAll(ctx, it.query(nil, nil))
		out.warn(warnings...)
		if err != nil {
			return out, err
		}
		out.Searched = 1
		cands, err := e.evaluate(ctx, it, p, nil, nil, results, cfg)
		if err != nil {
			return out, err
		}
		if ok, err := e.grabBest(ctx, itemID, cands, out); err != nil || ok {
			return out, err
		}
		out.Note = noteFor(cands)
		return out, nil
	}

	eps, err := e.loadEpisodes(ctx, itemID)
	if err != nil {
		return nil, err
	}
	wants := func(ep *episode) bool {
		if !ep.Monitored || ep.InQueue || ep.Status == "unreleased" {
			return false
		}
		if ep.Tier == nil {
			return true
		}
		return upgrades && ((p.UpgradeEnabled && !p.CutoffMet(*ep.Tier)) || p.TieBreakers.SmallerReplaces)
	}
	bySeason := map[int][]*episode{}
	var seasons []int
	for _, ep := range eps {
		if _, ok := bySeason[ep.Season]; !ok {
			seasons = append(seasons, ep.Season)
		}
		bySeason[ep.Season] = append(bySeason[ep.Season], ep)
	}
	sort.Ints(seasons)
	for _, sn := range seasons {
		list := bySeason[sn]
		var wanted []*episode
		aired := 0
		for _, ep := range list {
			if ep.Status != "unreleased" {
				aired++
			}
			if wants(ep) {
				wanted = append(wanted, ep)
			}
		}
		if len(wanted) == 0 {
			continue
		}
		// A pack makes sense when the season has finished airing and most of
		// it is wanted, or when the item asks for packs first.
		finished := aired == len(list)
		tryPack := sn > 0 && len(wanted) > 1 && finished && (it.PacksFirst || len(wanted)*2 > len(list))
		if tryPack && out.Searched < maxEpisodeSearches {
			want := map[int64]bool{}
			for _, ep := range wanted {
				want[ep.ID] = true
			}
			relSeason, _ := it.numbering(wanted[0])
			results, warnings, err := e.searchAll(ctx, it.query(&relSeason, nil))
			out.warn(warnings...)
			if err != nil {
				return out, err
			}
			out.Searched++
			cands, err := e.evaluate(ctx, it, p, eps, want, results, cfg)
			if err != nil {
				return out, err
			}
			var packs []Candidate
			for _, c := range cands {
				// Only true packs here; single episodes are handled below.
				if c.Parsed.SeasonPack && coversMost(c.EpisodeIDs, want) {
					packs = append(packs, c)
				}
			}
			ok, err := e.grabBest(ctx, itemID, packs, out)
			if err != nil {
				return out, err
			}
			if ok {
				continue
			}
			// No pack: the same results may hold individual episodes.
			for _, ep := range wanted {
				var single []Candidate
				for _, c := range cands {
					if !c.Parsed.SeasonPack && len(c.EpisodeIDs) >= 1 && c.EpisodeIDs[0] == ep.ID {
						single = append(single, c)
					}
				}
				if ok, err := e.grabBest(ctx, itemID, single, out); err != nil {
					return out, err
				} else if ok {
					ep.InQueue = true
				}
			}
		}
		for _, ep := range wanted {
			if ep.InQueue {
				continue
			}
			if out.Searched >= maxEpisodeSearches {
				out.Note = "stopped after " + fmt.Sprint(maxEpisodeSearches) + " searches; the rest follow on the next run"
				return out, nil
			}
			s, n := it.numbering(ep)
			results, warnings, err := e.searchAll(ctx, it.query(&s, &n))
			out.warn(warnings...)
			if err != nil {
				return out, err
			}
			out.Searched++
			cands, err := e.evaluate(ctx, it, p, eps, map[int64]bool{ep.ID: true}, results, cfg)
			if err != nil {
				return out, err
			}
			var usable []Candidate
			for _, c := range cands {
				if !c.Parsed.SeasonPack {
					usable = append(usable, c)
				}
			}
			ok, err := e.grabBest(ctx, itemID, usable, out)
			if err != nil {
				return out, err
			}
			if ok {
				// A multi-episode release covers its neighbours too.
				refreshed, err := e.loadEpisodes(ctx, itemID)
				if err == nil {
					state := map[int64]bool{}
					for _, r := range refreshed {
						state[r.ID] = r.InQueue
					}
					for _, w := range wanted {
						w.InQueue = state[w.ID]
					}
				}
			}
			_, _ = e.DB.ExecContext(ctx, `UPDATE episodes SET last_search_at = ? WHERE id = ?`, db.Now(), ep.ID)
		}
	}
	if out.Searched == 0 && out.Note == "" {
		out.Note = "nothing is wanted right now"
	}
	return out, nil
}

func coversMost(ids []int64, want map[int64]bool) bool {
	n := 0
	for _, id := range ids {
		if want[id] {
			n++
		}
	}
	return n*2 > len(want) || n == len(want)
}

// noteFor explains an empty-handed search in one line.
func noteFor(cands []Candidate) string {
	if len(cands) == 0 {
		return "no matching releases were found"
	}
	counts := map[string]int{}
	for _, c := range cands {
		for _, r := range c.Decision.Rejections {
			// Group "too large (x GB)" style reasons by their first words.
			key := r
			if i := strings.IndexAny(r, "(:"); i > 0 {
				key = strings.TrimSpace(r[:i])
			}
			counts[key]++
		}
	}
	top, n := "", 0
	for k, v := range counts {
		if v > n || (v == n && k < top) {
			top, n = k, v
		}
	}
	if top == "" {
		return fmt.Sprintf("%d releases found, none could be grabbed", len(cands))
	}
	return fmt.Sprintf("%d releases found, none acceptable - most common reason: %s", len(cands), top)
}
