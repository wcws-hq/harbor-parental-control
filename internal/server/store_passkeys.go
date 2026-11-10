package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// errLimit is returned when a per-account or per-household cap is reached.
var errLimit = errors.New("limit reached")

const (
	maxPasskeys      = 20
	maxLiveInvites   = 20
	auditKeepMillis  = 180 * 24 * 60 * 60 * 1000
	auditDefaultRows = 50
	auditMaxRows     = 200
	auditKeepRows    = 100_000 // the nightly job deletes the oldest entries beyond this
)

// ---------------------------------------------------------------- account state

// UserByID returns a parent by id.
func (st *Store) UserByID(ctx context.Context, id string) (User, error) {
	var u User
	err := st.db.QueryRowContext(ctx,
		`SELECT id, name, email, created_at FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.Name, &u.Email, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

// SignInState is how a parent can currently sign in.
type SignInState struct {
	Passkeys      int  `json:"passkeys"`
	PasswordLogin bool `json:"passwordLogin"`
}

// SignInState reports the passkey count and whether the password still works.
func (st *Store) SignInState(ctx context.Context, userID string) (SignInState, error) {
	var s SignInState
	var pw int
	err := st.db.QueryRowContext(ctx,
		`SELECT password_login_enabled, (SELECT COUNT(*) FROM passkeys WHERE user_id = users.id) FROM users WHERE id = ?`,
		userID).Scan(&pw, &s.Passkeys)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	s.PasswordLogin = pw != 0
	return s, err
}

// SignInMethods is SignInState looked up by email. It is the zero state, not
// an error, when no parent has that email, so callers do the same work either way.
func (st *Store) SignInMethods(ctx context.Context, email string) (SignInState, error) {
	var s SignInState
	var pw int
	err := st.db.QueryRowContext(ctx,
		`SELECT password_login_enabled, (SELECT COUNT(*) FROM passkeys WHERE user_id = users.id) FROM users WHERE email = ?`,
		email).Scan(&pw, &s.Passkeys)
	if errors.Is(err, sql.ErrNoRows) {
		return SignInState{}, nil
	}
	s.PasswordLogin = pw != 0
	return s, err
}

// ParentView is a parent as listed to other parents.
type ParentView struct {
	User
	SignInState
}

// ParentViews lists every parent with their sign-in state.
func (st *Store) ParentViews(ctx context.Context) ([]ParentView, error) {
	rows, err := st.db.QueryContext(ctx,
		`SELECT id, name, email, created_at, password_login_enabled,
		        (SELECT COUNT(*) FROM passkeys WHERE user_id = users.id)
		 FROM users ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ParentView{}
	for rows.Next() {
		var p ParentView
		var pw int
		if err := rows.Scan(&p.ID, &p.Name, &p.Email, &p.CreatedAt, &pw, &p.Passkeys); err != nil {
			return nil, err
		}
		p.PasswordLogin = pw != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetPasswordLogin turns password sign-in on (with a fresh hash) or off.
// Turning it off needs at least one passkey and clears the stored hash, so the
// old password cannot come back by accident; ErrConflict otherwise.
func (st *Store) SetPasswordLogin(ctx context.Context, userID string, enabled bool, hash string) error {
	return st.withTx(ctx, func(tx *sql.Tx) error {
		if enabled {
			res, err := tx.ExecContext(ctx,
				`UPDATE users SET password_hash = ?, password_login_enabled = 1 WHERE id = ?`, hash, userID)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return ErrNotFound
			}
			return nil
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM passkeys WHERE user_id = ?`, userID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrConflict
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE users SET password_hash = '', password_login_enabled = 0 WHERE id = ?`, userID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// ---------------------------------------------------------------- passkeys

// storedPasskey is a passkey row with the library credential it holds.
type storedPasskey struct {
	ID         string
	Label      string
	CreatedAt  int64
	LastUsedAt int64
	Cred       webauthn.Credential
}

const passkeyCols = `id, label, created_at, last_used_at, credential_id, public_key, sign_count, transports,
	aaguid, flags, attestation_type, attestation_format`

func scanPasskey(r rowScanner) (storedPasskey, error) {
	var p storedPasskey
	var transports string
	var signCount, flags int64
	err := r.Scan(&p.ID, &p.Label, &p.CreatedAt, &p.LastUsedAt, &p.Cred.ID, &p.Cred.PublicKey, &signCount, &transports,
		&p.Cred.Authenticator.AAGUID, &flags, &p.Cred.AttestationType, &p.Cred.AttestationFormat)
	if err != nil {
		return p, err
	}
	p.Cred.Authenticator.SignCount = uint32(signCount)
	p.Cred.Flags = webauthn.NewCredentialFlags(protocol.AuthenticatorFlags(byte(flags)))
	if transports != "" {
		for _, t := range strings.Split(transports, ",") {
			p.Cred.Transport = append(p.Cred.Transport, protocol.AuthenticatorTransport(t))
		}
	}
	return p, nil
}

// Passkeys lists a parent's passkeys, oldest first.
func (st *Store) Passkeys(ctx context.Context, userID string) ([]storedPasskey, error) {
	rows, err := st.db.QueryContext(ctx,
		`SELECT `+passkeyCols+` FROM passkeys WHERE user_id = ? ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedPasskey
	for rows.Next() {
		p, err := scanPasskey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// AddPasskey stores a new passkey. It returns errLimit at maxPasskeys and
// ErrConflict when the credential is already registered.
func (st *Store) AddPasskey(ctx context.Context, userID, id, label string, c webauthn.Credential, now int64) error {
	transports := make([]string, len(c.Transport))
	for i, t := range c.Transport {
		transports[i] = string(t)
	}
	err := st.withTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM passkeys WHERE user_id = ?`, userID).Scan(&n); err != nil {
			return err
		}
		if n >= maxPasskeys {
			return errLimit
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO passkeys(id, user_id, credential_id, public_key, sign_count, transports, aaguid, flags,
			                      attestation_type, attestation_format, label, created_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, userID, c.ID, c.PublicKey, c.Authenticator.SignCount, strings.Join(transports, ","),
			c.Authenticator.AAGUID, int(c.Flags.MsgpByte()), c.AttestationType, c.AttestationFormat, label, now)
		return err
	})
	if isUnique(err) {
		return ErrConflict
	}
	return err
}

// TouchPasskey records a successful sign-in: the counter, the flags and the time.
func (st *Store) TouchPasskey(ctx context.Context, c webauthn.Credential, now int64) error {
	_, err := st.db.ExecContext(ctx,
		`UPDATE passkeys SET sign_count = ?, flags = ?, last_used_at = ? WHERE credential_id = ?`,
		c.Authenticator.SignCount, int(c.Flags.MsgpByte()), now, c.ID)
	return err
}

// DeletePasskey removes one of the parent's passkeys and returns its label.
// It refuses (ErrConflict) to remove the last passkey while password sign-in
// is off, so the account always keeps a way in.
func (st *Store) DeletePasskey(ctx context.Context, userID, id string) (label string, err error) {
	err = st.withTx(ctx, func(tx *sql.Tx) error {
		var pw, n int
		if err := tx.QueryRowContext(ctx,
			`SELECT password_login_enabled, (SELECT COUNT(*) FROM passkeys WHERE user_id = users.id) FROM users WHERE id = ?`,
			userID).Scan(&pw, &n); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT label FROM passkeys WHERE id = ? AND user_id = ?`, id, userID).Scan(&label); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if pw == 0 && n <= 1 {
			return ErrConflict
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE id = ? AND user_id = ?`, id, userID)
		return err
	})
	return label, err
}

// ---------------------------------------------------------------- invites

// Invite is a stored parent invitation. UserID is set for a sign-in reset.
type Invite struct {
	TokenHash string
	CreatedBy string
	UserID    string
	Name      string
	Email     string
	CreatedAt int64
	ExpiresAt int64
}

// CreateInvite stores an invitation. A reset invite replaces earlier unused
// ones for the same parent. It returns errLimit when too many are outstanding.
func (st *Store) CreateInvite(ctx context.Context, inv Invite) error {
	return st.withTx(ctx, func(tx *sql.Tx) error {
		if inv.UserID != "" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM invites WHERE user_id = ? AND used_at = 0`, inv.UserID); err != nil {
				return err
			}
		}
		var n int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM invites WHERE used_at = 0 AND expires_at > ?`, inv.CreatedAt).Scan(&n); err != nil {
			return err
		}
		if n >= maxLiveInvites {
			return errLimit
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO invites(token_hash, created_by, user_id, name, email, created_at, expires_at) VALUES(?, ?, ?, ?, ?, ?, ?)`,
			inv.TokenHash, inv.CreatedBy, inv.UserID, inv.Name, inv.Email, inv.CreatedAt, inv.ExpiresAt)
		return err
	})
}

// LiveInvite returns an unused, unexpired invitation, ErrNotFound otherwise.
func (st *Store) LiveInvite(ctx context.Context, tokenHash string, now int64) (Invite, error) {
	var inv Invite
	err := st.db.QueryRowContext(ctx,
		`SELECT token_hash, created_by, user_id, name, email, created_at, expires_at FROM invites
		 WHERE token_hash = ? AND used_at = 0 AND expires_at > ?`, tokenHash, now).
		Scan(&inv.TokenHash, &inv.CreatedBy, &inv.UserID, &inv.Name, &inv.Email, &inv.CreatedAt, &inv.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Invite{}, ErrNotFound
	}
	return inv, err
}

// AcceptedInvite is what a parent chooses when accepting an invitation. An
// empty PasswordHash means password sign-in stays off until a passkey exists.
type AcceptedInvite struct {
	Name         string
	Email        string
	PasswordHash string
}

// AcceptInvite consumes the invitation exactly once and, in the same
// transaction, creates the new parent or resets the existing one: a reset
// replaces the password and removes every passkey and session of that parent.
// It returns ErrNotFound for an unknown, used or expired token and ErrConflict
// when the email already belongs to a parent (the invitation is then kept).
func (st *Store) AcceptInvite(ctx context.Context, tokenHash string, now int64, in AcceptedInvite, newID string) (User, error) {
	var u User
	err := st.withTx(ctx, func(tx *sql.Tx) error {
		var targetID string
		err := tx.QueryRowContext(ctx,
			`UPDATE invites SET used_at = ? WHERE token_hash = ? AND used_at = 0 AND expires_at > ? RETURNING user_id`,
			now, tokenHash, now).Scan(&targetID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		enabled := boolInt(in.PasswordHash != "")
		if targetID == "" {
			u = User{ID: newID, Name: in.Name, Email: in.Email, CreatedAt: now}
			_, err := tx.ExecContext(ctx,
				`INSERT INTO users(id, name, email, password_hash, password_login_enabled, created_at) VALUES(?, ?, ?, ?, ?, ?)`,
				u.ID, u.Name, u.Email, in.PasswordHash, enabled, u.CreatedAt)
			if isUnique(err) {
				return ErrConflict
			}
			return err
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE users SET password_hash = ?, password_login_enabled = ? WHERE id = ?`, in.PasswordHash, enabled, targetID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM passkeys WHERE user_id = ?`, targetID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, targetID); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT id, name, email, created_at FROM users WHERE id = ?`, targetID).
			Scan(&u.ID, &u.Name, &u.Email, &u.CreatedAt)
	})
	return u, err
}

// PurgeInvites deletes invitations that expired or were used more than a day ago.
func (st *Store) PurgeInvites(ctx context.Context, now int64) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM invites WHERE expires_at <= ?`, now-24*60*60*1000)
	return err
}

// ---------------------------------------------------------------- audit

// AuditRow is one entry of the account audit log.
type AuditRow struct {
	ID       int64  `json:"id"`
	TS       int64  `json:"ts"`
	Actor    string `json:"actor"`
	Kind     string `json:"kind"`
	Detail   string `json:"detail"`
	IP       string `json:"ip"`
	UA       string `json:"ua"`
	Attempts int    `json:"attempts"` // how many events the row stands for, 1 for most
}

// NewAudit is an entry to record. ActorID is empty for someone who is not a parent.
type NewAudit struct {
	TS                               int64
	ActorID, ActorName, Kind, Detail string
	IP, UA                           string
}

func (st *Store) AddAudit(ctx context.Context, a NewAudit) error {
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO audit(ts, actor_id, actor_name, kind, detail, ip, ua) VALUES(?, ?, ?, ?, ?, ?, ?)`,
		a.TS, a.ActorID, a.ActorName, a.Kind, a.Detail, a.IP, a.UA)
	return err
}

// AddAuditFolded records a, or adds one to the attempts of the newest entry of
// the same kind and address that is at most window milliseconds old. It keeps
// a flood of the same event from one address to one row per window.
func (st *Store) AddAuditFolded(ctx context.Context, a NewAudit, window int64) error {
	return st.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE audit SET attempts = attempts + 1
			 WHERE id = (SELECT id FROM audit WHERE kind = ? AND ip = ? AND actor_id = '' AND ts >= ? ORDER BY id DESC LIMIT 1)`,
			a.Kind, a.IP, a.TS-window)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return nil
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO audit(ts, actor_id, actor_name, kind, detail, ip, ua) VALUES(?, ?, ?, ?, ?, ?, ?)`,
			a.TS, a.ActorID, a.ActorName, a.Kind, a.Detail, a.IP, a.UA)
		return err
	})
}

// Audit returns the newest entries first.
func (st *Store) Audit(ctx context.Context, limit int) ([]AuditRow, error) {
	rows, err := st.db.QueryContext(ctx,
		`SELECT id, ts, actor_name, kind, detail, ip, ua, attempts FROM audit ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditRow{}
	for rows.Next() {
		var a AuditRow
		if err := rows.Scan(&a.ID, &a.TS, &a.Actor, &a.Kind, &a.Detail, &a.IP, &a.UA, &a.Attempts); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (st *Store) PurgeAudit(ctx context.Context, now int64) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM audit WHERE ts < ?`, now-auditKeepMillis)
	return err
}

// CapAudit deletes the oldest entries beyond the newest keep, so a flood of
// events cannot grow the log without bound inside the retention period.
func (st *Store) CapAudit(ctx context.Context, keep int) (int64, error) {
	res, err := st.db.ExecContext(ctx,
		`DELETE FROM audit WHERE id <= (SELECT id FROM audit ORDER BY id DESC LIMIT 1 OFFSET ?)`, keep)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
