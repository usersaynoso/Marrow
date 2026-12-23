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
