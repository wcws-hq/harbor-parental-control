package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"harbor/internal/lists"
	"harbor/internal/proto"
)

// ProfileView is the REST shape of a child profile: proto.Profile plus the
// display color the phone app uses.
type ProfileView struct {
	proto.Profile
	Color string `json:"color"`
}

const profileCols = `id, name, color, mode, categories, ask_categories, blocked, allowed, ask,
	block_keywords, alert_keywords, keyword_packs, safe_search, schedule, locked, bonus_date, bonus_minutes`

func encodeList(l []string) string {
	if l == nil {
		return "[]"
	}
	b, _ := json.Marshal(l)
	return string(b)
}

func decodeList(s string) []string {
	out := []string{}
	if s != "" {
		_ = json.Unmarshal([]byte(s), &out)
	}
	if out == nil {
		return []string{}
	}
	return out
}

// allowedMode reports whether mode is a valid choice for the pack with that id.
func allowedMode(id, mode string) bool {
	pk, ok := lists.PackByID(id)
	return ok && pk.Allows(mode)
}

// decodePackModes reads the stored pack choices. Every pack gets a mode: one
// that is missing (the pack was added after the child was saved) takes the
// pack's default, and unknown ids or invalid modes are dropped.
func decodePackModes(s string) map[string]string {
	out := lists.DefaultModes()
	var stored map[string]string
	if s != "" {
		_ = json.Unmarshal([]byte(s), &stored)
	}
	for id, mode := range stored {
		if allowedMode(id, mode) {
			out[id] = mode
		}
	}
	return out
}

func encodePackModes(m map[string]string) string {
	norm := lists.DefaultModes()
	for id, mode := range m {
		if allowedMode(id, mode) {
			norm[id] = mode
		}
	}
	b, _ := json.Marshal(norm)
	return string(b)
}

// normalizeSchedule always returns exactly 7 day rules.
func normalizeSchedule(in []proto.DayRule) []proto.DayRule {
	out := make([]proto.DayRule, 7)
	if len(in) == 7 {
		copy(out, in)
	}
	return out
}

func scanProfile(sc rowScanner) (*ProfileView, error) {
	var p ProfileView
	var cats, askCats, blocked, allowed, ask, bk, ak, packs, sched string
	var safe, locked int
	if err := sc.Scan(&p.ID, &p.Name, &p.Color, &p.Mode, &cats, &askCats, &blocked, &allowed, &ask,
		&bk, &ak, &packs, &safe, &sched, &locked, &p.BonusDate, &p.BonusMinutes); err != nil {
		return nil, err
	}
	p.Categories = decodeList(cats)
	p.AskCategories = decodeList(askCats)
	p.Blocked = decodeList(blocked)
	p.Allowed = decodeList(allowed)
	p.Ask = decodeList(ask)
	p.BlockKeywords = decodeList(bk)
	p.AlertKeywords = decodeList(ak)
	p.KeywordPacks = decodePackModes(packs)
	p.SafeSearch = safe != 0
	p.Locked = locked != 0
	var rules []proto.DayRule
	if sched != "" {
		_ = json.Unmarshal([]byte(sched), &rules)
	}
	p.Schedule = normalizeSchedule(rules)
	p.Grants = []proto.Grant{}
	return &p, nil
}

// activeGrants loads unexpired grants for the given profiles (all if none given).
func (st *Store) activeGrants(ctx context.Context, now time.Time, ids ...string) (map[string][]proto.Grant, error) {
	q := `SELECT profile_id, host, until FROM grants WHERE (until = 0 OR until > ?)`
	args := []any{now.UnixMilli()}
	if len(ids) > 0 {
		q += ` AND profile_id IN (?` + strings.Repeat(",?", len(ids)-1) + `)`
		for _, id := range ids {
			args = append(args, id)
		}
	}
	q += ` ORDER BY host`
	rows, err := st.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]proto.Grant{}
	for rows.Next() {
		var pid string
		var g proto.Grant
		if err := rows.Scan(&pid, &g.Host, &g.Until); err != nil {
			return nil, err
		}
		out[pid] = append(out[pid], g)
	}
	return out, rows.Err()
}

