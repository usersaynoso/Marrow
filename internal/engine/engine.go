// Package engine finds releases and gets them downloaded: it queries
// indexers within their rate limits, scores what comes back against the
// item's preset, hands the winner to a download client and watches the queue.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/usersaynoso/marrow/internal/db"
	"github.com/usersaynoso/marrow/internal/download"
	"github.com/usersaynoso/marrow/internal/events"
	"github.com/usersaynoso/marrow/internal/indexer"
	"github.com/usersaynoso/marrow/internal/library"
	"github.com/usersaynoso/marrow/internal/sched"
	"github.com/usersaynoso/marrow/internal/scoring"
	"github.com/usersaynoso/marrow/internal/secrets"
	"github.com/usersaynoso/marrow/internal/settings"
)

// SettingsKey holds Config.
const SettingsKey = "downloads"

// Config is the engine's tunable behaviour.
type Config struct {
	// StallMinutes: a torrent with no progress and no peers for this long is
	// abandoned and another release tried. 0 turns recovery off.
	StallMinutes int `json:"stall_minutes"`
	// MaxRetries caps how many replacement releases are tried per item.
	MaxRetries          int `json:"max_retries"`
	UsenetRetentionDays int `json:"usenet_retention_days"`
	// RemoveCompleted removes a download from the client once imported.
	// Torrents hardlinked into the library keep seeding when this is off.
	RemoveCompleted bool `json:"remove_completed"`
	// SearchIntervalHours is how often a still-missing title is searched again.
	SearchIntervalHours int `json:"search_interval_hours"`
	// MinSeeders rejects torrents with fewer seeders (0 = accept any living swarm).
	MinSeeders int `json:"min_seeders"`
}

// DefaultConfig is used until the user changes anything.
func DefaultConfig() Config {
	return Config{StallMinutes: 360, MaxRetries: 3, UsenetRetentionDays: 0, RemoveCompleted: false, SearchIntervalHours: 12, MinSeeders: 1}
}

// Engine is the search and download service.
type Engine struct {
	DB       *db.DB
	Box      *secrets.Box
	Settings *settings.Store
	Hub      *events.Hub
	Log      *slog.Logger
	Presets  *scoring.Store
	Library  *library.Service

	// NewIndexer and NewClient are swappable in tests.
	NewIndexer func(indexer.Config) (indexer.Indexer, error)
	NewClient  func(download.Config) (download.Client, error)
	// OnCompleted is called when a download finishes; the importer sets it.
	OnCompleted func(ctx context.Context, queueID int64)
	// Now is swappable in tests.
	Now func() time.Time

	mu       sync.Mutex
	indexers map[int64]*cachedIndexer
	clients  map[int64]*cachedClient
	limits   map[int64]*bucket
	itemLock map[int64]*sync.Mutex
	memory   map[string]remembered
	speeds   speedBook
	// listed holds the queue IDs whose file list has been looked at.
	listed sync.Map
}

type cachedIndexer struct {
	stamp string
	ix    indexer.Indexer
}

type cachedClient struct {
	stamp string
	cl    download.Client
}

// New builds an engine.
func New(d *db.DB, box *secrets.Box, st *settings.Store, hub *events.Hub, log *slog.Logger, presets *scoring.Store, lib *library.Service) *Engine {
	return &Engine{DB: d, Box: box, Settings: st, Hub: hub, Log: log, Presets: presets, Library: lib,
		NewIndexer: indexer.New, NewClient: download.New, Now: time.Now,
		indexers: map[int64]*cachedIndexer{}, clients: map[int64]*cachedClient{}, limits: map[int64]*bucket{}, itemLock: map[int64]*sync.Mutex{}}
}

// Config reads the current settings.
func (e *Engine) Config(ctx context.Context) Config {
	c := DefaultConfig()
	_, _ = e.Settings.Get(ctx, SettingsKey, &c)
	if c.MaxRetries < 0 {
		c.MaxRetries = 0
	}
	if c.SearchIntervalHours < 1 {
		c.SearchIntervalHours = 12
	}
	return c
}

