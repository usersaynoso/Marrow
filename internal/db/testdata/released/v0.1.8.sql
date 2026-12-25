-- The database as Marrow v0.1.8 creates it. Made by internal/db/release-schema.sh; do not edit.
CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL);
-- migration 0001_init
-- Marrow v1 schema. Timestamps are unix seconds. Columns ending _enc hold
-- envelope-encrypted values and never leave the server in clear text.

CREATE TABLE settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

-- ---------------------------------------------------------------- identity

CREATE TABLE users (
  id                     INTEGER PRIMARY KEY AUTOINCREMENT,
  username               TEXT NOT NULL UNIQUE COLLATE NOCASE,
  display_name           TEXT NOT NULL DEFAULT '',
  role                   TEXT NOT NULL DEFAULT 'viewer' CHECK (role IN ('viewer','requester','editor','admin')),
  password_hash_argon2id TEXT NOT NULL DEFAULT '',
  totp_secret_enc        TEXT NOT NULL DEFAULT '',
  totp_enabled           INTEGER NOT NULL DEFAULT 0,
  oidc_subject           TEXT UNIQUE,
  oidc_rebind_allowed    INTEGER NOT NULL DEFAULT 0,
  theme_mode             TEXT NOT NULL DEFAULT 'auto' CHECK (theme_mode IN ('light','dark','auto')),
  reduced_glass          INTEGER NOT NULL DEFAULT 0,
  request_quota          INTEGER,            -- requests per quota_days; NULL = unlimited
  quota_days             INTEGER NOT NULL DEFAULT 7,
  auto_approve           INTEGER NOT NULL DEFAULT 0,
  disabled               INTEGER NOT NULL DEFAULT 0,
  created_at             INTEGER NOT NULL,
  updated_at             INTEGER NOT NULL
);

CREATE TABLE sessions (
  id           TEXT PRIMARY KEY,             -- sha256 of the cookie token
  user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  totp_pending INTEGER NOT NULL DEFAULT 0,
  ip           TEXT NOT NULL DEFAULT '',
  user_agent   TEXT NOT NULL DEFAULT '',
  created_at   INTEGER NOT NULL,
  last_seen_at INTEGER NOT NULL,
  expires_at   INTEGER NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id);

CREATE TABLE api_keys (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name         TEXT NOT NULL,
  key_hash     TEXT NOT NULL UNIQUE,         -- sha256 of the key
  key_prefix   TEXT NOT NULL,
  scope        TEXT NOT NULL CHECK (scope IN ('read','request','admin')),
  created_at   INTEGER NOT NULL,
  last_used_at INTEGER
);

