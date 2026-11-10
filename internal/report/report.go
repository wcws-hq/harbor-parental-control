// Package report aggregates stored events into a per-child activity report and
// renders it as an email (HTML and plain text).
package report

import (
	"time"

	"harbor/internal/proto"
)

// ProfileInfo names a child profile to report on.
type ProfileInfo struct{ ID, Name string }

// Input is everything Build needs. Events of profiles that are not listed in
// Profiles are ignored.
type Input struct {
	From, To time.Time           // inclusive range, in TZ
	TZ       *time.Location      // calendar days are cut in this zone, UTC when nil
	Profiles []ProfileInfo       // children to report on (already filtered)
	Events   []proto.StoredEvent // every kind in range, any order
	BaseURL  string              // public URL of the phone app, for "Open in Harbor" links

	// Flagged returns the alert keywords of a profile. It may be nil.
	Flagged func(profileID string) []string
}

// Report is the aggregated result. Times are unix milliseconds.
type Report struct {
	From      int64         `json:"from"`
	To        int64         `json:"to"`
	TZ        string        `json:"tz"`
	Generated int64         `json:"generated"`
	Children  []ChildReport `json:"children"`
}

// ChildReport is the activity of one child.
type ChildReport struct {
	ProfileID string        `json:"profileId"`
	Name      string        `json:"name"`
	ActiveSec int           `json:"activeSec"`
	Days      []DayUsage    `json:"days"`     // one entry per calendar day in range, zero-filled
	TopSites  []SiteStat    `json:"topSites"` // top 15 by visits (web events, not blocked)
	TopApps   []AppStat     `json:"topApps"`  // top 10 by seconds
	Searches  []SearchItem  `json:"searches"` // newest first, max 100, flagged ones marked
	Blocks    []BlockStat   `json:"blocks"`   // grouped by host+reason, by count desc, max 20
	Requests  []RequestItem `json:"requests"` // newest first, max 50
	Alerts    []AlertItem   `json:"alerts"`   // newest first, max 50
	Logins    []LoginItem   `json:"logins"`   // login/logout/forced-lock, newest first, max 50
	Devices   []string      `json:"devices"`  // device names used
}

// DayUsage is the active screen time of one calendar day (YYYY-MM-DD).
type DayUsage struct {
	Date      string `json:"date"`
	ActiveSec int    `json:"activeSec"`
}

// SiteStat is a visited site.
type SiteStat struct {
	Host      string `json:"host"`
	Visits    int    `json:"visits"`
	LastTitle string `json:"lastTitle"`
}

// AppStat is the time spent in one application.
type AppStat struct {
	App     string `json:"app"`
	Seconds int    `json:"seconds"`
}

// SearchItem is one search query.
type SearchItem struct {
	TS      int64  `json:"ts"`
	Engine  string `json:"engine"`
	Query   string `json:"query"`
	Flagged bool   `json:"flagged"`
}

// BlockStat is a group of blocked attempts for one host and reason.
type BlockStat struct {
	Host   string `json:"host"`
	Reason string `json:"reason"`
	Detail string `json:"detail"`
	Count  int    `json:"count"`
	LastTS int64  `json:"lastTs"`
}

// RequestItem is an answered permission request. A request for more computer
// time has the host "More time" and the granted minutes.
type RequestItem struct {
	TS       int64  `json:"ts"`
	Host     string `json:"host"`
	Status   string `json:"status"`
	Duration string `json:"duration"`
	Minutes  int    `json:"minutes"` // time requests: minutes granted, otherwise 0
}

// AlertItem is a keyword alert. Pack is the label of the word pack the term
// belongs to, empty for the parent's own words.
type AlertItem struct {
	TS     int64  `json:"ts"`
	Term   string `json:"term"`
	Source string `json:"source"`
	Detail string `json:"detail"`
	Pack   string `json:"pack"`
}

// LoginItem is a sign-in, sign-out or forced lock.
type LoginItem struct {
	TS     int64  `json:"ts"`
	User   string `json:"user"`
	Device string `json:"device"`
	State  string `json:"state"`
}
