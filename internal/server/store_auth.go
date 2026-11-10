package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// ErrConflict is returned when a write violates a uniqueness or state rule.
var ErrConflict = errors.New("conflict")

// User is a parent account.
type User struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	CreatedAt int64  `json:"createdAt"`
}

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// CreateFirstUser inserts the very first parent. It fails with ErrConflict if
// any user already exists, atomically.
func (st *Store) CreateFirstUser(ctx context.Context, u User, hash string) error {
	res, err := st.db.ExecContext(ctx,
		`INSERT INTO users(id, name, email, password_hash, created_at)
		 SELECT ?, ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM users)`,
		u.ID, u.Name, u.Email, hash, u.CreatedAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

func (st *Store) CreateUser(ctx context.Context, u User, hash string) error {
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO users(id, name, email, password_hash, created_at) VALUES(?, ?, ?, ?, ?)`,
		u.ID, u.Name, u.Email, hash, u.CreatedAt)
	if isUnique(err) {
		return ErrConflict
	}
	return err
}

func (st *Store) UserCount(ctx context.Context) (int, error) {
	var n int
	err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// UserByEmail returns the user, the stored password hash and whether password
// sign-in is turned on for the account.
func (st *Store) UserByEmail(ctx context.Context, email string) (u User, hash string, passwordLogin bool, err error) {
	var pw int
	err = st.db.QueryRowContext(ctx,
		`SELECT id, name, email, created_at, password_hash, password_login_enabled FROM users WHERE email = ?`, email).
		Scan(&u.ID, &u.Name, &u.Email, &u.CreatedAt, &hash, &pw)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, "", false, ErrNotFound
	}
	return u, hash, pw != 0, err
}

// PasswordHash returns the stored hash of a user.
func (st *Store) PasswordHash(ctx context.Context, id string) (string, error) {
	var hash string
	err := st.db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, id).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return hash, err
}

func (st *Store) SetPassword(ctx context.Context, id, hash string) error {
	_, err := st.db.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, hash, id)
	return err
}

func (st *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT id, name, email, created_at FROM users ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Name, &u.Email, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// DeleteUser removes a parent. It refuses (ErrConflict) to remove the last one
// and to remove a parent when none of the others could sign in afterwards,
// meaning every remaining account has neither a passkey nor password sign-in.
func (st *Store) DeleteUser(ctx context.Context, id string) error {
	return st.withTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM users WHERE id <> ? AND (password_login_enabled = 1
			   OR EXISTS (SELECT 1 FROM passkeys WHERE user_id = users.id))`, id).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrConflict
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if c, _ := res.RowsAffected(); c == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// ---------------------------------------------------------------- sessions

// NewSession is a session to store. Expires is the moment it ends unless used again.
type NewSession struct {
	TokenHash, ID, UserID, UA, IP string
	Now, Expires                  int64
}

func (st *Store) CreateSession(ctx context.Context, s NewSession) error {
	// A session starts out freshly authenticated: the person just signed in.
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO sessions(token_hash, id, user_id, created_at, last_seen, expires_at, ua, ip, reauth_at) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.TokenHash, s.ID, s.UserID, s.Now, s.Now, s.Expires, s.UA, s.IP, s.Now)
	return err
}

// SessionReauthAt is when the session last proved who is behind it, by signing
// in or by a step-up. Sessions that existed before step-up report 0.
func (st *Store) SessionReauthAt(ctx context.Context, tokenHash string) (int64, error) {
	var at int64
	err := st.db.QueryRowContext(ctx, `SELECT reauth_at FROM sessions WHERE token_hash = ?`, tokenHash).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return at, err
}

// MarkReauth records a fresh authentication on a session.
func (st *Store) MarkReauth(ctx context.Context, tokenHash string, now int64) error {
	res, err := st.db.ExecContext(ctx, `UPDATE sessions SET reauth_at = ? WHERE token_hash = ?`, now, tokenHash)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SessionUser resolves a live session. created and lastSeen are the stored
// timestamps the expiry is computed from.
func (st *Store) SessionUser(ctx context.Context, tokenHash string, now int64) (u User, created, lastSeen int64, err error) {
	err = st.db.QueryRowContext(ctx,
		`SELECT u.id, u.name, u.email, u.created_at, s.created_at, s.last_seen
		 FROM sessions s JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = ? AND s.expires_at > ?`, tokenHash, now).
		Scan(&u.ID, &u.Name, &u.Email, &u.CreatedAt, &created, &lastSeen)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

func (st *Store) SlideSession(ctx context.Context, tokenHash string, now, expires int64) error {
	_, err := st.db.ExecContext(ctx, `UPDATE sessions SET last_seen = ?, expires_at = ? WHERE token_hash = ?`, now, expires, tokenHash)
	return err
}

func (st *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// StoredSession is a live session as listed to its owner.
type StoredSession struct {
	ID, UA, IP          string
	CreatedAt, LastSeen int64
	Current             bool
}

// Sessions lists the live sessions of a parent, most recently used first.
// current is the token hash of the caller's own session.
func (st *Store) Sessions(ctx context.Context, userID, current string, now int64) ([]StoredSession, error) {
	rows, err := st.db.QueryContext(ctx,
		`SELECT id, ua, ip, created_at, last_seen, token_hash = ? FROM sessions
		 WHERE user_id = ? AND expires_at > ? ORDER BY last_seen DESC, created_at DESC, id`, current, userID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StoredSession{}
	for rows.Next() {
		var s StoredSession
		if err := rows.Scan(&s.ID, &s.UA, &s.IP, &s.CreatedAt, &s.LastSeen, &s.Current); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// RevokeSession ends one of the parent's sessions and returns its token hash
// and user agent. ErrNotFound when the id is not one of theirs.
func (st *Store) RevokeSession(ctx context.Context, userID, id string) (tokenHash, ua string, err error) {
	err = st.db.QueryRowContext(ctx,
		`DELETE FROM sessions WHERE id = ? AND user_id = ? RETURNING token_hash, ua`, id, userID).Scan(&tokenHash, &ua)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

// DeleteSessions signs a parent out everywhere.
func (st *Store) DeleteSessions(ctx context.Context, userID string) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

func (st *Store) PurgeSessions(ctx context.Context, now int64) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now)
	return err
}

// ---------------------------------------------------------------- push subscriptions

// PushSub is a stored Web Push subscription.
type PushSub struct {
	Endpoint, P256dh, Auth, Label string
}

// UpsertPushSub stores a subscription. A parent can hold at most limit of them;
// registering an endpoint they already hold never counts against the limit.
func (st *Store) UpsertPushSub(ctx context.Context, userID string, s PushSub, now int64, limit int) error {
	return st.withTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM push_subscriptions WHERE user_id = ? AND endpoint != ?`, userID, s.Endpoint).Scan(&n); err != nil {
			return err
		}
		if n >= limit {
			return errLimit
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO push_subscriptions(endpoint, user_id, p256dh, auth, label, created_at) VALUES(?, ?, ?, ?, ?, ?)
			 ON CONFLICT(endpoint) DO UPDATE SET user_id = excluded.user_id, p256dh = excluded.p256dh, auth = excluded.auth, label = excluded.label`,
			s.Endpoint, userID, s.P256dh, s.Auth, s.Label, now)
		return err
	})
}

func (st *Store) DeletePushSub(ctx context.Context, endpoint string) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE endpoint = ?`, endpoint)
	return err
}

func (st *Store) PushSubs(ctx context.Context) ([]PushSub, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT endpoint, p256dh, auth, label FROM push_subscriptions ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PushSub
	for rows.Next() {
		var s PushSub
		if err := rows.Scan(&s.Endpoint, &s.P256dh, &s.Auth, &s.Label); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// FirstUser is the oldest parent account, used as the email target and VAPID contact.
func (st *Store) FirstUser(ctx context.Context) (User, error) {
	var u User
	err := st.db.QueryRowContext(ctx, `SELECT id, name, email, created_at FROM users ORDER BY created_at, id LIMIT 1`).
		Scan(&u.ID, &u.Name, &u.Email, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}
