-- Bookkeeping for the automatic import of the public block lists. One row per
-- category: what Harbor imported itself, when, and whether the parent opted out.
CREATE TABLE preset_state (
  name         TEXT PRIMARY KEY,
  opted_out    INTEGER NOT NULL DEFAULT 0,
  source       TEXT NOT NULL DEFAULT '',
  content_hash TEXT NOT NULL DEFAULT '',
  last_ok_at   INTEGER NOT NULL DEFAULT 0,
  last_error   TEXT NOT NULL DEFAULT ''
);