// Profiles lists every child, oldest first, with active grants.
func (st *Store) Profiles(ctx context.Context, now time.Time) ([]*ProfileView, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT `+profileCols+` FROM profiles ORDER BY created_at, rowid`)
	if err != nil {
		return nil, err
	}
	var out []*ProfileView
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	grants, err := st.activeGrants(ctx, now)
	if err != nil {
		return nil, err
	}
	for _, p := range out {
		if g := grants[p.ID]; g != nil {
			p.Grants = g
		}
	}
	if out == nil {
		out = []*ProfileView{}
	}
	return out, nil
}

func (st *Store) Profile(ctx context.Context, id string, now time.Time) (*ProfileView, error) {
	p, err := scanProfile(st.db.QueryRowContext(ctx, `SELECT `+profileCols+` FROM profiles WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	grants, err := st.activeGrants(ctx, now, id)
	if err != nil {
		return nil, err
	}
	if g := grants[id]; g != nil {
		p.Grants = g
	}
	return p, nil
}

func (st *Store) InsertProfile(ctx context.Context, p *ProfileView, now int64) error {
	sched, _ := json.Marshal(normalizeSchedule(p.Schedule))
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO profiles(id, name, color, mode, categories, ask_categories, blocked, allowed, ask,
			block_keywords, alert_keywords, keyword_packs, safe_search, schedule, created_at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.Color, p.Mode, encodeList(p.Categories), encodeList(p.AskCategories),
		encodeList(p.Blocked), encodeList(p.Allowed), encodeList(p.Ask),
		encodeList(p.BlockKeywords), encodeList(p.AlertKeywords), encodePackModes(p.KeywordPacks),
		boolInt(p.SafeSearch), string(sched), now)
	return err
}

// UpdateProfile writes the editable fields. Lock, bonus and grants are untouched.
func (st *Store) UpdateProfile(ctx context.Context, p *ProfileView) error {
	sched, _ := json.Marshal(normalizeSchedule(p.Schedule))
	res, err := st.db.ExecContext(ctx,
		`UPDATE profiles SET name = ?, color = ?, mode = ?, categories = ?, ask_categories = ?, blocked = ?,
			allowed = ?, ask = ?, block_keywords = ?, alert_keywords = ?, keyword_packs = ?, safe_search = ?, schedule = ?
		 WHERE id = ?`,
		p.Name, p.Color, p.Mode, encodeList(p.Categories), encodeList(p.AskCategories),
		encodeList(p.Blocked), encodeList(p.Allowed), encodeList(p.Ask),
		encodeList(p.BlockKeywords), encodeList(p.AlertKeywords), encodePackModes(p.KeywordPacks),
		boolInt(p.SafeSearch), string(sched), p.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (st *Store) DeleteProfile(ctx context.Context, id string) error {
	res, err := st.db.ExecContext(ctx, `DELETE FROM profiles WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (st *Store) SetLocked(ctx context.Context, id string, locked bool) error {
	res, err := st.db.ExecContext(ctx, `UPDATE profiles SET locked = ? WHERE id = ?`, boolInt(locked), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AddBonus adds minutes to today's bonus. A bonus left over from another day is
// discarded first. The result never goes below zero.
func (st *Store) AddBonus(ctx context.Context, id, today string, minutes int) error {
	return st.withTx(ctx, func(tx *sql.Tx) error { return addBonusTx(ctx, tx, id, today, minutes) })
}

func addBonusTx(ctx context.Context, tx *sql.Tx, id, today string, minutes int) error {
	var date string
	var cur int
	err := tx.QueryRowContext(ctx, `SELECT bonus_date, bonus_minutes FROM profiles WHERE id = ?`, id).Scan(&date, &cur)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if date != today {
		cur = 0
	}
	cur = max(0, cur+minutes)
	_, err = tx.ExecContext(ctx, `UPDATE profiles SET bonus_date = ?, bonus_minutes = ? WHERE id = ?`, today, cur, id)
	return err
}

// UpsertGrant creates or replaces the grant for a host.
func (st *Store) UpsertGrant(ctx context.Context, profileID, host string, until, now int64) error {
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO grants(profile_id, host, until, created_at) VALUES(?, ?, ?, ?)
		 ON CONFLICT(profile_id, host) DO UPDATE SET until = excluded.until, created_at = excluded.created_at`,
		profileID, host, until, now)
	return err
}

func (st *Store) DeleteGrant(ctx context.Context, profileID, host string) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM grants WHERE profile_id = ? AND host = ?`, profileID, host)
	return err
}

func (st *Store) PurgeGrants(ctx context.Context, now int64) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM grants WHERE until > 0 AND until <= ?`, now)
	return err
}
