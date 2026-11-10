// REST routes of docs/api-reference.txt (everything except the agent endpoints and the SSE stream).

import { readFileSync } from 'node:fs';
import { createECDH, randomInt } from 'node:crypto';
import { fileURLToPath } from 'node:url';
import { CATEGORY_PRESETS } from './catalog.mjs';
import { PACKS, packById, packOut, saveEdit } from './packs.mjs';
import * as auth from './auth.mjs';
import { resetMock } from './live.mjs';
import { buildReport, renderReportHtml } from './report.mjs';
import { buildStats } from './stats.mjs';
import {
  DURATIONS,
  S,
  accountOf,
  addGrant,
  assignUnassigned,
  decideRequest,
  deviceById,
  deviceLive,
  emitDevice,
  eventOut,
  hooks,
  newProfile,
  normalizeHost,
  overview,
  PALETTE,
  profileById,
  profileOut,
  syncAll,
  tz,
  usersOfProfile,
} from './store.mjs';
import { applyProfileBody, applySettingsBody } from './validate.mjs';
import { HttpError, addDaysKey, b64url, dateKey, dayStart, rt } from './util.mjs';

export class Resp {
  constructor(status, body, headers = {}) {
    this.status = status;
    this.body = body;
    this.headers = headers;
  }
}

const bad = (msg) => new HttpError(400, msg);
const notFound = (what) => new HttpError(404, `${what} not found`);

// A valid P-256 uncompressed public key (65 bytes), generated once per process.
const PUSH_KEY = (() => {
  const e = createECDH('prime256v1');
  e.generateKeys();
  return b64url(e.getPublicKey());
})();

const FRAMES = [1, 2, 3].flatMap((n) => {
  try {
    return [readFileSync(fileURLToPath(new URL(`./frames/frame-${n}.jpg`, import.meta.url)))];
  } catch {
    return [];
  }
});

// ---------------------------------------------------------------- helpers

const num = (v) => (v === undefined || v === null || v === '' ? undefined : Number(v));
const profileOr404 = (id) => {
  const p = profileById(id);
  if (!p) throw notFound('Profile');
  return p;
};
const deviceOr404 = (id) => {
  const d = deviceById(id);
  if (!d) throw notFound('Device');
  return d;
};
const categoryOr404 = (name) => {
  const c = S.categories.find((x) => x.name === name);
  if (!c) throw notFound('Category');
  return c;
};
const bool = (v, field) => {
  if (typeof v !== 'boolean') throw bad(`${field} must be true or false`);
  return v;
};

function profileChanged(p, extra = []) {
  syncAll(Date.now(), [p.id, ...extra]);
  return profileOut(p);
}

function categoryOut(c) {
  return { name: c.name, label: c.label, description: c.description, count: c.count, source: c.source, updatedAt: c.updatedAt, importing: Boolean(c.importing), lastError: c.lastError || '' };
}

function settingsOut() {
  return { ...S.settings, push: { configured: true, subscriptions: S.pushSubs.length }, keywordPacks: { ...S.packRelease } };
}

function pairingCode() {
  const abc = 'ABCDEFGHJKMNPQRSTUVWXYZ23456789';
  const part = () => Array.from({ length: 4 }, () => abc[randomInt(abc.length)]).join('');
  return `${part()}-${part()}`;
}

// ---------------------------------------------------------------- route table

const routes = [];
const route = (method, path, handler, opts = {}) => {
  const keys = [];
  const re = new RegExp(
    '^' + path.replace(/:([a-z]+)/gi, (_, k) => (keys.push(k), '([^/]+)')).replace(/\./g, '\\.') + '$',
  );
  routes.push({ method, re, keys, handler, public: opts.public === true });
};

// Session and accounts

/** The reply to every sign-in: the parent, and a new session cookie that replaces the one the request came with. */
const signedIn = (c, user, extra = {}) => new Resp(200, { user: auth.publicUser(user), ...extra }, { 'Set-Cookie': auth.sessionCookie(auth.startSession(user, c)) });

/** A route that creates a way into an account or takes it over: it needs a recent sign-in or confirmation. */
const fresh = (handler) => (c) => {
  auth.requireFresh(c.user, c.token);
  return handler(c);
};

route('GET', '/api/session', (c) => ({ user: c.user ? auth.publicUser(c.user) : null, needsSetup: auth.needsSetup(), ...(auth.setupTokenRequired() ? { setupTokenRequired: true } : {}), ...(c.user ? auth.signInState(c.user) : {}) }), { public: true });

route(
  'POST',
  '/api/setup',
  (c) => {
    auth.checkSetupToken(c.body);
    if (!auth.needsSetup()) throw new HttpError(409, 'Harbor is already set up');
    return signedIn(c, auth.createUser(c.body));
  },
  { public: true },
);

route('POST', '/api/login/identify', (c) => auth.identify(c, c.body), { public: true });
route('POST', '/api/login', (c) => signedIn(c, auth.login(c, c.body)), { public: true });

route(
  'POST',
  '/api/logout',
  (c) => {
    auth.endSession(c.token);
    return new Resp(200, { ok: true }, { 'Set-Cookie': auth.clearCookie() });
  },
  { public: true },
);

route('GET', '/api/users', () => auth.listUsers());
route('POST', '/api/users', fresh((c) => {
  const u = auth.createUser(c.body);
  return { id: u.id, name: u.name, email: u.email, createdAt: u.createdAt, ...auth.signInState(u) };
}));
route('DELETE', '/api/users/:id', fresh((c) => {
  auth.deleteUser(c.params.id, c.user, c);
  return { ok: true };
}));
route('POST', '/api/users/:id/reset-login', fresh((c) => auth.resetLogin(c.user, c, c.params.id)));
route('POST', '/api/password', (c) => {
  auth.changePassword(c.user, c.body.current, c.body.next);
  // A new password ends every session; this browser gets a fresh one.
  return new Resp(200, { ok: true }, { 'Set-Cookie': auth.sessionCookie(auth.rotateSessions(c.user, c)) });
});
route('PUT', '/api/account/password-login', (c) => {
  if (c.body.enabled === true) auth.requireFresh(c.user, c.token);
  const out = auth.setPasswordLogin(c.user, c.body, c);
  // Turning password sign-in on ends every session; this browser gets a fresh one.
  return out.passwordLogin ? new Resp(200, out, { 'Set-Cookie': auth.sessionCookie(auth.rotateSessions(c.user, c)) }) : out;
});

route('GET', '/api/sessions', (c) => auth.listSessions(c.user, c.token));
route('DELETE', '/api/sessions/:id', (c) => {
  const own = auth.revokeSession(c.user, c.params.id, c);
  return new Resp(200, { ok: true }, own ? { 'Set-Cookie': auth.clearCookie() } : {});
});
route('POST', '/api/sessions/sign-out-everywhere', fresh((c) => {
  auth.signOutEverywhere(c.user, c);
  return new Resp(200, { ok: true }, { 'Set-Cookie': auth.clearCookie() });
}));
route('POST', '/api/reauth', (c) => {
  auth.reauthPassword(c.user, c.body, c);
  return { ok: true };
});
route('POST', '/api/reauth/passkey/begin', (c) => auth.reauthPasskeyBegin(c.user, c.host));
route('POST', '/api/reauth/passkey/finish', (c) => {
  auth.reauthPasskeyFinish(c.user, c.body, c);
  return { ok: true };
});
route('GET', '/api/audit', (c) => {
  const limit = Number(c.query.get('limit') ?? 50);
  if (!Number.isInteger(limit) || limit < 1 || limit > 200) throw new HttpError(400, 'limit must be a number between 1 and 200.');
  return auth.listAudit(limit);
});

// Passkeys and invitations
route('GET', '/api/passkeys', (c) => auth.listPasskeys(c.user));
route('POST', '/api/passkeys/register/begin', (c) => auth.registerBegin(c.user, c.host, c.body));
route('POST', '/api/passkeys/register/finish', (c) => auth.registerFinish(c.user, c.body, c));
route('DELETE', '/api/passkeys/:id', fresh((c) => {
  auth.deletePasskey(c.user, c.params.id, c);
  return { ok: true };
}));
route('POST', '/api/login/passkey/begin', (c) => auth.loginBegin(c, c.body), { public: true });
route('POST', '/api/login/passkey/finish', (c) => signedIn(c, auth.loginFinish(c, c.body)), { public: true });
route('POST', '/api/invites', fresh((c) => auth.createInvite(c.user, c, c.body)));
route('GET', '/api/invites/:token', (c) => auth.inviteInfo(c, c.params.token), { public: true });
route('POST', '/api/invites/:token/accept', (c) => {
  const u = auth.acceptInvite(c, c.params.token, c.body);
  return signedIn(c, u, auth.signInState(u));
}, { public: true });

// Overview
route('GET', '/api/overview', () => overview());

// Profiles
route('GET', '/api/profiles', () => S.profiles.map((p) => profileOut(p)));

route('POST', '/api/profiles', (c) => {
  const name = typeof c.body.name === 'string' ? c.body.name.trim() : '';
  if (!name || name.length > 40) throw bad('Enter a name (up to 40 characters)');
  if (c.body.color !== undefined && !PALETTE.includes(c.body.color)) throw bad(`color must be one of ${PALETTE.join(', ')}`);
  const p = newProfile(name, c.body.color);
  S.profiles.push(p);
  S.usageDays[p.id] = {};
  for (const dev of assignUnassigned()) emitDevice(dev);
  hooks.emit('profile', { id: p.id });
  return profileOut(p);
});

route('GET', '/api/profiles/:id', (c) => profileOut(profileOr404(c.params.id)));

route('PUT', '/api/profiles/:id', (c) => {
  const p = profileOr404(c.params.id);
  applyProfileBody(p, c.body);
  return profileChanged(p);
});

route('DELETE', '/api/profiles/:id', (c) => {
  const p = profileOr404(c.params.id);
  S.profiles = S.profiles.filter((x) => x.id !== p.id);
  delete S.usageDays[p.id];
  for (const dev of S.devices) for (const a of dev.accounts) if (a.profileId === p.id) a.profileId = null;
  if (S.settings.defaultProfileId === p.id) S.settings.defaultProfileId = null;
  assignUnassigned();
  syncAll(Date.now(), [p.id]);
  return { ok: true };
});

route('POST', '/api/profiles/:id/lock', (c) => {
  const p = profileOr404(c.params.id);
  p.locked = bool(c.body.locked, 'locked');
  return profileChanged(p);
});

route('POST', '/api/profiles/:id/bonus', (c) => {
  const p = profileOr404(c.params.id);
  const m = c.body.minutes;
  if (typeof m !== 'number' || !Number.isFinite(m) || Math.abs(m) > 1440) throw bad('minutes must be a number between -1440 and 1440');
  const today = dateKey(Date.now(), tz());
  if (p.bonusDate !== today) {
    p.bonusDate = today;
    p.bonusMinutes = 0;
  }
  p.bonusMinutes = Math.max(0, p.bonusMinutes + Math.trunc(m));
  return profileChanged(p);
});

route('POST', '/api/profiles/:id/message', (c) => {
  const p = profileOr404(c.params.id);
  const text = typeof c.body.text === 'string' ? c.body.text.trim() : '';
  if (!text) throw bad('Write a message first');
  if (text.length > 280) throw bad('Messages can be at most 280 characters');
  const delivered = S.devices.filter((d) => d.online && usersOfProfile(d, p.id).length > 0).length;
  return { delivered };
});

route('POST', '/api/profiles/:id/grants', (c) => {
  const p = profileOr404(c.params.id);
  const host = normalizeHost(c.body.host);
  if (!DURATIONS.includes(c.body.duration)) throw bad('duration must be 15m, 1h, today or always');
  addGrant(p, host, c.body.duration);
  return profileChanged(p);
});

route('DELETE', '/api/profiles/:id/grants/:host', (c) => {
  const p = profileOr404(c.params.id);
  const host = c.params.host.toLowerCase().replace(/^www\./, '');
  if (!p.grants.some((g) => g.host === host)) throw notFound('Grant');
  p.grants = p.grants.filter((g) => g.host !== host);
  return profileChanged(p);
});

// Devices
route('GET', '/api/devices', () => S.devices.map(deviceLive));

route('PATCH', '/api/devices/:id', (c) => {
  const dev = deviceOr404(c.params.id);
  const name = typeof c.body.name === 'string' ? c.body.name.trim() : '';
  if (!name || name.length > 40) throw bad('Enter a device name (up to 40 characters)');
  dev.name = name;
  emitDevice(dev);
  return deviceLive(dev);
});

route('DELETE', '/api/devices/:id', (c) => {
  const dev = deviceOr404(c.params.id);
  S.devices = S.devices.filter((d) => d.id !== dev.id);
  syncAll(Date.now(), dev.accounts.map((a) => a.profileId).filter(Boolean));
  return { ok: true };
});

route('PUT', '/api/devices/:id/accounts/:user', (c) => {
  const dev = deviceOr404(c.params.id);
  const user = c.params.user.toLowerCase();
  const a = accountOf(dev, user);
  if (!a) throw notFound('Account');
  const pid = c.body.profileId;
  if (pid !== null && typeof pid !== 'string') throw bad('profileId must be a profile id or null');
  if (c.body.parent !== undefined && typeof c.body.parent !== 'boolean') throw bad('parent must be true or false');
  if (pid !== null && !profileById(pid)) throw notFound('Profile');
  const before = a.profileId;
  a.profileId = pid;
  a.parent = pid === null && c.body.parent === true;
  a.manual = true;
  syncAll(Date.now(), [before, pid].filter(Boolean));
  return deviceLive(dev);
});

const PAIRING_TTL = 15 * 60_000;
const pairings = new Map(); // code -> expiresAt

route('POST', '/api/pairing', () => {
  const code = pairingCode();
  const expiresAt = Date.now() + PAIRING_TTL;
  pairings.set(code, expiresAt);
  return {
    code,
    expiresAt,
    serverUrl: 'http://localhost:5173',
    downloads: {
      windows: '/downloads/harbor-windows-amd64.zip?v=1',
      windowsArm64: '/downloads/harbor-windows-arm64.zip?v=1',
      darwinArm64: '/downloads/harbor-darwin-arm64.tar.gz?v=1',
      darwinAmd64: '/downloads/harbor-darwin-amd64.tar.gz?v=1',
    },
    install: {
      windows: `/api/install/windows?code=${code}`,
      mac: `/api/install/mac?code=${code}`,
    },
  };
});

// The real server answers GET and HEAD alike; the mock hands out a stub script.
const INSTALL_FILES = { windows: 'harbor-install.cmd', mac: 'harbor-install.command' };
for (const method of ['GET', 'HEAD']) {
  route(
    method,
    '/api/install/:os',
    (c) => {
      const file = INSTALL_FILES[c.params.os];
      const code = c.query.get('code') ?? '';
      const expiresAt = /^[A-Z0-9]{4}-[A-Z0-9]{4}$/.test(code) ? pairings.get(code) : undefined;
      if (!file || expiresAt === undefined || expiresAt <= Date.now()) {
        return new Resp(404, 'This link has expired or was already used. Open Add a computer in the Harbor app to get a new one.\n', {
          'Content-Type': 'text/plain; charset=utf-8',
        });
      }
      return new Resp(200, `echo Mock Harbor installer for code ${code}\n`, {
        'Content-Type': 'application/octet-stream',
        'Content-Disposition': `attachment; filename="${file}"`,
      });
    },
    { public: true },
  );
}

route('POST', '/api/devices/:id/screen', (c) => {
  const dev = deviceOr404(c.params.id);
  const on = bool(c.body.on, 'on');
  if (on) dev.screenUntil = Date.now();
  else dev.screenUntil = 0;
  if (dev.online && dev.state) {
    dev.state.screenOn = on;
    emitDevice(dev);
  }
  return { ok: true, online: dev.online };
});

route('GET', '/api/devices/:id/screen.jpg', (c) => {
  const dev = deviceOr404(c.params.id);
  if (!dev.online) throw notFound('Frame');
  if (dev.screenUntil === 0 || Date.now() - dev.screenUntil > 60_000) throw new HttpError(404, 'No frame yet. Start live view first.');
  if (FRAMES.length === 0) throw new HttpError(404, 'No frames on disk. Run: node web/mock/make-frames.mjs');
  const frame = FRAMES[dev.frameIdx++ % FRAMES.length];
  return new Resp(200, frame, { 'Content-Type': 'image/jpeg', 'Cache-Control': 'no-store', 'X-Frame-Ts': String(Date.now()) });
});

// Permission requests
route('GET', '/api/requests', (c) => {
  const status = c.query.get('status') ?? 'pending';
  if (status !== 'pending' && status !== 'all') throw bad('status must be "pending" or "all"');
  const limit = Math.min(200, Math.max(1, num(c.query.get('limit')) || 50));
  return S.requests
    .filter((r) => status === 'all' || r.status === 'pending')
    .sort((a, b) => b.createdAt - a.createdAt)
    .slice(0, limit);
});

route('POST', '/api/requests/:id/decide', (c) => decideRequest(c.params.id, c.body.decision, c.body.duration, c.body.minutes, c.user.name));

// Activity
route('GET', '/api/events', (c) => {
  const q = c.query;
  const limit = Math.min(200, Math.max(1, Math.trunc(num(q.get('limit')) || 60)));
  const before = num(q.get('before'));
  const from = num(q.get('from'));
  const to = num(q.get('to'));
  const profile = q.get('profile') || '';
  const device = q.get('device') || '';
  const needle = (q.get('q') || '').toLowerCase();
  const kinds = (q.get('kinds') || '')
    .split(',')
    .map((k) => k.trim())
    .filter(Boolean);
  const wanted = kinds.length ? new Set(kinds) : null;
  for (const n of [before, from, to]) if (Number.isNaN(n)) throw bad('before, from and to must be numbers');

  const out = [];
  let more = false;
  for (let i = S.events.length - 1; i >= 0; i--) {
    const e = S.events[i];
    if (before !== undefined && e.seq >= before) continue;
    if (e.kind === 'usage') continue;
    if (wanted && !wanted.has(e.kind)) continue;
    if (profile && e.profileId !== profile) continue;
    if (device && e.deviceId !== device) continue;
    if (from !== undefined && e.ts < from) continue;
    if (to !== undefined && e.ts > to) continue;
    if (needle && !JSON.stringify(e.data).toLowerCase().includes(needle)) continue;
    if (out.length === limit) {
      more = true;
      break;
    }
    out.push(eventOut(e));
  }
  return { events: out, next: more ? out[out.length - 1].seq : null };
});

// Stats for the Home charts
route('GET', '/api/stats', (c) => buildStats({ profileId: c.query.get('profile') || '', days: c.query.has('days') ? Number(c.query.get('days')) : 7 }));

// Reports
function reportRange(c) {
  const now = Date.now();
  const to = num(c.query.get('to')) ?? now;
  const from = num(c.query.get('from')) ?? dayStart(addDaysKey(dateKey(now, tz()), -6), tz());
  return { profileId: c.query.get('profile') || '', from, to };
}

route('GET', '/api/report', (c) => buildReport(reportRange(c)));

route('GET', '/api/report.html', (c) => {
  const html = renderReportHtml(buildReport(reportRange(c)), S.settings.publicUrl);
  return new Resp(200, html, { 'Content-Type': 'text/html; charset=utf-8', 'Cache-Control': 'no-store' });
});

route('POST', '/api/report/send', (c) => {
  const { from, to, profile } = c.body;
  if (typeof from !== 'number' || typeof to !== 'number') throw bad('from and to must be milliseconds');
  buildReport({ profileId: profile || '', from, to });
  return { sent: S.settings.report.recipients.length };
});

// Categories
route('GET', '/api/categories', () => S.categories.map(categoryOut));
route('GET', '/api/categories/presets', () => CATEGORY_PRESETS);

