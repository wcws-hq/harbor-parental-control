package report

import (
	"strconv"
	"strings"
	"time"

	"harbor/internal/lists"
)

// Duration formats seconds the way a person says it: "1h 25m", "40m", "under 1m".
func formatDuration(sec int) string {
	if sec <= 0 {
		return "0m"
	}
	if sec < 30 {
		return "under 1m"
	}
	min := (sec + 30) / 60
	h, m := min/60, min%60
	switch {
	case h == 0:
		return strconv.Itoa(m) + "m"
	case m == 0:
		return strconv.Itoa(h) + "h"
	}
	return strconv.Itoa(h) + "h " + strconv.Itoa(m) + "m"
}

// location resolves the zone name stored in a report. Unknown names fall back to UTC.
func location(name string) *time.Location {
	if loc, err := time.LoadLocation(name); err == nil {
		return loc
	}
	return time.UTC
}

// rangeLabel is "Nov 3 to Nov 9". It adds the year when the range crosses a year.
func rangeLabel(r Report) string {
	loc := location(r.TZ)
	from, to := time.UnixMilli(r.From).In(loc), time.UnixMilli(r.To).In(loc)
	switch {
	case from.Year() != to.Year():
		return from.Format("Jan 2, 2006") + " to " + to.Format("Jan 2, 2006")
	case from.YearDay() == to.YearDay():
		return from.Format("Jan 2")
	}
	return from.Format("Jan 2") + " to " + to.Format("Jan 2")
}

// Subject is the email subject line, for example "Harbor weekly report, Nov 3 to Nov 9".
func Subject(r Report) string {
	return "Harbor weekly report, " + rangeLabel(r)
}

func clock(ts int64, loc *time.Location) string {
	return time.UnixMilli(ts).In(loc).Format("Jan 2, 3:04 pm")
}

// dayLabel turns "2026-11-03" into "Tue 3".
func dayLabel(date string) string {
	t, err := time.Parse(dateLayout, date)
	if err != nil {
		return date
	}
	return t.Format("Mon 2")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return thousands(n) + " " + many
}

// thousands formats 12345 as "12,345".
func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func categoryLabel(name string) string {
	for _, c := range lists.Categories {
		if c.Name == name {
			return c.Label
		}
	}
	return name
}

// blockReason describes why a site was blocked.
func blockReason(b BlockStat) string {
	switch b.Reason {
	case "blacklist":
		return "On the blocked list"
	case "category":
		return "Category: " + categoryLabel(b.Detail)
	case "ask-list":
		return "On the ask list"
	case "ip-address":
		return "Opened by IP address"
	case "not-approved":
		return "Not on the approved list"
	case "keyword":
		return "Keyword: " + b.Detail
	}
	if b.Reason == "" {
		return "Blocked"
	}
	return b.Reason
}

func requestOutcome(r RequestItem) string {
	switch r.Status {
	case "allowed":
		if r.Minutes > 0 {
			return "Allowed " + plural(r.Minutes, "minute", "minutes")
		}
		switch r.Duration {
		case "15m":
			return "Allowed for 15 minutes"
		case "1h":
			return "Allowed for 1 hour"
		case "today":
			return "Allowed for today"
		case "always":
			return "Always allowed"
		}
		return "Allowed"
	case "denied":
		return "Denied"
	}
	return r.Status
}

func loginState(s string) string {
	switch s {
	case "login":
		return "Signed in"
	case "logout":
		return "Signed out"
	case "forced-lock":
		return "Locked by Harbor"
	}
	return s
}

func alertSource(s string) string {
	switch s {
	case "search":
		return "Search"
	}
	return s
}

// alertOrigin says where an alert came from: the source and, when the term
// belongs to a word pack, the pack. Empty when neither is known.
func alertOrigin(source, pack string) string {
	var parts []string
	if source != "" {
		parts = append(parts, alertSource(source))
	}
	if pack != "" {
		parts = append(parts, pack)
	}
	return strings.Join(parts, ", ")
}
