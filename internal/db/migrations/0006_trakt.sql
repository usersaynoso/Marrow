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
