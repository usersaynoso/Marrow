// Package portal is the Organizr side of Marrow: tiles for the user's other
// services, with health badges.
package portal

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/netguard"
)

type Service struct {
	DB   *db.DB
	Hub  *events.Hub
	HTTP *http.Client
}

func New(d *db.DB, hub *events.Hub) *Service {
	// Tiles point at the user's own LAN services, so the LAN policy applies:
	// private ranges are allowed, cloud metadata addresses are not.
	c := netguard.Client(netguard.LAN, 6*time.Second)
	return &Service{DB: d, Hub: hub, HTTP: c}
}

// Probe checks one URL. Any HTTP answer below 500 counts as up: a login page
// or a 401 still means the service is there.
func (s *Service) Probe(ctx context.Context, url string) (status string, latency time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "down", 0
	}
	req.Header.Set("User-Agent", "Marrow health check")
	start := time.Now()
	resp, err := s.HTTP.Do(req)
	latency = time.Since(start)
	if err != nil {
		return "down", latency
	}
	resp.Body.Close()
	if resp.StatusCode >= 500 {
		return "down", latency
	}
	return "up", latency
}

// CheckAll probes every tile, a few at a time.
func (s *Service) CheckAll(ctx context.Context) error {
	rows, err := s.DB.Rows(ctx, `SELECT id, url, health_url, health_status FROM portal_tiles`)
	if err != nil {
		return err
	}
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	changed := false
	var mu sync.Mutex
	for _, r := range rows {
		target, _ := r["health_url"].(string)
		if target == "" {
			target, _ = r["url"].(string)
		}
		if target == "" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(id any, target string, before any) {
			defer wg.Done()
			defer func() { <-sem }()
			status, latency := s.Probe(ctx, target)
			if ctx.Err() != nil {
				return
			}
			_, _ = s.DB.ExecContext(ctx, `UPDATE portal_tiles SET health_status = ?, health_latency_ms = ?, health_checked_at = ? WHERE id = ?`, status, latency.Milliseconds(), db.Now(), id)
			if status != before {
				mu.Lock()
				changed = true
				mu.Unlock()
			}
		}(r["id"], target, r["health_status"])
	}
	wg.Wait()
	if changed {
		s.Hub.Publish(events.TopicHealth, map[string]any{"op": "tiles"})
	}
	return nil
}
