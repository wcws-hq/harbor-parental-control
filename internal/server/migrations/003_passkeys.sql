-- Passkey (WebAuthn) sign-in, parent invitations and the account audit log.

ALTER TABLE users ADD COLUMN password_login_enabled INTEGER NOT NULL DEFAULT 1;

CREATE TABLE passkeys (
  id                 TEXT PRIMARY KEY,
  user_id            TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  credential_id      BLOB NOT NULL UNIQUE,
  public_key         BLOB NOT NULL,
  sign_count         INTEGER NOT NULL DEFAULT 0,
  transports         TEXT NOT NULL DEFAULT '',
  aaguid             BLOB NOT NULL DEFAULT x'',
  flags              INTEGER NOT NULL DEFAULT 0,
  attestation_type   TEXT NOT NULL DEFAULT '',
  attestation_format TEXT NOT NULL DEFAULT '',
  label              TEXT NOT NULL,
  created_at         INTEGER NOT NULL,
  last_used_at       INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX passkeys_user ON passkeys(user_id);

-- user_id is set for a sign-in reset of an existing parent and empty for a new parent.
CREATE TABLE invites (
  token_hash TEXT PRIMARY KEY,
  created_by TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  user_id    TEXT NOT NULL DEFAULT '',
  name       TEXT NOT NULL,
  email      TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  used_at    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX invites_expires ON invites(expires_at);

-- actor_name is copied so the history stays readable after a parent is removed.
CREATE TABLE audit (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  ts         INTEGER NOT NULL,
  actor_id   TEXT NOT NULL,
  actor_name TEXT NOT NULL,
  kind       TEXT NOT NULL,
  detail     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX audit_ts ON audit(ts);
