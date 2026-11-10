package server

import (
	"context"
	"net/http"
	"time"

	"harbor/internal/policy"
	"harbor/internal/proto"
)

// idleAfterSec is how long without input before a child counts as idle.
const idleAfterSec = 120

type overviewProfile struct {
	Profile      *ProfileView      `json:"profile"`
	Status       string            `json:"status"`
	LockReason   string            `json:"lockReason"`
	UsedTodaySec int               `json:"usedTodaySec"`
	LimitSec     *int              `json:"limitSec"`
	SecondsLeft  *int              `json:"secondsLeft"`
	DeviceID     *string           `json:"deviceId"`
	DeviceName   *string           `json:"deviceName"`
	Foreground   *proto.Foreground `json:"foreground,omitempty"`
	Site         *proto.SiteInfo   `json:"site,omitempty"`
	LastActiveTS int64             `json:"lastActiveTs"`
}

type unassignedAccount struct {
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName"`
	User       string `json:"user"`
}

type overviewResponse struct {
	Profiles   []overviewProfile   `json:"profiles"`
	Devices    []DeviceLive        `json:"devices"`
	Pending    []*RequestRow       `json:"pending"`
	Unassigned []unassignedAccount `json:"unassigned"`
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request, _ User) error {
	ov, err := s.buildOverview(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, ov)
	return nil
}

func (s *Server) buildOverview(ctx context.Context) (*overviewResponse, error) {
	now := s.now()
	loc, _, err := s.location(ctx)
	if err != nil {
		return nil, err
	}
	profiles, err := s.store.Profiles(ctx, now)
	if err != nil {
		return nil, err
	}
	devices, err := s.store.Devices(ctx)
	if err != nil {
		return nil, err
	}
	pending, err := s.store.Requests(ctx, true, 200)
	if err != nil {
		return nil, err
	}
	ov := &overviewResponse{
		Profiles:   make([]overviewProfile, 0, len(profiles)),
		Devices:    make([]DeviceLive, 0, len(devices)),
		Pending:    pending,
		Unassigned: []unassignedAccount{},
	}
	for _, d := range devices {
		ov.Devices = append(ov.Devices, s.live(d))
		for _, a := range d.Accounts {
			if a.ProfileID == nil && !a.Parent {
				ov.Unassigned = append(ov.Unassigned, unassignedAccount{DeviceID: d.ID, DeviceName: d.Name, User: a.User})
			}
		}
	}
	for _, p := range profiles {
		op, err := s.profileOverview(ctx, p, devices, now.In(loc))
		if err != nil {
			return nil, err
		}
		ov.Profiles = append(ov.Profiles, op)
	}
	return ov, nil
}

func (s *Server) profileOverview(ctx context.Context, p *ProfileView, devices []*Device, now time.Time) (overviewProfile, error) {
	op := overviewProfile{Profile: p, Status: "offline"}
	var best *Device // online device where the child is the console user
	locked := false
	for _, d := range devices {
		users := map[string]bool{}
		for _, a := range d.Accounts {
			if a.ProfileID != nil && *a.ProfileID == p.ID {
				users[a.User] = true
			}
		}
		if len(users) == 0 || d.State == nil {
			continue
		}
		if sameDay(time.UnixMilli(d.State.TS).In(now.Location()), now) {
			for u := range users {
				op.UsedTodaySec += d.State.UsedTodaySec[u]
			}
		}
		if !s.hub.online(d.ID) {
			continue
		}
		if users[d.State.ActiveUser] {
			if best == nil || d.State.IdleSec < best.State.IdleSec {
				best = d
			}
			continue
		}
		for _, sess := range d.State.Sessions {
			if users[sess.User] && sess.State == "locked" {
				locked = true
			}
		}
	}

	if best != nil {
		st := best.State
		id, name := best.ID, best.Name
		op.DeviceID, op.DeviceName = &id, &name
		op.Foreground, op.Site = st.Foreground, st.Site
		switch {
		case st.Locked:
			op.Status, op.LockReason = "locked", st.LockReason
		case st.IdleSec >= idleAfterSec:
			op.Status = "idle"
		default:
			op.Status = "active"
			op.LastActiveTS = st.TS
		}
	} else if locked {
		op.Status = "locked"
	}

	rule := p.Schedule[int(now.Weekday())]
	if rule.LimitMin > 0 {
		limit := rule.LimitMin
		if p.BonusDate == now.Format("2006-01-02") {
			limit += p.BonusMinutes
		}
		sec := limit * 60
		op.LimitSec = &sec
	}
	sched := policy.EvaluateSchedule(&p.Profile, now, op.UsedTodaySec)
	switch {
	case !sched.Allowed:
		zero := 0
		op.SecondsLeft = &zero
	case sched.SecondsLeft >= 0:
		left := sched.SecondsLeft
		op.SecondsLeft = &left
	}

	if op.LastActiveTS == 0 {
		ts, err := s.store.LastUsageTS(ctx, p.ID)
		if err != nil {
			return op, err
		}
		op.LastActiveTS = ts
	}
	return op, nil
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}
