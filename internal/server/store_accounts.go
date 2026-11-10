package server

import (
	"context"
	"database/sql"
	"errors"
)

// accountSeen is what is known about one OS account on a device. Admin is nil
// when the report does not say (events, usage), so the rule leaves it alone.
type accountSeen struct {
	User  string
	Admin *bool
}

// accountRow is the part of a device_accounts row the household rule works on.
type accountRow struct {
	profile string // "" while not mapped to a child
	parent  bool
	admin   sql.NullBool // not Valid until the agent reported it
	manual  bool
}

// applyRule returns the row after the household rule: an administrator is a
// parent, a standard account is monitored as the default child (def, "" when
// there is none). It never takes away a child a standard account already has,
// never touches a parent's own decision, and waits until the agent has said
// whether the account is an administrator.
func applyRule(row accountRow, def string) accountRow {
	if row.manual || !row.admin.Valid {
		return row
	}
	if row.admin.Bool {
		row.profile, row.parent = "", true
		return row
	}
	row.parent = false
	if row.profile == "" {
		row.profile = def
	}
	return row
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullBool(b sql.NullBool) any {
	if !b.Valid {
		return nil
	}
	return boolInt(b.Bool)
}

// syncResult tells the caller what a SyncAccounts call changed.
type syncResult struct {
	Changed bool // an account was added or changed: phones should refresh the device
	Mapped  bool // a child mapping changed: the device needs a new policy
}

// SyncAccounts records the accounts a device reported and applies the household
// rule to every account it has not been decided on by a parent: a new account is
// created already mapped, and an account whose administrator status changed
// follows it.
func (st *Store) SyncAccounts(ctx context.Context, deviceID string, seen []accountSeen, now int64) (syncResult, error) {
	var res syncResult
	if len(seen) == 0 {
		return res, nil
	}
	def, err := st.DefaultProfile(ctx)
	if err != nil {
		return res, err
	}
	err = st.withTx(ctx, func(tx *sql.Tx) error {
		for _, a := range seen {
			if a.User == "" {
				continue
			}
			var cur accountRow
			var pid sql.NullString
			var parent, manual int
			exists := true
			err := tx.QueryRowContext(ctx,
				`SELECT profile_id, is_parent, admin, manual FROM device_accounts WHERE device_id = ? AND os_user = ?`,
				deviceID, a.User).Scan(&pid, &parent, &cur.admin, &manual)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				exists = false
			case err != nil:
				return err
			}
			cur.profile, cur.parent, cur.manual = pid.String, parent != 0, manual != 0

			next := cur
			if a.Admin != nil {
				next.admin = sql.NullBool{Bool: *a.Admin, Valid: true}
			}
			next = applyRule(next, def)
			if exists && next == cur {
				continue
			}
			if exists {
				_, err = tx.ExecContext(ctx,
					`UPDATE device_accounts SET profile_id = ?, is_parent = ?, admin = ? WHERE device_id = ? AND os_user = ?`,
					nullString(next.profile), boolInt(next.parent), nullBool(next.admin), deviceID, a.User)
			} else {
				_, err = tx.ExecContext(ctx,
					`INSERT INTO device_accounts(device_id, os_user, profile_id, is_parent, admin, manual, first_seen) VALUES(?, ?, ?, ?, ?, 0, ?)`,
					deviceID, a.User, nullString(next.profile), boolInt(next.parent), nullBool(next.admin), now)
			}
			if err != nil {
				return err
			}
			res.Changed = true
			res.Mapped = res.Mapped || next.profile != cur.profile
		}
		return nil
	})
	return res, err
}

// DefaultProfile is the child new standard accounts are monitored as: the one
// chosen in the settings, or the only child when there is exactly one. It is ""
// when there is no such child.
func (st *Store) DefaultProfile(ctx context.Context) (string, error) {
	g, err := st.General(ctx)
	if err != nil {
		return "", err
	}
	if g.DefaultProfileID != nil {
		var n int
		if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profiles WHERE id = ?`, *g.DefaultProfileID).Scan(&n); err != nil {
			return "", err
		}
		if n > 0 {
			return *g.DefaultProfileID, nil
		}
	}
	rows, err := st.db.QueryContext(ctx, `SELECT id FROM profiles ORDER BY created_at, id LIMIT 2`)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(ids) == 1 {
		return ids[0], nil
	}
	return "", nil
}

// AssignUnassigned maps the standard accounts that no child is assigned to and
// that no parent has decided on to the default child. It returns the ids of the
// devices that changed.
func (st *Store) AssignUnassigned(ctx context.Context) ([]string, error) {
	def, err := st.DefaultProfile(ctx)
	if err != nil || def == "" {
		return nil, err
	}
	rows, err := st.db.QueryContext(ctx,
		`UPDATE device_accounts SET profile_id = ? WHERE manual = 0 AND admin = 0 AND is_parent = 0 AND profile_id IS NULL RETURNING device_id`, def)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	seen := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, rows.Err()
}
