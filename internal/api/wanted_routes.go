package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/engine"
)

// wantedMissing is every monitored film and aired episode that is not here.
// It takes today's date.
const wantedMissing = `SELECT m.id AS item_id, m.media_type, m.title, m.original_title, m.sort_title, m.year, m.poster_url, m.last_search_at, NULL AS episode_id, NULL AS season_number, NULL AS episode_number,
		'' AS episode_title, m.release_date AS date
	FROM media_items m WHERE m.media_type = 'movie' AND m.monitored = 1 AND m.status = 'wanted' AND ? != ''
	UNION ALL
	SELECT m.id, m.media_type, m.title, m.original_title, m.sort_title, m.year, m.poster_url, COALESCE(e.last_search_at, m.last_search_at), e.id, e.season_number, e.episode_number,
		e.title, e.air_date
	FROM episodes e JOIN media_items m ON m.id = e.media_item_id
	WHERE m.monitored = 1 AND e.monitored = 1 AND e.status = 'wanted' AND e.air_date != '' AND e.air_date <= ?`

// wantedCutoff is every monitored film and episode whose best file is below
// the quality its preset is still trying to reach.
const wantedCutoff = `SELECT m.id AS item_id, m.media_type, m.title, m.original_title, m.sort_title, m.year, m.poster_url, COALESCE(e.last_search_at, m.last_search_at) AS last_search_at,
		e.id AS episode_id, e.season_number, e.episode_number, e.title AS episode_title, COALESCE(e.air_date, m.release_date) AS date,
		p.name AS preset_name, f.resolution, f.source, MAX(f.quality_tier) AS quality_tier, p.upgrade_cutoff_tier AS cutoff_tier, f.size_bytes
	FROM media_files f JOIN media_items m ON m.id = f.media_item_id JOIN presets p ON p.id = m.preset_id
	LEFT JOIN episodes e ON e.id = f.episode_id
	WHERE f.trashed_at IS NULL AND m.monitored = 1 AND p.upgrade_enabled = 1 AND f.quality_tier >= 0 AND (e.id IS NULL OR e.monitored = 1)
	GROUP BY m.id, e.id HAVING MAX(f.quality_tier) < p.upgrade_cutoff_tier`

// wantedFilter is what the Wanted page is showing.
type wantedFilter struct {
	Kind string `json:"kind"` // missing or cutoff
	Type string `json:"type"` // movie, tv or both
	Text string `json:"q"`
	Sort string `json:"sort"` // out, title or searched
	Item int64  `json:"item"`
}

func (f *wantedFilter) check() error {
	if f.Kind != "cutoff" {
		f.Kind = "missing"
	}
	switch f.Type {
	case "", "movie", "tv":
	default:
		return badRequest("the type must be movie or tv")
	}
	switch f.Sort {
	case "":
		f.Sort = "out"
		if f.Kind == "cutoff" {
			f.Sort = "title"
		}
	case "out", "title", "searched":
	default:
		return badRequest("sort by out, title or searched")
	}
	return nil
}

func wantedQuery(r *http.Request) (wantedFilter, error) {
	q := r.URL.Query()
	f := wantedFilter{Kind: q.Get("kind"), Type: q.Get("type"), Text: q.Get("q"), Sort: q.Get("sort"), Item: int64(queryInt(r, "item", 0))}
	return f, f.check()
}

// from is the filtered list as the rest of a SELECT, with its arguments.
func (f wantedFilter) from() (string, []any) {
	base, args := wantedCutoff, []any{}
	if f.Kind == "missing" {
		today := time.Now().Format("2006-01-02")
		base, args = wantedMissing, []any{today, today}
	}
	sql := ` FROM (` + base + `) WHERE 1`
	if f.Type != "" {
		sql, args = sql+` AND media_type = ?`, append(args, f.Type)
	}
	if f.Item > 0 {
		sql, args = sql+` AND item_id = ?`, append(args, f.Item)
	}
	if text := strings.TrimSpace(f.Text); text != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text) + "%"
		sql, args = sql+` AND (title LIKE ? ESCAPE '\' OR original_title LIKE ? ESCAPE '\')`, append(args, like, like)
	}
	return sql, args
}

var (
	wantedRowOrder   = map[string]string{"out": "date DESC, sort_title", "title": "sort_title", "searched": "COALESCE(last_search_at, 0), sort_title"}
	wantedTitleOrder = map[string]string{"out": "MAX(date) DESC, sort_title", "title": "sort_title", "searched": "COALESCE(MAX(last_search_at), 0), sort_title"}
)

