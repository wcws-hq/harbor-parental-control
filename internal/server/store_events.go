package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"harbor/internal/proto"
)

type eventRow struct {
	DeviceID  string
	EventID   string
	ProfileID string
	User      string
	TS        int64
	Kind      string
	Data      json.RawMessage
}

// rowQuerier is the part of *sql.DB and *sql.Tx that insertEvent uses.
type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func insertEvent(ctx context.Context, q rowQuerier, e eventRow) (seq int64, inserted bool, err error) {
	err = q.QueryRowContext(ctx,
		`INSERT INTO events(device_id, event_id, profile_id, user, ts, kind, data) VALUES(?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(device_id, event_id) DO NOTHING RETURNING seq`,
		e.DeviceID, e.EventID, e.ProfileID, e.User, e.TS, e.Kind, string(e.Data)).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return seq, true, nil
}

// InsertEvent stores one event. inserted is false when the (device, event id)
// pair already exists, which makes agent retries idempotent.
func (st *Store) InsertEvent(ctx context.Context, e eventRow) (seq int64, inserted bool, err error) {
	return insertEvent(ctx, st.db, e)
}

// InsertEvents stores a batch in one transaction: all of it or none. seqs has
// one entry per row, 0 for a row whose (device, event id) pair already exists.
func (st *Store) InsertEvents(ctx context.Context, rows []eventRow) (seqs []int64, err error) {
	seqs = make([]int64, len(rows))
	err = st.withTx(ctx, func(tx *sql.Tx) error {
		for i, e := range rows {
			seq, _, err := insertEvent(ctx, tx, e)
			if err != nil {
				return err
			}
			seqs[i] = seq
		}
		return nil
	})
	return seqs, err
}

// EventFilter selects events for the activity feed.
type EventFilter struct {
	Profile string
	Device  string
	Kinds   []string // never empty
	Q       string
	From    int64
	To      int64
	Limit   int
	Before  int64 // seq cursor, 0 = newest
}

const storedEventCols = `e.seq, e.device_id, d.name, e.profile_id, e.user, e.ts, e.kind, e.data`

func scanStoredEvent(sc rowScanner) (proto.StoredEvent, error) {
	var ev proto.StoredEvent
	var data string
	err := sc.Scan(&ev.Seq, &ev.DeviceID, &ev.DeviceName, &ev.ProfileID, &ev.User, &ev.TS, &ev.Kind, &data)
	ev.Data = json.RawMessage(data)
	return ev, err
}

func placeholders(n int) string {
	return "?" + strings.Repeat(",?", n-1)
}

// QueryEvents returns up to f.Limit events, newest first.
func (st *Store) QueryEvents(ctx context.Context, f EventFilter) ([]proto.StoredEvent, error) {
	var where []string
	var args []any
	if f.Profile != "" {
		where = append(where, "e.profile_id = ?")
		args = append(args, f.Profile)
	}
	if f.Device != "" {
		where = append(where, "e.device_id = ?")
		args = append(args, f.Device)
	}
	if len(f.Kinds) > 0 {
		where = append(where, "e.kind IN ("+placeholders(len(f.Kinds))+")")
		for _, k := range f.Kinds {
			args = append(args, k)
		}
	}
	if f.Q != "" {
		where = append(where, "instr(lower(e.data), lower(?)) > 0")
		args = append(args, f.Q)
	}
	if f.From > 0 {
		where = append(where, "e.ts >= ?")
		args = append(args, f.From)
	}
	if f.To > 0 {
		where = append(where, "e.ts <= ?")
		args = append(args, f.To)
	}
	if f.Before > 0 {
		where = append(where, "e.seq < ?")
		args = append(args, f.Before)
	}
	q := `SELECT ` + storedEventCols + ` FROM events e JOIN devices d ON d.id = e.device_id`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, " AND ")
	}
	q += ` ORDER BY e.seq DESC LIMIT ?`
	args = append(args, f.Limit)
	rows, err := st.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []proto.StoredEvent{}
	for rows.Next() {
		ev, err := scanStoredEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// ReportEvents returns every stored event of the given profiles in [from, to],
// except server-written request events (the report uses the requests table).
func (st *Store) ReportEvents(ctx context.Context, profileIDs []string, from, to int64) ([]proto.StoredEvent, error) {
	if len(profileIDs) == 0 {
		return []proto.StoredEvent{}, nil
	}
	args := []any{from, to, proto.KindRequest}
	for _, id := range profileIDs {
		args = append(args, id)
	}
	rows, err := st.db.QueryContext(ctx,
		`SELECT `+storedEventCols+` FROM events e JOIN devices d ON d.id = e.device_id
		 WHERE e.ts >= ? AND e.ts <= ? AND e.kind <> ? AND e.profile_id IN (`+placeholders(len(profileIDs))+`)
		 ORDER BY e.ts`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []proto.StoredEvent{}
	for rows.Next() {
		ev, err := scanStoredEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// LastUsageTS is the time of the newest usage event of a profile, 0 if none.
func (st *Store) LastUsageTS(ctx context.Context, profileID string) (int64, error) {
	var ts sql.NullInt64
	err := st.db.QueryRowContext(ctx,
		`SELECT MAX(ts) FROM events WHERE profile_id = ? AND kind = ?`, profileID, proto.KindUsage).Scan(&ts)
	return ts.Int64, err
}

// PurgeEvents deletes events older than eventsBefore (unix ms), in batches so
// the write lock is released often.
func (st *Store) PurgeEvents(ctx context.Context, eventsBefore int64) (int64, error) {
	var total int64
	for {
		res, err := st.db.ExecContext(ctx,
			`DELETE FROM events WHERE seq IN (
				SELECT seq FROM events WHERE ts < ? LIMIT 5000)`,
			eventsBefore)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
		if n < 5000 {
			return total, nil
		}
	}
}
