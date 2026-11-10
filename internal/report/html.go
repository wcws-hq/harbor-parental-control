package report

import (
	"html"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// How much of each list the email shows. The full data stays in the app.
const (
	showBlocks   = 10
	showRequests = 10
	showSearches = 20
	showAlerts   = 10
	showLogins   = 10
	titleRunes   = 80
)

const fontStack = `-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,'Helvetica Neue',Arial,sans-serif`

// The stylesheet only carries the dark mode overrides and a few rules that
// inline styles cannot express. Every element also has inline light styles, so
// clients that drop <style> still show a complete light layout.
const stylesheet = `
body{margin:0;padding:0;-webkit-text-size-adjust:100%;-ms-text-size-adjust:100%}
table{border-collapse:collapse;mso-table-lspace:0;mso-table-rspace:0}
a{color:#0f766e}
@media (prefers-color-scheme:dark){
.page{background:#0c1211!important}
.card{background:#141c1b!important;border-color:#243130!important}
.t{color:#e7eeec!important}
.m{color:#9bacaa!important}
.f{color:#71827f!important}
.ln{border-color:#243130!important}
.tk{background:#243130!important}
.bar{background:#2aa89b!important}
.ac{color:#5fd0c5!important}
.warn{color:#fda29b!important;background:#3a1b19!important}
a{color:#5fd0c5}
}
`

type page struct {
	b    strings.Builder
	loc  *time.Location
	base string
}

func esc(s string) string { return html.EscapeString(s) }

func (p *page) w(parts ...string) {
	for _, s := range parts {
		p.b.WriteString(s)
	}
}

// safeLink returns baseURL when it is an absolute http or https address.
func safeLink(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.String()
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n])) + "..."
}

// RenderHTML renders the weekly email: a table layout with inline styles that
// works in mail clients, with light and dark colours and no external resources.
func RenderHTML(r Report, baseURL string) string {
	p := &page{loc: location(r.TZ), base: safeLink(baseURL)}
	subject := Subject(r)

	p.w("<!doctype html>\n<html lang=\"en\"><head><meta charset=\"utf-8\">",
		"<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">",
		"<meta name=\"color-scheme\" content=\"light dark\"><meta name=\"supported-color-schemes\" content=\"light dark\">",
		"<title>", esc(subject), "</title><style>", stylesheet, "</style></head>\n")
	p.w("<body class=\"page\" style=\"margin:0;padding:0;background:#f3f5f5;\">")
	p.w("<div style=\"display:none;max-height:0;overflow:hidden;opacity:0;font-size:1px;line-height:1px;color:#f3f5f5;\">", esc(preheader(r)), "</div>")
	p.w("<table role=\"presentation\" class=\"page\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\" style=\"background:#f3f5f5;\"><tr><td align=\"center\" style=\"padding:20px 12px 28px;\">")
	p.w("<table role=\"presentation\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\" style=\"width:100%;max-width:640px;font-family:", fontStack, ";\">")

	p.w("<tr><td style=\"padding:0 4px 12px;\"><table role=\"presentation\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\"><tr>",
		"<td class=\"ac\" style=\"font-size:16px;line-height:22px;font-weight:700;letter-spacing:.02em;color:#0f766e;\">Harbor</td>",
		"<td class=\"m\" align=\"right\" style=\"font-size:13px;line-height:22px;color:#5b6b69;\">Weekly report</td>",
		"</tr></table></td></tr>")

	p.summaryCard(r)
	for _, c := range r.Children {
		p.childCard(c)
	}
	p.footer(r)

	p.w("</table></td></tr></table></body></html>\n")
	return p.b.String()
}

func preheader(r Report) string {
	if len(r.Children) == 0 {
		return "No children to report on."
	}
	parts := make([]string, len(r.Children))
	for i, c := range r.Children {
		parts[i] = c.Name + " " + formatDuration(c.ActiveSec)
	}
	return "Screen time: " + strings.Join(parts, ", ")
}

func (p *page) cardOpen() {
	p.w("<tr><td style=\"padding:0 0 12px;\"><table role=\"presentation\" class=\"card\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\" style=\"background:#ffffff;border:1px solid #e2e8e7;border-top:3px solid #0f766e;border-radius:10px;\"><tr><td style=\"padding:22px 20px 22px;\">")
}

