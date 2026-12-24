package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/events"
)

// byHand is the reason given for a release somebody removed and blocked.
const byHand = "removed and blocklisted by hand"

// Speed is how fast a download was going when its client was last asked.
type Speed struct {
	BytesPerSecond int64
	ETASeconds     int64 // -1 unknown
}

// speedBook remembers the latest speed of every running download. It changes
// by the second, so it is kept in memory and never written to the database.
type speedBook struct {
	mu sync.Mutex
	m  map[int64]Speed
}

func (b *speedBook) set(id int64, s Speed) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[int64]Speed{}
	}
	b.m[id] = s
}

func (b *speedBook) forget(id int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.m, id)
}

// QueueSpeed is the last known speed of a download.
func (e *Engine) QueueSpeed(id int64) (Speed, bool) {
	e.speeds.mu.Lock()
	defer e.speeds.mu.Unlock()
	s, ok := e.speeds.m[id]
	return s, ok
}

// replace searches titles again, one after another, in the background.
func (e *Engine) replace(ctx context.Context, items []int64) {
	go func() {
		for _, id := range items {
			sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
			_, err := e.SearchItem(sctx, id, false)
			cancel()
			if errors.Is(err, ErrNoIndexers) {
				return
			}
			if err != nil {
				e.Log.Warn("replacement search failed", "item", id, "err", err)
			}
		}
	}()
}

// BulkResult says what became of the downloads a bulk action was given.
// Skipped ones are those the action does not apply to.
type BulkResult struct {
	Done    int    `json:"done"`
	Skipped int    `json:"skipped"`
	Failed  int    `json:"failed"`
	Error   string `json:"error,omitempty"` // the first failure
}

func (b *BulkResult) fail(err error) {
	b.Failed++
	if b.Error == "" {
		b.Error = err.Error()
	}
}

