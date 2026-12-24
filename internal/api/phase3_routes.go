package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/download"
	"github.com/usersaynoso/marrow/internal/engine"
	"github.com/usersaynoso/marrow/internal/indexer"
	"github.com/usersaynoso/marrow/internal/sched"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/subtitles"
)

func (s *Server) phase3Routes() {
	s.indexerRoutes()
	s.clientRoutes()
	s.queueRoutes()
	s.searchRoutes()
	s.subtitleRoutes()
	s.phase4Routes()
}

func httpURL(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// engineErr maps engine failures to useful status codes.
func engineErr(err error) error {
	var ge *engine.GrabError
	switch {
	case errors.Is(err, engine.ErrNoIndexers), errors.Is(err, engine.ErrNoClient):
		return errf(http.StatusPreconditionFailed, "%v", err)
	case errors.As(err, &ge):
		return errf(http.StatusBadGateway, "%v", err)
	}
	var he *HTTPError
	if errors.As(err, &he) {
		return err
	}
	return errf(http.StatusBadGateway, "%v", err)
}

// ----------------------------------------------------------------- indexers

func (s *Server) indexerRoutes() {
	kinds := map[string]bool{"torznab": true, "newznab": true, "cardigann": true}
	validate := func(r *http.Request, row map[string]any, cfg map[string]any) error {
		if k, ok := row["protocol"].(string); ok && !kinds[k] {
			return badRequest("the indexer type must be torznab, newznab or cardigann")
		}
		if u, _ := row["url"].(string); u != "" && !httpURL(u) {
			return badRequest("the address must be a full http:// or https:// URL")
		}
		if u, _ := row["flaresolverr_url"].(string); u != "" && !httpURL(u) {
			return badRequest("the FlareSolverr address must be a full http:// or https:// URL")
		}
		if c, _ := row["cron_override"].(string); c != "" {
			if _, err := sched.ParseCron(c); err != nil {
				return badRequest("the schedule is not a valid cron expression: %v", err)
			}
		}
		if y, _ := row["definition_yaml"].(string); y != "" {
			if _, err := indexer.ParseDefinition(y); err != nil {
				return badRequest("%v", err)
			}
		}
		if row["protocol"] == "cardigann" && row["definition_yaml"] == "" {
			return badRequest("a Cardigann indexer needs its YAML definition")
		}
		if (row["protocol"] == "torznab" || row["protocol"] == "newznab") && row["url"] == "" {
			return badRequest("the indexer needs an address")
		}
		for _, k := range []string{"rate_limit_rpm", "rss_interval_minutes", "priority"} {
			if n, ok := row[k].(int64); ok && (n < 0 || n > 10000) {
				return badRequest("%s is out of range", k)
			}
		}
		return nil
	}
	s.registerResource(resource{
		name: "indexers", table: "indexers", config: true, read: auth.RoleAdmin, write: auth.RoleAdmin, order: "priority, name",
		cols:  []string{"name", "protocol", "url", "definition_yaml", "flaresolverr_url", "categories", "priority", "rate_limit_rpm", "rss_interval_minutes", "cron_override", "enabled", "rss_enabled", "search_enabled"},
		bools: []string{"enabled", "rss_enabled", "search_enabled"}, validate: validate,
		changed: func(ctx context.Context, id int64, op string) { s.Engine.ForgetIndexer(id) },
	})

	// Test settings before (or after) saving. With an id, masked secrets
	// are filled in from what is stored.
	s.handle("POST /api/v1/indexers/test", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in map[string]any
		if err := decode(r, &in); err != nil {
			return err
		}
		cfg, _ := in["config"].(map[string]any)
		if cfg == nil {
			cfg = map[string]any{}
		}
		if id, ok := in["id"].(float64); ok && id > 0 {
			var enc string
			if err := s.DB.QueryRowContext(r.Context(), `SELECT config_enc FROM indexers WHERE id = ?`, int64(id)).Scan(&enc); err == nil {
				cfg = secrets.MergeMasked(cfg, s.storedConfig(enc))
			}
		}
		delete(in, "id") // never reuse a cached session for a test
		ix, err := s.Engine.NewIndexer(engine.IndexerConfig(in, cfg))
		if err != nil {
			return badRequest("%v", err)
		}
		ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
		defer cancel()
		if err := ix.Test(ctx); err != nil {
			return errf(http.StatusBadGateway, "%v", err)
		}
		return ok(w, map[string]any{"ok": true})
	})
	s.handle("POST /api/v1/indexers/{id}/reset", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if _, err := s.DB.ExecContext(r.Context(), `UPDATE indexers SET failure_count = 0, backoff_until = NULL, last_error = '' WHERE id = ?`, id); err != nil {
			return err
		}
		s.Engine.ForgetIndexer(id)
		return noContent(w)
	})
	// Ready-made definitions for well-known public indexers.
	s.handle("GET /api/v1/indexers/catalogue", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		return ok(w, indexer.Catalogue())
	})
	// Reads a Cardigann definition so the form can ask for what it needs.
	s.handle("POST /api/v1/indexers/definition", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			YAML string `json:"yaml"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		def, err := indexer.ParseDefinition(in.YAML)
		if err != nil {
			return badRequest("%v", err)
		}
		return ok(w, map[string]any{"id": def.ID, "name": def.Name, "description": def.Description, "type": def.Type, "language": def.Language, "links": def.Links, "settings": def.UserSettings()})
	})
}

// --------------------------------------------------------- download clients

func (s *Server) clientRoutes() {
	s.registerResource(resource{
		name: "download-clients", table: "download_clients", config: true, read: auth.RoleAdmin, write: auth.RoleAdmin, order: "priority, name",
		cols: []string{"name", "kind", "priority", "enabled"}, bools: []string{"enabled"},
		validate: func(r *http.Request, row map[string]any, cfg map[string]any) error {
			kind, _ := row["kind"].(string)
			if kind == "" {
				return nil // an update that leaves the kind alone
			}
			if _, ok := download.Kinds[kind]; !ok {
				return badRequest("unknown download client type")
			}
			if _, err := download.New(engine.ClientConfig(kind, cfg)); err != nil {
				return badRequest("%v", err)
			}
			return nil
		},
		changed: func(ctx context.Context, id int64, op string) { s.Engine.ForgetClient(id) },
		decorate: func(ctx context.Context, row map[string]any) {
			if kind, _ := row["kind"].(string); kind != "" {
				proto := download.Kinds[kind]
				if kind == "blackhole" {
					proto = "torrent"
					if cfg, _ := row["config"].(map[string]any); cfg["protocol"] == "usenet" {
						proto = "usenet"
					}
				}
				row["protocol"] = proto
			}
		},
	})
	s.handle("POST /api/v1/download-clients/test", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			ID     int64          `json:"id"`
			Kind   string         `json:"kind"`
			Config map[string]any `json:"config"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if in.Config == nil {
			in.Config = map[string]any{}
		}
		if in.ID > 0 {
			var enc string
			if err := s.DB.QueryRowContext(r.Context(), `SELECT config_enc FROM download_clients WHERE id = ?`, in.ID).Scan(&enc); err == nil {
				in.Config = secrets.MergeMasked(in.Config, s.storedConfig(enc))
			}
		}
		cl, err := s.Engine.NewClient(engine.ClientConfig(in.Kind, in.Config))
		if err != nil {
			return badRequest("%v", err)
		}
		ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
		defer cancel()
		if err := cl.Test(ctx); err != nil {
			return errf(http.StatusBadGateway, "%v", err)
		}
		return ok(w, map[string]any{"ok": true})
	})
	s.registerResource(resource{
		name: "remote-path-mappings", table: "remote_path_mappings", read: auth.RoleAdmin, write: auth.RoleAdmin, order: "download_client_id, id",
		cols: []string{"download_client_id", "client_path", "local_path"},
		validate: func(r *http.Request, row map[string]any, _ map[string]any) error {
			for _, k := range []string{"client_path", "local_path"} {
				if v, ok := row[k].(string); ok && strings.TrimSpace(v) == "" {
					return badRequest("both paths are needed")
				}
			}
			return nil
		},
		changed: func(ctx context.Context, id int64, op string) {
			rows, _ := s.DB.Rows(ctx, `SELECT id FROM download_clients`)
			for _, c := range rows {
				if cid, ok := c["id"].(int64); ok {
					s.Engine.ForgetClient(cid)
				}
			}
		},
	})
	s.handle("GET /api/v1/settings/downloads", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		return ok(w, s.Engine.Config(r.Context()))
	})
	s.handle("PUT /api/v1/settings/downloads", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		c := s.Engine.Config(r.Context())
		if err := decode(r, &c); err != nil {
			return err
		}
		switch {
		case c.StallMinutes < 0 || c.StallMinutes > 100000:
			return badRequest("the stall time is out of range")
		case c.MaxRetries < 0 || c.MaxRetries > 20:
			return badRequest("retries must be between 0 and 20")
		case c.SearchIntervalHours < 1 || c.SearchIntervalHours > 720:
			return badRequest("the search interval must be between 1 and 720 hours")
		case c.UsenetRetentionDays < 0, c.MinSeeders < 0:
			return badRequest("values cannot be negative")
		}
		if err := s.Settings.Set(r.Context(), engine.SettingsKey, c); err != nil {
			return err
		}
		s.audit(r, "settings.downloads", "", nil)
		return ok(w, c)
	})
}