func (p *page) cardClose() { p.w("</td></tr></table></td></tr>") }

func (p *page) summaryCard(r Report) {
	p.cardOpen()
	p.w("<h1 class=\"t\" style=\"margin:0;font-size:22px;line-height:28px;font-weight:700;color:#14201f;\">", esc(rangeLabel(r)), "</h1>")
	p.w("<p class=\"m\" style=\"margin:4px 0 0;font-size:13px;line-height:19px;color:#5b6b69;\">Activity on the computers Harbor watches. Days are counted in ", esc(r.TZ), ".</p>")

	p.sectionHeading("Screen time")
	if len(r.Children) == 0 {
		p.empty("No children to report on.")
	} else {
		p.w("<table role=\"presentation\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\">")
		for i, c := range r.Children {
			sub := "about " + formatDuration(c.ActiveSec/max(len(c.Days), 1)) + " a day"
			if len(c.Alerts) > 0 {
				sub += " &middot; " + esc(plural(len(c.Alerts), "alert", "alerts"))
			}
			p.row(i == 0, esc(c.Name), sub, "<span class=\"t\" style=\"font-size:17px;font-weight:700;color:#14201f;\">"+esc(formatDuration(c.ActiveSec))+"</span>")
		}
		p.w("</table>")
	}
	if p.base != "" {
		p.w("<table role=\"presentation\" cellpadding=\"0\" cellspacing=\"0\" style=\"margin-top:22px;\"><tr><td class=\"btn\" style=\"background:#0f766e;border-radius:6px;\">",
			"<a href=\"", esc(p.base), "\" style=\"display:inline-block;padding:10px 18px;font-size:14px;line-height:20px;font-weight:600;color:#ffffff;text-decoration:none;\">Open in Harbor</a>",
			"</td></tr></table>")
	}
	p.cardClose()
}

