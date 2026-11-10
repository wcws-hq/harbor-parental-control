package server

import (
	"context"
	"net/http"
	"slices"
	"time"
)

// SettingsView is the REST shape of the settings. Email, Push and PublicURL
// are read-only. DefaultProfileID is the child new standard accounts are
// monitored as; null means automatic.
type SettingsView struct {
	Timezone         string         `json:"timezone"`
	InspectAllHTTPS  bool           `json:"inspectAllHttps"`
	Retention        Retention      `json:"retention"`
	Report           ReportSettings `json:"report"`
	DefaultProfileID *string        `json:"defaultProfileId"`
	Email            struct {
		Configured bool   `json:"configured"`
		From       string `json:"from"`
	} `json:"email"`
	Push struct {
		Configured    bool `json:"configured"`
		Subscriptions int  `json:"subscriptions"`
	} `json:"push"`
	PublicURL string `json:"publicUrl"`
	// KeywordPacks describes the built-in word lists: their version and when
	// they last changed (a new Harbor version with different words). Read-only.
	KeywordPacks struct {
		Version   int   `json:"version"`
		UpdatedAt int64 `json:"updatedAt"`
	} `json:"keywordPacks"`
}

func (s *Server) settingsView(ctx context.Context) (SettingsView, error) {
	g, err := s.store.General(ctx)
	if err != nil {
		return SettingsView{}, err
	}
	subs, err := s.store.PushSubs(ctx)
	if err != nil {
		return SettingsView{}, err
	}
	v := SettingsView{Timezone: g.Timezone, InspectAllHTTPS: g.InspectAllHTTPS, Retention: g.Retention, Report: g.Report, DefaultProfileID: g.DefaultProfileID, PublicURL: s.cfg.PublicURL}
	v.Email.Configured = s.mailConfigured
	if s.mailConfigured {
		v.Email.From = s.cfg.SESFrom
	}
	v.Push.Configured = s.vapidPublic != ""
	v.Push.Subscriptions = len(subs)
	rel, _, err := s.store.PackRelease(ctx)
	if err != nil {
		return SettingsView{}, err
	}
	v.KeywordPacks.Version, v.KeywordPacks.UpdatedAt = rel.Version, rel.UpdatedAt
	return v, nil
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request, _ User) error {
	v, err := s.settingsView(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request, _ User) error {
	var in SettingsView
	if err := decodeJSON(w, r, &in, maxBody); err != nil {
		return err
	}
	if _, err := time.LoadLocation(in.Timezone); err != nil || in.Timezone == "" || in.Timezone == "Local" {
		return errf(http.StatusBadRequest, "Pick a valid time zone, for example America/Toronto.")
	}
	if in.DefaultProfileID != nil && *in.DefaultProfileID == "" {
		in.DefaultProfileID = nil
	}
	if in.DefaultProfileID != nil {
		if _, err := s.store.Profile(r.Context(), *in.DefaultProfileID, s.now()); err != nil {
			return errf(http.StatusBadRequest, "That child does not exist.")
		}
	}
	if in.Retention.EventsDays < 1 || in.Retention.EventsDays > 3650 {
		return errf(http.StatusBadRequest, "Keep activity for 1 to 3650 days.")
	}
	if in.Report.DayOfWeek < 0 || in.Report.DayOfWeek > 6 || in.Report.Hour < 0 || in.Report.Hour > 23 {
		return errf(http.StatusBadRequest, "Pick a weekday and an hour for the weekly report.")
	}
	if len(in.Report.Recipients) > 10 {
		return errf(http.StatusBadRequest, "The weekly report can go to at most 10 addresses.")
	}
	recipients := make([]string, 0, len(in.Report.Recipients))
	for _, raw := range in.Report.Recipients {
		email, err := normalizeEmail(raw)
		if err != nil {
			return err
		}
		if !slices.Contains(recipients, email) {
			recipients = append(recipients, email)
		}
	}
	old, err := s.store.General(r.Context())
	if err != nil {
		return err
	}
	next := General{
		Timezone:         in.Timezone,
		InspectAllHTTPS:  in.InspectAllHTTPS,
		Retention:        in.Retention,
		Report:           ReportSettings{Enabled: in.Report.Enabled, DayOfWeek: in.Report.DayOfWeek, Hour: in.Report.Hour, Recipients: recipients},
		DefaultProfileID: in.DefaultProfileID,
	}
	if err := s.store.SetGeneral(r.Context(), next); err != nil {
		return err
	}
	if old.Timezone != next.Timezone || old.InspectAllHTTPS != next.InspectAllHTTPS {
		if err := s.policyChanged(r.Context(), policyScope{All: true}); err != nil {
			return err
		}
	}
	if !sameString(old.DefaultProfileID, next.DefaultProfileID) {
		if err := s.reconcileAccounts(r.Context()); err != nil {
			return err
		}
	}
	v, err := s.settingsView(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
