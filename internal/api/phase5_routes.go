package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/backup"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/doctor"
	"github.com/usersaynoso/marrow/internal/engine"
	"github.com/usersaynoso/marrow/internal/library"
	"github.com/usersaynoso/marrow/internal/notify"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/tunnel"
)

func (s *Server) phase5Routes() {
	s.notificationRoutes()
	s.backupRoutes()
	s.tunnelRoutes()
	s.doctorRoutes()
	s.calendarRoutes()
	s.wantedRoutes()
	s.bulkRoutes()
	s.importRoutes()
	s.compatRoutes()
}

// ------------------------------------------------------------ notifications

func (s *Server) notificationRoutes() {
	known := func(id string) bool {
		for _, e := range notify.Events {
			if e.ID == id {
				return true
			}
		}
		return false
	}
	s.registerResource(resource{
		name: "notification-channels", table: "notification_channels", cols: []string{"name", "kind", "enabled", "events_json"},
		bools: []string{"enabled"}, jsons: []string{"events_json"}, config: true, read: auth.RoleAdmin, write: auth.RoleAdmin, order: "id",
		validate: func(r *http.Request, row map[string]any, cfg map[string]any) error {
			kind, _ := row["kind"].(string)
			if kind == "" {
				id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
				_ = s.DB.QueryRowContext(r.Context(), `SELECT kind FROM notification_channels WHERE id = ?`, id).Scan(&kind)
			}
			if err := notify.Validate(kind, cfg); err != nil {
				return badRequest("%v", err)
			}
			if raw, ok := row["events_json"].(string); ok {
				var evs []string
				if err := jsonUnmarshal(raw, &evs); err != nil {
					return badRequest("events must be a list")
				}
				for _, e := range evs {
					if !known(e) {
						return badRequest("unknown event %q", e)
					}
				}
			}
			return nil
		},
	})
	s.handle("GET /api/v1/notifications/meta", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		return ok(w, map[string]any{"kinds": notify.Kinds, "events": notify.Events, "default_events": notify.DefaultEvents})
	})
	s.handle("POST /api/v1/notification-channels/test", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			ID     int64          `json:"id"`
			Kind   string         `json:"kind"`
			Config map[string]any `json:"config"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		stored := map[string]any{}
		if in.ID > 0 {
			var enc, kind string
			if err := s.DB.QueryRowContext(r.Context(), `SELECT kind, config_enc FROM notification_channels WHERE id = ?`, in.ID).Scan(&kind, &enc); err != nil {
				return errNotFound
			}
			stored = s.storedConfig(enc)
			if in.Kind == "" {
				in.Kind = kind
			}
		}
		cfg := stored
		if in.Config != nil {
			cfg = secrets.MergeMasked(in.Config, stored)
		}
		if err := notify.Validate(in.Kind, cfg); err != nil {
			return badRequest("%v", err)
		}
		if err := s.Notify.Test(r.Context(), in.Kind, cfg); err != nil {
			return errf(http.StatusBadGateway, "%v", err)
		}
		return ok(w, map[string]any{"ok": true, "message": "A test message was sent."})
	})
}

// ------------------------------------------------------------------ backups

func (s *Server) backupRoutes() {
	list := func(w http.ResponseWriter, r *http.Request) error {
		entries, err := s.Backups.List(r.Context())
		if err != nil {
			return err
		}
		return ok(w, map[string]any{"entries": entries, "config": s.Backups.Config(r.Context()), "key_source": s.Box.Source, "can_include_key": s.Backups.KeyFile() != "", "folder": s.Backups.Dir})
	}
	s.handle("GET /api/v1/backups", auth.RoleAdmin, list)
	s.handle("POST /api/v1/backups", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		e, err := s.Backups.Create(r.Context(), "manual")
		if err != nil {
			return err
		}
		s.audit(r, "backup.create", e.Name, nil)
		return list(w, r)
	})
	s.handle("PUT /api/v1/settings/backups", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in backup.Config
		if err := decode(r, &in); err != nil {
			return err
		}
		if err := s.Backups.SaveConfig(r.Context(), in); err != nil {
			return badRequest("%v", err)
		}
		s.audit(r, "settings.backups", "", map[string]any{"include_key": in.IncludeKey})
		return list(w, r)
	})
	s.handle("DELETE /api/v1/backups/{id}", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		if err := s.Backups.Delete(r.Context(), id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errNotFound
			}
			return err
		}
		s.audit(r, "backup.delete", fmt.Sprint(id), nil)
		return noContent(w)
	})
	s.handle("GET /api/v1/backups/{id}/download", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "id")
		if err != nil {
			return err
		}
		e, err := s.Backups.Get(r.Context(), id)
		if err != nil {
			return errNotFound
		}
		s.audit(r, "backup.download", e.Name, nil)
		w.Header().Set("Content-Disposition", `attachment; filename="`+e.Name+`"`)
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, e.Path)
		return nil
	})
}

// ------------------------------------------------------------------- tunnel

func (s *Server) tunnelRoutes() {
	show := func(w http.ResponseWriter, r *http.Request) error {
		cfg, err := s.Tunnel.Load(r.Context(), false)
		if err != nil {
			return err
		}
		bin := map[string]any{}
		if path, version, err := s.Tunnel.Check(r.Context()); err != nil {
			bin["error"] = err.Error()
		} else {
			bin["path"], bin["version"] = path, version
		}
		ac := s.Auth.Config(r.Context())
		return ok(w, map[string]any{"config": cfg, "status": s.Tunnel.Status(), "binary": bin, "in_container": s.Runtime.InContainer, "lan_trust": ac.LANTrust})
	}
	s.handle("GET /api/v1/tunnel", auth.RoleAdmin, show)
	s.handle("PUT /api/v1/tunnel", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var in tunnel.Config
		if err := decode(r, &in); err != nil {
			return err
		}
		if err := s.Tunnel.Save(r.Context(), in); err != nil {
			return badRequest("%v", err)
		}
		s.audit(r, "tunnel.update", "", map[string]any{"mode": in.Mode, "hostname": in.Hostname})
		// Give cloudflared a moment so the reply shows where it got to.
		time.Sleep(400 * time.Millisecond)
		return show(w, r)
	})
	s.handle("DELETE /api/v1/tunnel/token", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		if err := s.Tunnel.ForgetToken(r.Context()); err != nil {
			return err
		}
		s.audit(r, "tunnel.forget_token", "", nil)
		return show(w, r)
	})
}

// ------------------------------------------------------------------- doctor

func (s *Server) doctorRoutes() {
	s.handle("GET /api/v1/doctor", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		return ok(w, doctor.Run(r.Context(), s.DoctorChecks(true)))
	})
	// The last background run, for a badge: cheap, and never contacts anything.
	s.handle("GET /api/v1/doctor/summary", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		rep := s.LastHealth()
		if rep == nil {
			return ok(w, map[string]any{"at": 0, "worst": "ok", "counts": doctor.Counts{}})
		}
		return ok(w, map[string]any{"at": rep.At, "worst": rep.Worst, "counts": rep.Counts})
	})
	s.handle("GET /api/v1/doctor/bundle", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		var buf bytes.Buffer
		if err := doctor.Bundle(&buf, s.SupportBundle(r.Context())); err != nil {
			return err
		}
		s.audit(r, "doctor.bundle", "", nil)
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="marrow-support-`+time.Now().UTC().Format("20060102-150405")+`.zip"`)
		w.Header().Set("Cache-Control", "no-store")
		_, err := w.Write(buf.Bytes())
		return err
	})
}

