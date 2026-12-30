package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/download"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/indexer"
	"github.com/usersaynoso/marrow/internal/release"
	"github.com/usersaynoso/marrow/internal/sched"
)

// activeStatuses are queue rows the engine still watches in the client.
const activeStatuses = `('queued','downloading','stalled')`

type queueRow struct {
	ID           int64
	ItemID       int64
	EpisodeIDs   []int64
	ClientID     int64
	IndexerID    int64
	ClientItemID string
	Title        string
	GUID         string
	Protocol     string
	Size         int64
	Status       string
	Progress     float64
	StalledSince int64
	Retries      int
	AddedAt      int64
	OutputPath   string
	Error        string
	Paused       bool
}

func (e *Engine) queueRows(ctx context.Context, where string, args ...any) ([]queueRow, error) {
	rows, err := e.DB.Rows(ctx, `SELECT * FROM queue_items WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	out := make([]queueRow, 0, len(rows))
	for _, r := range rows {
		prog, _ := r["progress"].(float64)
		out = append(out, queueRow{ID: num(r["id"]), ItemID: num(r["media_item_id"]), EpisodeIDs: parseIDs(str(r["episode_ids"])), ClientID: num(r["download_client_id"]), IndexerID: num(r["indexer_id"]),
			ClientItemID: str(r["client_item_id"]), Title: str(r["release_title"]), GUID: str(r["guid"]), Protocol: str(r["protocol"]), Size: num(r["size_bytes"]), Status: str(r["status"]),
			Progress: prog, StalledSince: num(r["stalled_since"]), Retries: int(num(r["retries"])), AddedAt: num(r["added_at"]), OutputPath: str(r["output_path"]), Error: str(r["error"]), Paused: num(r["paused"]) != 0})
	}
	return out, nil
}

// PollQueue syncs the queue with the download clients: progress, completion,
// failures and stalls.
func (e *Engine) PollQueue(ctx context.Context) error {
	rows, err := e.queueRows(ctx, `status IN `+activeStatuses+` ORDER BY id`)
	if err != nil || len(rows) == 0 {
		return err
	}
	cfg := e.Config(ctx)
	byClient := map[int64][]queueRow{}
	for _, r := range rows {
		byClient[r.ClientID] = append(byClient[r.ClientID], r)
	}
	var firstErr error
	for clientID, list := range byClient {
		if clientID == 0 {
			for _, q := range list {
				e.failQueue(ctx, q, "its download client was removed", false, cfg)
			}
			continue
		}
		cl, cr, err := e.ClientByID(ctx, clientID)
		var items []download.Item
		if err == nil {
			pctx, cancel := context.WithTimeout(ctx, 45*time.Second)
			items, err = cl.Items(pctx)
			cancel()
		}
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("download client: %w", err)
			}
			for _, q := range list {
				e.speeds.forget(q.ID)
			}
			e.Hub.Publish(events.TopicHealth, map[string]any{"client": clientID, "ok": false, "error": err.Error()})
			continue
		}
		index := map[string]*download.Item{}
		for i := range items {
			index[strings.ToLower(items[i].ID)] = &items[i]
		}
		for i := range items {
			for _, alias := range items[i].Aliases {
				if k := strings.ToLower(alias); index[k] == nil {
					index[k] = &items[i]
				}
			}
		}
		for _, q := range list {
			it := index[strings.ToLower(q.ClientItemID)]
			if it == nil {
				// Clients take a moment to list a new item; after that, a
				// missing item was removed behind Marrow's back.
				if e.Now().Unix()-q.AddedAt > 300 {
					e.failQueue(ctx, q, "it disappeared from "+cr.Name, false, cfg)
				}
				continue
			}
			// Found under another of its IDs: keep the one the client uses,
			// because pausing, removing and watching all ask for it by that.
			if !strings.EqualFold(it.ID, q.ClientItemID) {
				if _, err := e.DB.ExecContext(ctx, `UPDATE queue_items SET client_item_id = ? WHERE id = ?`, it.ID, q.ID); err != nil {
					e.Log.Warn("could not save a download's new ID", "release", q.Title, "err", err)
				}
				q.ClientItemID = it.ID
			}
			if program := e.fakeProgram(ctx, cl, cr, q, it); program != "" {
				e.failQueue(ctx, q, "fake release: it contains "+program, true, cfg)
				continue
			}
			e.applyItem(ctx, q, it, cr, cfg)
		}
	}
	return firstErr
}

// fakeProgram looks at what a download is made of while it is still arriving,
// so a fake is dropped before all of it has been fetched. It names the program
// found, or returns "". Clients that cannot say what is in a download leave it
// to the import.
func (e *Engine) fakeProgram(ctx context.Context, cl download.Client, cr *ClientRow, q queueRow, it *download.Item) string {
	if it.State == download.StateFailed {
		return ""
	}
	lctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	switch w := cl.(type) {
	case download.TorrentWatcher:
		// A torrent's file list never changes: one look is enough.
		if _, done := e.listed.Load(q.ID); done {
			return ""
		}
		t, err := w.WatchTorrent(lctx, q.ClientItemID)
		if err != nil || len(t.Files) == 0 {
			return "" // a magnet link has no file list yet: look again next time
		}
		e.listed.Store(q.ID, true)
		files := make([]release.FileInfo, 0, len(t.Files))
		for _, f := range t.Files {
			files = append(files, release.FileInfo{Name: f.Name, Size: f.Size})
		}
		return release.FakeProgram(files)
	case download.UsenetWatcher:
		if it.State == download.StateCompleted {
			return "" // the import looks at the finished files
		}
		// Nothing new can appear in a job that is only waiting. One that is
		// arriving is looked at every time, as its RAR volumes give up their
		// contents bit by bit.
		_, done := e.listed.Load(q.ID)
		if done && it.State != download.StateDownloading {
			return ""
		}
		job, err := w.WatchUsenet(lctx, q.ClientItemID)
		if err != nil || !job.Queued {
			return ""
		}
		e.listed.Store(q.ID, true)
		// The list leaves out finished files and may hold made-up names, so
		// "there is no video" proves nothing here: only a big program does.
		for _, f := range job.Files {
			if release.BigProgram(f.Name, f.Size) {
				return f.Name
			}
		}
		if job.DestDir != "" {
			if name := bigProgramUnder(lctx, download.MapPath(job.DestDir, cr.Mappings)); name != "" {
				return name
			}
		}
		if job.FinalDir != "" {
			return bigProgramUnder(lctx, filepath.Join(download.MapPath(job.FinalDir, cr.Mappings), "_unpack"))
		}
	}
	return ""
}

// bigProgramUnder finds a large program in a folder that is being unpacked
// into. A folder that is missing or cannot be read holds none.
func bigProgramUnder(ctx context.Context, dir string) string {
	found, seen := "", 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if seen++; ctx.Err() != nil || seen > 20000 {
			return fs.SkipAll
		}
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil && release.BigProgram(d.Name(), info.Size()) {
			found = d.Name()
			return fs.SkipAll
		}
		return nil
	})
	return found
}

func (e *Engine) applyItem(ctx context.Context, q queueRow, it *download.Item, cr *ClientRow, cfg Config) {
	now := e.Now().Unix()
	if it.State == download.StateDownloading {
		e.speeds.set(q.ID, Speed{BytesPerSecond: it.SpeedBps, ETASeconds: it.ETASeconds})
	} else {
		e.speeds.forget(q.ID)
	}
	switch it.State {
	case download.StateCompleted:
		path := download.MapPath(it.OutputPath, cr.Mappings)
		_, _ = e.DB.ExecContext(ctx, `UPDATE queue_items SET status = 'completed', progress = 1, output_path = ?, stalled_since = NULL, error = '', updated_at = ? WHERE id = ? AND status IN `+activeStatuses, path, now, q.ID)
		e.Hub.Publish(events.TopicQueue, map[string]any{"op": "completed", "id": q.ID, "item": q.ItemID})
		if e.OnCompleted != nil {
			e.OnCompleted(ctx, q.ID)
		}
	case download.StateFailed:
		e.failQueue(ctx, q, firstNonEmpty(it.Error, "the download client reported a failure"), true, cfg)
	default:
		status := "downloading"
		if it.State == download.StateQueued || it.State == download.StatePaused {
			status = "queued"
		}
		var stalledSince any
		// A stall only counts while nothing is arriving.
		if it.Stalled && it.State == download.StateDownloading && it.Progress <= q.Progress+0.0001 {
			since := q.StalledSince
			if since == 0 {
				since = now
			}
			stalledSince = since
			status = "stalled"
			if cfg.StallMinutes > 0 && now-since >= int64(cfg.StallMinutes)*60 {
				e.failQueue(ctx, q, fmt.Sprintf("stalled for %d minutes with nobody to download from", (now-since)/60), true, cfg)
				return
			}
		}
		paused := it.State == download.StatePaused
		if status != q.Status || it.Progress != q.Progress || (stalledSince == nil) != (q.StalledSince == 0) || paused != q.Paused {
			_, _ = e.DB.ExecContext(ctx, `UPDATE queue_items SET status = ?, progress = ?, stalled_since = ?, paused = ?, size_bytes = CASE WHEN ? > 0 THEN ? ELSE size_bytes END, updated_at = ? WHERE id = ?`,
				status, it.Progress, stalledSince, paused, it.SizeBytes, it.SizeBytes, now, q.ID)
			e.Hub.Publish(events.TopicQueue, map[string]any{"op": "progress", "id": q.ID, "item": q.ItemID, "status": status, "progress": it.Progress, "speed": it.SpeedBps, "eta": it.ETASeconds, "paused": paused})
		}
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// The things an admin can do to a download from the Activity page.
const (
	ActionPause  = "pause"
	ActionResume = "resume"
	ActionTop    = "top"
	ActionBottom = "bottom"
)

// ErrNoControl means the download cannot be paused, resumed or moved.
var ErrNoControl = errors.New("that download cannot be controlled")

// ControlQueueItem pauses or resumes a download in its client, or moves it
// to the front or back of that client's queue.
func (e *Engine) ControlQueueItem(ctx context.Context, id int64, action string) error {
	rows, err := e.queueRows(ctx, `id = ?`, id)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return fmt.Errorf("%w: it is no longer in the queue", ErrNoControl)
	}
	q := rows[0]
	if q.Status != "queued" && q.Status != "downloading" && q.Status != "stalled" {
		return fmt.Errorf("%w: it has already finished downloading", ErrNoControl)
	}
	if q.ClientID == 0 {
		return fmt.Errorf("%w: its download client was removed", ErrNoControl)
	}
	cl, cr, err := e.ClientByID(ctx, q.ClientID)
	if err != nil {
		return err
	}
	ctl, ok := cl.(download.Controller)
	if !ok {
		return fmt.Errorf("%w: %s is a watch folder, which Marrow can only hand files to", ErrNoControl, cr.Name)
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch action {
	case ActionPause:
		err = ctl.Pause(cctx, q.ClientItemID)
	case ActionResume:
		err = ctl.Resume(cctx, q.ClientItemID)
	case ActionTop:
		err = ctl.Move(cctx, q.ClientItemID, true)
	case ActionBottom:
		err = ctl.Move(cctx, q.ClientItemID, false)
	default:
		return fmt.Errorf("%w: unknown action %q", ErrNoControl, action)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", cr.Name, err)
	}
	if action == ActionPause || action == ActionResume {
		// Shown at once; the next poll confirms it from the client itself.
		paused := action == ActionPause
		status := q.Status
		if paused {
			status = "queued"
		}
		_, _ = e.DB.ExecContext(ctx, `UPDATE queue_items SET paused = ?, status = ?, stalled_since = CASE WHEN ? THEN NULL ELSE stalled_since END, updated_at = ? WHERE id = ? AND status IN `+activeStatuses, paused, status, paused, e.Now().Unix(), id)
	}
	e.Hub.Publish(events.TopicQueue, map[string]any{"op": "control", "id": id, "item": q.ItemID, "action": action})
	return nil
}

// markFailed marks a download failed, blocklists the release and removes it
// from the client. It reports false when the download had already ended.
func (e *Engine) markFailed(ctx context.Context, q queueRow, reason string, removeFromClient bool) bool {
	res, err := e.DB.ExecContext(ctx, `UPDATE queue_items SET status = 'failed', error = ?, updated_at = ? WHERE id = ? AND status NOT IN ('failed','imported')`, reason, e.Now().Unix(), q.ID)
	if err != nil {
		return false
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false
	}
	e.speeds.forget(q.ID)
	e.Blocklist(ctx, q.ItemID, q.Title, q.GUID, q.IndexerID, reason)
	e.history(ctx, "failed", q.ItemID, q.EpisodeIDs, q.IndexerID, q.ClientID, q.Title, q.GUID, q.Size, 0, map[string]any{"reason": reason})
	if removeFromClient && q.ClientID > 0 {
		e.removeFromClient(ctx, q, true)
	}
	e.Log.Warn("download failed", "release", q.Title, "reason", reason)
	e.Hub.Publish(events.TopicQueue, map[string]any{"op": "failed", "id": q.ID, "item": q.ItemID})
	if q.ItemID > 0 {
		_ = e.Library.RecomputeStatus(ctx, q.ItemID)
	}
	return true
}

// failQueue is markFailed for a download that went wrong: it tells the user
// and (within the retry budget) looks for a replacement.
func (e *Engine) failQueue(ctx context.Context, q queueRow, reason string, removeFromClient bool, cfg Config) {
	if !e.markFailed(ctx, q, reason, removeFromClient) {
		return
	}
	e.Hub.Notify("failure", "Download failed", q.Title+": "+reason, map[string]any{"item": q.ItemID})
	if q.ItemID == 0 {
		return
	}
	// Count failures for this item across its recent attempts.
	var fails int
	_ = e.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM grab_history WHERE media_item_id = ? AND event = 'failed' AND created_at > ?`, q.ItemID, e.Now().Unix()-48*3600).Scan(&fails)
	if fails > cfg.MaxRetries {
		e.Log.Info("retry budget spent; leaving it to the scheduled search", "item", q.ItemID)
		return
	}
	e.replace(ctx, []int64{q.ItemID})
}