// lockItem serialises searches and grabs for one item so two triggers
// cannot grab the same thing twice.
func (e *Engine) lockItem(id int64) func() {
	e.mu.Lock()
	m := e.itemLock[id]
	if m == nil {
		m = &sync.Mutex{}
		e.itemLock[id] = m
	}
	e.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// ---- rate limiting

// bucket is a per-indexer token bucket: rpm tokens a minute, burst of rpm/4.
type bucket struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
	rpm    int
}

func (b *bucket) wait(ctx context.Context, rpm int) error {
	if rpm <= 0 {
		return nil
	}
	for {
		b.mu.Lock()
		now := time.Now()
		burst := max(1.0, float64(rpm)/4)
		if b.rpm != rpm || b.last.IsZero() {
			b.rpm, b.tokens, b.last = rpm, burst, now
		}
		b.tokens = min(burst, b.tokens+now.Sub(b.last).Minutes()*float64(rpm))
		b.last = now
		if b.tokens >= 1 {
			b.tokens--
			b.mu.Unlock()
			return nil
		}
		need := time.Duration((1 - b.tokens) / float64(rpm) * float64(time.Minute))
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(need):
		}
	}
}

// ---- indexers

// IndexerRow is an indexer as the engine uses it.
type IndexerRow struct {
	ID          int64
	Name        string
	Kind        string
	Priority    int
	RPM         int
	RSSMinutes  int
	Cron        string
	LastRSSAt   int64
	LastRSSGUID string
	Failures    int
	cfg         indexer.Config
	stamp       string
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case float64:
		return int64(n)
	}
	return 0
}

func (e *Engine) indexerConfig(row map[string]any) indexer.Config {
	stored := map[string]any{}
	if enc := str(row["config_enc"]); enc != "" {
		_ = e.Box.DecryptJSON(enc, &stored)
	}
	return IndexerConfig(row, stored)
}

// loadIndexers returns enabled indexers that are not backing off.
func (e *Engine) loadIndexers(ctx context.Context, purpose string) ([]IndexerRow, error) {
	col := "search_enabled"
	if purpose == "rss" {
		col = "rss_enabled"
	}
	rows, err := e.DB.Rows(ctx, `SELECT * FROM indexers WHERE enabled = 1 AND `+col+` = 1 AND (backoff_until IS NULL OR backoff_until <= ?) ORDER BY priority, id`, e.Now().Unix())
	if err != nil {
		return nil, err
	}
	out := make([]IndexerRow, 0, len(rows))
	for _, r := range rows {
		ir := IndexerRow{ID: num(r["id"]), Name: str(r["name"]), Kind: str(r["protocol"]), Priority: int(num(r["priority"])), RPM: int(num(r["rate_limit_rpm"])),
			RSSMinutes: int(num(r["rss_interval_minutes"])), Cron: str(r["cron_override"]), LastRSSAt: num(r["last_rss_at"]), LastRSSGUID: str(r["last_rss_guid"]), Failures: int(num(r["failure_count"]))}
		ir.cfg = e.indexerConfig(r)
		ir.stamp = fmt.Sprint(r["url"], r["config_enc"], r["definition_yaml"], r["flaresolverr_url"], r["categories"], r["priority"], r["name"])
		out = append(out, ir)
	}
	return out, nil
}

// indexerFor returns a live indexer, reusing sessions until its settings change.
func (e *Engine) indexerFor(ir IndexerRow) (indexer.Indexer, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.indexers[ir.ID]; c != nil && c.stamp == ir.stamp {
		return c.ix, nil
	}
	ix, err := e.NewIndexer(ir.cfg)
	if err != nil {
		return nil, err
	}
	e.indexers[ir.ID] = &cachedIndexer{stamp: ir.stamp, ix: ix}
	return ix, nil
}

