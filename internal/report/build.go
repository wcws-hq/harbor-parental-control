package report

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"harbor/internal/policy"
	"harbor/internal/proto"
)

// moreTimeHost stands in for the host of a request for more computer time.
const moreTimeHost = "More time"

const (
	maxDays     = 366
	maxSites    = 15
	maxApps     = 10
	maxSearches = 100
	maxBlocks   = 20
	maxRequests = 50
	maxAlerts   = 50
	maxLogins   = 50

	// A block is paired with the web event the proxy logged for the same attempt
	// when both happened within this many milliseconds.
	blockPairWindow = 10_000
)

const dateLayout = "2006-01-02"

type webHit struct {
	ts     int64
	title  string
	paired bool
}

type blockKey struct{ host, reason string }

type appAgg struct {
	name    string
	seconds int
}

// childAgg collects the raw material of one child's report.
type childAgg struct {
	out        ChildReport
	flagged    []string
	days       map[string]int // date -> index in out.Days
	web        map[string][]*webHit
	blockTimes map[string][]int64
	apps       map[string]*appAgg
	blocks     map[blockKey]*BlockStat
	requests   map[string]RequestItem
	devices    map[string]struct{}
}

// Build aggregates the events of the listed profiles. Calendar days are cut in
// in.TZ, events outside the first and last day of the range are ignored.
func Build(in Input) Report {
	tz := in.TZ
	if tz == nil {
		tz = time.UTC
	}
	dates, startMs, endMs := dayRange(in.From, in.To, tz)

	aggs := make(map[string]*childAgg, len(in.Profiles))
	for _, p := range in.Profiles {
		if _, dup := aggs[p.ID]; dup {
			continue
		}
		a := &childAgg{
			out: ChildReport{
				ProfileID: p.ID,
				Name:      p.Name,
				Days:      make([]DayUsage, len(dates)),
				TopSites:  []SiteStat{},
				TopApps:   []AppStat{},
				Searches:  []SearchItem{},
				Blocks:    []BlockStat{},
				Requests:  []RequestItem{},
				Alerts:    []AlertItem{},
				Logins:    []LoginItem{},
				Devices:   []string{},
			},
			days:       make(map[string]int, len(dates)),
			web:        map[string][]*webHit{},
			blockTimes: map[string][]int64{},
			apps:       map[string]*appAgg{},
			blocks:     map[blockKey]*BlockStat{},
			requests:   map[string]RequestItem{},
			devices:    map[string]struct{}{},
		}
		if in.Flagged != nil {
			a.flagged = in.Flagged(p.ID)
		}
		for i, d := range dates {
			a.out.Days[i] = DayUsage{Date: d}
			a.days[d] = i
		}
		aggs[p.ID] = a
	}

	events := make([]proto.StoredEvent, 0, len(in.Events))
	for _, e := range in.Events {
		if _, ok := aggs[e.ProfileID]; ok && e.TS >= startMs && e.TS < endMs {
			events = append(events, e)
		}
	}
	slices.SortStableFunc(events, func(a, b proto.StoredEvent) int {
		return cmp.Or(cmp.Compare(a.TS, b.TS), cmp.Compare(a.Seq, b.Seq))
	})

	for _, e := range events {
		a := aggs[e.ProfileID]
		if e.DeviceName != "" {
			a.devices[e.DeviceName] = struct{}{}
		}
		a.add(e, tz)
	}

	r := Report{
		From:      in.From.UnixMilli(),
		To:        in.To.UnixMilli(),
		TZ:        tz.String(),
		Generated: time.Now().UnixMilli(),
		Children:  make([]ChildReport, 0, len(in.Profiles)),
	}
	done := map[string]bool{}
	for _, p := range in.Profiles {
		if done[p.ID] {
			continue
		}
		done[p.ID] = true
		r.Children = append(r.Children, aggs[p.ID].finish())
	}
	return r
}