CREATE TABLE audit_log (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id    INTEGER,
  actor      TEXT NOT NULL DEFAULT '',       -- username, 'cli', 'system'
  action     TEXT NOT NULL,
  target     TEXT NOT NULL DEFAULT '',
  details    TEXT NOT NULL DEFAULT '{}',
  ip         TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE INDEX audit_created ON audit_log(created_at);

-- ------------------------------------------------------------------ portal

CREATE TABLE portal_tiles (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  title      TEXT NOT NULL,
  url        TEXT NOT NULL,
  icon       TEXT NOT NULL DEFAULT '',
  category   TEXT NOT NULL DEFAULT '',
  embed      INTEGER NOT NULL DEFAULT 0,     -- open as an iframe tab
  health_url TEXT NOT NULL DEFAULT '',
  min_role   TEXT NOT NULL DEFAULT 'viewer',
  position   INTEGER NOT NULL DEFAULT 0,
  health_status     TEXT NOT NULL DEFAULT 'unknown',
  health_latency_ms INTEGER NOT NULL DEFAULT 0,
  health_checked_at INTEGER
);

-- --------------------------------------------------------- storage/presets

CREATE TABLE storage_backends (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  name       TEXT NOT NULL UNIQUE,
  kind       TEXT NOT NULL,                  -- local, s3, sftp, webdav
  config_enc TEXT NOT NULL DEFAULT '',
  enabled    INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL
);

CREATE TABLE root_folders (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  storage_backend_id INTEGER NOT NULL REFERENCES storage_backends(id) ON DELETE CASCADE,
  path               TEXT NOT NULL,
  media_type         TEXT NOT NULL DEFAULT 'movie',
  naming_preset      TEXT NOT NULL DEFAULT 'plex_clean',
  naming_template    TEXT NOT NULL DEFAULT '',  -- advanced token override
  UNIQUE (storage_backend_id, path)
);

CREATE TABLE presets (
  id                  INTEGER PRIMARY KEY AUTOINCREMENT,
  name                TEXT NOT NULL UNIQUE,
  is_builtin          INTEGER NOT NULL DEFAULT 0,
  max_gb_per_hour     REAL,
  min_bytes           INTEGER,
  max_bytes           INTEGER,
  audio_pref          TEXT NOT NULL DEFAULT 'original',
  preferred_language  TEXT NOT NULL DEFAULT 'en',
  upgrade_enabled     INTEGER NOT NULL DEFAULT 0,
  upgrade_cutoff_tier INTEGER NOT NULL DEFAULT 0,
  hard_blocks_json    TEXT NOT NULL DEFAULT '{}',
  tie_breakers_json   TEXT NOT NULL DEFAULT '{}',
  created_at          INTEGER NOT NULL,
  updated_at          INTEGER NOT NULL
);

CREATE TABLE preset_ladder_steps (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  preset_id  INTEGER NOT NULL REFERENCES presets(id) ON DELETE CASCADE,
  position   INTEGER NOT NULL,               -- 0 = least wanted
  resolution INTEGER NOT NULL,               -- 480, 720, 1080, 2160
  source     TEXT NOT NULL,                  -- hdtv, webrip, webdl, bluray, remux, any
  UNIQUE (preset_id, position)
);

-- ------------------------------------------------------------------- media

CREATE TABLE media_items (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  media_type         TEXT NOT NULL CHECK (media_type IN ('movie','tv','music')),
  tmdb_id            INTEGER,
  tvdb_id            INTEGER,
  imdb_id            TEXT NOT NULL DEFAULT '',
  title              TEXT NOT NULL,
  original_title     TEXT NOT NULL DEFAULT '',
  original_language  TEXT NOT NULL DEFAULT '',
  sort_title         TEXT NOT NULL DEFAULT '',
  year               INTEGER NOT NULL DEFAULT 0,
  overview           TEXT NOT NULL DEFAULT '',
  poster_url         TEXT NOT NULL DEFAULT '',
  backdrop_url       TEXT NOT NULL DEFAULT '',
  runtime_seconds    INTEGER NOT NULL DEFAULT 0,
  release_date       TEXT NOT NULL DEFAULT '',   -- ISO date: cinema/first air
  digital_date       TEXT NOT NULL DEFAULT '',
  physical_date      TEXT NOT NULL DEFAULT '',
  series_status      TEXT NOT NULL DEFAULT '',   -- continuing, ended
  storage_backend_id INTEGER REFERENCES storage_backends(id),
  root_path          TEXT NOT NULL DEFAULT '',
  folder             TEXT NOT NULL DEFAULT '',   -- item folder under root_path
  preset_id          INTEGER REFERENCES presets(id),
  monitored          INTEGER NOT NULL DEFAULT 1,
  monitor_mode       TEXT NOT NULL DEFAULT 'all',
  ordering_type      TEXT NOT NULL DEFAULT 'aired',
  season_packs_first INTEGER NOT NULL DEFAULT 0,
  specials_enabled   INTEGER NOT NULL DEFAULT 0,
  status             TEXT NOT NULL DEFAULT 'wanted', -- wanted, downloading, available, partial, unreleased
  last_search_at     INTEGER,
  added_at           INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL
);
CREATE UNIQUE INDEX media_items_tmdb ON media_items(media_type, tmdb_id) WHERE tmdb_id IS NOT NULL;
CREATE INDEX media_items_tvdb ON media_items(tvdb_id);
CREATE INDEX media_items_status ON media_items(status);

CREATE TABLE seasons (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  media_item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
  season_number INTEGER NOT NULL,
  title         TEXT NOT NULL DEFAULT '',
  monitored     INTEGER NOT NULL DEFAULT 1,
  UNIQUE (media_item_id, season_number)
);

CREATE TABLE episodes (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  media_item_id   INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
  season_id       INTEGER NOT NULL REFERENCES seasons(id) ON DELETE CASCADE,
  season_number   INTEGER NOT NULL,           -- aired order
  episode_number  INTEGER NOT NULL,
  dvd_season      INTEGER,
  dvd_episode     INTEGER,
  absolute_number INTEGER,
  ordering_type   TEXT NOT NULL DEFAULT 'aired',
  tmdb_id         INTEGER,
  tvdb_id         INTEGER,
  title           TEXT NOT NULL DEFAULT '',
  overview        TEXT NOT NULL DEFAULT '',
  air_date        TEXT NOT NULL DEFAULT '',
  runtime_seconds INTEGER NOT NULL DEFAULT 0,
  monitored       INTEGER NOT NULL DEFAULT 1,
  status          TEXT NOT NULL DEFAULT 'wanted',
  last_search_at  INTEGER,
  UNIQUE (media_item_id, season_number, episode_number)
);
CREATE INDEX episodes_air ON episodes(air_date);

CREATE TABLE media_files (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  media_item_id      INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
  episode_id         INTEGER REFERENCES episodes(id) ON DELETE SET NULL,
  storage_backend_id INTEGER REFERENCES storage_backends(id),
  storage_key        TEXT NOT NULL,           -- path or object key
  size_bytes         INTEGER NOT NULL DEFAULT 0,
  container          TEXT NOT NULL DEFAULT '',
  codec              TEXT NOT NULL DEFAULT '',
  audio_codec        TEXT NOT NULL DEFAULT '',
  audio_languages    TEXT NOT NULL DEFAULT '',
  resolution         INTEGER NOT NULL DEFAULT 0,
  source             TEXT NOT NULL DEFAULT '',
  quality_tier       INTEGER NOT NULL DEFAULT 0,
  release_group      TEXT NOT NULL DEFAULT '',
  release_title      TEXT NOT NULL DEFAULT '',
  duration_seconds   INTEGER NOT NULL DEFAULT 0,
  trashed_at         INTEGER,
  trash_key          TEXT NOT NULL DEFAULT '',
  created_at         INTEGER NOT NULL
);
CREATE INDEX media_files_item ON media_files(media_item_id);
CREATE INDEX media_files_trashed ON media_files(trashed_at);

CREATE TABLE subtitle_tracks (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  media_file_id INTEGER NOT NULL REFERENCES media_files(id) ON DELETE CASCADE,
  language      TEXT NOT NULL DEFAULT 'und',
  format        TEXT NOT NULL DEFAULT 'srt',  -- srt, ass, vtt, pgs
  forced        INTEGER NOT NULL DEFAULT 0,
  sdh           INTEGER NOT NULL DEFAULT 0,
  origin        TEXT NOT NULL DEFAULT 'embedded', -- embedded, extracted, sidecar, provider
  provider      TEXT NOT NULL DEFAULT '',
  stream_index  INTEGER,
  storage_key   TEXT NOT NULL DEFAULT '',
  offset_ms     INTEGER NOT NULL DEFAULT 0,
  match_score   INTEGER NOT NULL DEFAULT 0,
  created_at    INTEGER NOT NULL
);

-- ------------------------------------------------- requests, lists, blocks

CREATE TABLE media_requests (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  media_type    TEXT NOT NULL,
  tmdb_id       INTEGER,
  tvdb_id       INTEGER,
  title         TEXT NOT NULL,
  year          INTEGER NOT NULL DEFAULT 0,
  poster_url    TEXT NOT NULL DEFAULT '',
  seasons_json  TEXT NOT NULL DEFAULT '[]',
  status        TEXT NOT NULL DEFAULT 'pending', -- pending, approved, denied, available, failed
  media_item_id INTEGER REFERENCES media_items(id) ON DELETE SET NULL,
  decided_by    INTEGER,
  decided_at    INTEGER,
  note          TEXT NOT NULL DEFAULT '',
  created_at    INTEGER NOT NULL
);
CREATE INDEX media_requests_user ON media_requests(user_id, created_at);

CREATE TABLE import_lists (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  name               TEXT NOT NULL,
  kind               TEXT NOT NULL,           -- imdb, tmdb, trakt, plex_watchlist, rss
  config_enc         TEXT NOT NULL DEFAULT '',
  media_type         TEXT NOT NULL DEFAULT 'movie',
  preset_id          INTEGER REFERENCES presets(id),
  storage_backend_id INTEGER REFERENCES storage_backends(id),
  root_path          TEXT NOT NULL DEFAULT '',
  monitor_mode       TEXT NOT NULL DEFAULT 'all',
  search_on_add      INTEGER NOT NULL DEFAULT 1,
  enabled            INTEGER NOT NULL DEFAULT 1,
  interval_minutes   INTEGER NOT NULL DEFAULT 360,
  last_sync_at       INTEGER,
  last_error         TEXT NOT NULL DEFAULT ''
);

CREATE TABLE exclusions (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  media_type TEXT NOT NULL,
  tmdb_id    INTEGER,
  tvdb_id    INTEGER,
  imdb_id    TEXT NOT NULL DEFAULT '',
  title      TEXT NOT NULL DEFAULT '',
  year       INTEGER NOT NULL DEFAULT 0,
  reason     TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE UNIQUE INDEX exclusions_tmdb ON exclusions(media_type, tmdb_id) WHERE tmdb_id IS NOT NULL;

-- ------------------------------------------------ indexers, clients, queue

CREATE TABLE indexers (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  name             TEXT NOT NULL UNIQUE,
  protocol         TEXT NOT NULL,             -- torznab, newznab, cardigann
  url              TEXT NOT NULL DEFAULT '',
  config_enc       TEXT NOT NULL DEFAULT '',  -- api key, cardigann settings
  definition_yaml  TEXT NOT NULL DEFAULT '',
  flaresolverr_url TEXT NOT NULL DEFAULT '',
  categories       TEXT NOT NULL DEFAULT '',
  priority         INTEGER NOT NULL DEFAULT 25,
  rate_limit_rpm   INTEGER NOT NULL DEFAULT 30,
  rss_interval_minutes INTEGER NOT NULL DEFAULT 20,
  cron_override    TEXT NOT NULL DEFAULT '',
  enabled          INTEGER NOT NULL DEFAULT 1,
  rss_enabled      INTEGER NOT NULL DEFAULT 1,
  search_enabled   INTEGER NOT NULL DEFAULT 1,
  failure_count    INTEGER NOT NULL DEFAULT 0,
  backoff_until    INTEGER,
  last_error       TEXT NOT NULL DEFAULT '',
  last_rss_at      INTEGER,
  last_rss_guid    TEXT NOT NULL DEFAULT ''
);

CREATE TABLE download_clients (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  name       TEXT NOT NULL UNIQUE,
  kind       TEXT NOT NULL,                   -- qbittorrent, transmission, deluge, rtorrent, sabnzbd, nzbget, blackhole
  config_enc TEXT NOT NULL DEFAULT '',
  priority   INTEGER NOT NULL DEFAULT 1,
  enabled    INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE remote_path_mappings (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  download_client_id INTEGER NOT NULL REFERENCES download_clients(id) ON DELETE CASCADE,
  client_path        TEXT NOT NULL,
  local_path         TEXT NOT NULL
);

CREATE TABLE queue_items (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  media_item_id      INTEGER REFERENCES media_items(id) ON DELETE CASCADE,
  episode_ids        TEXT NOT NULL DEFAULT '[]',
  download_client_id INTEGER REFERENCES download_clients(id) ON DELETE SET NULL,
  indexer_id         INTEGER REFERENCES indexers(id) ON DELETE SET NULL,
  client_item_id     TEXT NOT NULL DEFAULT '',  -- hash or nzo id
  release_title      TEXT NOT NULL,
  guid               TEXT NOT NULL DEFAULT '',
  protocol           TEXT NOT NULL DEFAULT 'torrent',
  size_bytes         INTEGER NOT NULL DEFAULT 0,
  score              INTEGER NOT NULL DEFAULT 0,
  quality_tier       INTEGER NOT NULL DEFAULT 0,
  status             TEXT NOT NULL DEFAULT 'queued', -- queued, downloading, completed, importing, imported, failed, quarantined, stalled
  progress           REAL NOT NULL DEFAULT 0,
  output_path        TEXT NOT NULL DEFAULT '',
  quarantine_reason  TEXT NOT NULL DEFAULT '',
  error              TEXT NOT NULL DEFAULT '',
  stalled_since      INTEGER,
  retries            INTEGER NOT NULL DEFAULT 0,
  added_at           INTEGER NOT NULL,
  updated_at         INTEGER NOT NULL
);
CREATE INDEX queue_status ON queue_items(status);

CREATE TABLE blocklist (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  media_item_id INTEGER REFERENCES media_items(id) ON DELETE CASCADE,
  release_title TEXT NOT NULL,
  guid          TEXT NOT NULL DEFAULT '',
  indexer_id    INTEGER,
  reason        TEXT NOT NULL DEFAULT '',
  created_at    INTEGER NOT NULL
);
CREATE INDEX blocklist_item ON blocklist(media_item_id);

CREATE TABLE grab_history (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  media_item_id      INTEGER REFERENCES media_items(id) ON DELETE CASCADE,
  episode_ids        TEXT NOT NULL DEFAULT '[]',
  indexer_id         INTEGER,
  download_client_id INTEGER,
  event              TEXT NOT NULL,           -- grabbed, imported, upgraded, failed, quarantined, trashed, deleted
  release_title      TEXT NOT NULL DEFAULT '',
  guid               TEXT NOT NULL DEFAULT '',
  size_bytes         INTEGER NOT NULL DEFAULT 0,
  score              INTEGER NOT NULL DEFAULT 0,
  details            TEXT NOT NULL DEFAULT '{}',
  created_at         INTEGER NOT NULL
);
CREATE INDEX grab_history_item ON grab_history(media_item_id, created_at);
CREATE INDEX grab_history_guid ON grab_history(guid);

-- ---------------------------------------------- sync, notifications, tunnel

CREATE TABLE sync_targets (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  name       TEXT NOT NULL UNIQUE,
  kind       TEXT NOT NULL,                   -- plex, jellyfin, emby
  config_enc TEXT NOT NULL DEFAULT '',
  enabled    INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE notification_channels (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  name        TEXT NOT NULL UNIQUE,
  kind        TEXT NOT NULL,                  -- discord, telegram, slack, pushover, ntfy, gotify, webhook
  config_enc  TEXT NOT NULL DEFAULT '',
  events_json TEXT NOT NULL DEFAULT '["grab","upgrade","failure","tunnel_down"]',
  enabled     INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE tunnel_config (
  id          INTEGER PRIMARY KEY CHECK (id = 1),
  mode        TEXT NOT NULL DEFAULT 'off',    -- off, token, external, quick
  token_enc   TEXT NOT NULL DEFAULT '',
  binary_path TEXT NOT NULL DEFAULT '',
  hostname    TEXT NOT NULL DEFAULT '',
  updated_at  INTEGER NOT NULL DEFAULT 0
);
INSERT INTO tunnel_config (id) VALUES (1);

CREATE TABLE backups (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  path       TEXT NOT NULL,
  kind       TEXT NOT NULL,                   -- scheduled, manual, pre-migration
  size_bytes INTEGER NOT NULL DEFAULT 0,
  schema_version INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);

-- -------------------------------------------------------- v2 music stubs
-- Present so music can be added without a schema rewrite. Unused in v1.

CREATE TABLE artists_stub (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  media_item_id  INTEGER REFERENCES media_items(id) ON DELETE CASCADE,
  musicbrainz_id TEXT NOT NULL DEFAULT '',
  name           TEXT NOT NULL,
  created_at     INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE albums_stub (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  artist_id      INTEGER NOT NULL REFERENCES artists_stub(id) ON DELETE CASCADE,
  musicbrainz_id TEXT NOT NULL DEFAULT '',
  title          TEXT NOT NULL,
  year           INTEGER NOT NULL DEFAULT 0,
  monitored      INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE tracks_stub (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  album_id         INTEGER NOT NULL REFERENCES albums_stub(id) ON DELETE CASCADE,
  musicbrainz_id   TEXT NOT NULL DEFAULT '',
  title            TEXT NOT NULL,
  track_number     INTEGER NOT NULL DEFAULT 0,
  duration_seconds INTEGER NOT NULL DEFAULT 0,
  media_file_id    INTEGER REFERENCES media_files(id) ON DELETE SET NULL
);
-- end of migration
INSERT INTO schema_migrations (version, name, applied_at) VALUES (1, '0001_init', 1766000000);
-- migration 0002_metadata
-- Metadata response cache, alternative titles, and list bookkeeping.

CREATE TABLE metadata_cache (
  key        TEXT PRIMARY KEY,
  body       BLOB NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX metadata_cache_expiry ON metadata_cache(expires_at);

ALTER TABLE media_items ADD COLUMN aliases_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE media_items ADD COLUMN genres_json TEXT NOT NULL DEFAULT '[]';
ALTER TABLE media_items ADD COLUMN added_by INTEGER;
ALTER TABLE media_items ADD COLUMN import_list_id INTEGER;
ALTER TABLE media_items ADD COLUMN metadata_refreshed_at INTEGER;

ALTER TABLE import_lists ADD COLUMN last_added INTEGER NOT NULL DEFAULT 0;
ALTER TABLE import_lists ADD COLUMN last_seen INTEGER NOT NULL DEFAULT 0;
-- end of migration
INSERT INTO schema_migrations (version, name, applied_at) VALUES (2, '0002_metadata', 1766000000);
-- migration 0003_trash
-- Deleted and replaced files wait in a trash folder before they are removed
-- for good. The table has no foreign key to media_items on purpose: a file
-- must stay recoverable after its title has been removed from the library.
CREATE TABLE trash (
  id                 INTEGER PRIMARY KEY AUTOINCREMENT,
  storage_backend_id INTEGER NOT NULL REFERENCES storage_backends(id) ON DELETE CASCADE,
  trash_key          TEXT NOT NULL,
  original_key       TEXT NOT NULL,
  media_item_id      INTEGER,
  episode_id         INTEGER,
  title              TEXT NOT NULL DEFAULT '',
  size_bytes         INTEGER NOT NULL DEFAULT 0,
  reason             TEXT NOT NULL DEFAULT '',  -- deleted, upgraded
  file_json          TEXT NOT NULL DEFAULT '{}', -- the media_files row, for restore
  trashed_at         INTEGER NOT NULL,
  expires_at         INTEGER NOT NULL
);
CREATE INDEX trash_expires ON trash(expires_at);
-- end of migration
INSERT INTO schema_migrations (version, name, applied_at) VALUES (3, '0003_trash', 1766000000);
-- migration 0004_queue_paused
-- Whether a download is being held in its client. A held download is still
-- "queued" as far as everything else is concerned; this only lets the
-- Activity page offer Resume in place of Pause.
ALTER TABLE queue_items ADD COLUMN paused INTEGER NOT NULL DEFAULT 0;
-- end of migration
INSERT INTO schema_migrations (version, name, applied_at) VALUES (4, '0004_queue_paused', 1766000000);
-- migration 0005_watched
-- What each person has watched, and how far they have got. Both are kept
-- against the film or episode rather than the file, so a better copy arriving
-- or a file being deleted loses neither.

-- One row per person and film, or person and episode. A row with watched = 0
-- was watched once and has been unmarked since: it is kept so that a sync can
-- tell that apart from never having been watched.
CREATE TABLE watched (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  media_item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
  episode_id    INTEGER REFERENCES episodes(id) ON DELETE CASCADE, -- NULL for a film
  watched       INTEGER NOT NULL DEFAULT 1,
  watched_at    INTEGER NOT NULL,                -- when it was last watched
  source        TEXT NOT NULL DEFAULT 'marrow',  -- who made the latest change
  updated_at    INTEGER NOT NULL                 -- when the row last changed here
);
CREATE UNIQUE INDEX watched_once ON watched (user_id, media_item_id, COALESCE(episode_id, 0));
CREATE INDEX watched_changes ON watched (user_id, updated_at);

-- Where someone stopped part-way. Finishing or forgetting it removes the row.
CREATE TABLE play_positions (
  id               INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id          INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  media_item_id    INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
  episode_id       INTEGER REFERENCES episodes(id) ON DELETE CASCADE, -- NULL for a film
  media_file_id    INTEGER REFERENCES media_files(id) ON DELETE SET NULL, -- the copy being played
  position_seconds REAL NOT NULL,
  duration_seconds REAL NOT NULL DEFAULT 0,
  updated_at       INTEGER NOT NULL
);
CREATE UNIQUE INDEX play_positions_once ON play_positions (user_id, media_item_id, COALESCE(episode_id, 0));
-- end of migration
INSERT INTO schema_migrations (version, name, applied_at) VALUES (5, '0005_watched', 1766000000);
-- migration 0006_trakt
-- Each person's own Trakt account, and what the watched sync has to remember.

CREATE TABLE trakt_links (
  user_id          INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  account_id       TEXT NOT NULL,             -- Trakt's own id for the account
  username         TEXT NOT NULL DEFAULT '',
  client_id        TEXT NOT NULL,             -- the Trakt app the tokens belong to
  tokens_enc       TEXT NOT NULL,             -- access and refresh token and expiry, sealed
  -- When syncing began. A mark changed before this is from before Trakt came
  -- into it, and is only ever added to.
  linked_at        INTEGER NOT NULL,
  started          INTEGER NOT NULL DEFAULT 0, -- 0 until the person has said which way to sync
  direction        TEXT NOT NULL DEFAULT 'both', -- both, from (Trakt) or to (Trakt)
  -- What a first sync would do, last time that was worked out.
  preview_send     INTEGER,
  preview_take     INTEGER,
  -- Set while a mass change is being held back but not all of it has been
  -- checked yet, so that the rest of it is held too.
  holding          INTEGER NOT NULL DEFAULT 0,
  -- Trakt's last_activities stamps as of last_read_at. Empty: read everything.
  movies_stamp     TEXT NOT NULL DEFAULT '',
  episodes_stamp   TEXT NOT NULL DEFAULT '',
  library_stamp    TEXT NOT NULL DEFAULT '',  -- what the library held then
  last_read_at     INTEGER NOT NULL DEFAULT 0, -- when Trakt's watched list was last read in full
  last_pull_at     INTEGER NOT NULL DEFAULT 0, -- when Trakt was last asked, changed or not
  last_push_at     INTEGER NOT NULL DEFAULT 0, -- when marks were last sent
  pulled           INTEGER NOT NULL DEFAULT 0, -- marks that came from Trakt, in all
  pushed           INTEGER NOT NULL DEFAULT 0, -- marks that went to Trakt, in all
  retry_at         INTEGER NOT NULL DEFAULT 0, -- leave Trakt alone until then
  needs_reconnect  INTEGER NOT NULL DEFAULT 0,
  last_error       TEXT NOT NULL DEFAULT ''
);

-- What Trakt was last seen to have, and what was last sent to it, per title.
-- Only something seen on Trakt can later count as removed from it.
CREATE TABLE trakt_marks (
  user_id         INTEGER NOT NULL REFERENCES trakt_links(user_id) ON DELETE CASCADE,
  media_item_id   INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
  episode_id      INTEGER REFERENCES episodes(id) ON DELETE CASCADE, -- NULL for a film
  seen_at         INTEGER,                   -- when Trakt says it was last watched, NULL if not seen there
  sent_watched    INTEGER,                   -- the mark as last sent, NULL if never
  sent_watched_at INTEGER,
  sent_updated_at INTEGER,
  -- A change that waits for the person to agree to it, as part of many at
  -- once: 'here' to unmark it in Marrow, 'there' to take it off Trakt, 'go'
  -- once taking it off has been agreed to. It lapses if the mark changes.
  held            TEXT NOT NULL DEFAULT '',
  held_updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX trakt_marks_once ON trakt_marks (user_id, media_item_id, COALESCE(episode_id, 0));

-- Series Trakt has listed as watched, so that one can be asked about by name.
CREATE TABLE trakt_shows (
  user_id       INTEGER NOT NULL REFERENCES trakt_links(user_id) ON DELETE CASCADE,
  media_item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
  trakt_id      INTEGER NOT NULL,
  partial       INTEGER NOT NULL DEFAULT 0,  -- Trakt's list may leave some of it out
  checked_at    INTEGER NOT NULL DEFAULT 0,  -- when its whole history was last read
  checked_stamp TEXT NOT NULL DEFAULT '',    -- Trakt's episodes stamp at the time
  PRIMARY KEY (user_id, media_item_id)
);
-- end of migration
INSERT INTO schema_migrations (version, name, applied_at) VALUES (6, '0006_trakt', 1766000000);
-- migration 0007_app_version
-- Which version of Marrow made each change, so that an older one started on
-- this database can say which version is needed. Empty for the changes made
-- before this was recorded. The last version to open the database is kept in
-- settings, under "app.last_version".
ALTER TABLE schema_migrations ADD COLUMN app_version TEXT NOT NULL DEFAULT '';
-- end of migration
INSERT INTO schema_migrations (version, name, applied_at) VALUES (7, '0007_app_version', 1766000000);
UPDATE schema_migrations SET app_version = 'v0.1.8';