// IndexerByID loads one indexer regardless of its enabled state.
func (e *Engine) IndexerByID(ctx context.Context, id int64) (indexer.Indexer, *IndexerRow, error) {
	r, found, err := e.DB.Row(ctx, `SELECT * FROM indexers WHERE id = ?`, id)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, errors.New("that indexer no longer exists")
	}
	ir := IndexerRow{ID: id, Name: str(r["name"]), Kind: str(r["protocol"]), Priority: int(num(r["priority"])), RPM: int(num(r["rate_limit_rpm"]))}
	ir.cfg = e.indexerConfig(r)
	ir.stamp = fmt.Sprint(r["url"], r["config_enc"], r["definition_yaml"], r["flaresolverr_url"], r["categories"], r["priority"], r["name"])
	ix, err := e.indexerFor(ir)
	return ix, &ir, err
}

// ForgetIndexer drops a cached indexer after its settings change.
func (e *Engine) ForgetIndexer(id int64) {
	e.mu.Lock()
	delete(e.indexers, id)
	e.mu.Unlock()
}

// ForgetClient drops a cached download client.
func (e *Engine) ForgetClient(id int64) {
	e.mu.Lock()
	delete(e.clients, id)
	e.mu.Unlock()
}

// query runs one search against one indexer inside its rate limit and
// records the outcome: failures back the indexer off exponentially.
func (e *Engine) query(ctx context.Context, ir IndexerRow, q indexer.Query) ([]indexer.Result, error) {
	ix, err := e.indexerFor(ir)
	if err == nil {
		e.mu.Lock()
		b := e.limits[ir.ID]
		if b == nil {
			b = &bucket{}
			e.limits[ir.ID] = b
		}
		e.mu.Unlock()
		if err = b.wait(ctx, ir.RPM); err != nil {
			return nil, err
		}
	}
	var res []indexer.Result
	if err == nil {
		qctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		res, err = ix.Search(qctx, q)
		cancel()
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		e.indexerFailed(ctx, ir, err)
		return nil, err
	}
	if ir.Failures > 0 {
		_, _ = e.DB.ExecContext(ctx, `UPDATE indexers SET failure_count = 0, backoff_until = NULL, last_error = '' WHERE id = ?`, ir.ID)
		e.Hub.Publish(events.TopicHealth, map[string]any{"indexer": ir.ID, "ok": true})
	}
	for i := range res {
		res[i].IndexerID, res[i].Indexer, res[i].Priority = ir.ID, ir.Name, ir.Priority
	}
	return res, nil
}

func (e *Engine) indexerFailed(ctx context.Context, ir IndexerRow, err error) {
	failures := ir.Failures + 1
	wait := sched.Backoff(5*time.Minute, failures, 24*time.Hour)
	var rl *indexer.RateLimited
	if errors.As(err, &rl) && rl.RetryAfter > 0 {
		wait = rl.RetryAfter
	}
	until := e.Now().Add(wait).Unix()
	_, _ = e.DB.ExecContext(ctx, `UPDATE indexers SET failure_count = ?, backoff_until = ?, last_error = ? WHERE id = ?`, failures, until, err.Error(), ir.ID)
	e.Log.Warn("indexer failed", "indexer", ir.Name, "err", err, "retry_in", wait.Round(time.Second).String())
	e.Hub.Publish(events.TopicHealth, map[string]any{"indexer": ir.ID, "ok": false, "error": err.Error()})
	if failures == 3 {
		e.Hub.Notify("failure", "Indexer is failing", fmt.Sprintf("%s has failed three times in a row: %v", ir.Name, err), map[string]any{"indexer": ir.Name})
	}
}

