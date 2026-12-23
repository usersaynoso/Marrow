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
