package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/engine"
	"github.com/usersaynoso/marrow/internal/release"
)

// maxBulk is the most rows one bulk action takes. The queue list shows 500
// and the blocklist 1000.
const maxBulk = 1000

// historyEvents are the kinds of entry the history can hold.
var historyEvents = []string{"grabbed", "imported", "upgraded", "failed", "quarantined", "skipped", "trashed", "deleted", "restored", "purged"}

// activityRoutes are the Activity page's bulk actions and filters. The lists
// themselves are in queueRoutes.
func (s *Server) activityRoutes() {
	// One action for several downloads: pause, resume, remove, import (try
	// the import again) or retry (look for another in place of a failed one).
	// Downloads the action does not apply to are skipped, not refused.
	s.handle("POST /api/v1/queue/bulk", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			IDs       []int64 `json:"ids"`
			Action    string  `json:"action"`
			Blocklist bool    `json:"blocklist"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		ids, err := bulkIDs(in.IDs, "download")
		if err != nil {
			return err
		}
		ctx := context.WithoutCancel(r.Context())
		var res engine.BulkResult
		switch in.Action {
		case engine.ActionPause, engine.ActionResume:
			res, err = s.Engine.ControlQueueItems(ctx, ids, in.Action)
		case "remove":
			res, err = s.Engine.RemoveQueueItems(ctx, ids, in.Blocklist)
		case "retry":
			res, err = s.Engine.RetryFailed(ctx, ids)
		case "import":
			res, err = s.importAgain(ctx, ids)
		default:
			return badRequest("unknown action %q", in.Action)
		}
		if err != nil {
			return err
		}
		details := map[string]any{"downloads": res.Done}
		if in.Action == "remove" {
			details["blocklist"] = in.Blocklist
		}
		s.audit(r, "queue.bulk_"+in.Action, "", details)
		return ok(w, res)
	})

	// How many entries of each kind the history holds, for its filter. Takes
	// the same item and q as the history itself.
	s.handle("GET /api/v1/history/events", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		where, args, err := historyFilter(r)
		if err != nil {
			return err
		}
		rows, err := s.DB.Rows(r.Context(), `SELECT h.event, COUNT(*) AS n FROM grab_history h LEFT JOIN media_items m ON m.id = h.media_item_id WHERE `+where+` GROUP BY h.event`, args...)
		if err != nil {
			return err
		}
		out := map[string]any{}
		for _, row := range rows {
			if ev, isText := row["event"].(string); isText {
				out[ev] = row["n"]
			}
		}
		return ok(w, out)
	})

	// Block the release a history entry names.
	s.handle("POST /api/v1/history/{id}/block", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		title, err := s.Engine.BlockFromHistory(r.Context(), id)
		if errors.Is(err, engine.ErrNotBlockable) {
			return errf(http.StatusConflict, "%v", err)
		}
		if err != nil {
			return err
		}
		s.audit(r, "blocklist.add", title, nil)
		return noContent(w)
	})

	// Take several releases off the blocklist.
	s.handle("POST /api/v1/blocklist/allow", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			IDs []int64 `json:"ids"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		ids, err := bulkIDs(in.IDs, "release")
		if err != nil {
			return err
		}
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		res, err := s.DB.ExecContext(r.Context(), `DELETE FROM blocklist WHERE id IN (`+marks(len(ids))+`)`, args...)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		s.audit(r, "blocklist.allow", "", map[string]any{"releases": n})
		return ok(w, map[string]any{"allowed": n})
	})
}

func marks(n int) string { return strings.TrimSuffix(strings.Repeat("?,", n), ",") }

func bulkIDs(in []int64, noun string) ([]int64, error) {
	ids := uniqueIDs(in)
	if len(ids) == 0 {
		return nil, badRequest("choose at least one %s", noun)
	}
	if len(ids) > maxBulk {
		return nil, badRequest("choose %d %ss at most in one go", maxBulk, noun)
	}
	return ids, nil
}

// importAgain starts the import of every download that is waiting for one,
// one after another in the background.
func (s *Server) importAgain(ctx context.Context, ids []int64) (engine.BulkResult, error) {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.DB.Rows(ctx, `SELECT id FROM queue_items WHERE status IN ('quarantined','completed') AND id IN (`+marks(len(ids))+`) ORDER BY id`, args...)
	if err != nil {
		return engine.BulkResult{}, err
	}
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 12*time.Hour)
		defer cancel()
		for _, row := range rows {
			id, _ := row["id"].(int64)
			if err := s.Importer.Import(ctx, id, false); err != nil {
				s.Log.Warn("import did not run", "queue", id, "err", err)
			}
		}
	}()
	return engine.BulkResult{Done: len(rows), Skipped: len(ids) - len(rows)}, nil
}

// addSpeed gives a queue row the speed and time left last heard from its
// download client. Both are null when they are not known.
func (s *Server) addSpeed(row map[string]any) {
	row["speed"], row["eta"] = nil, nil
	id, _ := row["id"].(int64)
	sp, known := s.Engine.QueueSpeed(id)
	if !known || row["status"] != "downloading" {
		return
	}
	row["speed"] = sp.BytesPerSecond
	if sp.ETASeconds > 0 {
		row["eta"] = sp.ETASeconds
	}
}

