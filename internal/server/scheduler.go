package server

import (
	"context"
	"time"
)

const (
	reportMaxAttempts = 3
	retentionHour     = 3 // local hour of the nightly cleanup
)

// startBackground launches the periodic jobs. They stop when the server context ends.
func (s *Server) startBackground() {
	s.spawn(s.maintenanceLoop)
	s.spawn(s.retentionLoop)
	s.spawn(s.presetLoop)
}

func (s *Server) maintenanceLoop() {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.maintain(s.ctx)
		}
	}
}

// maintain is the once-a-minute housekeeping: expire stale requests, drop
// expired sessions, grants, pairing codes, invitations and old audit entries,
// forget old throttle entries and ceremonies and send the weekly report when
// it is due.
func (s *Server) maintain(ctx context.Context) {
	now := s.now()
	s.expireRequests(ctx)
	if err := s.store.PurgeSessions(ctx, ms(now)); err != nil {
		s.log.Warn("purge sessions", "err", err)
	}
	if err := s.store.PurgeGrants(ctx, ms(now)); err != nil {
		s.log.Warn("purge grants", "err", err)
	}
	if err := s.store.PurgePairingCodes(ctx, ms(now)); err != nil {
		s.log.Warn("purge pairing codes", "err", err)
	}
	if err := s.store.PurgeInvites(ctx, ms(now)); err != nil {
		s.log.Warn("purge invites", "err", err)
	}
	if err := s.store.PurgeAudit(ctx, ms(now)); err != nil {
		s.log.Warn("purge audit", "err", err)
	}
	s.guard.sweep(ctx, now)
	s.pairThrottle.sweep(now)
	s.passkeyThrottle.sweep(now)
	s.ceremonyThrottle.sweep(now)
	s.inviteThrottle.sweep(now)
	s.identifyIPThrottle.sweep(now)
	s.identifyEmailThrottle.sweep(now)
	s.beginEmailThrottle.sweep(now)
	s.setupThrottle.sweep(now)
	s.ceremonies.sweep(now)
	s.reportTick(ctx, now)
}

// reportTick sends the weekly report once per period, at the configured
// weekday and hour in the household time zone. It covers the last seven
// calendar days including today. report_log makes it send at most once per
// day even across restarts and failed attempts are retried up to three times.
func (s *Server) reportTick(ctx context.Context, now time.Time) {
	loc, g, err := s.location(ctx)
	if err != nil {
		s.log.Warn("report schedule: settings", "err", err)
		return
	}
	if !g.Report.Enabled {
		return
	}
	local := now.In(loc)
	if int(local.Weekday()) != g.Report.DayOfWeek || local.Hour() != g.Report.Hour {
		return
	}
	period := local.Format("2006-01-02")
	claimed, err := s.store.ClaimReport(ctx, period, reportMaxAttempts)
	if err != nil {
		s.log.Warn("report schedule: claim", "err", err)
		return
	}
	if !claimed {
		return
	}
	from := time.Date(local.Year(), local.Month(), local.Day()-6, 0, 0, 0, 0, loc)
	sent, err := s.sendReport(ctx, "", ms(from), ms(now), s.cfg.PublicURL)
	if err != nil {
		s.log.Warn("weekly report not sent", "err", err)
		return
	}
	if err := s.store.MarkReportSent(ctx, period, sent, ms(now)); err != nil {
		s.log.Warn("report schedule: mark sent", "err", err)
	}
	s.log.Info("weekly report sent", "recipients", sent)
}

func (s *Server) retentionLoop() {
	for {
		if err := s.runRetention(s.ctx, s.now()); err != nil && s.ctx.Err() == nil {
			s.log.Warn("retention cleanup", "err", err)
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(s.untilNextRetention(s.now())):
		}
	}
}

// untilNextRetention is the time until 03:00 in the household time zone.
func (s *Server) untilNextRetention(now time.Time) time.Duration {
	loc := time.UTC
	if l, _, err := s.location(s.ctx); err == nil {
		loc = l
	}
	l := now.In(loc)
	next := time.Date(l.Year(), l.Month(), l.Day(), retentionHour, 0, 0, 0, loc)
	if !next.After(l) {
		next = time.Date(l.Year(), l.Month(), l.Day()+1, retentionHour, 0, 0, 0, loc)
	}
	return next.Sub(now)
}

// runRetention deletes events past their retention, plus old answered
// requests, report log rows and audit entries beyond the row cap.
func (s *Server) runRetention(ctx context.Context, now time.Time) error {
	g, err := s.store.General(ctx)
	if err != nil {
		return err
	}
	day := 24 * time.Hour
	eventsBefore := ms(now.Add(-time.Duration(g.Retention.EventsDays) * day))
	n, err := s.store.PurgeEvents(ctx, eventsBefore)
	if err != nil {
		return err
	}
	if err := s.store.PurgeRequests(ctx, eventsBefore); err != nil {
		return err
	}
	if err := s.store.PurgeReportLog(ctx, now.AddDate(-1, 0, 0).Format("2006-01-02")); err != nil {
		return err
	}
	trimmed, err := s.store.CapAudit(ctx, auditKeepRows)
	if err != nil {
		return err
	}
	if n > 0 || trimmed > 0 {
		s.log.Info("retention cleanup", "eventsDeleted", n, "auditDeleted", trimmed)
	}
	return nil
}
