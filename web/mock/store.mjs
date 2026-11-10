// In-memory state and the domain logic shared by routes, the live ticker and reports.

import { defaultModes, modesOf } from './packs.mjs';
import { HttpError, MIN, dateKey, endOfDay, hhmm, rt, tzParts } from './util.mjs';

export const PALETTE = ['slate', 'teal', 'amber', 'rose', 'indigo', 'olive', 'clay', 'sky'];
export const CATEGORY_NAMES = ['adult', 'gambling', 'drugs', 'malware', 'proxy-vpn', 'social', 'games', 'video', 'chat'];
export const DURATIONS = ['15m', '1h', 'today', 'always'];

/** live.mjs installs the SSE broadcaster here. */
export const hooks = { emit: () => {} };

export let S = null;
export const setState = (s) => {
  S = s;
};

export const tz = () => S.settings.timezone;
export const emptyRule = () => ({ from: '', to: '', limitMin: 0, off: false });
export const emptySchedule = () => Array.from({ length: 7 }, emptyRule);

// ---------------------------------------------------------------- lookups

export const profileById = (id) => S.profiles.find((p) => p.id === id) ?? null;
export const deviceById = (id) => S.devices.find((d) => d.id === id) ?? null;
export const requestById = (id) => S.requests.find((r) => r.id === id) ?? null;

export function accountOf(dev, user) {
  return dev.accounts.find((a) => a.user === user) ?? null;
}

export function profileOfUser(dev, user) {
  const a = accountOf(dev, user);
  return a?.profileId ? profileById(a.profileId) : null;
}

export function usersOfProfile(dev, profileId) {
  return dev.accounts.filter((a) => a.profileId === profileId).map((a) => a.user);
}

// ---------------------------------------------------------------- account rule

/** The child new standard accounts are monitored as: the chosen one, else the only child, else null. */
export function defaultProfileId() {
  const chosen = S.settings.defaultProfileId;
  if (chosen && profileById(chosen)) return chosen;
  return S.profiles.length === 1 ? S.profiles[0].id : null;
}

/**
 * Maps the standard accounts that have no child and that no parent decided on
 * to the default child. Returns the ids of the devices that changed.
 */
export function assignUnassigned() {
  const def = defaultProfileId();
  const devices = [];
  if (!def) return devices;
  for (const dev of S.devices) {
    let changed = false;
    for (const a of dev.accounts) {
      if (!a.manual && !a.admin && !a.parent && !a.profileId) {
        a.profileId = def;
        changed = true;
      }
    }
    if (changed) devices.push(dev);
  }
  return devices;
}

// ---------------------------------------------------------------- profiles

export function activeGrants(p, now = Date.now()) {
  return p.grants.filter((g) => g.until === 0 || g.until > now);
}

export function profileOut(p, now = Date.now()) {
  return {
    id: p.id,
    name: p.name,
    color: p.color,
    mode: p.mode,
    categories: [...p.categories],
    askCategories: [...p.askCategories],
    blocked: [...p.blocked],
    allowed: [...p.allowed],
    ask: [...p.ask],
    blockKeywords: [...p.blockKeywords],
    alertKeywords: [...p.alertKeywords],
    keywordPacks: modesOf(p),
    safeSearch: p.safeSearch,
    schedule: p.schedule.map((r) => ({ ...r })),
    locked: p.locked,
    bonusDate: p.bonusDate,
    bonusMinutes: p.bonusMinutes,
    grants: activeGrants(p, now).map((g) => ({ ...g })),
  };
}

