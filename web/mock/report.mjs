// Report builder (mirrors internal/report) and the email-style HTML renderer.

import { alertWords } from './packs.mjs';
import { S, profileById, tz, usedFor } from './store.mjs';
import { HttpError, addDaysKey, dateKey, dayStart } from './util.mjs';

const MAX_DAYS = 92;

export function buildReport({ profileId, from, to }) {
  const zone = tz();
  const now = Date.now();
  let profiles = S.profiles;
  if (profileId) {
    const p = profileById(profileId);
    if (!p) throw new HttpError(404, 'Profile not found');
    profiles = [p];
  }
  if (!Number.isFinite(from) || !Number.isFinite(to) || to < from) throw new HttpError(400, 'from and to must be milliseconds with from <= to');

  const firstKey = dateKey(from, zone);
  const lastKey = dateKey(to, zone);
  const keys = [];
  for (let k = firstKey; k <= lastKey; k = addDaysKey(k, 1)) {
    keys.push(k);
    if (keys.length > MAX_DAYS) throw new HttpError(400, `Pick a range of at most ${MAX_DAYS} days`);
  }
  const todayKey = dateKey(now, zone);

  const children = profiles.map((p) => {
    const evs = S.events.filter((e) => e.profileId === p.id && e.ts >= from && e.ts <= to).sort((a, b) => b.ts - a.ts);
    const days = keys.map((date) => ({
      date,
      activeSec: date === todayKey ? usedFor(p) : (S.usageDays[p.id]?.[date] ?? 0),
    }));

    const sites = new Map();
    const apps = new Map();
    const searches = [];
    const blocks = new Map();
    const lastReq = new Map();
    const alerts = [];
    const logins = [];
    const devices = new Set();
    const kws = alertWords(S, p);

    for (const e of evs) {
      devices.add(e.deviceName);
      const d = e.data;
      if (e.kind === 'web') {
        const s = sites.get(d.host) ?? { host: d.host, visits: 0, lastTitle: '' };
        s.visits++;
        if (!s.lastTitle && d.title) s.lastTitle = d.title; // evs is newest first
        sites.set(d.host, s);
      } else if (e.kind === 'app') {
        apps.set(d.app, (apps.get(d.app) ?? 0) + d.seconds);
      } else if (e.kind === 'search') {
        const q = d.query.toLowerCase();
        searches.push({ ts: e.ts, engine: d.engine, query: d.query, flagged: kws.some((k) => q.includes(k)) });
      } else if (e.kind === 'block') {
        const key = `${d.host}|${d.reason}`;
        const b = blocks.get(key) ?? { host: d.host, reason: d.reason, detail: d.detail, count: 0, lastTs: e.ts };
        b.count++;
        blocks.set(key, b);
      } else if (e.kind === 'request') {
        if (!lastReq.has(d.requestId)) lastReq.set(d.requestId, { ts: e.ts, host: d.host, status: d.status, duration: d.duration });
      } else if (e.kind === 'alert') {
        alerts.push({ ts: e.ts, term: d.term, source: d.source, detail: d.detail, pack: d.pack ?? '' });
      } else if (e.kind === 'session' && ['login', 'logout', 'forced-lock'].includes(d.state)) {
        logins.push({ ts: e.ts, user: e.user, device: e.deviceName, state: d.state });
      }
    }

    return {
      profileId: p.id,
      name: p.name,
      activeSec: days.reduce((a, d) => a + d.activeSec, 0),
      days,
      topSites: [...sites.values()].sort((a, b) => b.visits - a.visits).slice(0, 15),
      topApps: [...apps].map(([app, seconds]) => ({ app, seconds })).sort((a, b) => b.seconds - a.seconds).slice(0, 10),
      searches: searches.slice(0, 100),
      blocks: [...blocks.values()].sort((a, b) => b.count - a.count).slice(0, 20),
      requests: [...lastReq.values()].slice(0, 50),
      alerts: alerts.slice(0, 50),
      logins: logins.slice(0, 50),
      devices: [...devices],
    };
  });

  return { from, to, tz: zone, generated: now, children };
}

// ---------------------------------------------------------------- HTML

const esc = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

function dur(sec) {
  const m = Math.round(sec / 60);
  if (m < 60) return `${m}m`;
  return `${Math.floor(m / 60)}h ${String(m % 60).padStart(2, '0')}m`;
}

