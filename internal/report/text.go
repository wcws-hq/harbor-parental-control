package report

import (
	"slices"
	"strconv"
	"strings"
)

// RenderText is the plain text alternative of RenderHTML. Every line of user
// data is flattened so that it cannot break the layout.
func RenderText(r Report, baseURL string) string {
	loc := location(r.TZ)
	var b strings.Builder
	line := func(s ...string) {
		b.WriteString(strings.Join(s, ""))
		b.WriteByte('\n')
	}

	line("Harbor weekly report")
	line(rangeLabel(r), " (days counted in ", flat(r.TZ), ")")
	line()
	line("Screen time")
	if len(r.Children) == 0 {
		line("  No children to report on.")
	}
	for _, c := range r.Children {
		line("  ", flat(c.Name), ": ", formatDuration(c.ActiveSec), ", about ", formatDuration(c.ActiveSec/max(len(c.Days), 1)), " a day")
	}
	if link := safeLink(baseURL); link != "" {
		line()
		line("Open in Harbor: ", link)
	}

	for _, c := range r.Children {
		line()
		line("----------------------------------------")
		line(flat(c.Name))
		if len(c.Devices) > 0 {
			line("Used on ", flat(strings.Join(c.Devices, ", ")))
		}

		section := func(title, none string, n int) bool {
			line()
			line(title)
			if n == 0 {
				line("  ", none)
			}
			return n > 0
		}
		more := func(total, shown int) {
			if total > shown {
				line("  ", strconv.Itoa(total-shown), " more in Harbor.")
			}
		}

		section("Screen time per day", "", len(c.Days))
		for _, d := range c.Days {
			line("  ", dayLabel(d.Date), "  ", formatDuration(d.ActiveSec))
		}

		if section("Top sites", "No sites recorded.", len(c.TopSites)) {
			for _, s := range c.TopSites {
				text := "  " + flat(s.Host) + ", " + plural(s.Visits, "visit", "visits")
				if s.LastTitle != "" {
					text += " (" + clip(flat(s.LastTitle), titleRunes) + ")"
				}
				line(text)
			}
		}

		if section("Top apps", "No app time recorded.", len(c.TopApps)) {
			for _, a := range c.TopApps {
				line("  ", flat(a.App), ", ", formatDuration(a.Seconds))
			}
		}

		if section("Blocked attempts", "Nothing was blocked.", len(c.Blocks)) {
			for _, bl := range c.Blocks[:min(len(c.Blocks), showBlocks)] {
				line("  ", flat(bl.Host), ", ", flat(blockReason(bl)), ", ", plural(bl.Count, "time", "times"))
			}
			more(len(c.Blocks), showBlocks)
		}

		if section("Permission requests", "No permission requests.", len(c.Requests)) {
			for _, q := range c.Requests[:min(len(c.Requests), showRequests)] {
				line("  ", flat(q.Host), ", ", flat(requestOutcome(q)), ", ", clock(q.TS, loc))
			}
			more(len(c.Requests), showRequests)
		}

		if section("Searches", "No searches recorded.", len(c.Searches)) {
			searches := slices.Clone(c.Searches)
			slices.SortStableFunc(searches, func(x, y SearchItem) int {
				switch {
				case x.Flagged && !y.Flagged:
					return -1
				case !x.Flagged && y.Flagged:
					return 1
				}
				return 0
			})
			for _, s := range searches[:min(len(searches), showSearches)] {
				text := "  "
				if s.Flagged {
					text += "[flagged] "
				}
				text += flat(s.Query)
				if s.Engine != "" {
					text += ", " + flat(s.Engine)
				}
				line(text, ", ", clock(s.TS, loc))
			}
			more(len(searches), showSearches)
		}

		if section("Alerts", "No alerts.", len(c.Alerts)) {
			for _, a := range c.Alerts[:min(len(c.Alerts), showAlerts)] {
				text := "  " + flat(a.Term)
				if src := alertOrigin(flat(a.Source), flat(a.Pack)); src != "" {
					text += ", " + src
				}
				text += ", " + clock(a.TS, loc)
				if a.Detail != "" {
					text += ": " + clip(flat(a.Detail), 140)
				}
				line(text)
			}
			more(len(c.Alerts), showAlerts)
		}

		if section("Sign-ins", "No sign-ins recorded.", len(c.Logins)) {
			for _, l := range c.Logins[:min(len(c.Logins), showLogins)] {
				who := flat(l.User)
				if l.Device != "" {
					who = strings.TrimSpace(who + " on " + flat(l.Device))
				}
				line("  ", loginState(l.State), ", ", who, ", ", clock(l.TS, loc))
			}
			more(len(c.Logins), showLogins)
		}
	}

	line()
	line("Sent by your Harbor server on ", clock(r.Generated, loc), ".")
	return b.String()
}

// flat puts user data on one line.
func flat(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