// removeFromClient takes a download out of its client. Clients that cannot
// delete data themselves have it removed through the mapped local path.
func (e *Engine) removeFromClient(ctx context.Context, q queueRow, deleteData bool) {
	cl, cr, err := e.ClientByID(ctx, q.ClientID)
	if err != nil {
		return
	}
	localPath := ""
	if lv, ok := cl.(interface{ LeavesData() bool }); ok && lv.LeavesData() && deleteData {
		rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		if items, err := cl.Items(rctx); err == nil {
			for _, it := range items {
				if strings.EqualFold(it.ID, q.ClientItemID) {
					localPath = download.MapPath(it.OutputPath, cr.Mappings)
				}
			}
		}
		cancel()
	}
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := cl.Remove(rctx, q.ClientItemID, deleteData); err != nil {
		e.Log.Warn("could not remove the download from its client", "client", cr.Name, "err", err)
		return
	}
	if localPath != "" && safeToDelete(localPath) {
		_ = os.RemoveAll(localPath)
	}
}

// safeToDelete refuses anything that is not clearly a single download.
func safeToDelete(p string) bool {
	clean := filepath.Clean(p)
	if !filepath.IsAbs(clean) || strings.Count(clean, string(filepath.Separator)) < 3 {
		return false
	}
	_, err := os.Lstat(clean)
	return err == nil
}