const fmtDate = (ms, zone) => new Intl.DateTimeFormat('en-GB', { timeZone: zone, day: 'numeric', month: 'short', year: 'numeric' }).format(ms);
const fmtDay = (key, zone) => new Intl.DateTimeFormat('en-GB', { timeZone: zone, weekday: 'short', day: 'numeric', month: 'short' }).format(dayStart(key, zone) + 12 * 3600_000);
const fmtTime = (ms, zone) => new Intl.DateTimeFormat('en-GB', { timeZone: zone, day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(ms);

const STYLE = `
  body{margin:0;padding:0;background:#f4f5f6;color:#1d2328}
  .wrap{background:#f4f5f6}
  .card{background:#ffffff;border:1px solid #e1e5e8;border-radius:10px}
  .muted{color:#66727c}
  .accent{color:#0f766e}
  .bar{background:#0f766e;border-radius:4px;height:10px;line-height:10px;font-size:1px}
  .track{background:#e8ecee;border-radius:4px}
  .btn{background:#0f766e;color:#ffffff !important;text-decoration:none;border-radius:8px;display:inline-block;padding:11px 20px;font-weight:600}
  .flag{color:#b42318;font-weight:600}
  td,th{border-color:#e1e5e8}
  @media (prefers-color-scheme: dark){
    body,.wrap{background:#0f1315 !important;color:#e6eaed !important}
    .card{background:#171c1f !important;border-color:#2a3237 !important}
    .muted{color:#97a3ac !important}
    .accent{color:#5eead4 !important}
    .bar{background:#2dd4bf !important}
    .track{background:#252c30 !important}
    .btn{background:#2dd4bf !important;color:#06201d !important}
    .flag{color:#fda29b !important}
    td,th{border-color:#2a3237 !important}
  }`;

function table(rows, cols) {
  if (rows.length === 0) return '<p class="muted" style="margin:0;font-size:14px">Nothing in this period.</p>';
  const head = cols.map((c) => `<th align="${c.align ?? 'left'}" style="font-size:12px;font-weight:600;padding:6px 8px;border-bottom:1px solid #e1e5e8" class="muted">${esc(c.label)}</th>`).join('');
  const body = rows
    .map((r) => `<tr>${cols.map((c) => `<td align="${c.align ?? 'left'}" style="font-size:14px;padding:7px 8px;border-bottom:1px solid #e1e5e8">${c.cell(r)}</td>`).join('')}</tr>`)
    .join('');
  return `<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="border-collapse:collapse"><tr>${head}</tr>${body}</table>`;
}

const section = (title, inner) => `<tr><td style="padding:18px 20px 6px"><div style="font-size:13px;font-weight:700;letter-spacing:.04em;text-transform:uppercase" class="muted">${esc(title)}</div></td></tr><tr><td style="padding:0 12px 8px">${inner}</td></tr>`;

function childHtml(c, zone) {
  const max = Math.max(1, ...c.days.map((d) => d.activeSec));
  const bars = c.days
    .map((d) => {
      const w = Math.round((d.activeSec / max) * 100);
      return `<tr><td width="84" style="font-size:13px;padding:4px 8px" class="muted">${esc(fmtDay(d.date, zone))}</td><td style="padding:4px 8px"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" class="track"><tr><td width="${w}%" class="bar" style="height:10px;line-height:10px;font-size:1px">&nbsp;</td><td></td></tr></table></td><td width="64" align="right" style="font-size:13px;padding:4px 8px">${dur(d.activeSec)}</td></tr>`;
    })
    .join('');
  const flaggedFirst = [...c.searches].sort((a, b) => Number(b.flagged) - Number(a.flagged));
  return `
<tr><td style="padding:14px 0 0"><table role="presentation" width="100%" cellpadding="0" cellspacing="0" class="card">
  <tr><td style="padding:18px 20px 4px"><div style="font-size:20px;font-weight:700">${esc(c.name)}</div><div class="muted" style="font-size:14px;margin-top:2px">${dur(c.activeSec)} screen time${c.devices.length ? ` on ${esc(c.devices.join(', '))}` : ''}</div></td></tr>
  ${section('Screen time per day', `<table role="presentation" width="100%" cellpadding="0" cellspacing="0">${bars}</table>`)}
  ${section('Top sites', table(c.topSites.slice(0, 8), [{ label: 'Site', cell: (r) => `${esc(r.host)}<div class="muted" style="font-size:12px">${esc(r.lastTitle)}</div>` }, { label: 'Visits', align: 'right', cell: (r) => r.visits }]))}
  ${section('Top apps', table(c.topApps.slice(0, 6), [{ label: 'App', cell: (r) => esc(r.app) }, { label: 'Time', align: 'right', cell: (r) => dur(r.seconds) }]))}
  ${section('Blocked attempts', table(c.blocks.slice(0, 8), [{ label: 'Site', cell: (r) => esc(r.host) }, { label: 'Why', cell: (r) => esc(r.detail ? `${r.reason}: ${r.detail}` : r.reason) }, { label: 'Times', align: 'right', cell: (r) => r.count }]))}
  ${section('Permission requests', table(c.requests, [{ label: 'Site', cell: (r) => esc(r.host) }, { label: 'Outcome', cell: (r) => esc(r.duration ? `${r.status} (${r.duration})` : r.status) }, { label: 'When', align: 'right', cell: (r) => esc(fmtTime(r.ts, zone)) }]))}
  ${section('Searches', table(flaggedFirst.slice(0, 10), [{ label: 'Search', cell: (r) => `<span class="${r.flagged ? 'flag' : ''}">${esc(r.query)}</span>${r.flagged ? ' <span class="flag">(flagged)</span>' : ''}` }, { label: 'Engine', cell: (r) => esc(r.engine) }, { label: 'When', align: 'right', cell: (r) => esc(fmtTime(r.ts, zone)) }]))}
  ${section('Alerts', table(c.alerts, [{ label: 'Term', cell: (r) => `<span class="flag">${esc(r.term)}</span>` }, { label: 'Where', cell: (r) => `${esc(r.source)}: ${esc(r.detail)}` }, { label: 'When', align: 'right', cell: (r) => esc(fmtTime(r.ts, zone)) }]))}
  ${section('Logins', table(c.logins.slice(0, 10), [{ label: 'Event', cell: (r) => esc(r.state) }, { label: 'Device', cell: (r) => esc(r.device) }, { label: 'When', align: 'right', cell: (r) => esc(fmtTime(r.ts, zone)) }]))}
  <tr><td style="height:12px"></td></tr>
</table></td></tr>`;
}

export function renderReportHtml(r, baseUrl) {
  const range = `${fmtDate(r.from, r.tz)} to ${fmtDate(r.to, r.tz)}`;
  const totals = r.children
    .map((c) => `<tr><td style="font-size:15px;padding:3px 0">${esc(c.name)}</td><td align="right" style="font-size:15px;font-weight:600;padding:3px 0">${dur(c.activeSec)}</td></tr>`)
    .join('');
  return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark"><meta name="supported-color-schemes" content="light dark">
<title>Harbor family report</title>
<style>${STYLE}</style></head>
<body style="margin:0;padding:0;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Helvetica,Arial,sans-serif">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" class="wrap"><tr><td align="center" style="padding:20px 12px">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:640px">
  <tr><td class="card" style="padding:22px 22px 18px">
    <div class="accent" style="font-size:13px;font-weight:700;letter-spacing:.06em;text-transform:uppercase">Harbor</div>
    <div style="font-size:24px;font-weight:700;margin:4px 0 2px">Family report</div>
    <div class="muted" style="font-size:14px;margin-bottom:14px">${esc(range)}</div>
    <table role="presentation" width="100%" cellpadding="0" cellspacing="0">${totals}</table>
  </td></tr>
  ${r.children.map((c) => childHtml(c, r.tz)).join('')}
  <tr><td align="center" style="padding:22px 0 8px"><a class="btn" href="${esc(baseUrl)}" style="background:#0f766e;color:#ffffff;text-decoration:none;border-radius:8px;display:inline-block;padding:11px 20px;font-weight:600">Open in Harbor</a></td></tr>
  <tr><td align="center" class="muted" style="font-size:12px;padding:6px 0 14px">Generated ${esc(fmtTime(r.generated, r.tz))}</td></tr>
</table></td></tr></table>
</body></html>`;
}
