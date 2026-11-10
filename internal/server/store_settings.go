package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Retention is how long events are kept, in days.
type Retention struct {
	EventsDays int `json:"eventsDays"`
}

// ReportSettings configures the weekly emailed report.
type ReportSettings struct {
	Enabled    bool     `json:"enabled"`
	DayOfWeek  int      `json:"dayOfWeek"` // 0 = Sunday
	Hour       int      `json:"hour"`
	Recipients []string `json:"recipients"`
}

// General is the editable part of the settings, stored as one JSON value.
// DefaultProfileID is the child new standard accounts are monitored as; nil
// means automatic (the only child, when there is exactly one).
type General struct {
	Timezone         string         `json:"timezone"`
	InspectAllHTTPS  bool           `json:"inspectAllHttps"`
	Retention        Retention      `json:"retention"`
	Report           ReportSettings `json:"report"`
	DefaultProfileID *string        `json:"defaultProfileId"`
}

const (
	keyGeneral = "general"
	keyRev     = "policy_rev"
	keyVAPID   = "vapid"
)

type vapidKeys struct {
	Public  string `json:"public"`
	Private string `json:"private"`
}

// initSettings writes defaults for anything that does not exist yet.
func (st *Store) initSettings(ctx context.Context, tz string) error {
	def := General{
		Timezone:        tz,
		InspectAllHTTPS: true,
		Retention:       Retention{EventsDays: 90},
		Report:          ReportSettings{DayOfWeek: 0, Hour: 18, Recipients: []string{}},
	}
	b, _ := json.Marshal(def)
	if _, err := st.db.ExecContext(ctx, `INSERT OR IGNORE INTO settings(key, value) VALUES(?, ?)`, keyGeneral, string(b)); err != nil {
		return err
	}
	_, err := st.db.ExecContext(ctx, `INSERT OR IGNORE INTO settings(key, value) VALUES(?, '1')`, keyRev)
	return err
}

func (st *Store) General(ctx context.Context) (General, error) {
	var raw string
	if err := st.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, keyGeneral).Scan(&raw); err != nil {
		return General{}, err
	}
	var g General
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		return General{}, err
	}
	if g.Report.Recipients == nil {
		g.Report.Recipients = []string{}
	}
	return g, nil
}

func (st *Store) SetGeneral(ctx context.Context, g General) error {
	if g.Report.Recipients == nil {
		g.Report.Recipients = []string{}
	}
	b, err := json.Marshal(g)
	if err != nil {
		return err
	}
	_, err = st.db.ExecContext(ctx, `UPDATE settings SET value = ? WHERE key = ?`, string(b), keyGeneral)
	return err
}

// Rev is the global policy revision.
func (st *Store) Rev(ctx context.Context) (int64, error) {
	var rev int64
	err := st.db.QueryRowContext(ctx, `SELECT CAST(value AS INTEGER) FROM settings WHERE key = ?`, keyRev).Scan(&rev)
	return rev, err
}

// BumpRev increments the global policy revision and returns the new value.
func (st *Store) BumpRev(ctx context.Context) (int64, error) {
	var rev int64
	err := st.db.QueryRowContext(ctx,
		`UPDATE settings SET value = CAST(value AS INTEGER) + 1 WHERE key = ? RETURNING CAST(value AS INTEGER)`, keyRev).Scan(&rev)
	return rev, err
}

// VAPID returns the stored Web Push key pair, generating it once on first use.
func (st *Store) VAPID(ctx context.Context, generate func() (public, private string, err error)) (vapidKeys, error) {
	read := func() (vapidKeys, error) {
		var raw string
		if err := st.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, keyVAPID).Scan(&raw); err != nil {
			return vapidKeys{}, err
		}
		var k vapidKeys
		return k, json.Unmarshal([]byte(raw), &k)
	}
	k, err := read()
	if err == nil {
		return k, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return vapidKeys{}, err
	}
	pub, priv, err := generate()
	if err != nil {
		return vapidKeys{}, err
	}
	b, _ := json.Marshal(vapidKeys{Public: pub, Private: priv})
	if _, err := st.db.ExecContext(ctx, `INSERT OR IGNORE INTO settings(key, value) VALUES(?, ?)`, keyVAPID, string(b)); err != nil {
		return vapidKeys{}, err
	}
	return read()
}