// Blocklist records a release so it is never grabbed again for this item.
func (e *Engine) Blocklist(ctx context.Context, itemID int64, title, guid string, indexerID int64, reason string) {
	var item any
	if itemID > 0 {
		item = itemID
	}
	var n int
	_ = e.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocklist WHERE media_item_id IS ? AND release_title = ?`, item, title).Scan(&n)
	if n > 0 {
		return
	}
	_, _ = e.DB.ExecContext(ctx, `INSERT INTO blocklist (media_item_id, release_title, guid, indexer_id, reason, created_at) VALUES (?, ?, ?, ?, ?, ?)`, item, title, guid, indexerID, reason, db.Now())
}

// FileRelease names the release a library file was downloaded from.
type FileRelease struct {
	ItemID    int64
	Title     string
	GUID      string
	IndexerID int64
	Monitored bool // the film, or the series and the episode, is monitored
}

// ReleaseOfFile looks up the release behind a library file. It reports false
// for a file Marrow did not download itself. Read it before the file is
// trashed: the file's row goes with it.
func (e *Engine) ReleaseOfFile(ctx context.Context, fileID int64) (FileRelease, bool) {
	var r FileRelease
	err := e.DB.QueryRowContext(ctx, `SELECT f.media_item_id, h.release_title, h.guid, COALESCE(h.indexer_id, 0), m.monitored = 1 AND COALESCE(ep.monitored, 1) = 1
		FROM media_files f
		JOIN media_items m ON m.id = f.media_item_id
		LEFT JOIN episodes ep ON ep.id = f.episode_id
		JOIN grab_history h ON h.media_item_id = f.media_item_id AND h.release_title = f.release_title AND h.event = 'grabbed'
		WHERE f.id = ? ORDER BY h.id DESC LIMIT 1`, fileID).Scan(&r.ItemID, &r.Title, &r.GUID, &r.IndexerID, &r.Monitored)
	return r, err == nil
}

// RejectRelease bars the release behind a file that has just been deleted
// and, when the title is monitored, looks for another in the background.
func (e *Engine) RejectRelease(ctx context.Context, r FileRelease) {
	e.Blocklist(ctx, r.ItemID, r.Title, r.GUID, r.IndexerID, "file deleted and release blocked by hand")
	e.Hub.Publish(events.TopicQueue, map[string]any{"op": "blocked", "item": r.ItemID})
	if !r.Monitored {
		return
	}
	e.replace(ctx, []int64{r.ItemID})
}

// RemoveQueueItem takes a download out of the queue. blocklist also bars
// the release and searches for another.
func (e *Engine) RemoveQueueItem(ctx context.Context, id int64, deleteData, blocklist bool) error {
	rows, err := e.queueRows(ctx, `id = ?`, id)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return errors.New("that download is no longer in the queue")
	}
	q := rows[0]
	if blocklist && q.Status != "failed" && q.Status != "imported" {
		if e.markFailed(ctx, q, byHand, true) && q.ItemID > 0 {
			// Asked for by hand, so the retry budget does not come into it.
			e.replace(ctx, []int64{q.ItemID})
		}
		return nil
	}
	return e.dropQueueRow(ctx, q, deleteData)
}

// dropQueueRow takes a download off the list and, unless it is already in
// the library, out of its client.
func (e *Engine) dropQueueRow(ctx context.Context, q queueRow, deleteData bool) error {
	if q.ClientID > 0 && q.Status != "imported" {
		e.removeFromClient(ctx, q, deleteData)
	}
	if _, err := e.DB.ExecContext(ctx, `DELETE FROM queue_items WHERE id = ?`, q.ID); err != nil {
		return err
	}
	e.speeds.forget(q.ID)
	if q.ItemID > 0 {
		_ = e.Library.RecomputeStatus(ctx, q.ItemID)
	}
	e.Hub.Publish(events.TopicQueue, map[string]any{"op": "removed", "id": q.ID, "item": q.ItemID})
	return nil
}

// RemoveItemDownloads stops every unfinished download for a title and takes
// it, and whatever it had fetched, out of its download client. It is called
// before a title is deleted: the queue rows go with the title, and without
// this the downloads would carry on with nothing waiting for them.
func (e *Engine) RemoveItemDownloads(ctx context.Context, itemID int64) int {
	rows, err := e.queueRows(ctx, `media_item_id = ? AND status != 'imported'`, itemID)
	if err != nil {
		return 0
	}
	n := 0
	for _, q := range rows {
		if q.ClientID > 0 {
			e.removeFromClient(ctx, q, true)
		}
		if _, err := e.DB.ExecContext(ctx, `DELETE FROM queue_items WHERE id = ?`, q.ID); err == nil {
			n++
			e.speeds.forget(q.ID)
			e.Hub.Publish(events.TopicQueue, map[string]any{"op": "removed", "id": q.ID, "item": itemID})
		}
	}
	return n
}

// ClearQueue takes every imported download out of the queue and, when
// failed is set, every failed one too. It returns how many went. Library
// files are never touched; what a failed download left in its client goes
// with it, as it does when one is removed by hand.
func (e *Engine) ClearQueue(ctx context.Context, failed bool) (int, error) {
	where := `status = 'imported'`
	if failed {
		where = `status IN ('imported', 'failed')`
	}
	rows, err := e.queueRows(ctx, where)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, q := range rows {
		if err := e.RemoveQueueItem(ctx, q.ID, true, false); err == nil {
			n++
		}
	}
	return n, nil
}

// FailImport lets the importer report a bad download (a fake, a sample, the
// wrong thing): it is blocklisted and replaced like any other failure.
func (e *Engine) FailImport(ctx context.Context, queueID int64, reason string, deleteData bool) {
	rows, err := e.queueRows(ctx, `id = ?`, queueID)
	if err != nil || len(rows) == 0 {
		return
	}
	e.failQueue(ctx, rows[0], reason, deleteData, e.Config(ctx))
}

// Imported lets the importer close a queue row.
func (e *Engine) Imported(ctx context.Context, queueID int64) {
	rows, err := e.queueRows(ctx, `id = ?`, queueID)
	if err != nil || len(rows) == 0 {
		return
	}
	q := rows[0]
	_, _ = e.DB.ExecContext(ctx, `UPDATE queue_items SET status = 'imported', error = '', quarantine_reason = '', updated_at = ? WHERE id = ?`, db.Now(), queueID)
	if e.Config(ctx).RemoveCompleted && q.ClientID > 0 {
		e.removeFromClient(ctx, q, true)
	}
	e.Hub.Publish(events.TopicQueue, map[string]any{"op": "imported", "id": queueID, "item": q.ItemID})
}

// PruneQueue clears finished rows after a while so the queue stays readable.
func (e *Engine) PruneQueue(ctx context.Context) error {
	cut := e.Now().Add(-7 * 24 * time.Hour).Unix()
	_, err := e.DB.ExecContext(ctx, `DELETE FROM queue_items WHERE (status = 'imported' AND updated_at < ?) OR (status = 'failed' AND updated_at < ?)`, e.Now().Add(-24*time.Hour).Unix(), cut)
	return err
}

// ---- RSS

// rssDue reports whether an indexer's feed should be read now.
func rssDue(ir IndexerRow, now time.Time) bool {
	if ir.LastRSSAt == 0 {
		return true
	}
	last := time.Unix(ir.LastRSSAt, 0)
	if ir.Cron != "" {
		if c, err := sched.ParseCron(ir.Cron); err == nil {
			next := c.Next(last)
			return !next.IsZero() && !next.After(now)
		}
	}
	every := ir.RSSMinutes
	if every < 5 {
		every = 5
	}
	return now.Sub(last) >= time.Duration(every)*time.Minute
}

// RSSSync reads the latest releases from every indexer that is due and grabs
// anything the library wants.
func (e *Engine) RSSSync(ctx context.Context) error {
	idx, err := e.loadIndexers(ctx, "rss")
	if err != nil {
		return err
	}
	now := e.Now()
	var fresh []indexer.Result
	for _, ir := range idx {
		if !rssDue(ir, now) {
			continue
		}
		res, err := e.query(ctx, ir, indexer.Query{Limit: 100})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		// Results arrive newest first: stop at the one seen last time.
		newest := ""
		for i, r := range res {
			if i == 0 {
				newest = r.GUID
			}
			if ir.LastRSSGUID != "" && r.GUID == ir.LastRSSGUID {
				break
			}
			fresh = append(fresh, r)
		}
		if newest == "" {
			newest = ir.LastRSSGUID
		}
		_, _ = e.DB.ExecContext(ctx, `UPDATE indexers SET last_rss_at = ?, last_rss_guid = ? WHERE id = ?`, now.Unix(), newest, ir.ID)
	}
	if len(fresh) == 0 {
		return nil
	}
	return e.matchFeed(ctx, fresh)
}

// matchFeed files feed releases under the library items they belong to and
// grabs the best wanted one for each.
func (e *Engine) matchFeed(ctx context.Context, results []indexer.Result) error {
	rows, err := e.DB.Rows(ctx, `SELECT id, media_type, title, original_title, aliases_json, year FROM media_items WHERE monitored = 1 AND media_type IN ('movie','tv')`)
	if err != nil || len(rows) == 0 {
		return err
	}
	type key struct{ mediaType, title string }
	lookup := map[key][]int64{}
	for _, r := range rows {
		it := item{Title: str(r["title"]), Original: str(r["original_title"])}
		names := []string{it.Title, it.Original}
		var aliases []string
		if a := str(r["aliases_json"]); a != "" {
			_ = jsonUnmarshal(a, &aliases)
		}
		names = append(names, aliases...)
		year := int(num(r["year"]))
		seen := map[string]bool{}
		for _, n := range names {
			for _, variant := range []string{n, fmt.Sprintf("%s %d", n, year)} {
				norm := release.NormaliseTitle(variant)
				if n == "" || norm == "" || seen[norm] {
					continue
				}
				seen[norm] = true
				k := key{str(r["media_type"]), norm}
				lookup[k] = append(lookup[k], num(r["id"]))
			}
		}
	}
	perItem := map[int64][]indexer.Result{}
	for _, r := range results {
		rel := release.Parse(r.Title)
		mt := "movie"
		if rel.IsTV() {
			mt = "tv"
		}
		for _, id := range lookup[key{mt, release.NormaliseTitle(rel.Title)}] {
			perItem[id] = append(perItem[id], r)
		}
	}
	cfg := e.Config(ctx)
	for id, list := range perItem {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := e.grabFromFeed(ctx, id, list, cfg); err != nil {
			e.Log.Warn("feed grab failed", "item", id, "err", err)
		}
	}
	return nil
}

func (e *Engine) grabFromFeed(ctx context.Context, itemID int64, results []indexer.Result, cfg Config) error {
	unlock := e.lockItem(itemID)
	defer unlock()
	it, err := e.loadItem(ctx, itemID)
	if err != nil {
		return err
	}
	p, err := e.preset(ctx, it)
	if err != nil {
		return err
	}
	out := &Outcome{}
	if it.MediaType == "movie" {
		var active int
		_ = e.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM queue_items WHERE media_item_id = ? AND status IN ('queued','downloading','completed','importing','stalled')`, itemID).Scan(&active)
		if active > 0 {
			return nil
		}
		cands, err := e.evaluate(ctx, it, p, nil, nil, results, cfg)
		if err != nil {
			return err
		}
		_, err = e.grabBest(ctx, itemID, cands, out)
		return err
	}
	eps, err := e.loadEpisodes(ctx, itemID)
	if err != nil {
		return err
	}
	want := map[int64]bool{}
	for _, ep := range eps {
		if !ep.Monitored || ep.InQueue {
			continue
		}
		if ep.Tier == nil || (p.UpgradeEnabled && !p.CutoffMet(*ep.Tier)) {
			want[ep.ID] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	cands, err := e.evaluate(ctx, it, p, eps, want, results, cfg)
	if err != nil {
		return err
	}
	// Grab greedily, best first, never covering an episode twice.
	taken := map[int64]bool{}
	for _, c := range cands {
		if !c.Decision.Accepted {
			break
		}
		clash, useful := false, false
		for _, id := range c.EpisodeIDs {
			clash = clash || taken[id]
			useful = useful || want[id]
		}
		if clash || !useful {
			continue
		}
		if ok, err := e.grabBest(ctx, itemID, []Candidate{c}, out); err != nil {
			return err
		} else if ok {
			for _, id := range c.EpisodeIDs {
				taken[id] = true
			}
		}
	}
	return nil
}

// ---- scheduled searching

// shrinkEvery is how often a title already in the library is searched again
// for a smaller copy. Rarely: each look costs every indexer a request.
const shrinkEvery = 7 * 24 * time.Hour

// shrinkable lists titles that have their files, sit on a preset that takes
// a smaller copy, and have not been searched for a week, oldest search first.
func (e *Engine) shrinkable(ctx context.Context, limit int) []int64 {
	if limit <= 0 {
		return nil
	}
	presets, err := e.Presets.List(ctx)
	if err != nil || len(presets) == 0 {
		return nil
	}
	var marks []string
	var args []any
	for _, p := range presets {
		if p.TieBreakers.SmallerReplaces {
			marks = append(marks, "?")
			args = append(args, p.ID)
		}
	}
	if len(marks) == 0 {
		return nil
	}
	where := `preset_id IN (` + strings.Join(marks, ",") + `)`
	if presets[0].TieBreakers.SmallerReplaces {
		// A title with no preset of its own uses the first one.
		where = `(` + where + ` OR preset_id IS NULL)`
	}
	args = append(args, e.Now().Add(-shrinkEvery).Unix(), limit)
	rows, err := e.DB.QueryContext(ctx, `SELECT id FROM media_items WHERE monitored = 1 AND media_type IN ('movie','tv') AND status = 'available' AND `+where+` AND (last_search_at IS NULL OR last_search_at < ?) ORDER BY COALESCE(last_search_at, 0), id LIMIT ?`, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// SearchWanted searches a batch of missing titles that have not been
// searched recently, oldest search first. Room left in the batch goes to
// titles whose preset takes a smaller copy of what they already have.
func (e *Engine) SearchWanted(ctx context.Context, limit int) error {
	var n int
	if err := e.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM indexers WHERE enabled = 1 AND search_enabled = 1`).Scan(&n); err != nil || n == 0 {
		return err
	}
	cfg := e.Config(ctx)
	cut := e.Now().Add(-time.Duration(cfg.SearchIntervalHours) * time.Hour).Unix()
	rows, err := e.DB.QueryContext(ctx, `SELECT id FROM media_items WHERE monitored = 1 AND media_type IN ('movie','tv') AND status IN ('wanted','partial') AND (last_search_at IS NULL OR last_search_at < ?) ORDER BY COALESCE(last_search_at, 0), id LIMIT ?`, cut, limit)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	missing := len(ids)
	ids = append(ids, e.shrinkable(ctx, limit-missing)...)
	for i, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := e.SearchItem(ctx, id, i >= missing); err != nil {
			if errors.Is(err, ErrNoIndexers) {
				return nil
			}
			e.Log.Warn("scheduled search failed", "item", id, "err", err)
		}
	}
	return nil
}

// OnAdded is the library hook: search a title as soon as it is added.
func (e *Engine) OnAdded(itemID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	if _, err := e.SearchItem(ctx, itemID, false); err != nil && !errors.Is(err, ErrNoIndexers) {
		e.Log.Warn("search on add failed", "item", itemID, "err", err)
	}
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }
