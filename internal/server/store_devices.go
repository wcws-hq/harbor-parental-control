package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"harbor/internal/proto"
)

// Account is one OS account seen on a device. Auto is true while the account
// is mapped by the household rule and false once a parent decided.
type Account struct {
	User      string  `json:"user"`
	ProfileID *string `json:"profileId"`
	Parent    bool    `json:"parent"`
	Admin     bool    `json:"admin"`
	Auto      bool    `json:"auto"`
}

// Device is a paired computer.
type Device struct {
	ID           string
	Name         string
	OS           string
	Arch         string
	Hostname     string
	AgentVersion string
	PairedAt     int64
	LastSeen     int64
	State        *proto.DeviceState
	Accounts     []Account
}

const deviceCols = `id, name, os, arch, hostname, agent_version, paired_at, last_seen, last_state`

func scanDevice(sc rowScanner) (*Device, error) {
	var d Device
	var state string
	if err := sc.Scan(&d.ID, &d.Name, &d.OS, &d.Arch, &d.Hostname, &d.AgentVersion, &d.PairedAt, &d.LastSeen, &state); err != nil {
		return nil, err
	}
	if state != "" {
		var s proto.DeviceState
		if json.Unmarshal([]byte(state), &s) == nil {
			d.State = &s
		}
	}
	d.Accounts = []Account{}
	return &d, nil
}

func (st *Store) accountsByDevice(ctx context.Context, deviceID string) (map[string][]Account, error) {
	q := `SELECT device_id, os_user, profile_id, is_parent, COALESCE(admin, 0), manual FROM device_accounts`
	var args []any
	if deviceID != "" {
		q += ` WHERE device_id = ?`
		args = append(args, deviceID)
	}
	q += ` ORDER BY first_seen, os_user`
	rows, err := st.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Account{}
	for rows.Next() {
		var dev string
		var a Account
		var pid sql.NullString
		var parent, admin, manual int
		if err := rows.Scan(&dev, &a.User, &pid, &parent, &admin, &manual); err != nil {
			return nil, err
		}
		if pid.Valid {
			s := pid.String
			a.ProfileID = &s
		}
		a.Parent = parent != 0
		a.Admin = admin != 0
		a.Auto = manual == 0
		out[dev] = append(out[dev], a)
	}
	return out, rows.Err()
}

// Devices lists all paired devices with their accounts, oldest first.
func (st *Store) Devices(ctx context.Context) ([]*Device, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT `+deviceCols+` FROM devices ORDER BY paired_at, id`)
	if err != nil {
		return nil, err
	}
	var out []*Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	accts, err := st.accountsByDevice(ctx, "")
	if err != nil {
		return nil, err
	}
	for _, d := range out {
		if a := accts[d.ID]; a != nil {
			d.Accounts = a
		}
	}
	if out == nil {
		out = []*Device{}
	}
	return out, nil
}

func (st *Store) Device(ctx context.Context, id string) (*Device, error) {
	d, err := scanDevice(st.db.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	accts, err := st.accountsByDevice(ctx, id)
	if err != nil {
		return nil, err
	}
	if a := accts[id]; a != nil {
		d.Accounts = a
	}
	return d, nil
}

// DeviceByTokenHash authenticates an agent.
func (st *Store) DeviceByTokenHash(ctx context.Context, hash string) (*Device, error) {
	d, err := scanDevice(st.db.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM devices WHERE token_hash = ?`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

func (st *Store) RenameDevice(ctx context.Context, id, name string) error {
	res, err := st.db.ExecContext(ctx, `UPDATE devices SET name = ? WHERE id = ?`, name, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (st *Store) DeleteDevice(ctx context.Context, id string) error {
	res, err := st.db.ExecContext(ctx, `DELETE FROM devices WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateHello stores what the agent reported about itself.
func (st *Store) UpdateHello(ctx context.Context, id string, h proto.Hello, now int64) error {
	_, err := st.db.ExecContext(ctx,
		`UPDATE devices SET os = ?, arch = ?, hostname = ?, agent_version = ?, last_seen = ? WHERE id = ?`,
		h.OS, h.Arch, h.Hostname, h.Version, now, id)
	return err
}

func (st *Store) TouchDevice(ctx context.Context, id string, now int64) error {
	_, err := st.db.ExecContext(ctx, `UPDATE devices SET last_seen = ? WHERE id = ?`, now, id)
	return err
}

func (st *Store) SaveState(ctx context.Context, id string, s *proto.DeviceState, now int64) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = st.db.ExecContext(ctx, `UPDATE devices SET last_state = ?, last_seen = ? WHERE id = ?`, string(b), now, id)
	return err
}

// SetAccount records a parent's decision: it maps an OS user to a profile, marks
// it as a parent account, or clears it. The rule never changes it afterwards.
func (st *Store) SetAccount(ctx context.Context, deviceID, user string, profileID *string, parent bool, now int64) error {
	var pid any
	if profileID != nil {
		pid = *profileID
	}
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO device_accounts(device_id, os_user, profile_id, is_parent, manual, first_seen) VALUES(?, ?, ?, ?, 1, ?)
		 ON CONFLICT(device_id, os_user) DO UPDATE SET profile_id = excluded.profile_id, is_parent = excluded.is_parent, manual = 1`,
		deviceID, user, pid, boolInt(parent), now)
	return err
}

// AccountProfiles returns os_user -> profile id for the mapped accounts of a device.
func (st *Store) AccountProfiles(ctx context.Context, deviceID string) (map[string]string, error) {
	rows, err := st.db.QueryContext(ctx,
		`SELECT os_user, profile_id FROM device_accounts WHERE device_id = ? AND profile_id IS NOT NULL`, deviceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var u, p string
		if err := rows.Scan(&u, &p); err != nil {
			return nil, err
		}
		out[u] = p
	}
	return out, rows.Err()
}

// DevicesForProfiles returns ids of devices that have an account mapped to any of the profiles.
func (st *Store) DevicesForProfiles(ctx context.Context, profileIDs []string) ([]string, error) {
	if len(profileIDs) == 0 {
		return nil, nil
	}
	args := make([]any, len(profileIDs))
	for i, p := range profileIDs {
		args[i] = p
	}
	rows, err := st.db.QueryContext(ctx,
		`SELECT DISTINCT device_id FROM device_accounts WHERE profile_id IN (?`+strings.Repeat(",?", len(profileIDs)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- pairing

func (st *Store) CreatePairingCode(ctx context.Context, codeHash, userID string, now, expires int64) error {
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO pairing_codes(code_hash, created_by, created_at, expires_at) VALUES(?, ?, ?, ?)`,
		codeHash, userID, now, expires)
	return err
}

// PairingCodeUsable reports whether the code exists, is unused and has not
// expired. It does not use the code up.
func (st *Store) PairingCodeUsable(ctx context.Context, codeHash string, now int64) (bool, error) {
	var n int
	err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pairing_codes WHERE code_hash = ? AND used_at = 0 AND expires_at > ?`, codeHash, now).Scan(&n)
	return n > 0, err
}

// PairDevice consumes a pairing code (single use, unexpired) and creates the
// device in one transaction. It returns ErrNotFound for unknown, used or expired codes.
func (st *Store) PairDevice(ctx context.Context, codeHash string, d *Device, tokenHash string, now int64) error {
	return st.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE pairing_codes SET used_at = ? WHERE code_hash = ? AND used_at = 0 AND expires_at > ?`, now, codeHash, now)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO devices(id, token_hash, name, os, arch, hostname, agent_version, paired_at, last_seen)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			d.ID, tokenHash, d.Name, d.OS, d.Arch, d.Hostname, d.AgentVersion, now)
		return err
	})
}

func (st *Store) PurgePairingCodes(ctx context.Context, now int64) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM pairing_codes WHERE expires_at <= ? OR (used_at > 0 AND used_at <= ?)`, now-60_000, now-3_600_000)
	return err
}
