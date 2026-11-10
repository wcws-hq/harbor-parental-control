package server

import (
	"context"
	"database/sql"
	"errors"
)

// RequestRow is one request from a child: access to a site, or more computer time.
type RequestRow struct {
	ID          string `json:"id"`
	ProfileID   string `json:"profileId"`
	ProfileName string `json:"profileName"`
	DeviceID    string `json:"deviceId"`
	DeviceName  string `json:"deviceName"`
	Kind        string `json:"kind"` // site | time
	Host        string `json:"host"` // empty for time requests
	URL         string `json:"url"`
	Title       string `json:"title"`
	Note        string `json:"note"`
	Status      string `json:"status"` // pending | allowed | denied | expired
	Duration    string `json:"duration"`
	Minutes     int    `json:"minutes"` // time: asked while pending, granted once allowed; site: 0
	CreatedAt   int64  `json:"createdAt"`
	DecidedAt   int64  `json:"decidedAt"`
	DecidedBy   string `json:"decidedBy"`

	User string `json:"-"` // OS user that asked
}

const requestSelect = `SELECT r.id, r.profile_id, p.name, r.device_id, d.name, r.user, r.host, r.url, r.title, r.note,
	r.kind, r.status, r.duration, r.minutes, r.created_at, r.decided_at, r.decided_by
	FROM requests r JOIN profiles p ON p.id = r.profile_id JOIN devices d ON d.id = r.device_id`

func scanRequest(sc rowScanner) (*RequestRow, error) {
	var r RequestRow
	err := sc.Scan(&r.ID, &r.ProfileID, &r.ProfileName, &r.DeviceID, &r.DeviceName, &r.User, &r.Host, &r.URL, &r.Title,
		&r.Note, &r.Kind, &r.Status, &r.Duration, &r.Minutes, &r.CreatedAt, &r.DecidedAt, &r.DecidedBy)
	return &r, err
}

