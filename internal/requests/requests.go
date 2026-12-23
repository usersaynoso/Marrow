// Package requests is the built-in request portal: users ask for titles,
// quotas limit them, and editors approve or deny.
package requests

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/usersaynoso/marrow/internal/auth"
	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/library"
	"github.com/usersaynoso/marrow/internal/metadata"
	"github.com/usersaynoso/marrow/internal/settings"
)

// Config is the "requests" settings key.
type Config struct {
	DefaultQuota     int  `json:"default_quota"`      // requests per window for users with no quota of their own; 0 = unlimited
	DefaultQuotaDays int  `json:"default_quota_days"` // window length
	AutoApproveAll   bool `json:"auto_approve_all"`   // approve every request on arrival
}

const SettingsKey = "requests"

var (
	ErrNotFound  = errors.New("request not found")
	ErrDuplicate = errors.New("this has already been requested")
	ErrInLibrary = errors.New("this is already in the library")
)

// QuotaError says when the user may ask again.
type QuotaError struct {
	Limit, Days, Used int
}

func (e *QuotaError) Error() string {
	return fmt.Sprintf("request limit reached: %d of %d used in the last %d days", e.Used, e.Limit, e.Days)
}

type Service struct {
	DB       *db.DB
	Settings *settings.Store
	Library  *library.Service
	Meta     metadata.Provider
	Hub      *events.Hub
}

func (s *Service) Config(ctx context.Context) Config {
	c := Config{DefaultQuotaDays: 7}
	_, _ = s.Settings.Get(ctx, SettingsKey, &c)
	if c.DefaultQuotaDays < 1 {
		c.DefaultQuotaDays = 7
	}
	return c
}

// Quota describes a user's allowance.
type Quota struct {
	Limit     int  `json:"limit"` // 0 = unlimited
	Days      int  `json:"days"`
	Used      int  `json:"used"`
	Remaining int  `json:"remaining"` // -1 = unlimited
	Auto      bool `json:"auto_approve"`
}

// QuotaFor reports how much of their allowance a user has left. Denied
// requests do not count against it.
func (s *Service) QuotaFor(ctx context.Context, userID int64) (Quota, error) {
	cfg := s.Config(ctx)
	var limit sql.NullInt64
	var days int
	var auto bool
	if err := s.DB.QueryRowContext(ctx, `SELECT request_quota, quota_days, auto_approve FROM users WHERE id = ?`, userID).Scan(&limit, &days, &auto); err != nil {
		return Quota{}, err
	}
	q := Quota{Limit: cfg.DefaultQuota, Days: cfg.DefaultQuotaDays, Auto: auto || cfg.AutoApproveAll}
	if limit.Valid {
		q.Limit = int(limit.Int64)
		if days > 0 {
			q.Days = days
		}
	}
	since := db.Now() - int64(q.Days)*86400
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_requests WHERE user_id = ? AND created_at > ? AND status <> 'denied'`, userID, since).Scan(&q.Used)
	q.Remaining = -1
	if q.Limit > 0 {
		q.Remaining = max(0, q.Limit-q.Used)
	}
	return q, nil
}

// Input is a new request.
type Input struct {
	MediaType string `json:"media_type"`
	TMDBID    int64  `json:"tmdb_id"`
	Seasons   []int  `json:"seasons"`
}

// Create files a request. Editors and admins, and users flagged
// auto-approve, have theirs approved at once.
func (s *Service) Create(ctx context.Context, p *auth.Principal, in Input) (int64, string, error) {
	if in.MediaType != "movie" && in.MediaType != "tv" {
		return 0, "", errors.New("media_type must be movie or tv")
	}
	if s.Library.Excluded(ctx, in.MediaType, in.TMDBID) {
		return 0, "", library.ErrExcluded
	}
	if in.MediaType == "movie" && s.Library.Find(ctx, in.MediaType, in.TMDBID) > 0 {
		return 0, "", ErrInLibrary
	}
	var dup int
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_requests WHERE media_type = ? AND tmdb_id = ? AND status IN ('pending','approved') AND (media_type = 'movie' OR user_id = ?)`, in.MediaType, in.TMDBID, p.UserID).Scan(&dup)
	if dup > 0 {
		return 0, "", ErrDuplicate
	}
	q, err := s.QuotaFor(ctx, p.UserID)
	if err != nil {
		return 0, "", err
	}
	privileged := p.Role.AtLeast(auth.RoleEditor)
	if !privileged && q.Limit > 0 && q.Used >= q.Limit {
		return 0, "", &QuotaError{Limit: q.Limit, Days: q.Days, Used: q.Used}
	}
	var title, poster string
	var year int
	if in.MediaType == "movie" {
		m, err := s.Meta.Movie(ctx, in.TMDBID)
		if err != nil {
			return 0, "", err
		}
		title, poster, year = m.Title, m.PosterURL, m.Year
	} else {
		sr, err := s.Meta.Series(ctx, in.TMDBID)
		if err != nil {
			return 0, "", err
		}
		title, poster, year = sr.Title, sr.PosterURL, sr.Year
	}
	if in.Seasons == nil {
		in.Seasons = []int{}
	}
	seasons, _ := json.Marshal(in.Seasons)
	res, err := s.DB.ExecContext(ctx, `INSERT INTO media_requests (user_id, media_type, tmdb_id, title, year, poster_url, seasons_json, status, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?)`,
		p.UserID, in.MediaType, in.TMDBID, title, year, poster, string(seasons), db.Now())
	if err != nil {
		return 0, "", err
	}
	id, _ := res.LastInsertId()
	status := "pending"
	if privileged || q.Auto {
		if err := s.Approve(ctx, id, p.UserID); err != nil {
			return id, status, err
		}
		status = "approved"
	} else {
		s.Hub.Notify("request", "New request", fmt.Sprintf("%s asked for %s (%d)", p.Username, title, year), map[string]any{"request_id": id})
	}
	s.Hub.Publish(events.TopicRequest, map[string]any{"op": "created", "id": id, "status": status})
	return id, status, nil
}