// searchAll fans a query out to every search-enabled indexer.
func (e *Engine) searchAll(ctx context.Context, q indexer.Query) ([]indexer.Result, []string, error) {
	idx, err := e.loadIndexers(ctx, "search")
	if err != nil {
		return nil, nil, err
	}
	if len(idx) == 0 {
		var total int
		_ = e.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM indexers WHERE enabled = 1 AND search_enabled = 1`).Scan(&total)
		if total == 0 {
			return nil, nil, ErrNoIndexers
		}
		return nil, []string{"every indexer is backing off after errors"}, nil
	}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		all      []indexer.Result
		warnings []string
	)
	for _, ir := range idx {
		wg.Add(1)
		go func(ir IndexerRow) {
			defer wg.Done()
			res, err := e.query(ctx, ir, q)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				warnings = append(warnings, ir.Name+": "+err.Error())
				return
			}
			all = append(all, res...)
		}(ir)
	}
	wg.Wait()
	return all, warnings, ctx.Err()
}

// ErrNoIndexers means nothing can be searched yet.
var ErrNoIndexers = errors.New("no indexers are set up - add one under Settings > Indexers")

// ErrNoClient means nothing can download the release.
var ErrNoClient = errors.New("no download client is set up for this kind of release - add one under Settings > Download clients")

// ---- download clients

// ClientRow is a download client as the engine uses it.
type ClientRow struct {
	ID       int64
	Name     string
	Kind     string
	Category string
	Mappings [][2]string
	cfg      download.Config
	stamp    string
}

func (e *Engine) clientRow(ctx context.Context, r map[string]any) ClientRow {
	cr := ClientRow{ID: num(r["id"]), Name: str(r["name"]), Kind: str(r["kind"])}
	stored := map[string]any{}
	if enc := str(r["config_enc"]); enc != "" {
		_ = e.Box.DecryptJSON(enc, &stored)
	}
	set := map[string]string{}
	for k, v := range stored {
		switch t := v.(type) {
		case string:
			set[k] = t
		case float64:
			set[k] = fmt.Sprint(t)
		case bool:
			set[k] = fmt.Sprint(t)
		}
	}
	cr.cfg = download.Config{Kind: cr.Kind, Settings: set}
	cr.Category = strings.TrimSpace(set["category"])
	if cr.Category == "" {
		cr.Category = "marrow"
	}
	cr.stamp = fmt.Sprint(r["kind"], r["config_enc"])
	maps, _ := e.DB.Rows(ctx, `SELECT client_path, local_path FROM remote_path_mappings WHERE download_client_id = ?`, cr.ID)
	for _, m := range maps {
		cr.Mappings = append(cr.Mappings, [2]string{str(m["client_path"]), str(m["local_path"])})
	}
	return cr
}

func (e *Engine) clientFor(cr ClientRow) (download.Client, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.clients[cr.ID]; c != nil && c.stamp == cr.stamp {
		return c.cl, nil
	}
	cl, err := e.NewClient(cr.cfg)
	if err != nil {
		return nil, err
	}
	e.clients[cr.ID] = &cachedClient{stamp: cr.stamp, cl: cl}
	return cl, nil
}

// ClientByID loads one download client.
func (e *Engine) ClientByID(ctx context.Context, id int64) (download.Client, *ClientRow, error) {
	r, found, err := e.DB.Row(ctx, `SELECT * FROM download_clients WHERE id = ?`, id)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return nil, nil, errors.New("that download client no longer exists")
	}
	cr := e.clientRow(ctx, r)
	cl, err := e.clientFor(cr)
	return cl, &cr, err
}

// pickClient chooses the highest-priority enabled client for a protocol.
func (e *Engine) pickClient(ctx context.Context, protocol string) (download.Client, *ClientRow, error) {
	rows, err := e.DB.Rows(ctx, `SELECT * FROM download_clients WHERE enabled = 1 ORDER BY priority, id`)
	if err != nil {
		return nil, nil, err
	}
	var firstErr error
	for _, r := range rows {
		cr := e.clientRow(ctx, r)
		cl, err := e.clientFor(cr)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", cr.Name, err)
			}
			continue
		}
		if cl.Protocol() == protocol {
			return cl, &cr, nil
		}
	}
	if firstErr != nil {
		return nil, nil, firstErr
	}
	return nil, nil, ErrNoClient
}

func jsonIDs(ids []int64) string {
	if ids == nil {
		ids = []int64{}
	}
	b, _ := json.Marshal(ids)
	return string(b)
}

func parseIDs(s string) []int64 {
	var ids []int64
	_ = json.Unmarshal([]byte(s), &ids)
	return ids
}

// history appends to the grab history.
func (e *Engine) history(ctx context.Context, event string, itemID int64, episodeIDs []int64, indexerID, clientID int64, title, guid string, size int64, score int, details map[string]any) {
	if details == nil {
		details = map[string]any{}
	}
	d, _ := json.Marshal(details)
	var item any
	if itemID > 0 {
		item = itemID
	}
	_, err := e.DB.ExecContext(ctx, `INSERT INTO grab_history (media_item_id, episode_ids, indexer_id, download_client_id, event, release_title, guid, size_bytes, score, details, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item, jsonIDs(episodeIDs), indexerID, clientID, event, title, guid, size, score, string(d), db.Now())
	if err != nil {
		e.Log.Warn("could not write history", "err", err)
	}
}

// History records an event from another package (the importer, the trash).
func (e *Engine) History(ctx context.Context, event string, itemID int64, episodeIDs []int64, title string, size int64, details map[string]any) {
	e.history(ctx, event, itemID, episodeIDs, 0, 0, title, "", size, 0, details)
}

// ---- interactive search memory

type remembered struct {
	item int64
	c    Candidate
	at   time.Time
}

// Remember gives each candidate a short-lived token, so a manual grab names
// a release the server itself found rather than a URL supplied by a browser.
func (e *Engine) Remember(itemID int64, cands []Candidate) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.memory == nil {
		e.memory = map[string]remembered{}
	}
	now := time.Now()
	for k, v := range e.memory {
		if now.Sub(v.at) > 30*time.Minute {
			delete(e.memory, k)
		}
	}
	for i := range cands {
		raw := make([]byte, 18)
		if _, err := rand.Read(raw); err != nil {
			continue
		}
		tok := hex.EncodeToString(raw)
		cands[i].Token = tok
		e.memory[tok] = remembered{item: itemID, c: cands[i], at: now}
	}
}

