package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// presetState is what Harbor remembers about the automatic import of a category.
type presetState struct {
	OptedOut    bool   // the parent reset the category on purpose
	Source      string // source_url written by the last automatic import
	ContentHash string // hash of the domains written by it
	LastOKAt    int64
	LastError   string
}

// errSuperseded means the parent changed the category while a download was in
// flight, so the automatic import must not write.
var errSuperseded = errors.New("category was changed by the parent")

// PresetStates returns the automatic import state per category name.
func (st *Store) PresetStates(ctx context.Context) (map[string]presetState, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT name, opted_out, source, content_hash, last_ok_at, last_error FROM preset_state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]presetState{}
	for rows.Next() {
		var name string
		var s presetState
		var opted int
		if err := rows.Scan(&name, &opted, &s.Source, &s.ContentHash, &s.LastOKAt, &s.LastError); err != nil {
			return nil, err
		}
		s.OptedOut = opted != 0
		out[name] = s
	}
	return out, rows.Err()
}

// PresetState returns one category's automatic import state, zero when none.
func (st *Store) PresetState(ctx context.Context, name string) (presetState, error) {
	var s presetState
	var opted int
	err := st.db.QueryRowContext(ctx,
		`SELECT opted_out, source, content_hash, last_ok_at, last_error FROM preset_state WHERE name = ?`, name).
		Scan(&opted, &s.Source, &s.ContentHash, &s.LastOKAt, &s.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return presetState{}, nil
	}
	s.OptedOut = opted != 0
	return s, err
}

// ImportedSource returns the source URL of a category's imported part and
// whether one exists, without loading the domains.
func (st *Store) ImportedSource(ctx context.Context, name string) (source string, ok bool, err error) {
	err = st.db.QueryRowContext(ctx, `SELECT source_url FROM categories WHERE name = ?`, name).Scan(&source)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return source, err == nil, err
}

// ImportedAt returns when a category's imported part was stored and whether one
// exists, without loading the domains.
func (st *Store) ImportedAt(ctx context.Context, name string) (at int64, ok bool, err error) {
	err = st.db.QueryRowContext(ctx, `SELECT imported_at FROM categories WHERE name = ?`, name).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return at, err == nil, err
}

// RecordPresetFailure remembers why the last automatic import failed.
func (st *Store) RecordPresetFailure(ctx context.Context, name, msg string) error {
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO preset_state(name, last_error) VALUES(?, ?)
		 ON CONFLICT(name) DO UPDATE SET last_error = excluded.last_error`, name, msg)
	return err
}

// MarkPresetCurrent records a successful check that found the content unchanged.
func (st *Store) MarkPresetCurrent(ctx context.Context, name string, now int64) error {
	_, err := st.db.ExecContext(ctx, `UPDATE preset_state SET last_ok_at = ?, last_error = '' WHERE name = ?`, now, name)
	return err
}

// OptOutPreset stops automatic imports for a category: the parent reset it.
func (st *Store) OptOutPreset(ctx context.Context, name string) error {
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO preset_state(name, opted_out) VALUES(?, 1)
		 ON CONFLICT(name) DO UPDATE SET opted_out = 1, last_error = ''`, name)
	return err
}

// ClearPresetError drops a stale automatic import error, used when the parent
// imports a list by hand.
func (st *Store) ClearPresetError(ctx context.Context, name string) error {
	_, err := st.db.ExecContext(ctx, `UPDATE preset_state SET last_error = '' WHERE name = ?`, name)
	return err
}

// SaveAutoImport writes an automatically downloaded category together with its
// state. It re-checks inside the transaction that the parent has not reset the
// category or imported another list meanwhile, and returns errSuperseded if so.
func (st *Store) SaveAutoImport(ctx context.Context, name string, domains []string, source, hash string, now int64) error {
	blob := []byte(strings.Join(domains, "\n"))
	return st.withTx(ctx, func(tx *sql.Tx) error {
		var s presetState
		var opted int
		err := tx.QueryRowContext(ctx, `SELECT opted_out, source FROM preset_state WHERE name = ?`, name).Scan(&opted, &s.Source)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var current string
		err = tx.QueryRowContext(ctx, `SELECT source_url FROM categories WHERE name = ?`, name).Scan(&current)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if opted != 0 || (exists && current != s.Source) {
			return errSuperseded
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO categories(name, domains, count, imported_at, source_url) VALUES(?, ?, ?, ?, ?)
			 ON CONFLICT(name) DO UPDATE SET domains = excluded.domains, count = excluded.count,
				imported_at = excluded.imported_at, source_url = excluded.source_url`,
			name, blob, len(domains), now, source); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO preset_state(name, source, content_hash, last_ok_at, last_error) VALUES(?, ?, ?, ?, '')
			 ON CONFLICT(name) DO UPDATE SET source = excluded.source, content_hash = excluded.content_hash,
				last_ok_at = excluded.last_ok_at, last_error = ''`, name, source, hash, now)
		return err
	})
}
