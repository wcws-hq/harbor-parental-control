package server

import (
	"context"
	"database/sql"
	"errors"
)

// ClaimReport reserves one sending attempt for a period. It returns false when
// the period was already sent or the attempt budget is used up.
func (st *Store) ClaimReport(ctx context.Context, period string, maxAttempts int) (bool, error) {
	var attempts int
	err := st.db.QueryRowContext(ctx,
		`INSERT INTO report_log(period, attempts) VALUES(?, 1)
		 ON CONFLICT(period) DO UPDATE SET attempts = attempts + 1 WHERE sent = 0 AND attempts < ?
		 RETURNING attempts`, period, maxAttempts).Scan(&attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (st *Store) MarkReportSent(ctx context.Context, period string, sent int, now int64) error {
	_, err := st.db.ExecContext(ctx, `UPDATE report_log SET sent = ?, sent_at = ? WHERE period = ?`, sent, now, period)
	return err
}

func (st *Store) PurgeReportLog(ctx context.Context, keepFrom string) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM report_log WHERE period < ?`, keepFrom)
	return err
}
