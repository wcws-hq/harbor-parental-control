// GET /api/stats: the numbers behind the Home charts (mirrors internal/server/api_stats.go).

import { S, profileById, tz, usedFor } from './store.mjs';
import { HttpError, MIN, addDaysKey, dateKey, dayStart } from './util.mjs';

const MAX_DAYS = 31;
const TOP = 5;

const normHost = (h) => String(h ?? '').trim().toLowerCase().replace(/:\d+$/, '').replace(/\.$/, '');

export function buildStats({ profileId, days }) {
  if (!Number.isInteger(days) || days < 1 || days > MAX_DAYS) throw new HttpError(400, `days must be a number between 1 and ${MAX_DAYS}.`);
  const zone = tz();
  const now = Date.now();
  let profiles = S.profiles;
  if (profileId) {
    const p = profileById(profileId);
    if (!p) throw new HttpError(404, 'Profile not found');
    profiles = [p];
  }
  const ids = new Set(profiles.map((p) => p.id));
  const mine = (e) => (profileId ? e.profileId === profileId : e.profileId !== '');

  // Events per minute for the last hour, ending with the current minute.
  const curMinute = Math.floor(now / MIN);
  const firstMinute = curMinute - 59;
  const perMinute = Array.from({ length: 60 }, (_, i) => ({ t: (firstMinute + i) * MIN, count: 0 }));
  for (const e of S.events) {
    if (e.kind === 'usage' || !mine(e)) continue;
    const i = Math.floor(e.ts / MIN) - firstMinute;
    if (i >= 0 && i < 60) perMinute[i].count++;
  }

  // Active seconds per day, oldest first, today last.
  const todayKey = dateKey(now, zone);
  const out = [];
  for (let i = days - 1; i >= 0; i--) {
    const date = addDaysKey(todayKey, -i);
    out.push({
      date,
      profiles: profiles.map((p) => ({ profileId: p.id, activeSec: date === todayKey ? usedFor(p) : (S.usageDays[p.id]?.[date] ?? 0) })),
    });
  }

  // Today so far, and yesterday up to the same time of day.
  const todayStart = dayStart(todayKey, zone);
  const yStart = dayStart(addDaysKey(todayKey, -1), zone);
  const yEnd = Math.min(yStart + (now - todayStart), todayStart - 1);
  const counters = (from, to) => {
    const c = { blocks: 0, searches: 0, alerts: 0, requests: 0 };
    for (const e of S.events) {
      if (e.ts < from || e.ts > to || !mine(e)) continue;
      if (e.kind === 'block') c.blocks++;
      else if (e.kind === 'search') c.searches++;
      else if (e.kind === 'alert') c.alerts++;
    }
    c.requests = S.requests.filter((r) => ids.has(r.profileId) && r.createdAt >= from && r.createdAt <= to).length;
    return c;
  };

  const visits = new Map();
  const apps = new Map();
  for (const e of S.events) {
    if (e.ts < todayStart || e.ts > now || !mine(e)) continue;
    if (e.kind === 'web') {
      const h = normHost(e.data.host);
      if (h) visits.set(h, (visits.get(h) ?? 0) + 1);
    } else if (e.kind === 'block') {
      const h = normHost(e.data.host);
      if (h) visits.set(h, (visits.get(h) ?? 0) - 1);
    } else if (e.kind === 'app' && e.data.seconds > 0) {
      const key = String(e.data.app).trim().toLowerCase();
      const a = apps.get(key) ?? { app: String(e.data.app).trim(), seconds: 0 };
      a.seconds += e.data.seconds;
      apps.set(key, a);
    }
  }

  return {
    tz: zone,
    generated: now,
    perMinute,
    days: out,
    today: {
      topSites: [...visits]
        .filter(([, n]) => n > 0)
        .map(([host, n]) => ({ host, visits: n }))
        .sort((a, b) => b.visits - a.visits || a.host.localeCompare(b.host))
        .slice(0, TOP),
      topApps: [...apps.values()].sort((a, b) => b.seconds - a.seconds || a.app.localeCompare(b.app)).slice(0, TOP),
      ...counters(todayStart, now),
    },
    yesterday: counters(yStart, yEnd),
  };
}
