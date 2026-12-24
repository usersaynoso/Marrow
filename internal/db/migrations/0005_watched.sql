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