func (p *page) childCard(c ChildReport) {
	p.cardOpen()
	p.w("<h2 class=\"t\" style=\"margin:0;font-size:19px;line-height:26px;font-weight:700;color:#14201f;\">", esc(c.Name), "</h2>")
	if len(c.Devices) > 0 {
		p.w("<p class=\"m\" style=\"margin:2px 0 0;font-size:13px;line-height:19px;color:#5b6b69;\">Used on ", esc(strings.Join(c.Devices, ", ")), "</p>")
	}

	days := max(len(c.Days), 1)
	alerts := strconv.Itoa(len(c.Alerts))
	if len(c.Alerts) >= maxAlerts {
		alerts += "+"
	}
	p.w("<table role=\"presentation\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\" style=\"margin-top:16px;\"><tr>")
	p.stat("Screen time", formatDuration(c.ActiveSec), true)
	p.stat("Per day", formatDuration(c.ActiveSec/days), false)
	p.stat("Alerts", alerts, false)
	p.w("</tr></table>")

	p.sectionHeading("Screen time per day")
	p.dayBars(c)

	p.sectionHeading("Top sites")
	if len(c.TopSites) == 0 {
		p.empty("No sites recorded.")
	} else {
		p.w("<table role=\"presentation\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\">")
		for i, s := range c.TopSites {
			p.row(i == 0, esc(s.Host), esc(clip(s.LastTitle, titleRunes)), esc(plural(s.Visits, "visit", "visits")))
		}
		p.w("</table>")
	}

	p.sectionHeading("Top apps")
	if len(c.TopApps) == 0 {
		p.empty("No app time recorded.")
	} else {
		p.w("<table role=\"presentation\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\">")
		for i, a := range c.TopApps {
			p.row(i == 0, esc(a.App), "", esc(formatDuration(a.Seconds)))
		}
		p.w("</table>")
	}

	p.sectionHeading("Blocked attempts")
	if len(c.Blocks) == 0 {
		p.empty("Nothing was blocked.")
	} else {
		p.w("<table role=\"presentation\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\">")
		for i, b := range c.Blocks[:min(len(c.Blocks), showBlocks)] {
			p.row(i == 0, esc(b.Host), esc(blockReason(b)), esc(plural(b.Count, "time", "times")))
		}
		p.w("</table>")
		p.more(len(c.Blocks), showBlocks)
	}

	p.sectionHeading("Permission requests")
	if len(c.Requests) == 0 {
		p.empty("No permission requests.")
	} else {
		p.w("<table role=\"presentation\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\">")
		for i, q := range c.Requests[:min(len(c.Requests), showRequests)] {
			outcome := esc(requestOutcome(q))
			if q.Status == "allowed" {
				outcome = "<span class=\"ac\" style=\"color:#0f766e;\">" + outcome + "</span>"
			}
			p.row(i == 0, esc(q.Host), outcome, esc(clock(q.TS, p.loc)))
		}
		p.w("</table>")
		p.more(len(c.Requests), showRequests)
	}

	p.sectionHeading("Searches")
	if len(c.Searches) == 0 {
		p.empty("No searches recorded.")
	} else {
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
		p.w("<table role=\"presentation\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\">")
		for i, s := range searches[:min(len(searches), showSearches)] {
			main := esc(s.Query)
			if s.Flagged {
				main += " " + flaggedPill("Flagged")
			}
			sub := esc(clock(s.TS, p.loc))
			if s.Engine != "" {
				sub = esc(s.Engine) + " &middot; " + sub
			}
			p.row(i == 0, main, sub, "")
		}
		p.w("</table>")
		p.more(len(searches), showSearches)
	}

	p.sectionHeading("Alerts")
	if len(c.Alerts) == 0 {
		p.empty("No alerts.")
	} else {
		p.w("<table role=\"presentation\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\">")
		for i, a := range c.Alerts[:min(len(c.Alerts), showAlerts)] {
			main := flaggedPill(esc(a.Term))
			if src := alertOrigin(a.Source, a.Pack); src != "" {
				main += " <span class=\"m\" style=\"font-size:13px;color:#5b6b69;\">" + esc(src) + "</span>"
			}
			p.row(i == 0, main, esc(clip(a.Detail, 140)), esc(clock(a.TS, p.loc)))
		}
		p.w("</table>")
		p.more(len(c.Alerts), showAlerts)
	}

	p.sectionHeading("Sign-ins")
	if len(c.Logins) == 0 {
		p.empty("No sign-ins recorded.")
	} else {
		p.w("<table role=\"presentation\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\">")
		for i, l := range c.Logins[:min(len(c.Logins), showLogins)] {
			who := l.User
			if l.Device != "" {
				who = strings.TrimSpace(who + " on " + l.Device)
			}
			p.row(i == 0, esc(loginState(l.State)), esc(who), esc(clock(l.TS, p.loc)))
		}
		p.w("</table>")
		p.more(len(c.Logins), showLogins)
	}

	p.cardClose()
}

func (p *page) footer(r Report) {
	p.w("<tr><td class=\"f\" style=\"padding:8px 8px 0;font-size:12px;line-height:18px;color:#8a9896;\">",
		"Sent by your Harbor server on ", esc(clock(r.Generated, p.loc)), ". Harbor only sees computers where it is installed.",
		"</td></tr>")
}

func (p *page) sectionHeading(title string) {
	p.w("<div class=\"m\" style=\"margin:26px 0 8px;font-size:11px;line-height:16px;font-weight:700;letter-spacing:.08em;text-transform:uppercase;color:#5b6b69;\">", esc(title), "</div>")
}

func (p *page) empty(msg string) {
	p.w("<p class=\"f\" style=\"margin:0;font-size:13px;line-height:19px;color:#8a9896;\">", esc(msg), "</p>")
}

func (p *page) more(total, shown int) {
	if total > shown {
		p.w("<p class=\"f\" style=\"margin:8px 0 0;font-size:12px;line-height:18px;color:#8a9896;\">", esc(strconv.Itoa(total-shown)), " more in Harbor.</p>")
	}
}

func flaggedPill(inner string) string {
	return "<span class=\"warn\" style=\"display:inline-block;padding:0 7px;border-radius:9px;font-size:11px;line-height:18px;font-weight:700;color:#b42318;background:#fef0ee;\">" + inner + "</span>"
}

