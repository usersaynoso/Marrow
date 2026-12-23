-- Whether a download is being held in its client. A held download is still
-- "queued" as far as everything else is concerned; this only lets the
-- Activity page offer Resume in place of Pause.
ALTER TABLE queue_items ADD COLUMN paused INTEGER NOT NULL DEFAULT 0;