// dayRange lists the calendar days (YYYY-MM-DD) from the day of from to the day
// of to in tz and returns the unix millisecond bounds [start, end) of that span.
func dayRange(from, to time.Time, tz *time.Location) (dates []string, startMs, endMs int64) {
	from, to = from.In(tz), to.In(tz)
	first := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, tz)
	last := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, tz)
	if last.Before(first) {
		last = first
	}
	day := first
	for !day.After(last) && len(dates) < maxDays {
		dates = append(dates, day.Format(dateLayout))
		day = time.Date(day.Year(), day.Month(), day.Day()+1, 0, 0, 0, 0, tz)
	}
	return dates, first.UnixMilli(), day.UnixMilli()
}

func (a *childAgg) add(e proto.StoredEvent, tz *time.Location) {
	switch e.Kind {
	case proto.KindUsage:
		var d proto.UsageData
		if json.Unmarshal(e.Data, &d) != nil || d.Seconds <= 0 {
			return
		}
		a.out.ActiveSec += d.Seconds
		date := time.UnixMilli(e.TS).In(tz).Format(dateLayout)
		if i, ok := a.days[date]; ok {
			a.out.Days[i].ActiveSec += d.Seconds
		}

	case proto.KindWeb:
		var d proto.WebData
		if json.Unmarshal(e.Data, &d) != nil {
			return
		}
		if host := policy.Normalize(d.Host); host != "" {
			a.web[host] = append(a.web[host], &webHit{ts: e.TS, title: strings.TrimSpace(d.Title)})
		}

	case proto.KindApp:
		var d proto.AppData
		if json.Unmarshal(e.Data, &d) != nil || d.Seconds <= 0 {
			return
		}
		name := strings.TrimSpace(d.App)
		if name == "" {
			return
		}
		key := strings.ToLower(name)
		ag := a.apps[key]
		if ag == nil {
			ag = &appAgg{}
			a.apps[key] = ag
		}
		ag.name = name
		ag.seconds += d.Seconds

	case proto.KindSearch:
		var d proto.SearchData
		if json.Unmarshal(e.Data, &d) != nil || strings.TrimSpace(d.Query) == "" {
			return
		}
		a.out.Searches = append(a.out.Searches, SearchItem{
			TS:      e.TS,
			Engine:  d.Engine,
			Query:   d.Query,
			Flagged: len(policy.MatchKeywords(d.Query, a.flagged)) > 0,
		})

	case proto.KindBlock:
		var d proto.BlockData
		if json.Unmarshal(e.Data, &d) != nil {
			return
		}
		host := policy.Normalize(d.Host)
		if host == "" {
			return
		}
		a.blockTimes[host] = append(a.blockTimes[host], e.TS)
		k := blockKey{host, d.Reason}
		b := a.blocks[k]
		if b == nil {
			b = &BlockStat{Host: host, Reason: d.Reason}
			a.blocks[k] = b
		}
		b.Count++
		b.Detail = d.Detail
		b.LastTS = e.TS

	case proto.KindRequest:
		var d proto.RequestData
		if json.Unmarshal(e.Data, &d) != nil {
			return
		}
		id := d.RequestID
		if id == "" {
			id = "seq:" + strconv.FormatInt(e.Seq, 10)
		}
		item := RequestItem{TS: e.TS, Host: policy.Normalize(d.Host), Status: d.Status, Duration: d.Duration}
		if d.Kind == "time" {
			item.Host = moreTimeHost
			if d.Status == "allowed" {
				item.Minutes = d.Minutes
			}
		}
		a.requests[id] = item

	case proto.KindAlert:
		var d proto.AlertData
		if json.Unmarshal(e.Data, &d) != nil {
			return
		}
		a.out.Alerts = append(a.out.Alerts, AlertItem{TS: e.TS, Term: d.Term, Source: d.Source, Detail: d.Detail, Pack: d.Pack})

	case proto.KindSession:
		var d proto.SessionData
		if json.Unmarshal(e.Data, &d) != nil {
			return
		}
		switch d.State {
		case "login", "logout", "forced-lock":
			a.out.Logins = append(a.out.Logins, LoginItem{TS: e.TS, User: e.User, Device: e.DeviceName, State: d.State})
		}
	}
}