func (p *page) stat(label, value string, first bool) {
	border := "border-left:1px solid #edf1f0;padding-left:14px;"
	if first {
		border = ""
	}
	p.w("<td class=\"ln\" width=\"34%\" valign=\"top\" style=\"", border, "\">",
		"<div class=\"m\" style=\"font-size:11px;line-height:16px;font-weight:600;letter-spacing:.06em;text-transform:uppercase;color:#5b6b69;\">", esc(label), "</div>",
		"<div class=\"t\" style=\"margin-top:2px;font-size:20px;line-height:26px;font-weight:700;color:#14201f;font-variant-numeric:tabular-nums;\">", esc(value), "</div></td>")
}

// row writes one list row. mainHTML, subHTML and rightHTML are trusted HTML,
// callers escape user data before passing it in.
func (p *page) row(first bool, mainHTML, subHTML, rightHTML string) {
	line := "border-top:1px solid #edf1f0;"
	if first {
		line = ""
	}
	p.w("<tr><td class=\"ln t\" valign=\"top\" style=\"padding:10px 0;", line, "font-size:14px;line-height:20px;color:#14201f;word-break:break-word;overflow-wrap:anywhere;\">", mainHTML)
	if subHTML != "" {
		p.w("<div class=\"m\" style=\"font-size:12px;line-height:17px;color:#5b6b69;word-break:break-word;overflow-wrap:anywhere;\">", subHTML, "</div>")
	}
	p.w("</td>")
	if rightHTML != "" {
		p.w("<td class=\"ln m\" align=\"right\" valign=\"top\" style=\"padding:10px 0 10px 14px;", line, "font-size:13px;line-height:20px;color:#5b6b69;white-space:nowrap;font-variant-numeric:tabular-nums;\">", rightHTML, "</td>")
	}
	p.w("</tr>")
}

// dayBars draws one horizontal bar per day with plain table cells.
func (p *page) dayBars(c ChildReport) {
	peak := 0
	for _, d := range c.Days {
		peak = max(peak, d.ActiveSec)
	}
	p.w("<table role=\"presentation\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\">")
	for _, d := range c.Days {
		pct := 0
		if peak > 0 && d.ActiveSec > 0 {
			pct = min(100, max(2, d.ActiveSec*100/peak))
		}
		value := "<span class=\"t\" style=\"color:#14201f;\">" + esc(formatDuration(d.ActiveSec)) + "</span>"
		if d.ActiveSec == 0 {
			value = "<span class=\"f\" style=\"color:#8a9896;\">0m</span>"
		}
		p.w("<tr>",
			"<td class=\"m\" width=\"64\" valign=\"middle\" style=\"width:64px;padding:5px 0;font-size:13px;line-height:18px;color:#5b6b69;white-space:nowrap;\">", esc(dayLabel(d.Date)), "</td>",
			"<td valign=\"middle\" style=\"padding:5px 10px 5px 0;\">", barHTML(pct), "</td>",
			"<td align=\"right\" valign=\"middle\" width=\"72\" style=\"width:72px;padding:5px 0;font-size:13px;line-height:18px;white-space:nowrap;font-variant-numeric:tabular-nums;\">", value, "</td>",
			"</tr>")
	}
	p.w("</table>")
}

// barHTML is a track with a filled part pct percent wide.
func barHTML(pct int) string {
	const cell = "height:8px;line-height:8px;font-size:0;"
	var b strings.Builder
	b.WriteString("<table role=\"presentation\" class=\"tk\" width=\"100%\" cellpadding=\"0\" cellspacing=\"0\" style=\"background:#e9eeed;border-radius:4px;\"><tr>")
	if pct > 0 {
		b.WriteString("<td class=\"bar\" width=\"" + strconv.Itoa(pct) + "%\" style=\"width:" + strconv.Itoa(pct) + "%;" + cell + "background:#0f766e;border-radius:4px;\">&nbsp;</td>")
	}
	if pct < 100 {
		b.WriteString("<td style=\"" + cell + "\">&nbsp;</td>")
	}
	b.WriteString("</tr></table>")
	return b.String()
}
