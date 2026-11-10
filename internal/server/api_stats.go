package server

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"time"

	"harbor/internal/proto"
)

const (
	defaultStatsDays = 7
	maxStatsDays     = 31
	statsMinutes     = 60
	statsTopN        = 5
)

type minutePoint struct {
	T     int64 `json:"t"` // start of the minute, unix ms
	Count int   `json:"count"`
}

type dayProfileUsage struct {
	ProfileID string `json:"profileId"`
	ActiveSec int    `json:"activeSec"`
}

type dayUsage struct {
	Date     string            `json:"date"` // YYYY-MM-DD in the settings time zone
	Profiles []dayProfileUsage `json:"profiles"`
}

type topSite struct {
	Host   string `json:"host"`
	Visits int    `json:"visits"`
}

type topApp struct {
	App     string `json:"app"`
	Seconds int    `json:"seconds"`
}

type dayCounters struct {
	Blocks   int `json:"blocks"`
	Searches int `json:"searches"`
	Alerts   int `json:"alerts"`
	Requests int `json:"requests"`
}

type todayStats struct {
	TopSites []topSite `json:"topSites"`
	TopApps  []topApp  `json:"topApps"`
	dayCounters
}

type statsResponse struct {
	TZ        string        `json:"tz"`
	Generated int64         `json:"generated"`
	PerMinute []minutePoint `json:"perMinute"`
	Days      []dayUsage    `json:"days"`
	Today     todayStats    `json:"today"`
	Yesterday dayCounters   `json:"yesterday"`
}

// handleStats implements GET /api/stats?profile=&days=7.
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request, _ User) error {
	profile := r.URL.Query().Get("profile")
	days, err := queryInt(r, "days", defaultStatsDays, 1, maxStatsDays)
	if err != nil {
		return err
	}
	loc, _, err := s.location(r.Context())
	if err != nil {
		return err
	}
	now := s.now()
	profiles, err := s.store.Profiles(r.Context(), now)
	if err != nil {
		return err
	}
	var ids []string
	for _, p := range profiles {
		if profile == "" || p.ID == profile {
			ids = append(ids, p.ID)
		}
	}
	if profile != "" && len(ids) == 0 {
		return ErrNotFound
	}
	resp, err := s.buildStats(r.Context(), profile, ids, int(days), now, loc)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func (s *Server) buildStats(ctx context.Context, profile string, ids []string, days int, now time.Time, loc *time.Location) (*statsResponse, error) {
	nowMs := ms(now)
	local := now.In(loc)
	y, m, d := local.Date()
	todayStart := time.Date(y, m, d, 0, 0, 0, 0, loc)
	todayMs := ms(todayStart)

	resp := &statsResponse{TZ: loc.String(), Generated: nowMs}

	// Events per minute for the last hour, ending with the current minute.
	curMinute := nowMs / 60000
	firstMinute := curMinute - (statsMinutes - 1)
	perMin, err := s.store.EventsPerMinute(ctx, profile, firstMinute*60000, (curMinute+1)*60000)
	if err != nil {
		return nil, err
	}
	resp.PerMinute = make([]minutePoint, statsMinutes)
	for i := range resp.PerMinute {
		minute := firstMinute + int64(i)
		resp.PerMinute[i] = minutePoint{T: minute * 60000, Count: perMin[minute]}
	}

	// Active seconds per day, oldest first, today last.
	bounds := make([]int64, days)
	dates := make([]string, days)
	for i := range days {
		day := time.Date(y, m, d-(days-1-i), 0, 0, 0, 0, loc)
		bounds[i] = ms(day)
		dates[i] = day.Format("2006-01-02")
	}
	usage, err := s.store.UsageByDay(ctx, profile, bounds, ms(todayStart.AddDate(0, 0, 1)))
	if err != nil {
		return nil, err
	}
	resp.Days = make([]dayUsage, days)
	for i := range resp.Days {
		row := dayUsage{Date: dates[i], Profiles: make([]dayProfileUsage, 0, len(ids))}
		for _, id := range ids {
			row.Profiles = append(row.Profiles, dayProfileUsage{ProfileID: id, ActiveSec: usage[i][id]})
		}
		resp.Days[i] = row
	}

	// Today so far, and yesterday up to the same time of day so the two are comparable.
	yStart := ms(time.Date(y, m, d-1, 0, 0, 0, 0, loc))
	yEnd := min(ms(time.Date(y, m, d-1, local.Hour(), local.Minute(), local.Second(), local.Nanosecond(), loc)), todayMs)
	if resp.Today.dayCounters, err = s.dayCounters(ctx, profile, todayMs, nowMs+1); err != nil {
		return nil, err
	}
	if resp.Yesterday, err = s.dayCounters(ctx, profile, yStart, yEnd+1); err != nil {
		return nil, err
	}

	visits, err := s.store.SiteVisits(ctx, profile, todayMs, nowMs+1)
	if err != nil {
		return nil, err
	}
	resp.Today.TopSites = []topSite{}
	for host, n := range visits {
		if n > 0 {
			resp.Today.TopSites = append(resp.Today.TopSites, topSite{Host: host, Visits: n})
		}
	}
	slices.SortFunc(resp.Today.TopSites, func(a, b topSite) int {
		return cmp.Or(cmp.Compare(b.Visits, a.Visits), cmp.Compare(a.Host, b.Host))
	})
	resp.Today.TopSites = resp.Today.TopSites[:min(len(resp.Today.TopSites), statsTopN)]

	apps, err := s.store.AppSeconds(ctx, profile, todayMs, nowMs+1)
	if err != nil {
		return nil, err
	}
	resp.Today.TopApps = []topApp{}
	for _, a := range apps {
		resp.Today.TopApps = append(resp.Today.TopApps, topApp{App: a.Name, Seconds: a.Seconds})
	}
	slices.SortFunc(resp.Today.TopApps, func(a, b topApp) int {
		return cmp.Or(cmp.Compare(b.Seconds, a.Seconds), cmp.Compare(a.App, b.App))
	})
	resp.Today.TopApps = resp.Today.TopApps[:min(len(resp.Today.TopApps), statsTopN)]
	return resp, nil
}

// dayCounters counts blocks, searches, alerts and requests in [from, to).
func (s *Server) dayCounters(ctx context.Context, profile string, from, to int64) (dayCounters, error) {
	counts, err := s.store.KindCounts(ctx, profile, []string{proto.KindBlock, proto.KindSearch, proto.KindAlert}, from, to)
	if err != nil {
		return dayCounters{}, err
	}
	reqs, err := s.store.RequestCount(ctx, profile, from, to)
	if err != nil {
		return dayCounters{}, err
	}
	return dayCounters{Blocks: counts[proto.KindBlock], Searches: counts[proto.KindSearch], Alerts: counts[proto.KindAlert], Requests: reqs}, nil
}
