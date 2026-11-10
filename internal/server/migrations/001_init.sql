CREATE TABLE users (
  id            TEXT PRIMARY KEY,
  name          TEXT NOT NULL,
  email         TEXT NOT NULL UNIQUE COLLATE NOCASE,
  password_hash TEXT NOT NULL,
  created_at    INTEGER NOT NULL
);

CREATE TABLE sessions (
  token_hash TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at INTEGER NOT NULL,
  last_seen  INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  ua         TEXT NOT NULL DEFAULT ''
);
CREATE INDEX sessions_user ON sessions(user_id);
CREATE INDEX sessions_expires ON sessions(expires_at);

CREATE TABLE push_subscriptions (
  endpoint   TEXT PRIMARY KEY,
  user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  p256dh     TEXT NOT NULL,
  auth       TEXT NOT NULL,
  label      TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);

CREATE TABLE settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);

CREATE TABLE profiles (
  id             TEXT PRIMARY KEY,
  name           TEXT NOT NULL,
  color          TEXT NOT NULL,
  mode           TEXT NOT NULL DEFAULT 'open',
  categories     TEXT NOT NULL DEFAULT '[]',
  ask_categories TEXT NOT NULL DEFAULT '[]',
  blocked        TEXT NOT NULL DEFAULT '[]',
  allowed        TEXT NOT NULL DEFAULT '[]',
  ask            TEXT NOT NULL DEFAULT '[]',
  block_keywords TEXT NOT NULL DEFAULT '[]',
  alert_keywords TEXT NOT NULL DEFAULT '[]',
  safe_search    INTEGER NOT NULL DEFAULT 1,
  schedule       TEXT NOT NULL DEFAULT '[]',
  locked         INTEGER NOT NULL DEFAULT 0,
  bonus_date     TEXT NOT NULL DEFAULT '',
  bonus_minutes  INTEGER NOT NULL DEFAULT 0,
  created_at     INTEGER NOT NULL
);

CREATE TABLE devices (
  id            TEXT PRIMARY KEY,
  token_hash    TEXT NOT NULL UNIQUE,
  name          TEXT NOT NULL,
  os            TEXT NOT NULL,
  arch          TEXT NOT NULL DEFAULT '',
  hostname      TEXT NOT NULL DEFAULT '',
  agent_version TEXT NOT NULL DEFAULT '',
  paired_at     INTEGER NOT NULL,
  last_seen     INTEGER NOT NULL DEFAULT 0,
  last_state    TEXT NOT NULL DEFAULT ''
);

CREATE TABLE device_accounts (
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  os_user    TEXT NOT NULL,
  profile_id TEXT REFERENCES profiles(id) ON DELETE SET NULL,
  is_parent  INTEGER NOT NULL DEFAULT 0,
  first_seen INTEGER NOT NULL,
  PRIMARY KEY (device_id, os_user)
);
CREATE INDEX device_accounts_profile ON device_accounts(profile_id);

CREATE TABLE pairing_codes (
  code_hash  TEXT PRIMARY KEY,
  created_by TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  used_at    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX pairing_codes_expires ON pairing_codes(expires_at);

CREATE TABLE categories (
  name        TEXT PRIMARY KEY,
  domains     BLOB NOT NULL,
  count       INTEGER NOT NULL,
  imported_at INTEGER NOT NULL,
  source_url  TEXT NOT NULL
);

CREATE TABLE grants (
  profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
  host       TEXT NOT NULL,
  until      INTEGER NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (profile_id, host)
);

CREATE TABLE requests (
  id         TEXT PRIMARY KEY,
  profile_id TEXT NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  user       TEXT NOT NULL,
  host       TEXT NOT NULL,
  url        TEXT NOT NULL,
  title      TEXT NOT NULL,
  note       TEXT NOT NULL,
  status     TEXT NOT NULL,
  duration   TEXT NOT NULL DEFAULT '',
  kind       TEXT NOT NULL DEFAULT 'site',
  minutes    INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  decided_at INTEGER NOT NULL DEFAULT 0,
  decided_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX requests_status ON requests(status, created_at);
CREATE INDEX requests_profile_host ON requests(profile_id, kind, host, created_at);

-- The agent generates its own id for every ask. Several asks (same child, same
-- host, within the dedupe window) can map to one request; each of them gets the
-- decision on its originating device.
CREATE TABLE request_asks (
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  ask_id     TEXT NOT NULL,
  request_id TEXT NOT NULL REFERENCES requests(id) ON DELETE CASCADE,
  PRIMARY KEY (device_id, ask_id)
);
CREATE INDEX request_asks_request ON request_asks(request_id);

CREATE TABLE events (
  seq        INTEGER PRIMARY KEY AUTOINCREMENT,
  device_id  TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  event_id   TEXT NOT NULL,
  profile_id TEXT NOT NULL DEFAULT '',
  user       TEXT NOT NULL DEFAULT '',
  ts         INTEGER NOT NULL,
  kind       TEXT NOT NULL,
  data       TEXT NOT NULL,
  UNIQUE (device_id, event_id)
);
CREATE INDEX events_profile_ts ON events(profile_id, ts);
CREATE INDEX events_device_ts ON events(device_id, ts);
CREATE INDEX events_kind_ts ON events(kind, ts);
CREATE INDEX events_ts ON events(ts);

CREATE TABLE report_log (
  period   TEXT PRIMARY KEY,
  attempts INTEGER NOT NULL DEFAULT 0,
  sent     INTEGER NOT NULL DEFAULT 0,
  sent_at  INTEGER NOT NULL DEFAULT 0
);
