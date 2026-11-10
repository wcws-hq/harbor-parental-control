package server

import (
	"context"
	"database/sql"
)

// backoffRow is the stored form of one sign-in failure counter.
type backoffRow struct {
	Key, Kind   string
	Fails       int
	LastFail    int64
	LockedUntil int64
	NotifiedAt  int64
}

// LoadBackoff returns the counters that are still locked or failed at or after since.
func (st *Store) LoadBackoff(ctx context.Context, since int64) ([]backoffRow, error) {
	rows, err := st.db.QueryContext(ctx,
		`SELECT key, kind, fails, last_fail, locked_until, notified_at FROM login_backoff
		 WHERE last_fail >= ? OR locked_until >= ?`, since, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []backoffRow
	for rows.Next() {
		var b backoffRow
		if err := rows.Scan(&b.Key, &b.Kind, &b.Fails, &b.LastFail, &b.LockedUntil, &b.NotifiedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// SaveBackoff writes the counters in one transaction.
func (st *Store) SaveBackoff(ctx context.Context, rows ...backoffRow) error {
	return st.withTx(ctx, func(tx *sql.Tx) error {
		for _, b := range rows {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO login_backoff(key, kind, fails, last_fail, locked_until, notified_at) VALUES(?, ?, ?, ?, ?, ?)
				 ON CONFLICT(key) DO UPDATE SET fails = excluded.fails, last_fail = excluded.last_fail,
				   locked_until = excluded.locked_until, notified_at = excluded.notified_at`,
				b.Key, b.Kind, b.Fails, b.LastFail, b.LockedUntil, b.NotifiedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteBackoff removes counters.
func (st *Store) DeleteBackoff(ctx context.Context, keys ...string) error {
	return st.withTx(ctx, func(tx *sql.Tx) error {
		for _, k := range keys {
			if _, err := tx.ExecContext(ctx, `DELETE FROM login_backoff WHERE key = ?`, k); err != nil {
				return err
			}
		}
		return nil
	})
}

// PurgeBackoff drops counters that neither failed nor were locked since before.
func (st *Store) PurgeBackoff(ctx context.Context, before int64) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM login_backoff WHERE last_fail < ? AND locked_until < ?`, before, before)
	return err
}