// -------------------------------------------------------------------- queue

func (s *Server) queueRoutes() {
	s.handle("GET /api/v1/queue", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		rows, err := s.DB.Rows(r.Context(), `SELECT q.id, q.media_item_id, q.episode_ids, q.release_title, q.protocol, q.size_bytes, q.score, q.quality_tier, q.status, q.paused, q.download_client_id AS client_id, q.progress, q.quarantine_reason, q.error, q.stalled_since, q.added_at, q.updated_at, q.client_item_id,
			m.title AS item_title, m.media_type, m.poster_url, c.name AS client_name, c.kind AS client_kind, i.name AS indexer_name
			FROM queue_items q LEFT JOIN media_items m ON m.id = q.media_item_id LEFT JOIN download_clients c ON c.id = q.download_client_id LEFT JOIN indexers i ON i.id = q.indexer_id
			ORDER BY q.status IN ('imported','failed'), q.added_at DESC LIMIT 500`)
		if err != nil {
			return err
		}
		if err := s.labelEpisodes(r.Context(), rows); err != nil {
			return err
		}
		for _, row := range rows {
			s.addSpeed(row)
			if e, ok := row["episode_ids"].(string); ok {
				row["episode_ids"] = jsonRaw(e)
			}
			if n, ok := row["paused"].(int64); ok {
				row["paused"] = n != 0
			}
		}
		return ok(w, rows)
	})
	s.handle("DELETE /api/v1/queue/{id}", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		q := r.URL.Query()
		if err := s.Engine.RemoveQueueItem(context.WithoutCancel(r.Context()), id, q.Get("delete_data") != "false", q.Get("blocklist") == "true"); err != nil {
			return errf(http.StatusNotFound, "%v", err)
		}
		s.audit(r, "queue.remove", strconv.FormatInt(id, 10), map[string]any{"blocklist": q.Get("blocklist") == "true"})
		return noContent(w)
	})
	// Pause, resume, or move a download to the front or back of its client's queue.
	s.handle("POST /api/v1/queue/{id}/control", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		var in struct {
			Action string `json:"action"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		err = s.Engine.ControlQueueItem(context.WithoutCancel(r.Context()), id, in.Action)
		switch {
		case errors.Is(err, engine.ErrNoControl):
			return errf(http.StatusConflict, "%v", err)
		case err != nil:
			return errf(http.StatusBadGateway, "%v", err)
		}
		s.audit(r, "queue."+in.Action, strconv.FormatInt(id, 10), nil)
		return noContent(w)
	})
	s.handle("GET /api/v1/history", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		limit := min(max(queryInt(r, "limit", 100), 1), 500)
		offset := max(queryInt(r, "offset", 0), 0)
		where, args, err := historyFilter(r)
		if err != nil {
			return err
		}
		if ev := r.URL.Query().Get("event"); ev != "" {
			if !slices.Contains(historyEvents, ev) {
				return badRequest("unknown kind of event")
			}
			where += " AND h.event = ?"
			args = append(args, ev)
		}
		// Paging by id, unlike offset, does not repeat or miss a row when
		// something new is recorded between two pages.
		if v := r.URL.Query().Get("before"); v != "" {
			before, err := strconv.ParseInt(v, 10, 64)
			if err != nil || before < 1 {
				return badRequest("before must be the id of a history entry")
			}
			where += " AND h.id < ?"
			args = append(args, before)
		}
		rows, err := s.DB.Rows(r.Context(), `SELECT h.id, h.media_item_id, h.episode_ids, h.event, h.release_title, h.size_bytes, h.score, h.details, h.created_at, m.title AS item_title, m.media_type,
			`+engine.BlockableSQL+` AS can_block,
			EXISTS (SELECT 1 FROM blocklist b WHERE b.media_item_id = h.media_item_id AND b.release_title = h.release_title) AS blocked,
			CASE WHEN h.event IN ('imported','upgraded') AND m.id IS NOT NULL AND h.details NOT LIKE '%"adopted":%'
				THEN NOT EXISTS (SELECT 1 FROM media_files f WHERE f.media_item_id = h.media_item_id AND f.release_title = h.release_title AND f.trashed_at IS NULL) ELSE 0 END AS gone,
			CASE WHEN h.event IN ('deleted','trashed') AND json_valid(h.details) THEN EXISTS (SELECT 1 FROM trash t WHERE t.id = json_extract(h.details, '$.trash_id')) ELSE 0 END AS in_trash
			FROM grab_history h LEFT JOIN media_items m ON m.id = h.media_item_id WHERE `+where+` ORDER BY h.id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
		if err != nil {
			return err
		}
		if err := s.labelEpisodes(r.Context(), rows); err != nil {
			return err
		}
		for _, row := range rows {
			for _, k := range []string{"can_block", "blocked", "gone", "in_trash"} {
				row[k] = row[k] == int64(1)
			}
			for _, k := range []string{"episode_ids", "details"} {
				if v, ok := row[k].(string); ok {
					row[k] = jsonRaw(v)
				}
			}
		}
		return ok(w, rows)
	})
	s.handle("GET /api/v1/blocklist", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		where, args := "1 = 1", []any{}
		if item := queryInt(r, "item", 0); item > 0 {
			where, args = "b.media_item_id = ?", []any{item}
		}
		text, targs, err := textFilter(r, "b.release_title", "m.title")
		if err != nil {
			return err
		}
		where, args = where+text, append(args, targs...)
		rows, err := s.DB.Rows(r.Context(), `SELECT b.id, b.media_item_id, b.release_title, b.reason, b.created_at, m.title AS item_title FROM blocklist b LEFT JOIN media_items m ON m.id = b.media_item_id WHERE `+where+` ORDER BY b.id DESC LIMIT 1000`, args...)
		if err != nil {
			return err
		}
		return ok(w, rows)
	})
	s.handle("DELETE /api/v1/blocklist/{id}", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM blocklist WHERE id = ?`, id); err != nil {
			return err
		}
		return noContent(w)
	})
	s.handle("DELETE /api/v1/blocklist", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		if _, err := s.DB.ExecContext(r.Context(), `DELETE FROM blocklist`); err != nil {
			return err
		}
		s.audit(r, "blocklist.clear", "", nil)
		return noContent(w)
	})
}

// ------------------------------------------------------------------- search

func optInt(r *http.Request, name string) *int {
	v := r.URL.Query().Get(name)
	if v == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return nil
	}
	return &n
}

func (s *Server) searchRoutes() {
	// Automatic search: find and grab whatever the title still wants.
	s.handle("POST /api/v1/library/{id}/search", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		var in struct {
			Upgrades bool `json:"upgrades"`
		}
		_ = decode(r, &in)
		var mediaType string
		if err := s.DB.QueryRowContext(r.Context(), `SELECT media_type FROM media_items WHERE id = ?`, id).Scan(&mediaType); err != nil {
			return errNotFound
		}
		ctx := context.WithoutCancel(r.Context())
		// Asked for one title by hand: a search for something better may also
		// take a much smaller copy, where the preset allows it.
		search := func(ctx context.Context) (*engine.Outcome, error) {
			if in.Upgrades {
				return s.Engine.SearchForBetter(ctx, id)
			}
			return s.Engine.SearchItem(ctx, id, false)
		}
		if mediaType == "tv" {
			// A series can mean dozens of searches: report back by notification.
			go func() {
				ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
				defer cancel()
				out, err := search(ctx)
				switch {
				case err != nil:
					s.Hub.Notify("failure", "Search failed", err.Error(), map[string]any{"item": id})
				case len(out.Grabbed) == 0:
					s.Hub.Notify("info", "Search finished", firstOf(out.Note, "nothing new was found"), map[string]any{"item": id})
				}
			}()
			w.WriteHeader(http.StatusAccepted)
			return ok(w, map[string]any{"started": true})
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		out, err := search(ctx)
		if err != nil {
			return engineErr(err)
		}
		return ok(w, out)
	})
	// Interactive search: every candidate with its verdict.
	s.handle("GET /api/v1/library/{id}/releases", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
		defer cancel()
		cands, warnings, err := s.Engine.Candidates(ctx, engine.Target{ItemID: id, Season: optInt(r, "season"), Episode: optInt(r, "episode")})
		if err != nil {
			return engineErr(err)
		}
		s.Engine.Remember(id, cands)
		// Download links often embed API keys or passkeys: they stay here.
		for i := range cands {
			cands[i].DownloadURL, cands[i].MagnetURL, cands[i].GUID = "", "", ""
		}
		if cands == nil {
			cands = []engine.Candidate{}
		}
		if warnings == nil {
			warnings = []string{}
		}
		return ok(w, map[string]any{"candidates": cands, "warnings": warnings})
	})
	s.handle("POST /api/v1/library/{id}/grab", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		var in struct {
			Token string `json:"token"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		item, c, found := s.Engine.Recall(in.Token)
		if !found || item != id {
			return errf(http.StatusGone, "those search results have expired - search again")
		}
		qid, err := s.Engine.Grab(context.WithoutCancel(r.Context()), id, c)
		if err != nil {
			return engineErr(err)
		}
		s.audit(r, "release.grab", c.Title, map[string]any{"item": id, "forced": !c.Decision.Accepted})
		return ok(w, map[string]any{"queue_id": qid})
	})
}

