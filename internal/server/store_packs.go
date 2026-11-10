package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// packEdit is what the parent changed in one pack for the whole household.
type packEdit struct {
	Added   []string
	Removed []string
}

func (e packEdit) empty() bool { return len(e.Added) == 0 && len(e.Removed) == 0 }

// PackEdits returns the edits of every edited pack.
func (st *Store) PackEdits(ctx context.Context) (map[string]packEdit, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT pack_id, added, removed FROM keyword_pack_edits`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]packEdit{}
	for rows.Next() {
		var id, added, removed string
		if err := rows.Scan(&id, &added, &removed); err != nil {
			return nil, err
		}
		out[id] = packEdit{Added: decodeList(added), Removed: decodeList(removed)}
	}
	return out, rows.Err()
}

// SetPackEdit stores the edit of a pack. An empty edit removes the row, so a
// pack without changes has none.
func (st *Store) SetPackEdit(ctx context.Context, id string, e packEdit, now int64) error {
	if e.empty() {
		_, err := st.db.ExecContext(ctx, `DELETE FROM keyword_pack_edits WHERE pack_id = ?`, id)
		return err
	}
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO keyword_pack_edits(pack_id, added, removed, updated_at) VALUES(?, ?, ?, ?)
		 ON CONFLICT(pack_id) DO UPDATE SET added = excluded.added, removed = excluded.removed, updated_at = excluded.updated_at`,
		id, encodeList(e.Added), encodeList(e.Removed), now)
	return err
}

// packRelease remembers which built-in word lists this database last saw, to notice
// when a new Harbor version ships different ones.
type packRelease struct {
	Version   int    `json:"version"`
	Digest    string `json:"digest"`
	UpdatedAt int64  `json:"updatedAt"` // unix ms of the last change to the built-in lists
}

const keyPackRelease = "keyword_pack_release"

// PackRelease returns the remembered state, and false when there is none yet.
func (st *Store) PackRelease(ctx context.Context) (packRelease, bool, error) {
	var raw string
	err := st.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, keyPackRelease).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return packRelease{}, false, nil
	}
	if err != nil {
		return packRelease{}, false, err
	}
	var s packRelease
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return packRelease{}, false, err
	}
	return s, true, nil
}

func (st *Store) SetPackRelease(ctx context.Context, s packRelease) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = st.db.ExecContext(ctx,
		`INSERT INTO settings(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		keyPackRelease, string(b))
	return err
}