// ----------------------------------------------------------------- calendar

type calEntry struct {
	Date         string `json:"date"`
	Kind         string `json:"kind"` // episode, cinema, digital, physical
	ItemID       int64  `json:"item_id"`
	MediaType    string `json:"media_type"`
	Title        string `json:"title"`
	Poster       string `json:"poster_url"`
	Season       int    `json:"season,omitempty"`
	Episode      int    `json:"episode,omitempty"`
	EpisodeTitle string `json:"episode_title,omitempty"`
	Status       string `json:"status"`
	Monitored    bool   `json:"monitored"`
}

func validDate(v string) bool {
	_, err := time.Parse("2006-01-02", v)
	return err == nil
}

// calendar returns what airs or is released between two ISO dates, inclusive.
func (s *Server) calendar(ctx context.Context, from, to string, monitoredOnly bool) ([]calEntry, error) {
	out := []calEntry{}
	mon := ""
	if monitoredOnly {
		mon = " AND m.monitored = 1"
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT e.air_date, m.id, m.title, m.poster_url, e.season_number, e.episode_number, e.title, e.status, e.monitored
		FROM episodes e JOIN media_items m ON m.id = e.media_item_id
		WHERE e.air_date >= ? AND e.air_date <= ? AND e.season_number > 0`+mon+strings.ReplaceAll(mon, "m.monitored", "e.monitored")+`
		ORDER BY e.air_date, m.sort_title, e.season_number, e.episode_number`, from, to)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		e := calEntry{Kind: "episode", MediaType: "tv"}
		if err := rows.Scan(&e.Date, &e.ItemID, &e.Title, &e.Poster, &e.Season, &e.Episode, &e.EpisodeTitle, &e.Status, &e.Monitored); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, e)
	}
	rows.Close()
	for _, d := range []struct{ col, kind string }{{"release_date", "cinema"}, {"digital_date", "digital"}, {"physical_date", "physical"}} {
		rows, err := s.DB.QueryContext(ctx, `SELECT m.`+d.col+`, m.id, m.title, m.poster_url, m.status, m.monitored FROM media_items m
			WHERE m.media_type = 'movie' AND m.`+d.col+` >= ? AND m.`+d.col+` <= ?`+mon+` ORDER BY m.`+d.col+`, m.sort_title`, from, to)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			e := calEntry{Kind: d.kind, MediaType: "movie"}
			if err := rows.Scan(&e.Date, &e.ItemID, &e.Title, &e.Poster, &e.Status, &e.Monitored); err != nil {
				rows.Close()
				return nil, err
			}
			e.Date = e.Date[:min(len(e.Date), 10)]
			out = append(out, e)
		}
		rows.Close()
	}
	slices.SortStableFunc(out, func(a, b calEntry) int { return strings.Compare(a.Date, b.Date) })
	return out, nil
}

type storedFeed struct {
	TokenEnc string `json:"token_enc"`
}

const calendarFeedKey = "calendar_feed"

func (s *Server) feedToken(ctx context.Context, create bool) (string, error) {
	var st storedFeed
	_, _ = s.Settings.Get(ctx, calendarFeedKey, &st)
	if st.TokenEnc != "" {
		var t struct {
			Token string `json:"token"`
		}
		if err := s.Box.DecryptJSON(st.TokenEnc, &t); err == nil && t.Token != "" {
			return t.Token, nil
		}
	}
	if !create {
		return "", nil
	}
	return s.newFeedToken(ctx)
}

func (s *Server) newFeedToken(ctx context.Context) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)
	enc, err := s.Box.EncryptJSON(map[string]string{"token": token})
	if err != nil {
		return "", err
	}
	return token, s.Settings.Set(ctx, calendarFeedKey, storedFeed{TokenEnc: enc})
}

func icsEscape(v string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`).Replace(v)
}