// queueRowsByID loads the downloads that are still in the queue, in the
// order given.
func (e *Engine) queueRowsByID(ctx context.Context, ids []int64) ([]queueRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := e.queueRows(ctx, `id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]queueRow, len(rows))
	for _, q := range rows {
		byID[q.ID] = q
	}
	out := make([]queueRow, 0, len(rows))
	for _, id := range ids {
		if q, ok := byID[id]; ok {
			out = append(out, q)
		}
	}
	return out, nil
}

// clientGivesUp is how many refusals in a row end a bulk action for one
// download client: past that it is most likely down, and asking it hundreds
// more times would only keep everybody waiting.
const clientGivesUp = 3

// ControlQueueItems pauses or resumes several downloads. Any that cannot be
// controlled (finished, or handed to a watch folder) are skipped.
func (e *Engine) ControlQueueItems(ctx context.Context, ids []int64, action string) (BulkResult, error) {
	var res BulkResult
	if action != ActionPause && action != ActionResume {
		return res, fmt.Errorf("%w: unknown action %q", ErrNoControl, action)
	}
	rows, err := e.queueRowsByID(ctx, ids)
	if err != nil {
		return res, err
	}
	res.Skipped = len(ids) - len(rows)
	refusals := map[int64]int{}
	for _, q := range rows {
		if q.Paused == (action == ActionPause) {
			res.Skipped++
			continue
		}
		if refusals[q.ClientID] >= clientGivesUp {
			res.Failed++
			continue
		}
		err := e.ControlQueueItem(ctx, q.ID, action)
		switch {
		case err == nil:
			res.Done++
			refusals[q.ClientID] = 0
		case errors.Is(err, ErrNoControl):
			res.Skipped++
		default:
			res.fail(err)
			refusals[q.ClientID]++
		}
	}
	return res, nil
}

// RemoveQueueItems is RemoveQueueItem for several downloads. With blocklist,
// each title is searched again once, after all of them are out of the way.
func (e *Engine) RemoveQueueItems(ctx context.Context, ids []int64, blocklist bool) (BulkResult, error) {
	var res BulkResult
	rows, err := e.queueRowsByID(ctx, ids)
	if err != nil {
		return res, err
	}
	res.Skipped = len(ids) - len(rows)
	var again []int64
	for _, q := range rows {
		if blocklist && q.Status != "failed" && q.Status != "imported" {
			if !e.markFailed(ctx, q, byHand, true) {
				res.Skipped++
				continue
			}
			res.Done++
			again = addOnce(again, q.ItemID)
			continue
		}
		if err := e.dropQueueRow(ctx, q, true); err != nil {
			res.fail(err)
			continue
		}
		res.Done++
	}
	if len(again) > 0 {
		e.replace(ctx, again)
	}
	return res, nil
}

func addOnce(list []int64, id int64) []int64 {
	if id == 0 || slices.Contains(list, id) {
		return list
	}
	return append(list, id)
}

// RetryFailed takes failed downloads off the list, makes sure their releases
// are blocked, and searches their titles for another one in the background.
// Marrow already does this by itself when a download fails, up to the retry
// limit; this is for when that found nothing or the limit was reached.
func (e *Engine) RetryFailed(ctx context.Context, ids []int64) (BulkResult, error) {
	var res BulkResult
	rows, err := e.queueRowsByID(ctx, ids)
	if err != nil {
		return res, err
	}
	res.Skipped = len(ids) - len(rows)
	var again []int64
	for _, q := range rows {
		if q.Status != "failed" || q.ItemID == 0 {
			res.Skipped++
			continue
		}
		e.Blocklist(ctx, q.ItemID, q.Title, q.GUID, q.IndexerID, firstNonEmpty(q.Error, "the download failed"))
		if err := e.dropQueueRow(ctx, q, true); err != nil {
			res.fail(err)
			continue
		}
		res.Done++
		again = addOnce(again, q.ItemID)
	}
	if len(again) > 0 {
		go e.searchAndReport(context.WithoutCancel(ctx), again)
	}
	return res, nil
}

// searchAndReport searches titles again and says so when nothing came of it.
// Whatever is grabbed announces itself.
func (e *Engine) searchAndReport(ctx context.Context, items []int64) {
	var empty []string
	for _, id := range items {
		sctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		out, err := e.SearchItem(sctx, id, false)
		cancel()
		if errors.Is(err, ErrNoIndexers) {
			e.Hub.Notify("failure", "Search failed", err.Error(), nil)
			return
		}
		var note string
		switch {
		case err != nil:
			note = err.Error()
		case len(out.Grabbed) == 0:
			note = firstNonEmpty(out.Note, "no other release was found")
		default:
			continue
		}
		var title string
		if e.DB.QueryRowContext(ctx, `SELECT title FROM media_items WHERE id = ?`, id).Scan(&title) != nil {
			continue // removed in the meantime
		}
		empty = append(empty, title+": "+note)
	}
	switch n := len(empty); {
	case n == 1:
		e.Hub.Notify("info", "Nothing new was grabbed", empty[0], nil)
	case n > 1:
		e.Hub.Notify("info", "Nothing new was grabbed", fmt.Sprintf("%s (and %d more)", empty[0], n-1), nil)
	}
}

// ErrNotBlockable means a history entry does not name a release that can be
// blocked.
var ErrNotBlockable = errors.New("that history entry has no release to block")

// BlockableSQL is true for a row of grab_history (named h) that names a
// release for a title still in the library. An entry about a file only counts
// when Marrow grabbed its release: files taken over from a folder have none.
const BlockableSQL = `(h.media_item_id IS NOT NULL AND h.release_title != '' AND (h.event IN ('grabbed','failed','quarantined')
	OR (h.event IN ('imported','upgraded','trashed','deleted') AND EXISTS (SELECT 1 FROM grab_history g WHERE g.media_item_id = h.media_item_id AND g.release_title = h.release_title AND g.event = 'grabbed'))))`

// BlockFromHistory bars the release a history entry names, so it is never
// grabbed again for that title. Downloads and files are left as they are.
func (e *Engine) BlockFromHistory(ctx context.Context, id int64) (title string, err error) {
	// An import does not record where the release came from; the grab does.
	row, found, err := e.DB.Row(ctx, `SELECT h.media_item_id, h.release_title, h.guid, h.indexer_id, g.guid AS grab_guid, g.indexer_id AS grab_indexer
		FROM grab_history h LEFT JOIN grab_history g ON g.media_item_id = h.media_item_id AND g.release_title = h.release_title AND g.event = 'grabbed'
		WHERE h.id = ? AND `+BlockableSQL+` ORDER BY g.id DESC LIMIT 1`, id)
	if err != nil {
		return "", err
	}
	if !found {
		return "", ErrNotBlockable
	}
	title = str(row["release_title"])
	guid, indexerID := str(row["guid"]), num(row["indexer_id"])
	if guid == "" {
		guid, indexerID = str(row["grab_guid"]), num(row["grab_indexer"])
	}
	e.Blocklist(ctx, num(row["media_item_id"]), title, guid, indexerID, "blocked by hand from the history")
	e.Hub.Publish(events.TopicQueue, map[string]any{"op": "blocked", "item": num(row["media_item_id"])})
	return title, nil
}