func (s *Server) wantedRoutes() {
	// One row for each film or episode.
	s.handle("GET /api/v1/wanted", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		f, err := wantedQuery(r)
		if err != nil {
			return err
		}
		from, args := f.from()
		limit, offset := min(max(queryInt(r, "limit", 200), 1), 1000), max(queryInt(r, "offset", 0), 0)
		rows, err := s.DB.Rows(r.Context(), `SELECT *`+from+` ORDER BY `+wantedRowOrder[f.Sort]+`, item_id, season_number, episode_number LIMIT ? OFFSET ?`, append(args, limit, offset)...)
		if err != nil {
			return err
		}
		return s.wantedAnswer(w, r, f, rows)
	})

	// One row for each title, with how many of its episodes are on the list. A
	// title with only one says which; the rest are read with item= above.
	s.handle("GET /api/v1/wanted/titles", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		f, err := wantedQuery(r)
		if err != nil {
			return err
		}
		from, args := f.from()
		limit, offset := min(max(queryInt(r, "limit", 100), 1), 500), max(queryInt(r, "offset", 0), 0)
		cols := `item_id, media_type, title, year, poster_url, COUNT(*) AS count, MAX(date) AS date, MAX(last_search_at) AS last_search_at,
			MAX(episode_id) AS episode_id, MAX(season_number) AS season_number, MAX(episode_number) AS episode_number, MAX(episode_title) AS episode_title`
		if f.Kind == "cutoff" {
			cols += `, MAX(resolution) AS resolution, MAX(source) AS source`
		}
		rows, err := s.DB.Rows(r.Context(), `SELECT `+cols+from+` GROUP BY item_id ORDER BY `+wantedTitleOrder[f.Sort]+`, item_id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if n, _ := row["count"].(int64); n > 1 {
				for _, k := range []string{"episode_id", "season_number", "episode_number", "episode_title", "resolution", "source"} {
					delete(row, k)
				}
			}
		}
		return s.wantedAnswer(w, r, f, rows)
	})

	// How many titles are on the missing list. Only a number, for the figures
	// on Home, so anyone signed in may read it.
	s.handle("GET /api/v1/wanted/count", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		n, titles, err := s.wantedCount(r.Context(), wantedFilter{Kind: "missing"})
		if err != nil {
			return err
		}
		return ok(w, map[string]any{"titles": titles, "missing": n})
	})

	// Search a set of titles or episodes in the background, one at a time.
	// With all, everything the filter shows, longest since a search first.
	s.handle("POST /api/v1/wanted/search", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			ItemIDs    []int64      `json:"item_ids"`
			EpisodeIDs []int64      `json:"episode_ids"`
			Upgrades   bool         `json:"upgrades"`
			All        bool         `json:"all"`
			Filter     wantedFilter `json:"filter"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		const most = 500
		ids, eps := uniqueIDs(in.ItemIDs), uniqueIDs(in.EpisodeIDs)
		if in.All {
			if err := in.Filter.check(); err != nil {
				return err
			}
			from, args := in.Filter.from()
			found, err := s.DB.Rows(r.Context(), `SELECT item_id`+from+` GROUP BY item_id ORDER BY `+wantedTitleOrder["searched"]+` LIMIT ?`, append(args, most)...)
			if err != nil {
				return err
			}
			ids, eps = nil, nil
			for _, row := range found {
				id, _ := row["item_id"].(int64)
				ids = append(ids, id)
			}
			in.Upgrades = in.Filter.Kind == "cutoff"
		}
		if len(ids)+len(eps) == 0 {
			return badRequest("choose at least one title")
		}
		if len(ids)+len(eps) > most {
			return badRequest("search %d titles at most in one go", most)
		}
		s.audit(r, "wanted.search", "", map[string]any{"titles": len(ids), "episodes": len(eps), "upgrades": in.Upgrades})
		if len(ids) > 0 {
			s.searchInBackground(ids, in.Upgrades)
		}
		if len(eps) > 0 {
			s.searchEpisodesInBackground(eps, in.Upgrades)
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"started": len(ids) + len(eps)})
		return nil
	})

	// Take titles off the list. A film stops being monitored. For a series only
	// the episodes on the list do, so new ones are still fetched.
	s.handle("POST /api/v1/wanted/unmonitor", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Kind       string  `json:"kind"`
			ItemIDs    []int64 `json:"item_ids"`
			EpisodeIDs []int64 `json:"episode_ids"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		ids, eps := uniqueIDs(in.ItemIDs), uniqueIDs(in.EpisodeIDs)
		if len(ids)+len(eps) == 0 {
			return badRequest("choose at least one title")
		}
		if len(ids)+len(eps) > 2000 {
			return badRequest("change 2000 titles at most in one go")
		}
		ctx := r.Context()
		films, episodes := []int64{}, map[int64][]int64{}
		for _, id := range ids {
			f := wantedFilter{Kind: in.Kind, Item: id}
			_ = f.check()
			from, args := f.from()
			rows, err := s.DB.Rows(ctx, `SELECT media_type, episode_id`+from, args...)
			if err != nil {
				return err
			}
			for _, row := range rows {
				if ep, ok := row["episode_id"].(int64); ok {
					episodes[id] = append(episodes[id], ep)
				} else if row["media_type"] == "movie" {
					films = append(films, id)
				}
			}
		}
		for _, ep := range eps {
			var item int64
			if s.DB.QueryRowContext(ctx, `SELECT media_item_id FROM episodes WHERE id = ?`, ep).Scan(&item) == nil {
				episodes[item] = append(episodes[item], ep)
			}
		}
		for _, id := range films {
			if _, err := s.DB.ExecContext(ctx, `UPDATE media_items SET monitored = 0, updated_at = ? WHERE id = ?`, time.Now().Unix(), id); err != nil {
				return err
			}
			_ = s.Library.RecomputeStatus(ctx, id)
		}
		n := 0
		for id, list := range episodes {
			list = uniqueIDs(list)
			if err := s.Library.SetEpisodesMonitored(ctx, id, list, false); err != nil {
				return err
			}
			n += len(list)
		}
		s.audit(r, "wanted.unmonitor", "", map[string]any{"films": len(films), "episodes": n})
		s.Hub.Publish("media", map[string]any{"op": "bulk"})
		return ok(w, map[string]any{"films": len(films), "episodes": n})
	})

	// Search for one episode and say what came of it.
	s.handle("POST /api/v1/library/{id}/episodes/{episode}/search", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		ep, err := pathID(r, "episode")
		if err != nil {
			return err
		}
		var in struct {
			Upgrades bool `json:"upgrades"`
		}
		_ = decode(r, &in)
		var n int
		if s.DB.QueryRowContext(r.Context(), `SELECT 1 FROM episodes WHERE id = ? AND media_item_id = ?`, ep, id).Scan(&n) != nil {
			return errNotFound
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Minute)
		defer cancel()
		out, err := s.Engine.SearchEpisode(ctx, id, ep, in.Upgrades)
		if errors.Is(err, engine.ErrNoEpisode) {
			return errNotFound
		}
		if err != nil {
			return engineErr(err)
		}
		return ok(w, out)
	})
}

// wantedCount is how many films and episodes match, and of how many titles.
func (s *Server) wantedCount(ctx context.Context, f wantedFilter) (n, titles int, err error) {
	from, args := f.from()
	err = s.DB.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(DISTINCT item_id)`+from, args...).Scan(&n, &titles)
	return n, titles, err
}

