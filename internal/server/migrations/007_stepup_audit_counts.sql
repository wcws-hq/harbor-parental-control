-- Step-up authentication and aggregated audit rows.

-- reauth_at is when a session last proved who is behind it, by signing in or
-- by entering the password or using a passkey again. Sessions that exist when
-- this migration runs get 0, so their first sensitive action asks again.
ALTER TABLE sessions ADD COLUMN reauth_at INTEGER NOT NULL DEFAULT 0;

-- attempts is how many attempts an audit row stands for. Failed sign-ins for
-- unknown emails from one address are folded into one row per ten minutes.
ALTER TABLE audit ADD COLUMN attempts INTEGER NOT NULL DEFAULT 1;
CREATE INDEX audit_kind_ip ON audit(kind, ip, ts);