// icsLine folds a content line at 75 octets, as RFC 5545 asks.
func icsLine(b *strings.Builder, line string) {
	for len(line) > 75 {
		cut := 75
		for cut > 0 && line[cut]&0xC0 == 0x80 { // do not split a UTF-8 sequence
			cut--
		}
		b.WriteString(line[:cut] + "\r\n ")
		line = line[cut:]
	}
	b.WriteString(line + "\r\n")
}

func (s *Server) calendarRoutes() {
	s.handle("GET /api/v1/calendar", auth.RoleViewer, func(w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		from, to := q.Get("from"), q.Get("to")
		if !validDate(from) || !validDate(to) || to < from {
			return badRequest("from and to must be dates such as 2026-12-01")
		}
		f, _ := time.Parse("2006-01-02", from)
		t, _ := time.Parse("2006-01-02", to)
		if t.Sub(f) > 370*24*time.Hour {
			return badRequest("ask for a year at most")
		}
		entries, err := s.calendar(r.Context(), from, to, q.Get("monitored") == "1")
		if err != nil {
			return err
		}
		return ok(w, entries)
	})
	feedURL := func(r *http.Request, token string) string {
		base := strings.TrimRight(s.Cfg.BaseURL, "/")
		if base == "" {
			scheme := "http"
			if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
				scheme = "https"
			}
			base = scheme + "://" + r.Host
		}
		return base + "/feeds/calendar/" + token + ".ics"
	}
	s.handle("GET /api/v1/calendar/feed", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		token, err := s.feedToken(r.Context(), true)
		if err != nil {
			return err
		}
		return ok(w, map[string]any{"url": feedURL(r, token)})
	})
	s.handle("POST /api/v1/calendar/feed/reset", auth.RoleAdmin, func(w http.ResponseWriter, r *http.Request) error {
		token, err := s.newFeedToken(r.Context())
		if err != nil {
			return err
		}
		s.audit(r, "calendar.feed_reset", "", nil)
		return ok(w, map[string]any{"url": feedURL(r, token)})
	})
	// Calendar apps cannot sign in, so the feed is guarded by the unguessable
	// token in its address. It reveals titles and dates only.
	s.mux.HandleFunc("GET /feeds/calendar/{file}", func(w http.ResponseWriter, r *http.Request) {
		ip, _ := auth.ClientIP(r, s.Auth.TrustedProxies(r.Context()))
		if allowed, _ := s.apiLimiter.AllowRetry("feed:" + ip.String()); !allowed {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		given := strings.TrimSuffix(r.PathValue("file"), ".ics")
		want, _ := s.feedToken(r.Context(), false)
		if want == "" || len(given) != len(want) || subtle.ConstantTimeCompare([]byte(given), []byte(want)) != 1 {
			http.NotFound(w, r)
			return
		}
		now := time.Now().UTC()
		entries, err := s.calendar(r.Context(), now.AddDate(0, 0, -30).Format("2006-01-02"), now.AddDate(0, 0, 180).Format("2006-01-02"), true)
		if err != nil {
			http.Error(w, "unavailable", http.StatusInternalServerError)
			return
		}
		var b strings.Builder
		icsLine(&b, "BEGIN:VCALENDAR")
		icsLine(&b, "VERSION:2.0")
		icsLine(&b, "PRODID:-//Marrow//Calendar//EN")
		icsLine(&b, "CALSCALE:GREGORIAN")
		icsLine(&b, "X-WR-CALNAME:Marrow")
		icsLine(&b, "REFRESH-INTERVAL;VALUE=DURATION:PT6H")
		icsLine(&b, "X-PUBLISHED-TTL:PT6H")
		kinds := map[string]string{"cinema": "in cinemas", "digital": "digital release", "physical": "disc release"}
		for _, e := range entries {
			day, err := time.Parse("2006-01-02", e.Date)
			if err != nil {
				continue
			}
			summary := e.Title
			uid := fmt.Sprintf("marrow-%s-%d-%s", e.Kind, e.ItemID, e.Date)
			if e.Kind == "episode" {
				summary = fmt.Sprintf("%s %dx%02d", e.Title, e.Season, e.Episode)
				if e.EpisodeTitle != "" {
					summary += " - " + e.EpisodeTitle
				}
				uid = fmt.Sprintf("marrow-ep-%d-%d-%d", e.ItemID, e.Season, e.Episode)
			} else {
				summary += " (" + kinds[e.Kind] + ")"
			}
			icsLine(&b, "BEGIN:VEVENT")
			icsLine(&b, "UID:"+uid+"@marrow")
			icsLine(&b, "DTSTAMP:"+now.Format("20060102T150405Z"))
			icsLine(&b, "DTSTART;VALUE=DATE:"+day.Format("20060102"))
			icsLine(&b, "DTEND;VALUE=DATE:"+day.AddDate(0, 0, 1).Format("20060102"))
			icsLine(&b, "SUMMARY:"+icsEscape(summary))
			icsLine(&b, "TRANSP:TRANSPARENT")
			icsLine(&b, "END:VEVENT")
		}
		icsLine(&b, "END:VCALENDAR")
		w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
		w.Header().Set("Cache-Control", "private, max-age=900")
		_, _ = w.Write([]byte(b.String()))
	})
}

