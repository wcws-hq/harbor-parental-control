// Parent accounts, sessions, passkeys, invitations and the audit log. Login
// throttling too. Survives /api/__mock/reset.
//
// Passkeys: the ceremonies return correctly shaped options and accept any
// credential with an id, so a real browser (or a virtual authenticator) can
// walk the whole UI flow. Nothing is cryptographically verified here.
//
// Functions that act for a request take `meta`: the request context of
// routes.mjs, of which this module reads { ip, ua, host, token }.

import { createHmac, randomBytes, scryptSync, timingSafeEqual } from 'node:crypto';
import { DAY, HttpError, MIN } from './util.mjs';

export const COOKIE = 'harbor_session';
const SESSION_ABSOLUTE = 30 * DAY;
const SESSION_IDLE = 14 * DAY;
const MAX_FAILS = 5; // failures per IP and email before the first lock
const LOCKS = [1, 2, 5, 15, 60].map((m) => m * MIN); // lock after the 5th, 6th, 7th, 8th and every later failure
const FAIL_MEMORY = 60 * MIN; // a quiet hour starts the failure count over
const INVITE_TTL = DAY;
const CEREMONY_TTL = 5 * MIN;
const MAX_PASSKEYS = 20;
const MAX_INVITES = 20;
const REAUTH_WINDOW = Number(process.env.MOCK_REAUTH_SECONDS || 600) * 1000;
const SETUP_TOKEN = process.env.MOCK_SETUP_TOKEN ?? '';
const TOO_MANY = 'Too many sign-in attempts. Try again in a moment.';
const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

export const DEMO = { name: 'Hana Rahman', email: 'hana@example.org', password: 'harbor-demo-1' };

const UA = {
  iphone: 'Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1',
  windows: 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36',
  android: 'Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Mobile Safari/537.36',
};

const users = [];
const sessions = new Map(); // token -> { id, userId, createdAt, lastUsedAt, ip, device }
const fails = new Map(); // key -> { count, until, last }
const windows = new Map(); // bucket -> request times
const ceremonies = new Map(); // id -> { kind, userId, label, expires }
const invites = new Map(); // token -> { name, email, userId, createdBy, expires, used }
const audit = [];
let auditSeq = 0;
const decoyKey = randomBytes(32);

function hash(password) {
  const salt = randomBytes(16);
  return `${salt.toString('hex')}:${scryptSync(password, salt, 32).toString('hex')}`;
}

function verify(password, stored) {
  const [salt, key] = stored.split(':');
  const got = scryptSync(password, Buffer.from(salt, 'hex'), 32);
  return timingSafeEqual(got, Buffer.from(key, 'hex'));
}

const newId = () => `u_${randomBytes(4).toString('hex')}`;
const normEmail = (v) => (typeof v === 'string' ? v.trim().toLowerCase() : '');

/** actor: a parent, or the email that was tried for a failed sign-in. */
function logAudit(actor, kind, detail, meta = {}, ts = Date.now()) {
  audit.unshift({ id: ++auditSeq, ts, actor: typeof actor === 'string' ? actor : actor.name, kind, detail, ip: meta.ip ?? '', ua: meta.ua ?? '', attempts: 1 });
  if (audit.length > 500) audit.length = 500;
}

const passkey = (label, ago, used, synced) => ({
  id: `pk_${randomBytes(4).toString('hex')}`,
  credId: randomBytes(16).toString('base64url'),
  label,
  createdAt: Date.now() - ago,
  lastUsedAt: used ? Date.now() - used : 0,
  synced,
});

// ---------------------------------------------------------------- devices