export function normalizeHost(raw) {
  const h = String(raw ?? '')
    .trim()
    .toLowerCase()
    .replace(/^[a-z]+:\/\//, '')
    .replace(/[/?#].*$/, '')
    .replace(/:\d+$/, '')
    .replace(/^www\./, '');
  if (!/^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$/.test(h)) {
    throw new HttpError(400, 'Enter a valid website like example.com');
  }
  return h;
}

export function addGrant(p, host, duration, now = Date.now()) {
  const until =
    duration === 'always' ? 0 : duration === '15m' ? now + 15 * MIN : duration === '1h' ? now + 60 * MIN : endOfDay(now, tz());
  p.grants = p.grants.filter((g) => g.host !== host && (g.until === 0 || g.until > now));
  p.grants.push({ host, until });
}

export function newProfile(name, color) {
  const used = new Set(S.profiles.map((p) => p.color));
  return {
    id: `pf_${rt.id(8)}`,
    name,
    color: color ?? PALETTE.find((c) => !used.has(c)) ?? PALETTE[S.profiles.length % PALETTE.length],
    mode: 'open',
    categories: ['adult', 'gambling', 'malware', 'proxy-vpn'],
    askCategories: [],
    blocked: [],
    allowed: [],
    ask: [],
    blockKeywords: [],
    alertKeywords: [],
    keywordPacks: defaultModes(),
    safeSearch: true,
    schedule: emptySchedule(),
    locked: false,
    bonusDate: '',
    bonusMinutes: 0,
    grants: [],
  };
}

// ---------------------------------------------------------------- policy

/** Today's limit / window for a profile and the resulting lock reason. */
export function lockInfo(p, usedSec, now = Date.now()) {
  const zone = tz();
  const parts = tzParts(now, zone);
  const rule = p.schedule[parts.dow] ?? emptyRule();
  const nowSec = (parts.hh * 60 + parts.mm) * 60 + parts.ss;

  let limitSec = null;
  if (!rule.off && rule.limitMin > 0) {
    const bonus = p.bonusDate === dateKey(now, zone) ? p.bonusMinutes : 0;
    limitSec = (rule.limitMin + bonus) * 60;
  }

  let windowLeft = null;
  let outside = rule.off;
  const from = hhmm(rule.from);
  const to = hhmm(rule.to);
  if (!rule.off && from !== null && to !== null) {
    const end = rule.to === '23:59' ? 86400 : to * 60;
    outside = nowSec < from * 60 || nowSec >= end;
    windowLeft = end - nowSec;
  }

  let reason = '';
  if (p.locked) reason = 'parent';
  else if (outside) reason = 'schedule';
  else if (limitSec !== null && usedSec >= limitSec) reason = 'limit';

  let secondsLeft = null;
  if (reason) secondsLeft = 0;
  else {
    const parts2 = [];
    if (limitSec !== null) parts2.push(limitSec - usedSec);
    if (windowLeft !== null) parts2.push(windowLeft);
    if (parts2.length) secondsLeft = Math.max(0, Math.min(...parts2));
  }
  return { reason, limitSec, secondsLeft };
}

/** Active seconds today for a profile, summed over online devices. */
export function usedFor(p) {
  let sum = 0;
  for (const dev of S.devices) {
    if (!dev.online || !dev.state) continue;
    for (const user of usersOfProfile(dev, p.id)) sum += dev.state.usedTodaySec[user] ?? 0;
  }
  return sum;
}

/**
 * Recompute lock state and session states of one online device. Writes
 * session events for the active user when the lock reason changed.
 * Returns the profile ids whose lock reason changed.
 */
export function syncDevice(dev, now = Date.now(), silent = false) {
  const changed = new Set();
  if (!dev.online || !dev.state) return changed;
  const st = dev.state;
  for (const s of st.sessions) {
    const prof = profileOfUser(dev, s.user);
    const reason = prof ? lockInfo(prof, usedFor(prof), now).reason : '';
    const prev = dev.lockNow[s.user] ?? '';
    dev.lockNow[s.user] = reason;
    const next = reason ? 'locked' : s.user === st.activeUser ? 'active' : 'disconnected';
    if (s.state !== next) {
      s.state = next;
      s.since = now;
    }
    if (reason !== prev) {
      if (prof) changed.add(prof.id);
      if (!silent && s.user === st.activeUser) {
        if (reason) addEvent(dev.id, s.user, 'session', { state: 'forced-lock', why: reason }, now);
        else addEvent(dev.id, s.user, 'session', { state: 'unlock' }, now);
      }
    }
  }
  const active = dev.lockNow[st.activeUser] ?? '';
  st.locked = active !== '';
  st.lockReason = active;
  st.foreground = active ? undefined : dev.fg;
  st.site = dev.site;
  return changed;
}

/**
 * Re-sync every online device and push resulting profile/device events.
 * quiet: only push when a lock reason actually changed (used by GET /overview).
 */
export function syncAll(now = Date.now(), alsoProfiles = [], quiet = false) {
  const changed = new Set(alsoProfiles);
  for (const dev of S.devices) for (const id of syncDevice(dev, now)) changed.add(id);
  if (quiet && changed.size === 0) return;
  for (const dev of S.devices) if (dev.online) emitDevice(dev);
  for (const id of changed) hooks.emit('profile', { id });
}

// ---------------------------------------------------------------- serializers

export function deviceLive(dev) {
  const st = dev.state;
  return {
    id: dev.id,
    name: dev.name,
    os: dev.os,
    hostname: dev.hostname,
    agentVersion: dev.agentVersion,
    online: dev.online,
    lastSeen: dev.lastSeen,
    pairedAt: dev.pairedAt,
    state: st
      ? {
          ...st,
          sessions: st.sessions.map((s) => {
            const a = accountOf(dev, s.user);
            return { ...s, ...(a?.profileId ? { profileId: a.profileId } : {}) };
          }),
          usedTodaySec: { ...st.usedTodaySec },
          health: { ...st.health, issues: [...st.health.issues] },
        }
      : null,
    accounts: dev.accounts.map((a) => ({ user: a.user, profileId: a.profileId, parent: a.parent, admin: a.admin, auto: !a.manual })),
  };
}

export function emitDevice(dev) {
  hooks.emit('device', deviceLive(dev));
}

export function eventOut(e) {
  const dev = deviceById(e.deviceId);
  return { seq: e.seq, deviceId: e.deviceId, deviceName: dev?.name ?? e.deviceName, profileId: e.profileId, user: e.user, ts: e.ts, kind: e.kind, data: e.data };
}

const ACTIVITY_KINDS = new Set(['web', 'app', 'search', 'session']);

export function lastActiveTs(profileId) {
  for (let i = S.events.length - 1; i >= 0; i--) {
    const e = S.events[i];
    if (e.profileId === profileId && ACTIVITY_KINDS.has(e.kind)) return e.ts;
  }
  return 0;
}

export function profileLive(p, now = Date.now()) {
  const used = usedFor(p);
  const info = lockInfo(p, used, now);

  let best = null;
  let bestRank = 0;
  for (const dev of S.devices) {
    if (!dev.online || !dev.state) continue;
    for (const s of dev.state.sessions) {
      if (profileOfUser(dev, s.user)?.id !== p.id) continue;
      const rank = s.state === 'active' ? 3 : s.state === 'locked' ? 2 : 1;
      if (rank > bestRank) {
        best = { dev, sess: s };
        bestRank = rank;
      }
    }
  }

  const out = {
    profile: profileOut(p, now),
    status: 'offline',
    lockReason: '',
    usedTodaySec: used,
    limitSec: info.limitSec,
    secondsLeft: info.secondsLeft,
    deviceId: null,
    deviceName: null,
    lastActiveTs: 0,
  };
  if (best) {
    const { dev, sess } = best;
    const st = dev.state;
    out.deviceId = dev.id;
    out.deviceName = dev.name;
    if (sess.state === 'locked') {
      out.status = 'locked';
      out.lockReason = dev.lockNow[sess.user] || info.reason;
      out.secondsLeft = 0;
      out.lastActiveTs = lastActiveTs(p.id);
    } else if (sess.state === 'disconnected') {
      // Signed in but not at the console (fast user switching): idle, no foreground.
      out.status = 'idle';
      out.lastActiveTs = lastActiveTs(p.id);
    } else {
      out.status = st.idleSec >= 120 ? 'idle' : 'active';
      if (st.foreground) out.foreground = { ...st.foreground };
      if (st.site) out.site = { ...st.site };
      out.lastActiveTs = st.ts - st.idleSec * 1000;
    }
  } else {
    out.lastActiveTs = lastActiveTs(p.id);
  }
  return out;
}

export function overview(now = Date.now()) {
  syncAll(now, [], true);
  const unassigned = [];
  for (const dev of S.devices) {
    for (const a of dev.accounts) {
      if (!a.profileId && !a.parent) unassigned.push({ deviceId: dev.id, deviceName: dev.name, user: a.user });
    }
  }
  return {
    profiles: S.profiles.map((p) => profileLive(p, now)),
    devices: S.devices.map(deviceLive),
    pending: S.requests.filter((r) => r.status === 'pending').sort((a, b) => b.createdAt - a.createdAt),
    unassigned,
  };
}

// ---------------------------------------------------------------- events

/** Store an event, push it to SSE clients (never for kind usage). */
export function addEvent(deviceId, user, kind, data, ts = Date.now()) {
  const dev = deviceById(deviceId);
  const a = dev ? accountOf(dev, user) : null;
  const ev = {
    seq: ++S.seq,
    deviceId,
    deviceName: dev?.name ?? '',
    profileId: a?.profileId ?? '',
    user,
    ts,
    kind,
    data,
  };
  S.events.push(ev);
  if (kind !== 'usage') hooks.emit('activity', eventOut(ev));
  return ev;
}

// ---------------------------------------------------------------- requests

export function createRequest({ profileId, deviceId, host = '', url = '', title = '', note = '', kind = 'site', minutes = 0 }, now = Date.now()) {
  const p = profileById(profileId);
  const dev = deviceById(deviceId);
  const row = {
    id: `rq_${rt.id(8)}`,
    profileId,
    profileName: p?.name ?? '',
    deviceId,
    deviceName: dev?.name ?? '',
    host,
    url,
    title,
    note,
    kind,
    minutes,
    status: 'pending',
    duration: '',
    createdAt: now,
    decidedAt: 0,
    decidedBy: '',
  };
  S.requests.push(row);
  const user = dev && p ? (usersOfProfile(dev, profileId)[0] ?? '') : '';
  addEvent(deviceId, user, 'request', { requestId: row.id, host, status: 'pending', duration: '', decidedBy: '' }, now);
  hooks.emit('request', row);
  return row;
}

export function decideRequest(id, decision, duration, minutes, decidedBy, now = Date.now()) {
  const row = requestById(id);
  if (!row) throw new HttpError(404, 'Request not found');
  if (row.status !== 'pending') throw new HttpError(409, 'This request has already been answered');
  if (decision !== 'allow' && decision !== 'deny') throw new HttpError(400, 'decision must be "allow" or "deny"');
  const timeRequest = row.kind === 'time';
  if (decision === 'allow' && !timeRequest && !DURATIONS.includes(duration)) {
    throw new HttpError(400, 'Choose how long to allow it: 15m, 1h, today or always');
  }
  if (decision === 'allow' && timeRequest && !(Number.isInteger(minutes) && minutes >= 5 && minutes <= 480)) {
    throw new HttpError(400, 'Choose between 5 and 480 minutes');
  }
  const p = profileById(row.profileId);
  row.status = decision === 'allow' ? 'allowed' : 'denied';
  row.duration = decision === 'allow' && !timeRequest ? duration : '';
  if (decision === 'allow' && timeRequest) row.minutes = minutes;
  row.decidedAt = now;
  row.decidedBy = decidedBy;
  if (decision === 'allow' && p) {
    if (timeRequest) {
      const today = dateKey(now, tz());
      if (p.bonusDate !== today) {
        p.bonusDate = today;
        p.bonusMinutes = 0;
      }
      p.bonusMinutes += minutes;
    } else {
      addGrant(p, normalizeHost(row.host), duration, now);
    }
  }
  const dev = deviceById(row.deviceId);
  const user = dev && p ? (usersOfProfile(dev, p.id)[0] ?? '') : '';
  addEvent(row.deviceId, user, 'request', { requestId: row.id, host: row.host, status: row.status, duration: row.duration, decidedBy }, now);
  hooks.emit('request', row);
  syncAll(now, p ? [p.id] : []);
  return row;
}