// textFilter turns ?q= into SQL that wants every word of it somewhere in the
// given columns. Going by word lets "the matrix" find "The.Matrix.1999".
func textFilter(r *http.Request, cols ...string) (string, []any, error) {
	q := r.URL.Query().Get("q")
	if utf8.RuneCountInString(q) > 200 {
		return "", nil, badRequest("the search text is too long")
	}
	words := strings.Fields(q)
	if len(words) > 20 {
		return "", nil, badRequest("the search text has too many words")
	}
	var sql strings.Builder
	var args []any
	escape := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	for _, w := range words {
		alts := make([]string, len(cols))
		for i, c := range cols {
			alts[i] = c + ` LIKE ? ESCAPE '\'`
			args = append(args, "%"+escape.Replace(w)+"%")
		}
		sql.WriteString(" AND (" + strings.Join(alts, " OR ") + ")")
	}
	return sql.String(), args, nil
}

// historyFilter reads the item and q filters of the history routes.
func historyFilter(r *http.Request) (string, []any, error) {
	where, args := "1 = 1", []any{}
	if item := queryInt(r, "item", 0); item > 0 {
		where, args = "h.media_item_id = ?", []any{item}
	}
	text, targs, err := textFilter(r, "h.release_title", "m.title")
	return where + text, append(args, targs...), err
}

type episodeCode struct{ season, number int }

// labelEpisodes adds episode_label to queue or history rows: which episodes
// a release is for, as "S02E05" or "Season 2". It is empty for films. One
// query covers every row (or a few, for a very long list).
func (s *Server) labelEpisodes(ctx context.Context, rows []map[string]any) error {
	perRow := make([][]int64, len(rows))
	var all []int64
	for i, row := range rows {
		raw, _ := row["episode_ids"].(string)
		_ = json.Unmarshal([]byte(raw), &perRow[i])
		all = append(all, perRow[i]...)
	}
	codes := map[int64]episodeCode{}
	for chunk := range slices.Chunk(uniqueIDs(all), 5000) {
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		found, err := s.DB.QueryContext(ctx, `SELECT id, season_number, episode_number FROM episodes WHERE id IN (`+marks(len(chunk))+`)`, args...)
		if err != nil {
			return err
		}
		for found.Next() {
			var id int64
			var c episodeCode
			if err := found.Scan(&id, &c.season, &c.number); err != nil {
				found.Close()
				return err
			}
			codes[id] = c
		}
		found.Close()
		if err := found.Err(); err != nil {
			return err
		}
	}
	for i, row := range rows {
		var eps []episodeCode
		for _, id := range perRow[i] {
			if c, known := codes[id]; known {
				eps = append(eps, c)
			}
		}
		// What was imported from a pack may be only part of it, so entries
		// about files always say which episodes.
		ev, inHistory := row["event"].(string)
		title, _ := row["release_title"].(string)
		whole := !inHistory || ev == "grabbed" || ev == "failed" || ev == "quarantined"
		pack := len(eps) > 1 && whole && release.Parse(title).SeasonPack
		row["episode_label"] = episodeLabel(eps, pack)
	}
	return nil
}

// episodeLabel names a set of episodes: by season for a pack, otherwise by
// code, with runs joined up ("S02E05-E07") and a long list cut short.
func episodeLabel(eps []episodeCode, pack bool) string {
	if len(eps) == 0 {
		return ""
	}
	eps = slices.Clone(eps)
	slices.SortFunc(eps, func(a, b episodeCode) int {
		return cmp.Or(cmp.Compare(a.season, b.season), cmp.Compare(a.number, b.number))
	})
	eps = slices.Compact(eps)
	if pack {
		var seasons []int
		for _, e := range eps {
			seasons = append(seasons, e.season)
		}
		seasons = slices.Compact(seasons)
		first, last := seasons[0], seasons[len(seasons)-1]
		switch {
		case len(seasons) == 1 && first == 0:
			return "Specials"
		case len(seasons) == 1:
			return fmt.Sprintf("Season %d", first)
		case last-first == len(seasons)-1:
			return fmt.Sprintf("Seasons %d to %d", first, last)
		}
		parts := make([]string, len(seasons))
		for i, n := range seasons {
			parts[i] = strconv.Itoa(n)
		}
		return "Seasons " + strings.Join(parts, ", ")
	}
	const most = 3
	var parts []string
	left := 0
	for i := 0; i < len(eps); {
		j := i
		for j+1 < len(eps) && eps[j+1].season == eps[i].season && eps[j+1].number == eps[j].number+1 {
			j++
		}
		if len(parts) == most {
			left += j - i + 1
		} else if part := fmt.Sprintf("S%02dE%02d", eps[i].season, eps[i].number); j > i {
			parts = append(parts, fmt.Sprintf("%s-E%02d", part, eps[j].number))
		} else {
			parts = append(parts, part)
		}
		i = j + 1
	}
	label := strings.Join(parts, ", ")
	if left > 0 {
		label += fmt.Sprintf(" and %d more", left)
	}
	return label
}