// finish turns the collected data into the ordered, truncated child report.
func (a *childAgg) finish() ChildReport {
	c := a.out

	for host, hits := range a.web {
		pairBlocks(hits, a.blockTimes[host])
		visits, title := 0, ""
		for _, h := range hits {
			if h.paired {
				continue
			}
			visits++
			if h.title != "" {
				title = h.title
			}
		}
		if visits > 0 {
			c.TopSites = append(c.TopSites, SiteStat{Host: host, Visits: visits, LastTitle: title})
		}
	}
	slices.SortFunc(c.TopSites, func(x, y SiteStat) int {
		return cmp.Or(cmp.Compare(y.Visits, x.Visits), strings.Compare(x.Host, y.Host))
	})
	c.TopSites = truncate(c.TopSites, maxSites)

	for _, ag := range a.apps {
		c.TopApps = append(c.TopApps, AppStat{App: ag.name, Seconds: ag.seconds})
	}
	slices.SortFunc(c.TopApps, func(x, y AppStat) int {
		return cmp.Or(cmp.Compare(y.Seconds, x.Seconds), strings.Compare(x.App, y.App))
	})
	c.TopApps = truncate(c.TopApps, maxApps)

	for _, b := range a.blocks {
		c.Blocks = append(c.Blocks, *b)
	}
	slices.SortFunc(c.Blocks, func(x, y BlockStat) int {
		return cmp.Or(cmp.Compare(y.Count, x.Count), cmp.Compare(y.LastTS, x.LastTS),
			strings.Compare(x.Host, y.Host), strings.Compare(x.Reason, y.Reason))
	})
	c.Blocks = truncate(c.Blocks, maxBlocks)

	for _, r := range a.requests {
		if r.Status != "" && r.Status != "pending" {
			c.Requests = append(c.Requests, r)
		}
	}
	slices.SortFunc(c.Requests, func(x, y RequestItem) int {
		return cmp.Or(cmp.Compare(y.TS, x.TS), strings.Compare(x.Host, y.Host))
	})
	c.Requests = truncate(c.Requests, maxRequests)

	// Flagged searches are kept even when they are older than the newest 100.
	slices.SortStableFunc(c.Searches, func(x, y SearchItem) int { return cmp.Compare(y.TS, x.TS) })
	c.Searches = newestWithFlagged(c.Searches)

	slices.SortStableFunc(c.Alerts, func(x, y AlertItem) int { return cmp.Compare(y.TS, x.TS) })
	c.Alerts = truncate(c.Alerts, maxAlerts)

	slices.SortStableFunc(c.Logins, func(x, y LoginItem) int { return cmp.Compare(y.TS, x.TS) })
	c.Logins = truncate(c.Logins, maxLogins)

	for d := range a.devices {
		c.Devices = append(c.Devices, d)
	}
	slices.Sort(c.Devices)
	return c
}

// pairBlocks marks the web hits that the proxy logged for a blocked attempt, so
// that a host which was only ever blocked does not count as visited.
func pairBlocks(hits []*webHit, blockTimes []int64) {
	for _, bt := range blockTimes {
		best, bestGap := -1, int64(blockPairWindow+1)
		for i, h := range hits {
			if h.paired {
				continue
			}
			gap := h.ts - bt
			if gap < 0 {
				gap = -gap
			}
			if gap < bestGap {
				best, bestGap = i, gap
			}
		}
		if best >= 0 {
			hits[best].paired = true
		}
	}
}

func truncate[T any](s []T, n int) []T {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// newestWithFlagged keeps at most maxSearches items from a newest-first list.
// Flagged items take priority, the rest is filled with the newest others.
func newestWithFlagged(s []SearchItem) []SearchItem {
	if len(s) <= maxSearches {
		return s
	}
	room := maxSearches
	for _, it := range s {
		if it.Flagged {
			room--
		}
	}
	out := make([]SearchItem, 0, maxSearches)
	for _, it := range s {
		switch {
		case it.Flagged && len(out) < maxSearches:
			out = append(out, it)
		case !it.Flagged && room > 0:
			out = append(out, it)
			room--
		}
	}
	return out
}