// ------------------------------------------------------------------- wanted

func (s *Server) wantedRoutes() {
	s.handle("GET /api/v1/wanted", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		today := time.Now().Format("2006-01-02")
		kind := r.URL.Query().Get("kind")
		limit := min(max(queryInt(r, "limit", 200), 1), 1000)
		var rows []map[string]any
		var err error
		if kind == "cutoff" {
			// Files below the quality their preset is still trying to reach.
			rows, err = s.DB.Rows(ctx, `SELECT m.id AS item_id, m.media_type, m.title, m.year, m.poster_url, m.last_search_at, p.name AS preset_name,
					e.id AS episode_id, e.season_number, e.episode_number, e.title AS episode_title, COALESCE(e.air_date, m.release_date) AS date,
					f.resolution, f.source, f.quality_tier, p.upgrade_cutoff_tier AS cutoff_tier, f.size_bytes
				FROM media_files f JOIN media_items m ON m.id = f.media_item_id JOIN presets p ON p.id = m.preset_id
				LEFT JOIN episodes e ON e.id = f.episode_id
				WHERE f.trashed_at IS NULL AND m.monitored = 1 AND p.upgrade_enabled = 1 AND f.quality_tier >= 0 AND f.quality_tier < p.upgrade_cutoff_tier
					AND (e.id IS NULL OR e.monitored = 1)
				ORDER BY m.sort_title, e.season_number, e.episode_number LIMIT ?`, limit)
		} else {
			kind = "missing"
			rows, err = s.DB.Rows(ctx, `SELECT * FROM (
					SELECT m.id AS item_id, m.media_type, m.title, m.year, m.poster_url, m.last_search_at, NULL AS episode_id, NULL AS season_number, NULL AS episode_number,
						'' AS episode_title, m.release_date AS date, m.sort_title AS sort_title
					FROM media_items m WHERE m.media_type = 'movie' AND m.monitored = 1 AND m.status = 'wanted'
					UNION ALL
					SELECT m.id, m.media_type, m.title, m.year, m.poster_url, COALESCE(e.last_search_at, m.last_search_at), e.id, e.season_number, e.episode_number,
						e.title, e.air_date, m.sort_title
					FROM episodes e JOIN media_items m ON m.id = e.media_item_id
					WHERE m.monitored = 1 AND e.monitored = 1 AND e.status = 'wanted' AND e.air_date != '' AND e.air_date <= ?
				) ORDER BY date DESC, sort_title, season_number, episode_number LIMIT ?`, today, limit)
		}
		if err != nil {
			return err
		}
		var missing, cutoff int
		_ = s.DB.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM media_items WHERE media_type = 'movie' AND monitored = 1 AND status = 'wanted') +
			(SELECT COUNT(*) FROM episodes e JOIN media_items m ON m.id = e.media_item_id WHERE m.monitored = 1 AND e.monitored = 1 AND e.status = 'wanted' AND e.air_date != '' AND e.air_date <= ?)`, today).Scan(&missing)
		_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_files f JOIN media_items m ON m.id = f.media_item_id JOIN presets p ON p.id = m.preset_id LEFT JOIN episodes e ON e.id = f.episode_id
			WHERE f.trashed_at IS NULL AND m.monitored = 1 AND p.upgrade_enabled = 1 AND f.quality_tier >= 0 AND f.quality_tier < p.upgrade_cutoff_tier AND (e.id IS NULL OR e.monitored = 1)`).Scan(&cutoff)
		if rows == nil {
			rows = []map[string]any{}
		}
		return ok(w, map[string]any{"kind": kind, "rows": rows, "missing": missing, "cutoff": cutoff})
	})

	// Search a set of titles in the background, one at a time.
	s.handle("POST /api/v1/wanted/search", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			ItemIDs  []int64 `json:"item_ids"`
			Upgrades bool    `json:"upgrades"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		ids := uniqueIDs(in.ItemIDs)
		if len(ids) == 0 {
			return badRequest("choose at least one title")
		}
		if len(ids) > 500 {
			return badRequest("search 500 titles at most in one go")
		}
		s.audit(r, "wanted.search", "", map[string]any{"titles": len(ids), "upgrades": in.Upgrades})
		s.searchInBackground(ids, in.Upgrades)
		writeJSON(w, http.StatusAccepted, map[string]any{"started": len(ids)})
		return nil
	})
}

func uniqueIDs(in []int64) []int64 {
	seen := map[int64]bool{}
	out := make([]int64, 0, len(in))
	for _, id := range in {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// searchInBackground searches titles one after another and reports once.
func (s *Server) searchInBackground(ids []int64, upgrades bool) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		grabbed, failed, skipped := 0, 0, 0
		for _, id := range ids {
			// A search of many titles at once leaves unmonitored ones alone:
			// "search all" must not fetch what the owner chose not to. One
			// title searched on its own page is a different matter.
			var monitored bool
			if err := s.DB.QueryRowContext(ctx, `SELECT monitored FROM media_items WHERE id = ?`, id).Scan(&monitored); err != nil || !monitored {
				skipped++
				continue
			}
			out, err := s.Engine.SearchItem(ctx, id, upgrades)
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
		msg := fmt.Sprintf("%d titles searched, %d releases grabbed", len(ids)-skipped, grabbed)
		if skipped > 0 {
			msg += fmt.Sprintf(", %d not monitored and left alone", skipped)
		}
		if failed > 0 {
			msg += fmt.Sprintf(", %d searches failed", failed)
		}
		s.Hub.Notify("info", "Search finished", msg, nil)
	}()
}

// ------------------------------------------------------------- mass editor

func (s *Server) bulkRoutes() {
	s.handle("POST /api/v1/library/bulk", auth.RoleEditor, func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			IDs          []int64 `json:"ids"`
			Monitored    *bool   `json:"monitored"`
			PresetID     *int64  `json:"preset_id"`
			RootFolderID *int64  `json:"root_folder_id"`
			MonitorMode  string  `json:"monitor_mode"`
			Search       bool    `json:"search"`
			Delete       bool    `json:"delete"`
			DeleteFiles  bool    `json:"delete_files"`
			Exclude      bool    `json:"exclude"`
		}
		if err := decode(r, &in); err != nil {
			return err
		}
		ctx := r.Context()
		ids := uniqueIDs(in.IDs)
		if len(ids) == 0 {
			return badRequest("choose at least one title")
		}
		if len(ids) > 2000 {
			return badRequest("edit 2000 titles at most in one go")
		}
		if in.Delete {
			if p := principalOf(r); p == nil || !p.Role.AtLeast(auth.RoleAdmin) {
				if in.DeleteFiles {
					return errf(http.StatusForbidden, "only an admin can delete files in bulk")
				}
			}
			deleted, failures := 0, []string{}
			for _, id := range ids {
				if in.DeleteFiles && s.deleteItemFiles != nil {
					if err := s.deleteItemFiles(ctx, id); err != nil {
						failures = append(failures, fmt.Sprintf("title %d: %v", id, err))
						continue
					}
				}
				s.Engine.RemoveItemDownloads(context.WithoutCancel(ctx), id)
				if err := s.Library.Delete(ctx, id, in.Exclude); err != nil {
					if !errors.Is(err, library.ErrNotFound) {
						failures = append(failures, fmt.Sprintf("title %d: %v", id, err))
					}
					continue
				}
				deleted++
			}
			s.audit(r, "library.bulk_delete", "", map[string]any{"titles": deleted, "delete_files": in.DeleteFiles, "exclude": in.Exclude})
			return ok(w, map[string]any{"deleted": deleted, "failures": failures})
		}

		sets, args := []string{}, []any{}
		if in.Monitored != nil {
			sets, args = append(sets, "monitored = ?"), append(args, *in.Monitored)
		}
		if in.PresetID != nil {
			if _, err := s.Presets.Get(ctx, *in.PresetID); err != nil {
				return badRequest("that quality preset no longer exists")
			}
			sets, args = append(sets, "preset_id = ?"), append(args, *in.PresetID)
		}
		var rootType string
		if in.RootFolderID != nil {
			var backend int64
			var path string
			if err := s.DB.QueryRowContext(ctx, `SELECT storage_backend_id, path, media_type FROM root_folders WHERE id = ?`, *in.RootFolderID).Scan(&backend, &path, &rootType); err != nil {
				return badRequest("that library folder no longer exists")
			}
			sets, args = append(sets, "storage_backend_id = ?", "root_path = ?"), append(args, backend, path)
		}
		if in.MonitorMode != "" && !slices.Contains(library.MonitorModes, in.MonitorMode) {
			return badRequest("unknown monitoring choice")
		}
		if len(sets) == 0 && in.MonitorMode == "" && !in.Search {
			return badRequest("nothing to change")
		}
		updated := 0
		if len(sets) > 0 {
			sets, args = append(sets, "updated_at = ?"), append(args, db.Now())
			marks := strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ")
			for _, id := range ids {
				args = append(args, id)
			}
			q := `UPDATE media_items SET ` + strings.Join(sets, ", ") + ` WHERE id IN (` + marks + `)`
			if rootType != "" {
				// A films folder never takes a series, and the other way round.
				q += ` AND media_type = ?`
				args = append(args, rootType)
			}
			res, err := s.DB.ExecContext(ctx, q, args...)
			if err != nil {
				return constraintErr(err)
			}
			n, _ := res.RowsAffected()
			updated = int(n)
		}
		if in.MonitorMode != "" {
			for _, id := range ids {
				var mt string
				if s.DB.QueryRowContext(ctx, `SELECT media_type FROM media_items WHERE id = ?`, id).Scan(&mt) == nil && mt == "tv" {
					if err := s.Library.SetMonitorMode(ctx, id, in.MonitorMode); err == nil && len(sets) == 0 {
						updated++
					}
				}
			}
		}
		if in.Monitored != nil {
			for _, id := range ids {
				_ = s.Library.RecomputeStatus(ctx, id)
			}
		}
		if in.Search {
			s.searchInBackground(ids, false)
		}
		s.audit(r, "library.bulk_update", "", map[string]any{"titles": len(ids), "updated": updated, "search": in.Search})
		s.Hub.Publish("media", map[string]any{"op": "bulk"})
		return ok(w, map[string]any{"updated": updated, "searching": in.Search})
	})
}

func jsonUnmarshal(raw string, v any) error { return json.Unmarshal([]byte(raw), v) }

// engineStops reports errors that make carrying on with a batch pointless.
func engineStops(err error) bool {
	return errors.Is(err, engine.ErrNoIndexers) || errors.Is(err, engine.ErrNoClient) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}
