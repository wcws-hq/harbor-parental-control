package server

import (
	"context"
	"fmt"
	"strings"

	"harbor/internal/policy"
	"harbor/internal/proto"
)

// statsScope is the part of a WHERE clause that limits stats queries to one
// child, or to every monitored child when profile is empty.
func statsScope(profile string, col string) (string, []any) {
	if profile != "" {
		return col + " = ?", []any{profile}
	}
	return col + " <> ''", nil
}

// EventsPerMinute counts activity events (everything the feed shows by
// default, so no usage ticks) per minute in [from, to). The result maps a
// minute number (unix ms / 60000) to its count; empty minutes are absent.
func (st *Store) EventsPerMinute(ctx context.Context, profile string, from, to int64) (map[int64]int, error) {
	scope, args := statsScope(profile, "profile_id")
	kinds := defaultKinds()
	q := `SELECT ts / 60000, COUNT(*) FROM events
	      WHERE ts >= ? AND ts < ? AND kind IN (` + placeholders(len(kinds)) + `) AND ` + scope + `
	      GROUP BY ts / 60000`
	qargs := []any{from, to}
	for _, k := range kinds {
		qargs = append(qargs, k)
	}
	rows, err := st.db.QueryContext(ctx, q, append(qargs, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var minute int64
		var n int
		if err := rows.Scan(&minute, &n); err != nil {
			return nil, err
		}
		out[minute] = n
	}
	return out, rows.Err()
}

// UsageByDay sums active seconds per child and day. bounds are the ascending
// start times (unix ms) of consecutive days; the result is indexed
// [day][profile id]. Events before bounds[0] or at or after end are ignored.
func (st *Store) UsageByDay(ctx context.Context, profile string, bounds []int64, end int64) ([]map[string]int, error) {
	n := len(bounds)
	out := make([]map[string]int, n)
	for i := range out {
		out[i] = map[string]int{}
	}
	if n == 0 {
		return out, nil
	}
	// Day boundaries differ in length across daylight-saving changes, so the
	// day number is chosen by comparing against the real boundaries.
	var cases strings.Builder
	var args []any
	cases.WriteString("CASE")
	for i := n - 1; i >= 1; i-- {
		fmt.Fprintf(&cases, " WHEN ts >= ? THEN %d", i)
		args = append(args, bounds[i])
	}
	cases.WriteString(" ELSE 0 END")
	scope, sargs := statsScope(profile, "profile_id")
	q := `SELECT profile_id, ` + cases.String() + ` AS day, SUM(COALESCE(json_extract(data, '$.seconds'), 0)) FROM events
	      WHERE kind = ? AND ts >= ? AND ts < ? AND ` + scope + ` GROUP BY profile_id, day`
	args = append(args, proto.KindUsage, bounds[0], end)
	rows, err := st.db.QueryContext(ctx, q, append(args, sargs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var day, sec int
		if err := rows.Scan(&id, &day, &sec); err != nil {
			return nil, err
		}
		if sec > 0 {
			out[day][id] = sec
		}
	}
	return out, rows.Err()
}

// KindCounts counts events per kind in [from, to) for the given kinds.
func (st *Store) KindCounts(ctx context.Context, profile string, kinds []string, from, to int64) (map[string]int, error) {
	scope, sargs := statsScope(profile, "profile_id")
	args := []any{from, to}
	for _, k := range kinds {
		args = append(args, k)
	}
	rows, err := st.db.QueryContext(ctx,
		`SELECT kind, COUNT(*) FROM events WHERE ts >= ? AND ts < ? AND kind IN (`+placeholders(len(kinds))+`) AND `+scope+` GROUP BY kind`,
		append(args, sargs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			return nil, err
		}
		out[kind] = n
	}
	return out, rows.Err()
}

// RequestCount counts permission requests created in [from, to).
func (st *Store) RequestCount(ctx context.Context, profile string, from, to int64) (int, error) {
	scope, sargs := statsScope(profile, "profile_id")
	var n int
	err := st.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM requests WHERE created_at >= ? AND created_at < ? AND `+scope,
		append([]any{from, to}, sargs...)...).Scan(&n)
	return n, err
}

// SiteVisits counts page visits per host in [from, to). A page view that the
// proxy logged for a blocked attempt is not a visit, so each block cancels one
// web event of the same host (the report pairs them by time; per day the
// count is close enough for a ranking).
func (st *Store) SiteVisits(ctx context.Context, profile string, from, to int64) (map[string]int, error) {
	scope, sargs := statsScope(profile, "profile_id")
	visits := map[string]int{}
	for _, c := range []struct {
		kind string
		sign int
	}{{proto.KindWeb, 1}, {proto.KindBlock, -1}} {
		rows, err := st.db.QueryContext(ctx,
			`SELECT lower(COALESCE(json_extract(data, '$.host'), '')), COUNT(*) FROM events
			 WHERE kind = ? AND ts >= ? AND ts < ? AND `+scope+` GROUP BY 1`,
			append([]any{c.kind, from, to}, sargs...)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var host string
			var n int
			if err := rows.Scan(&host, &n); err != nil {
				rows.Close()
				return nil, err
			}
			if host = policy.Normalize(host); host != "" {
				visits[host] += c.sign * n
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return visits, nil
}

// AppSeconds sums foreground seconds per application in [from, to).
func (st *Store) AppSeconds(ctx context.Context, profile string, from, to int64) (map[string]appTotal, error) {
	scope, sargs := statsScope(profile, "profile_id")
	rows, err := st.db.QueryContext(ctx,
		`SELECT lower(trim(COALESCE(json_extract(data, '$.app'), ''))), MAX(trim(json_extract(data, '$.app'))),
		        SUM(COALESCE(json_extract(data, '$.seconds'), 0)) FROM events
		 WHERE kind = ? AND ts >= ? AND ts < ? AND `+scope+` GROUP BY 1`,
		append([]any{proto.KindApp, from, to}, sargs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]appTotal{}
	for rows.Next() {
		var key string
		var name *string
		var sec int
		if err := rows.Scan(&key, &name, &sec); err != nil {
			return nil, err
		}
		if key != "" && name != nil && sec > 0 {
			out[key] = appTotal{Name: *name, Seconds: sec}
		}
	}
	return out, rows.Err()
}

type appTotal struct {
	Name    string
	Seconds int
}