// Recall returns a remembered candidate.
func (e *Engine) Recall(token string) (int64, Candidate, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	r, ok := e.memory[token]
	if !ok || time.Since(r.at) > 30*time.Minute {
		return 0, Candidate{}, false
	}
	return r.item, r.c, true
}

// IndexerConfig builds an indexer config from a stored or submitted row and
// its clear-text settings.
func IndexerConfig(row map[string]any, cfg map[string]any) indexer.Config {
	c := indexer.Config{ID: num(row["id"]), Name: str(row["name"]), Kind: str(row["protocol"]), URL: str(row["url"]), Priority: int(num(row["priority"])),
		Categories: indexer.ParseCategories(str(row["categories"])), DefinitionYAML: str(row["definition_yaml"]), FlareSolverrURL: str(row["flaresolverr_url"]), Settings: map[string]string{}}
	for k, v := range cfg {
		s := ""
		switch t := v.(type) {
		case string:
			s = t
		case bool:
			if t {
				s = "true"
			}
		case float64:
			s = fmt.Sprint(t)
		}
		if k == "api_key" {
			c.APIKey = s
		} else {
			c.Settings[k] = s
		}
	}
	return c
}

// ClientConfig builds a download client config the same way.
func ClientConfig(kind string, cfg map[string]any) download.Config {
	set := map[string]string{}
	for k, v := range cfg {
		switch t := v.(type) {
		case string:
			set[k] = t
		case float64:
			set[k] = fmt.Sprint(t)
		case bool:
			set[k] = fmt.Sprint(t)
		}
	}
	return download.Config{Kind: kind, Settings: set}
}
