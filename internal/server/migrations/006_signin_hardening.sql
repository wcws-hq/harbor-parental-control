-- Sign-in hardening: listable sessions with an idle limit, ip and user agent
-- on the audit log, and sign-in failure counters that survive a restart.

-- id is the public handle of a session (the token hash stays private).
-- A session now ends 14 days after its last use or 30 days after it began,
-- whichever comes first; expires_at holds that moment.
ALTER TABLE sessions ADD COLUMN id TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN ip TEXT NOT NULL DEFAULT '';
UPDATE sessions SET id = lower(hex(randomblob(13)));
UPDATE sessions SET expires_at = MIN(created_at + 2592000000, last_seen + 1209600000);
CREATE UNIQUE INDEX sessions_id ON sessions(id);

ALTER TABLE audit ADD COLUMN ip TEXT NOT NULL DEFAULT '';
ALTER TABLE audit ADD COLUMN ua TEXT NOT NULL DEFAULT '';

-- One row per throttled key. key is a SHA-256 of the kind and the value, so
-- the table holds no addresses and no attacker-chosen text.
--   kind: 'pair' (address and email), 'email' or 'ip'.
CREATE TABLE login_backoff (
  key          TEXT PRIMARY KEY,
  kind         TEXT NOT NULL,
  fails        INTEGER NOT NULL,
  last_fail    INTEGER NOT NULL,
  locked_until INTEGER NOT NULL DEFAULT 0,
  notified_at  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX login_backoff_last ON login_backoff(last_fail);