route('POST', '/api/categories/:name/import', (c) => {
  const cat = categoryOr404(c.params.name);
  const raw = typeof c.body.url === 'string' ? c.body.url.trim() : '';
  let url;
  try {
    url = new URL(raw);
  } catch {
    throw bad('That does not look like a web address. Paste a full https:// link.');
  }
  if (url.protocol !== 'https:') throw bad('Only https:// links can be imported.');
  if (/bad/i.test(raw)) throw bad(`Could not download that list: ${url.hostname} could not be reached.`);
  cat.source = 'imported';
  cat.count = rt.int(4_000, 90_000);
  cat.updatedAt = Date.now();
  return categoryOut(cat);
});

route('POST', '/api/categories/:name/reset', (c) => {
  const cat = categoryOr404(c.params.name);
  cat.source = 'builtin';
  cat.count = cat.base;
  cat.updatedAt = 0;
  return categoryOut(cat);
});

// Word packs
const packOr404 = (id) => {
  const p = packById(id);
  if (!p) throw notFound('Word list');
  return p;
};
route('GET', '/api/keyword-packs', (c) => PACKS.map((p) => packOut(S, p, c.query.get('words') === '1')));
route('PUT', '/api/keyword-packs/:id', (c) => {
  const pack = packOr404(c.params.id);
  saveEdit(S, pack.id, c.body);
  syncAll(Date.now());
  return packOut(S, pack, true);
});
route('POST', '/api/keyword-packs/:id/reset', (c) => {
  const pack = packOr404(c.params.id);
  delete S.packEdits[pack.id];
  syncAll(Date.now());
  return packOut(S, pack, true);
});

// Settings and notifications
route('GET', '/api/settings', () => settingsOut());
route('PUT', '/api/settings', (c) => {
  const before = S.settings.defaultProfileId;
  applySettingsBody(S.settings, c.body);
  if (S.settings.defaultProfileId !== before) {
    assignUnassigned();
    syncAll(Date.now());
  }
  return settingsOut();
});

route('GET', '/api/push/key', () => ({ publicKey: PUSH_KEY }));

route('POST', '/api/push/subscribe', (c) => {
  const sub = c.body.subscription;
  if (!sub || typeof sub.endpoint !== 'string' || !sub.endpoint.startsWith('https://')) throw bad('subscription.endpoint is required');
  if (!S.pushSubs.some((s) => s.endpoint === sub.endpoint)) {
    S.pushSubs.push({ endpoint: sub.endpoint, label: typeof c.body.label === 'string' ? c.body.label.slice(0, 60) : '' });
  }
  return { ok: true };
});

route('DELETE', '/api/push/subscribe', (c) => {
  if (typeof c.body.endpoint !== 'string') throw bad('endpoint is required');
  S.pushSubs = S.pushSubs.filter((s) => s.endpoint !== c.body.endpoint);
  return { ok: true };
});

route('POST', '/api/push/test', () => ({ sent: S.pushSubs.length }));

// Mock only: reseed everything except parent accounts and re-arm the demo request.
route('POST', '/api/__mock/reset', () => {
  resetMock();
  return { ok: true };
}, { public: true });

// ---------------------------------------------------------------- dispatch

/** Returns Resp | undefined (no route) and throws HttpError. */
export function dispatch(ctx) {
  let pathMatched = false;
  for (const r of routes) {
    const m = r.re.exec(ctx.path);
    if (!m) continue;
    pathMatched = true;
    if (r.method !== ctx.method) continue;
    if (!r.public && !ctx.user) throw new HttpError(401, 'unauthorized');
    ctx.params = {};
    r.keys.forEach((k, i) => (ctx.params[k] = decodeURIComponent(m[i + 1])));
    const result = r.handler(ctx);
    return result instanceof Resp ? result : new Resp(200, result);
  }
  if (pathMatched) {
    if (!ctx.user && !ctx.path.startsWith('/api/session')) throw new HttpError(401, 'unauthorized');
    throw new HttpError(405, 'Method not allowed');
  }
  if (!ctx.user && !isPublicPath(ctx.path)) throw new HttpError(401, 'unauthorized');
  throw new HttpError(404, 'Not found');
}

const isPublicPath = (p) => ['/api/session', '/api/setup', '/api/login'].includes(p) || p.startsWith('/api/agent/');