func firstOf(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// ---------------------------------------------------------------- subtitles

func maskProviders(in map[string]map[string]string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for name, set := range in {
		m := map[string]any{}
		for k, v := range set {
			m[k] = v
		}
		out[name] = secrets.MaskMap(m)
	}
	return out
}

func (s *Server) subtitleRoutes() {
	s.handle("GET /api/v1/settings/subtitles", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		c := s.Subs.Config(r.Context())
		return ok(w, map[string]any{"enabled": c.Enabled, "languages": c.Languages, "hearing_impaired": c.HearingImpaired, "min_score": c.MinScore, "providers": maskProviders(c.Providers), "available": subtitles.Providers()})
	})
	s.handle("PUT /api/v1/settings/subtitles", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		cur := s.Subs.Config(r.Context())
		var in struct {
			Enabled         bool                      `json:"enabled"`
			Languages       []string                  `json:"languages"`
			HearingImpaired bool                      `json:"hearing_impaired"`
			MinScore        int                       `json:"min_score"`
			Providers       map[string]map[string]any `json:"providers"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		next := subtitles.Config{Enabled: in.Enabled, Languages: in.Languages, HearingImpaired: in.HearingImpaired, MinScore: in.MinScore, Providers: map[string]map[string]string{}}
		for name, set := range in.Providers {
			stored := map[string]any{}
			for k, v := range cur.Providers[name] {
				stored[k] = v
			}
			merged := map[string]string{}
			for k, v := range secrets.MergeMasked(set, stored) {
				if str, ok := v.(string); ok {
					merged[k] = str
				}
			}
			next.Providers[name] = merged
		}
		if err := s.Subs.SaveConfig(r.Context(), next); err != nil {
			return badRequest("%v", err)
		}
		s.audit(r, "settings.subtitles", "", nil)
		c := s.Subs.Config(r.Context())
		return ok(w, map[string]any{"enabled": c.Enabled, "languages": c.Languages, "hearing_impaired": c.HearingImpaired, "min_score": c.MinScore, "providers": maskProviders(c.Providers), "available": subtitles.Providers()})
	})
	s.handle("POST /api/v1/settings/subtitles/test/{name}", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		name := r.PathValue("name")
		var in map[string]any
		if err := decode(r, &in); err != nil {
			return err
		}
		stored := map[string]any{}
		for k, v := range s.Subs.Config(r.Context()).Providers[name] {
			stored[k] = v
		}
		set := map[string]string{}
		for k, v := range secrets.MergeMasked(in, stored) {
			if str, ok := v.(string); ok {
				set[k] = str
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
		defer cancel()
		if err := s.Subs.TestProvider(ctx, name, set); err != nil {
			return errf(http.StatusBadGateway, "%v", err)
		}
		return ok(w, map[string]any{"ok": true})
	})

	needFiles := func() error {
		if s.Subs.Files == nil {
			return errf(http.StatusPreconditionFailed, "storage is not set up yet")
		}
		return nil
	}
	s.handle("GET /api/v1/files/{id}/subtitles", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		tracks, err := s.Subs.Tracks(r.Context(), id)
		if err != nil {
			return err
		}
		return ok(w, tracks)
	})
	s.handle("POST /api/v1/files/{id}/subtitles/search", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if err := needFiles(); err != nil {
			return err
		}
		var in struct {
			Languages []string `json:"languages"`
		}
		_ = decode(r, &in)
		found, warnings, err := s.Subs.Search(r.Context(), id, in.Languages)
		if err != nil {
			return errf(http.StatusPreconditionFailed, "%v", err)
		}
		if warnings == nil {
			warnings = []string{}
		}
		return ok(w, map[string]any{"results": found, "warnings": warnings})
	})
	s.handle("POST /api/v1/files/{id}/subtitles/download", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if err := needFiles(); err != nil {
			return err
		}
		var f subtitles.Found
		if err := decode(r, &f); err != nil {
			return err
		}
		trackID, err := s.Subs.Download(context.WithoutCancel(r.Context()), id, f)
		if err != nil {
			return errf(http.StatusBadGateway, "%v", err)
		}
		return ok(w, map[string]any{"track_id": trackID})
	})
	s.handle("POST /api/v1/files/{id}/subtitles/fetch", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if err := needFiles(); err != nil {
			return err
		}
		added, err := s.Subs.Fetch(context.WithoutCancel(r.Context()), id)
		if err != nil {
			return errf(http.StatusBadGateway, "%v", err)
		}
		if added == nil {
			added = []string{}
		}
		return ok(w, map[string]any{"added": added})
	})
	s.handle("GET /api/v1/subtitles/{id}/vtt", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if err := needFiles(); err != nil {
			return err
		}
		vtt, err := s.Subs.VTT(r.Context(), id)
		if err != nil {
			return errf(http.StatusUnprocessableEntity, "%v", err)
		}
		w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
		w.Header().Set("Cache-Control", "private, no-cache")
		_, _ = w.Write(vtt)
		return nil
	})
	s.handle("PATCH /api/v1/subtitles/{id}", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		var in struct {
			OffsetMS int64 `json:"offset_ms"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		if err := s.Subs.SetOffset(r.Context(), id, in.OffsetMS); err != nil {
			return badRequest("%v", err)
		}
		return noContent(w)
	})
	s.handle("DELETE /api/v1/subtitles/{id}", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if err := s.Subs.Delete(r.Context(), id); err != nil {
			return badRequest("%v", err)
		}
		return noContent(w)
	})
}