const BROWSERS = [
  [/Edg\//, 'Edge'],
  [/OPR\//, 'Opera'],
  [/Firefox|FxiOS/, 'Firefox'],
  [/Chrome|CriOS/, 'Chrome'],
  [/Safari/, 'Safari'],
];
const SYSTEMS = [
  [/iPhone/, 'iPhone'],
  [/iPad/, 'iPad'],
  [/Android/, 'Android'],
  [/Windows/, 'Windows'],
  [/Macintosh|Mac OS X/, 'Mac'],
  [/CrOS/, 'ChromeOS'],
  [/Linux/, 'Linux'],
];

/** A readable label for a User-Agent, such as "Safari on iPhone". */
export function deviceLabel(ua) {
  const text = typeof ua === 'string' ? ua : '';
  const browser = BROWSERS.find(([re]) => re.test(text))?.[1];
  const system = SYSTEMS.find(([re]) => re.test(text))?.[1];
  if (browser && system) return `${browser} on ${system}`;
  return browser ?? system ?? 'Unknown device';
}

// ---------------------------------------------------------------- seed

function seedSession(user, ua, ip, createdAgo, usedAgo) {
  const now = Date.now();
  sessions.set(randomBytes(24).toString('base64url'), { id: `s_${randomBytes(4).toString('hex')}`, userId: user.id, createdAt: now - createdAgo, lastUsedAt: now - usedAgo, reauthAt: 0, ip, device: deviceLabel(ua) });
}

/**
 * fresh: no parent at all (first-run setup). withPasskeys: the demo parent
 * already has passkeys and a second and third parent exist, to show every state.
 * Either way the demo parent has two other signed-in browsers to list and revoke.
 */
export function seedUsers(fresh, withPasskeys = false) {
  users.length = 0;
  audit.length = 0;
  sessions.clear();
  fails.clear();
  windows.clear();
  invites.clear();
  ceremonies.clear();
  if (fresh) return;
  const hana = { id: 'u_hana01', name: DEMO.name, email: DEMO.email, pw: hash(DEMO.password), passwordLogin: true, passkeys: [], createdAt: Date.now() - 120 * DAY };
  users.push(hana);
  seedSession(hana, UA.iphone, '203.0.113.24', 20 * DAY, 90 * MIN);
  seedSession(hana, UA.windows, '198.51.100.7', 9 * DAY, 3 * DAY);
  if (!withPasskeys) return;
  hana.passkeys.push(passkey('iPhone', 40 * DAY, 90 * MIN, true), passkey('MacBook', 12 * DAY, 3 * DAY, true));
  users.push(
    { id: 'u_omar02', name: 'Omar Rahman', email: 'omar@example.org', pw: hash('harbor-demo-2'), passwordLogin: true, passkeys: [passkey('Pixel', 20 * DAY, 5 * 60 * MIN, true)], createdAt: Date.now() - 60 * DAY },
    { id: 'u_dina03', name: 'Dina Rahman', email: 'dina@example.org', pw: null, passwordLogin: false, passkeys: [], createdAt: Date.now() - 2 * 60 * MIN },
  );
  seedSession(users[1], UA.android, '192.0.2.45', 15 * DAY, 5 * 60 * MIN);
  logAudit(hana, 'passkey_added', 'MacBook', { ip: '198.51.100.7', ua: UA.windows }, Date.now() - 12 * DAY);
  logAudit(users[1], 'login', 'passkey', { ip: '192.0.2.45', ua: UA.android }, Date.now() - 5 * 60 * MIN);
  logAudit(hana, 'invite_created', 'Dina Rahman', { ip: '203.0.113.24', ua: UA.iphone }, Date.now() - 2 * 60 * MIN - MIN);
  logAudit({ name: 'Dina Rahman' }, 'invite_used', 'new parent', { ip: '192.0.2.88', ua: UA.android }, Date.now() - 2 * 60 * MIN);
  logAudit(hana, 'login', 'passkey', { ip: '203.0.113.24', ua: UA.iphone }, Date.now() - 90 * MIN);
  logAudit(DEMO.email, 'login_failed', 'password', { ip: '198.51.100.99', ua: UA.windows }, Date.now() - 27 * MIN);
  logAudit(DEMO.email, 'login_failed', 'password', { ip: '198.51.100.99', ua: UA.windows }, Date.now() - 26 * MIN);
  logAudit(DEMO.email, 'login_alert', DEMO.email, { ip: '198.51.100.99', ua: UA.windows }, Date.now() - 25 * MIN);
}

export const publicUser = (u) => ({ id: u.id, name: u.name, email: u.email });
export const needsSetup = () => users.length === 0;
export const setupTokenRequired = () => needsSetup() && SETUP_TOKEN !== '';

/** First-run setup needs the token when one is configured. */
export function checkSetupToken(body) {
  if (SETUP_TOKEN !== '' && body.setupToken !== SETUP_TOKEN) {
    throw new HttpError(403, 'The setup token is wrong. It is the HARBOR_SETUP_TOKEN setting of the server.');
  }
}
export const signInState = (u) => ({ passkeys: u.passkeys.length, passwordLogin: u.passwordLogin });
export const listUsers = () => users.map((u) => ({ id: u.id, name: u.name, email: u.email, createdAt: u.createdAt, ...signInState(u) }));

const canSignIn = (u) => u.passwordLogin || u.passkeys.length > 0;

export function validateNewUser(body) {
  const name = typeof body.name === 'string' ? body.name.trim() : '';
  const email = normEmail(body.email);
  const password = typeof body.password === 'string' ? body.password : '';
  if (!name || name.length > 60) throw new HttpError(400, 'Enter a name (up to 60 characters)');
  if (!EMAIL_RE.test(email)) throw new HttpError(400, 'Enter a valid email address');
  if (password.length < 10) throw new HttpError(400, 'Password must be at least 10 characters');
  return { name, email, password };
}

export function createUser(body) {
  const v = validateNewUser(body);
  if (users.some((u) => u.email === v.email)) throw new HttpError(409, 'A parent with that email already exists');
  const u = { id: newId(), name: v.name, email: v.email, pw: hash(v.password), passwordLogin: true, passkeys: [], createdAt: Date.now() };
  users.push(u);
  return u;
}

export function deleteUser(id, self, meta) {
  const target = users.find((u) => u.id === id);
  if (!target) throw new HttpError(404, 'User not found');
  if (id === self.id) throw new HttpError(400, 'You cannot delete your own account');
  if (!users.some((u) => u.id !== id && canSignIn(u))) throw new HttpError(409, 'Harbor needs at least one other parent who can sign in.');
  users.splice(users.indexOf(target), 1);
  endUserSessions(id);
  for (const [t, i] of invites) if (i.createdBy === id) invites.delete(t);
  logAudit(self, 'parent_removed', target.name, meta);
}

export function changePassword(user, current, next) {
  if (!user.passwordLogin || !user.pw) throw new HttpError(409, 'Password sign-in is off. Turn it on in Security to set a password.');
  if (typeof current !== 'string' || !verify(current, user.pw)) throw new HttpError(403, 'The current password is wrong.');
  if (typeof next !== 'string' || next.length < 10) throw new HttpError(400, 'New password must be at least 10 characters');
  user.pw = hash(next);
}

// ---------------------------------------------------------------- throttling

const retryAfter = (ms) => ({ 'Retry-After': String(Math.max(1, Math.ceil(ms / 1000))) });

/** Throws 429 while the key is locked; returns its failure record otherwise. */
function throttleKey(key) {
  const now = Date.now();
  const f = fails.get(key);
  if (!f) return undefined;
  if (f.until > now) {
    const mins = Math.max(1, Math.ceil((f.until - now) / MIN));
    throw new HttpError(429, `Too many failed attempts. Try again in ${mins} minute${mins === 1 ? '' : 's'}.`, retryAfter(f.until - now));
  }
  if (now - f.last > FAIL_MEMORY) {
    fails.delete(key);
    return undefined;
  }
  return f;
}

/** Records a failure and returns how many the key has now. From the fifth on it locks for longer each time. */
function failKey(key, f) {
  const now = Date.now();
  const count = (f?.count ?? 0) + 1;
  const lock = count >= MAX_FAILS ? LOCKS[Math.min(count - MAX_FAILS, LOCKS.length - 1)] : 0;
  fails.set(key, { count, until: now + lock, last: now });
  if (fails.size > 2000) for (const [k, v] of fails) if (now - v.last > FAIL_MEMORY) fails.delete(k);
  return count;
}

/** Counts a request in a bucket and throws 429 once it holds `limit` requests within `windowMs`. */
function rateLimit(bucket, limit, windowMs) {
  const now = Date.now();
  const recent = (windows.get(bucket) ?? []).filter((t) => t > now - windowMs);
  if (recent.length >= limit) {
    windows.set(bucket, recent);
    throw new HttpError(429, TOO_MANY, retryAfter(recent[0] + windowMs - now));
  }
  recent.push(now);
  windows.set(bucket, recent);
  if (windows.size > 2000) windows.delete(windows.keys().next().value);
}

/** A failed sign-in: counts towards the lock and leaves an audit row (and an alert when the lock first engages). */
function recordFailure(key, f, email, how, meta) {
  const count = failKey(key, f);
  if (!email) return;
  logAudit(email, 'login_failed', how, meta);
  if (count === MAX_FAILS) logAudit(email, 'login_alert', email, meta);
}

// ---------------------------------------------------------------- sign in

/** The ways an email can sign in. Unknown emails and accounts without a passkey look the same: password. */
export function identify(meta, body) {
  rateLimit(`identify|ip|${meta.ip}`, 30, MIN);
  const email = normEmail(body.email);
  if (!EMAIL_RE.test(email)) throw new HttpError(400, 'Enter a valid email address.');
  rateLimit(`identify|email|${email}`, 10, MIN);
  const u = users.find((x) => x.email === email);
  if (!u || u.passkeys.length === 0) return { methods: ['password'] };
  return { methods: u.passwordLogin ? ['passkey', 'password'] : ['passkey'] };
}

export function login(meta, body) {
  const email = normEmail(body.email);
  const password = typeof body.password === 'string' ? body.password : '';
  rateLimit('login|global', 120, MIN);
  const key = `${meta.ip}|${email}`;
  const f = throttleKey(key);
  const u = users.find((x) => x.email === email);
  if (!u || !u.passwordLogin || !u.pw || !verify(password, u.pw)) {
    recordFailure(key, f, email, 'password', meta);
    throw new HttpError(401, 'The email or password is wrong, or this account signs in with a passkey.');
  }
  fails.delete(key);
  logAudit(u, 'login', 'password', meta);
  return u;
}

// ---------------------------------------------------------------- sessions

function openSession(user, meta) {
  const now = Date.now();
  const token = randomBytes(24).toString('base64url');
  sessions.set(token, { id: `s_${randomBytes(4).toString('hex')}`, userId: user.id, createdAt: now, lastUsedAt: now, reauthAt: now, ip: meta.ip, device: deviceLabel(meta.ua) });
  return token;
}

/** Signing in always issues a new token; the cookie that arrived with the request is retired. */
export function startSession(user, meta) {
  endSession(meta.token);
  return openSession(user, meta);
}

export function endSession(token) {
  if (token) sessions.delete(token);
}

function endUserSessions(userId) {
  for (const [t, s] of sessions) if (s.userId === userId) sessions.delete(t);
}

/** Ends every session of the parent and returns a fresh token for this browser. */
export function rotateSessions(user, meta) {
  endUserSessions(user.id);
  return openSession(user, meta);
}

/** The parent a cookie belongs to, or null once the session is past its idle or absolute limit. Counts as use. */
export function userFromToken(token) {
  const s = token ? sessions.get(token) : null;
  if (!s) return null;
  const now = Date.now();
  if (now - s.createdAt > SESSION_ABSOLUTE || now - s.lastUsedAt > SESSION_IDLE) {
    sessions.delete(token);
    return null;
  }
  s.lastUsedAt = now;
  return users.find((u) => u.id === s.userId) ?? null;
}

export function listSessions(user, token) {
  return [...sessions]
    .filter(([, s]) => s.userId === user.id)
    .map(([t, s]) => ({ id: s.id, device: s.device, ip: s.ip, createdAt: s.createdAt, lastUsedAt: s.lastUsedAt, current: t === token }))
    .sort((a, b) => b.lastUsedAt - a.lastUsedAt);
}

/** Returns true when the revoked session is the one making the request. */
export function revokeSession(user, id, meta) {
  const hit = [...sessions].find(([, s]) => s.id === id && s.userId === user.id);
  if (!hit) throw new HttpError(404, 'That item was not found.');
  sessions.delete(hit[0]);
  logAudit(user, 'session_revoked', hit[1].device, meta);
  return hit[0] === meta.token;
}

export function signOutEverywhere(user, meta) {
  endUserSessions(user.id);
  logAudit(user, 'signed_out_everywhere', '', meta);
}

// ---------------------------------------------------------------- step-up

/** Throws 403 reauth_required unless this session signed in or confirmed within the window. */
export function requireFresh(user, token) {
  const s = token ? sessions.get(token) : null;
  if (s && Date.now() - s.reauthAt <= REAUTH_WINDOW) return;
  if (!canSignIn(user)) return;
  throw new HttpError(403, 'Confirm it is you to continue.', {}, 'reauth_required');
}

function markFresh(user, token, how, meta) {
  const s = sessions.get(token);
  if (s) s.reauthAt = Date.now();
  logAudit(user, 'reauth', how, meta);
}

export function reauthPassword(user, body, meta) {
  const key = `${meta.ip}|${user.email}`;
  const f = throttleKey(key);
  if (!user.passwordLogin || !user.pw) throw new HttpError(409, 'Password sign-in is off. Confirm with a passkey instead.');
  const password = typeof body.password === 'string' ? body.password : '';
  if (!verify(password, user.pw)) {
    recordFailure(key, f, user.email, 'password (confirm)', meta);
    throw new HttpError(403, 'The password is wrong.');
  }
  fails.delete(key);
  markFresh(user, meta.token, 'password', meta);
}

export function reauthPasskeyBegin(user, host) {
  if (user.passkeys.length === 0) throw new HttpError(409, 'You have no passkey. Confirm with your password instead.');
  return {
    ceremony: startCeremony('reauth', user.id, ''),
    options: {
      publicKey: {
        challenge: randomBytes(32).toString('base64url'),
        rpId: hostOf(host),
        timeout: CEREMONY_TTL,
        userVerification: 'required',
        allowCredentials: user.passkeys.map((p) => ({ type: 'public-key', id: p.credId })),
      },
    },
  };
}

export function reauthPasskeyFinish(user, body, meta) {
  const c = takeCeremony(body.ceremony, 'reauth');
  if (!c || c.userId !== user.id) throw new HttpError(400, 'That confirmation expired. Try again.');
  const id = body.credential?.id;
  const p = typeof id === 'string' ? user.passkeys.find((x) => x.credId === id) : undefined;
  if (!p) throw new HttpError(403, 'That passkey was not accepted.');
  p.lastUsedAt = Date.now();
  markFresh(user, meta.token, 'passkey', meta);
}

// ---------------------------------------------------------------- passkeys

const hostOf = (host) => String(host ?? 'localhost').replace(/:\d+$/, '');

function startCeremony(kind, userId, label) {
  const now = Date.now();
  for (const [k, c] of ceremonies) if (c.expires < now) ceremonies.delete(k);
  if (ceremonies.size >= 1000) ceremonies.delete(ceremonies.keys().next().value);
  const id = randomBytes(24).toString('base64url');
  ceremonies.set(id, { kind, userId, label, expires: now + CEREMONY_TTL });
  return id;
}

function takeCeremony(id, kind) {
  const c = typeof id === 'string' ? ceremonies.get(id) : undefined;
  ceremonies.delete(id);
  if (!c || c.kind !== kind || c.expires < Date.now()) return null;
  return c;
}

export const passkeyOut = (p) => ({ id: p.id, label: p.label, createdAt: p.createdAt, lastUsedAt: p.lastUsedAt, synced: p.synced });
export const listPasskeys = (u) => u.passkeys.map(passkeyOut);

export function registerBegin(user, host, body) {
  const label = typeof body.label === 'string' ? body.label.trim() : '';
  if (label.length > 40) throw new HttpError(400, 'Enter a passkey name of up to 40 characters.');
  if (user.passkeys.length >= MAX_PASSKEYS) throw new HttpError(409, `You can have at most ${MAX_PASSKEYS} passkeys. Remove one first.`);
  return {
    ceremony: startCeremony('register', user.id, label || 'Passkey'),
    options: {
      publicKey: {
        rp: { id: hostOf(host), name: 'Harbor' },
        user: { id: Buffer.from(user.id).toString('base64url'), name: user.email, displayName: user.name },
        challenge: randomBytes(32).toString('base64url'),
        pubKeyCredParams: [
          { type: 'public-key', alg: -7 },
          { type: 'public-key', alg: -257 },
        ],
        timeout: CEREMONY_TTL,
        excludeCredentials: user.passkeys.map((p) => ({ type: 'public-key', id: p.credId })),
        authenticatorSelection: { requireResidentKey: true, residentKey: 'required', userVerification: 'required' },
        attestation: 'none',
      },
    },
  };
}

export function registerFinish(user, body, meta) {
  const c = takeCeremony(body.ceremony, 'register');
  if (!c || c.userId !== user.id) throw new HttpError(400, 'That passkey request expired. Try again.');
  const cred = body.credential;
  if (!cred || typeof cred.id !== 'string' || !cred.id || cred.type !== 'public-key' || !cred.response) throw new HttpError(400, 'That passkey could not be read.');
  if (users.some((u) => u.passkeys.some((p) => p.credId === cred.id))) throw new HttpError(409, 'That passkey is already registered.');
  const p = { id: `pk_${randomBytes(4).toString('hex')}`, credId: cred.id, label: c.label, createdAt: Date.now(), lastUsedAt: 0, synced: cred.authenticatorAttachment === 'platform' };
  user.passkeys.push(p);
  logAudit(user, 'passkey_added', p.label, meta);
  return { passkey: passkeyOut(p), ...signInState(user) };
}

export function deletePasskey(user, id, meta) {
  const i = user.passkeys.findIndex((p) => p.id === id);
  if (i < 0) throw new HttpError(404, 'That item was not found.');
  if (!user.passwordLogin && user.passkeys.length <= 1) {
    throw new HttpError(409, 'This is your only way to sign in. Turn password sign-in back on or add another passkey first.');
  }
  const [gone] = user.passkeys.splice(i, 1);
  logAudit(user, 'passkey_removed', gone.label, meta);
}

/**
 * Without an email the device offers any passkey it has (discoverable). With one the options
 * name that account's passkeys, or a decoy of the same shape when there are none, so the
 * reply never says whether the email has an account.
 */
export function loginBegin(meta, body) {
  throttleKey(`${meta.ip}|passkey`);
  const email = normEmail(body.email);
  if (email && !EMAIL_RE.test(email)) throw new HttpError(400, 'Enter a valid email address.');
  const publicKey = { challenge: randomBytes(32).toString('base64url'), rpId: hostOf(meta.host), timeout: CEREMONY_TTL, userVerification: 'required' };
  if (email) {
    const u = users.find((x) => x.email === email);
    const ids = u && u.passkeys.length > 0 ? u.passkeys.map((p) => p.credId) : [createHmac('sha256', decoyKey).update(email).digest().subarray(0, 16).toString('base64url')];
    publicKey.allowCredentials = ids.map((id) => ({ type: 'public-key', id }));
  }
  return { ceremony: startCeremony('login', '', email), options: { publicKey } };
}

export function loginFinish(meta, body) {
  const key = `${meta.ip}|passkey`;
  const f = throttleKey(key);
  const c = takeCeremony(body.ceremony, 'login');
  const refuse = (status, message) => {
    recordFailure(key, f, c?.label, 'passkey', meta);
    throw new HttpError(status, message);
  };
  if (!c) refuse(400, 'That sign-in request expired. Try again.');
  const id = body.credential?.id;
  const u = typeof id === 'string' ? users.find((x) => x.passkeys.some((p) => p.credId === id)) : undefined;
  if (!u) refuse(401, 'That passkey was not accepted.');
  u.passkeys.find((p) => p.credId === id).lastUsedAt = Date.now();
  fails.delete(key);
  logAudit(u, 'login', 'passkey', meta);
  return u;
}

export function setPasswordLogin(user, body, meta) {
  if (body.enabled === true) {
    const pw = typeof body.password === 'string' ? body.password : '';
    if (pw.length < 10) throw new HttpError(400, 'The password must be at least 10 characters.');
    user.pw = hash(pw);
    user.passwordLogin = true;
  } else {
    if (user.passkeys.length === 0) throw new HttpError(409, 'Add a passkey first. Password sign-in can only be turned off once you have one.');
    user.pw = null;
    user.passwordLogin = false;
  }
  logAudit(user, 'password_login', user.passwordLogin ? 'on' : 'off', meta);
  return { ok: true, passwordLogin: user.passwordLogin };
}

// ---------------------------------------------------------------- invitations

function newInvite(by, host, inv) {
  const live = [...invites.values()].filter((i) => !i.used && i.expires > Date.now());
  if (live.length >= MAX_INVITES) throw new HttpError(409, 'There are too many open invitations. Wait for one to expire first.');
  const token = randomBytes(32).toString('base64url');
  const expires = Date.now() + INVITE_TTL;
  invites.set(token, { ...inv, createdBy: by.id, expires, used: false });
  return { url: `http://${host}/join?token=${token}`, expiresAt: expires };
}

export function createInvite(by, meta, body) {
  const name = typeof body.name === 'string' ? body.name.trim() : '';
  const email = normEmail(body.email);
  if (!name || name.length > 60) throw new HttpError(400, 'Enter a name of up to 60 characters.');
  if (email && !EMAIL_RE.test(email)) throw new HttpError(400, 'Enter a valid email address.');
  const out = newInvite(by, meta.host, { name, email, userId: '' });
  logAudit(by, 'invite_created', name, meta);
  return out;
}

export function resetLogin(by, meta, id) {
  const target = users.find((u) => u.id === id);
  if (!target) throw new HttpError(404, 'That item was not found.');
  if (target.id === by.id) throw new HttpError(400, 'Use Security to change your own sign-in.');
  for (const [t, i] of invites) if (i.userId === id && !i.used) invites.delete(t);
  const out = newInvite(by, meta.host, { name: target.name, email: target.email, userId: target.id });
  logAudit(by, 'login_reset', target.name, meta);
  return out;
}

function liveInvite(meta, token) {
  const key = `${meta.ip}|invite`;
  const f = throttleKey(key);
  const inv = invites.get(token);
  if (!inv || inv.used || inv.expires <= Date.now()) {
    failKey(key, f);
    return null;
  }
  return inv;
}

export function inviteInfo(meta, token) {
  const inv = liveInvite(meta, token);
  return inv ? { valid: true, name: inv.name, email: inv.email, reset: inv.userId !== '' } : { valid: false, name: '', email: '', reset: false };
}

export function acceptInvite(meta, token, body) {
  const inv = liveInvite(meta, token);
  if (!inv) throw new HttpError(404, 'This invitation link is no longer valid.');
  const password = typeof body.password === 'string' ? body.password : '';
  if (password && password.length < 10) throw new HttpError(400, 'The password must be at least 10 characters.');
  let user;
  if (inv.userId === '') {
    const name = typeof body.name === 'string' ? body.name.trim() : '';
    const email = normEmail(body.email);
    if (!name || name.length > 60) throw new HttpError(400, 'Enter a name of up to 60 characters.');
    if (!EMAIL_RE.test(email)) throw new HttpError(400, 'Enter a valid email address.');
    if (users.some((u) => u.email === email)) throw new HttpError(409, 'A parent with that email already exists.');
    user = { id: newId(), name, email, pw: password ? hash(password) : null, passwordLogin: password !== '', passkeys: [], createdAt: Date.now() };
    users.push(user);
  } else {
    user = users.find((u) => u.id === inv.userId);
    if (!user) throw new HttpError(404, 'This invitation link is no longer valid.');
    user.pw = password ? hash(password) : null;
    user.passwordLogin = password !== '';
    user.passkeys = [];
    endUserSessions(user.id);
  }
  inv.used = true;
  logAudit(user, 'invite_used', inv.userId ? 'sign-in reset' : 'new parent', meta);
  return user;
}

export const listAudit = (limit) => audit.slice(0, limit);

export function parseCookies(header) {
  const out = {};
  for (const part of (header ?? '').split(';')) {
    const i = part.indexOf('=');
    if (i > 0) out[part.slice(0, i).trim()] = decodeURIComponent(part.slice(i + 1).trim());
  }
  return out;
}

export const sessionCookie = (token) => `${COOKIE}=${token}; HttpOnly; SameSite=Strict; Path=/; Max-Age=${SESSION_ABSOLUTE / 1000}`;
export const clearCookie = () => `${COOKIE}=; HttpOnly; SameSite=Strict; Path=/; Max-Age=0`;
