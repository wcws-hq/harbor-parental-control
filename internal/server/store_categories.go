package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// importedCategory is the imported part of a block-list category.
type importedCategory struct {
	Domains    []string
	Count      int
	ImportedAt int64
	Source     string
}

// ImportedCategory returns one imported category, ok false when none exists.
func (st *Store) ImportedCategory(ctx context.Context, name string) (c importedCategory, ok bool, err error) {
	var blob []byte
	err = st.db.QueryRowContext(ctx, `SELECT domains, count, imported_at, source_url FROM categories WHERE name = ?`, name).
		Scan(&blob, &c.Count, &c.ImportedAt, &c.Source)
	if errors.Is(err, sql.ErrNoRows) {
		return importedCategory{}, false, nil
	}
	if err != nil {
		return importedCategory{}, false, err
	}
	c.Domains = splitDomains(blob)
	return c, true, nil
}

func (st *Store) SaveImportedCategory(ctx context.Context, name string, domains []string, source string, now int64) error {
	_, err := st.db.ExecContext(ctx,
		`INSERT INTO categories(name, domains, count, imported_at, source_url) VALUES(?, ?, ?, ?, ?)
		 ON CONFLICT(name) DO UPDATE SET domains = excluded.domains, count = excluded.count,
			imported_at = excluded.imported_at, source_url = excluded.source_url`,
		name, []byte(strings.Join(domains, "\n")), len(domains), now, source)
	return err
}

func (st *Store) ResetImportedCategory(ctx context.Context, name string) error {
	_, err := st.db.ExecContext(ctx, `DELETE FROM categories WHERE name = ?`, name)
	return err
}

func splitDomains(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	return strings.Split(string(b), "\n")
}