// CreateRequest stores a new pending request for an ask, or links the ask to
// an already pending request of the same kind for the same profile and host
// (time requests have no host) created at or after dedupeSince. created
// reports whether a new row was made. updated reports that a pending time
// request was raised to a larger number of minutes.
func (st *Store) CreateRequest(ctx context.Context, r *RequestRow, askID string, dedupeSince int64) (row *RequestRow, created, updated bool, err error) {
	err = st.withTx(ctx, func(tx *sql.Tx) error {
		var existing string
		var existingMinutes int
		qerr := tx.QueryRowContext(ctx,
			`SELECT id, minutes FROM requests WHERE profile_id = ? AND kind = ? AND host = ? AND status = 'pending' AND created_at >= ?
			 ORDER BY created_at DESC LIMIT 1`, r.ProfileID, r.Kind, r.Host, dedupeSince).Scan(&existing, &existingMinutes)
		switch {
		case qerr == nil:
			if r.Kind == "time" && r.Minutes > existingMinutes {
				if _, err := tx.ExecContext(ctx, `UPDATE requests SET minutes = ? WHERE id = ?`, r.Minutes, existing); err != nil {
					return err
				}
				updated = true
			}
			_, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO request_asks(device_id, ask_id, request_id) VALUES(?, ?, ?)`, r.DeviceID, askID, existing)
			if err != nil {
				return err
			}
			row, err = scanRequest(tx.QueryRowContext(ctx, requestSelect+` WHERE r.id = ?`, existing))
			return err
		case errors.Is(qerr, sql.ErrNoRows):
		default:
			return qerr
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO requests(id, profile_id, device_id, user, kind, host, url, title, note, minutes, status, created_at)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?)`,
			r.ID, r.ProfileID, r.DeviceID, r.User, r.Kind, r.Host, r.URL, r.Title, r.Note, r.Minutes, r.CreatedAt); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO request_asks(device_id, ask_id, request_id) VALUES(?, ?, ?)`, r.DeviceID, askID, r.ID); err != nil {
			return err
		}
		created = true
		var err error
		row, err = scanRequest(tx.QueryRowContext(ctx, requestSelect+` WHERE r.id = ?`, r.ID))
		return err
	})
	return
}

func (st *Store) Request(ctx context.Context, id string) (*RequestRow, error) {
	r, err := scanRequest(st.db.QueryRowContext(ctx, requestSelect+` WHERE r.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

// Requests lists requests newest first. pendingOnly restricts to status pending.
func (st *Store) Requests(ctx context.Context, pendingOnly bool, limit int) ([]*RequestRow, error) {
	q := requestSelect
	if pendingOnly {
		q += ` WHERE r.status = 'pending'`
	}
	q += ` ORDER BY r.created_at DESC, r.id LIMIT ?`
	rows, err := st.db.QueryContext(ctx, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*RequestRow{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DecideRequest records a decision on a request that is still pending and not
// older than notBefore. When grantUntil is set (allow), the grant for the
// request's profile and host is created or replaced in the same transaction.
// For a time request, minutes is the amount granted (0 when denied, which keeps the asked minutes); an allow
// adds it to the profile's bonus for bonusDate in the same transaction.
// It reports whether the request was changed.
func (st *Store) DecideRequest(ctx context.Context, id, status, duration, by string, minutes int, bonusDate string, now, notBefore int64, grantUntil *int64) (bool, error) {
	changed := false
	err := st.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE requests SET status = ?, duration = ?, minutes = CASE WHEN ? > 0 THEN ? ELSE minutes END,
			 decided_by = ?, decided_at = ?
			 WHERE id = ? AND status = 'pending' AND created_at >= ?`, status, duration, minutes, minutes, by, now, id, notBefore)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		changed = true
		if status == "allowed" && minutes > 0 {
			var profileID string
			if err := tx.QueryRowContext(ctx, `SELECT profile_id FROM requests WHERE id = ?`, id).Scan(&profileID); err != nil {
				return err
			}
			if err := addBonusTx(ctx, tx, profileID, bonusDate, minutes); err != nil {
				return err
			}
		}
		if grantUntil == nil {
			return nil
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO grants(profile_id, host, until, created_at)
			 SELECT profile_id, host, ?, ? FROM requests WHERE id = ?
			 ON CONFLICT(profile_id, host) DO UPDATE SET until = excluded.until, created_at = excluded.created_at`,
			*grantUntil, now, id)
		return err
	})
	return changed && err == nil, err
}

// ExpireRequests marks pending requests created before cutoff as expired and
// returns their ids.
func (st *Store) ExpireRequests(ctx context.Context, cutoff, now int64) ([]string, error) {
	var ids []string
	err := st.withTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM requests WHERE status = 'pending' AND created_at < ?`, cutoff)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		_, err = tx.ExecContext(ctx,
			`UPDATE requests SET status = 'expired', decided_at = ? WHERE status = 'pending' AND created_at < ?`, now, cutoff)
		return err
	})
	return ids, err
}

type askLink struct {
	DeviceID string
	AskID    string
}

// RequestAsks lists the agent asks that fed a request.
func (st *Store) RequestAsks(ctx context.Context, requestID string) ([]askLink, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT device_id, ask_id FROM request_asks WHERE request_id = ?`, requestID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []askLink
	for rows.Next() {
		var a askLink
		if err := rows.Scan(&a.DeviceID, &a.AskID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// RequestsInRange returns requests of the given profiles created in [from, to].
func (st *Store) RequestsInRange(ctx context.Context, profileIDs []string, from, to int64) ([]*RequestRow, error) {
	if len(profileIDs) == 0 {
		return []*RequestRow{}, nil
	}
	args := []any{from, to}
	for _, id := range profileIDs {
		args = append(args, id)
	}
	rows, err := st.db.QueryContext(ctx,
		requestSelect+` WHERE r.created_at >= ? AND r.created_at <= ? AND r.profile_id IN (`+placeholders(len(profileIDs))+`)
		 ORDER BY r.created_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*RequestRow{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (st *Store) PurgeRequests(ctx context.Context, before int64) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM requests WHERE status <> 'pending' AND created_at < ?`, before)
	return err
}