type row struct {
	mediaType string
	tmdbID    int64
	userID    int64
	status    string
	title     string
	seasons   []int
}

func (s *Service) load(ctx context.Context, id int64) (*row, error) {
	var r row
	var seasons string
	err := s.DB.QueryRowContext(ctx, `SELECT media_type, COALESCE(tmdb_id, 0), user_id, status, title, seasons_json FROM media_requests WHERE id = ?`, id).Scan(&r.mediaType, &r.tmdbID, &r.userID, &r.status, &r.title, &seasons)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	_ = json.Unmarshal([]byte(seasons), &r.seasons)
	return &r, err
}

// Approve adds the title to the library and marks the request approved.
func (s *Service) Approve(ctx context.Context, id, by int64) error {
	r, err := s.load(ctx, id)
	if err != nil {
		return err
	}
	if r.status != "pending" && r.status != "denied" && r.status != "failed" {
		return errors.New("this request has already been decided")
	}
	itemID, created, err := s.Library.Add(ctx, library.AddOptions{MediaType: r.mediaType, TMDBID: r.tmdbID, Seasons: r.seasons, AddedBy: r.userID})
	if err != nil {
		_, _ = s.DB.ExecContext(ctx, `UPDATE media_requests SET status = 'failed', note = ? WHERE id = ?`, err.Error(), id)
		return err
	}
	if !created && len(r.seasons) > 0 {
		// The series is already here: switch on the seasons asked for.
		for _, n := range r.seasons {
			_ = s.Library.SetSeasonMonitored(ctx, itemID, n, true)
		}
	}
	status := "approved"
	var cur string
	_ = s.DB.QueryRowContext(ctx, `SELECT status FROM media_items WHERE id = ?`, itemID).Scan(&cur)
	if cur == "available" {
		status = "available"
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE media_requests SET status = ?, media_item_id = ?, decided_by = ?, decided_at = ?, note = '' WHERE id = ?`, status, itemID, by, db.Now(), id)
	s.Hub.Publish(events.TopicRequest, map[string]any{"op": "approved", "id": id})
	return err
}

// Deny refuses a request, with an optional note shown to the requester.
func (s *Service) Deny(ctx context.Context, id, by int64, note string) error {
	r, err := s.load(ctx, id)
	if err != nil {
		return err
	}
	if r.status != "pending" {
		return errors.New("only pending requests can be denied")
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE media_requests SET status = 'denied', decided_by = ?, decided_at = ?, note = ? WHERE id = ?`, by, db.Now(), note, id)
	s.Hub.Publish(events.TopicRequest, map[string]any{"op": "denied", "id": id})
	return err
}

// Delete removes a request. Owners may withdraw their own pending ones.
func (s *Service) Delete(ctx context.Context, id int64, p *auth.Principal) error {
	r, err := s.load(ctx, id)
	if err != nil {
		return err
	}
	if !p.Role.AtLeast(auth.RoleEditor) && (r.userID != p.UserID || r.status != "pending") {
		return errors.New("you can only withdraw your own pending requests")
	}
	_, err = s.DB.ExecContext(ctx, `DELETE FROM media_requests WHERE id = ?`, id)
	return err
}

// SyncAvailability marks approved requests available once their item is.
func (s *Service) SyncAvailability(ctx context.Context) {
	rows, err := s.DB.Rows(ctx, `SELECT r.id, r.title, r.user_id FROM media_requests r JOIN media_items m ON m.id = r.media_item_id WHERE r.status = 'approved' AND m.status = 'available'`)
	if err != nil {
		return
	}
	for _, r := range rows {
		if _, err := s.DB.ExecContext(ctx, `UPDATE media_requests SET status = 'available' WHERE id = ?`, r["id"]); err == nil {
			s.Hub.Notify("request_available", "Request ready", fmt.Sprintf("%v is now available", r["title"]), map[string]any{"request_id": r["id"], "user_id": r["user_id"]})
			s.Hub.Publish(events.TopicRequest, map[string]any{"op": "available", "id": r["id"]})
		}
	}
}

// Run keeps request status in step with the library until ctx ends.
func (s *Service) Run(ctx context.Context) {
	ch, cancel := s.Hub.Subscribe(64)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.Topic == events.TopicMedia {
				s.SyncAvailability(ctx)
			}
		}
	}
}