// wantedAnswer sends a page of the list with the counts around it: how much
// matches the filter, and how long each of the two lists is without one.
func (s *Server) wantedAnswer(w http.ResponseWriter, r *http.Request, f wantedFilter, rows []map[string]any) error {
	ctx := r.Context()
	total, titles, err := s.wantedCount(ctx, f)
	if err != nil {
		return err
	}
	missing, _, err := s.wantedCount(ctx, wantedFilter{Kind: "missing"})
	if err != nil {
		return err
	}
	cutoff, _, err := s.wantedCount(ctx, wantedFilter{Kind: "cutoff"})
	if err != nil {
		return err
	}
	return ok(w, map[string]any{"kind": f.Kind, "rows": rows, "total": total, "titles": titles, "missing": missing, "cutoff": cutoff})
}

// searchEpisodesInBackground searches single episodes one after another and
// reports once.
func (s *Server) searchEpisodesInBackground(eps []int64, upgrades bool) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		grabbed, failed := 0, 0
		for _, ep := range eps {
			var item int64
			if s.DB.QueryRowContext(ctx, `SELECT media_item_id FROM episodes WHERE id = ?`, ep).Scan(&item) != nil {
				continue
			}
			out, err := s.Engine.SearchEpisode(ctx, item, ep, upgrades)
			if err != nil {
				failed++
				if engineStops(err) {
					s.Hub.Notify("failure", "Search stopped", err.Error(), nil)
					return
				}
				continue
			}
			grabbed += len(out.Grabbed)
		}
		msg := fmt.Sprintf("%d episodes searched, %d releases grabbed", len(eps), grabbed)
		if failed > 0 {
			msg += fmt.Sprintf(", %d searches failed", failed)
		}
		s.Hub.Notify("info", "Search finished", msg, nil)
	}()
}
