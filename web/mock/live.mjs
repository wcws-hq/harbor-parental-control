// Server-Sent Events hub, the 5 s device ticker and the delayed demo request.

import { CATALOG, NEW_REQUEST, SEARCH_URL } from './catalog.mjs';
import { buildState } from './data.mjs';
import { S, addEvent, createRequest, emitDevice, hooks, profileById, setState, syncDevice, tz, usersOfProfile } from './store.mjs';
import { dateKey, rt } from './util.mjs';

const clients = new Set();

export function broadcast(name, data) {
  const msg = `event: ${name}\ndata: ${JSON.stringify(data)}\n\n`;
  for (const res of clients) res.write(msg);
}
hooks.emit = broadcast;

// ---------------------------------------------------------------- SSE connections

export function openStream(req, res) {
  res.writeHead(200, {
    'Content-Type': 'text/event-stream',
    'Cache-Control': 'no-cache, no-transform',
    Connection: 'keep-alive',
    'X-Accel-Buffering': 'no',
  });
  res.write('retry: 3000\n\n');
  res.write(`event: hello\ndata: ${JSON.stringify({ ts: Date.now() })}\n\n`);
  clients.add(res);
  onConnect();
  req.on('close', () => {
    clients.delete(res);
    onDisconnect();
  });
}

// ---------------------------------------------------------------- demo request arming

let armed = true; // a demo request may be scheduled by the next connect
let armTimer = null;
let rearmTimer = null;

function onConnect() {
  clearTimeout(rearmTimer);
  if (armed && !armTimer) armTimer = setTimeout(fireDemoRequest, 20_000);
}

function onDisconnect() {
  if (clients.size === 0) {
    clearTimeout(rearmTimer);
    rearmTimer = setTimeout(() => {
      armed = true;
    }, 90_000);
  }
}

function fireDemoRequest() {
  armTimer = null;
  if (clients.size === 0) return; // stays armed for the next connect
  armed = false;
  const now = Date.now();
  const p = S.profiles.find((x) => x.name === 'Zaynab') ?? S.profiles.find((x) => x.mode === 'approved');
  if (!p) return;
  const dev = S.devices.find((d) => d.online && usersOfProfile(d, p.id).length > 0);
  if (!dev) return;
  if (S.requests.some((r) => r.status === 'pending' && r.profileId === p.id && r.host === NEW_REQUEST.host)) return;
  const user = usersOfProfile(dev, p.id)[0];
  addEvent(dev.id, user, 'block', { host: NEW_REQUEST.host, url: NEW_REQUEST.url, reason: 'not-approved', detail: '', askable: true }, now - 14_000);
  createRequest({ profileId: p.id, deviceId: dev.id, host: NEW_REQUEST.host, url: NEW_REQUEST.url, title: NEW_REQUEST.title, note: NEW_REQUEST.note }, now);
  setTimeout(fireDemoTimeRequest, 12_000);
}

function fireDemoTimeRequest() {
  const p = S.profiles.find((x) => x.name === 'Imran');
  const dev = p && S.devices.find((d) => d.online && usersOfProfile(d, p.id).length > 0);
  if (!p || !dev || S.requests.some((r) => r.status === 'pending' && r.kind === 'time' && r.profileId === p.id)) return;
  createRequest({ profileId: p.id, deviceId: dev.id, kind: 'time', minutes: 45, note: 'Can I finish my Redstone build?' });
}

/** POST /api/__mock/reset: reseed everything (not accounts) and re-arm the demo request. */
export function resetMock() {
  setState(buildState());
  armed = true;
  clearTimeout(armTimer);
  armTimer = null;
  if (clients.size > 0) armTimer = setTimeout(fireDemoRequest, 20_000);
  broadcast('hello', { ts: Date.now() });
}

// ---------------------------------------------------------------- ticker

const catalogFor = (profile) => CATALOG[profile?.name.toLowerCase()] ?? CATALOG.sam;

function rotate(dev, cat, now) {
  const browser = cat.browser[dev.os];
  if (rt.chance(0.6) || cat.apps.length === 0) {
    const s = rt.pick(cat.sites);
    dev.fg = { app: browser, title: s.title };
    dev.site = { host: s.host, url: `https://${s.host}${s.path}`, title: s.title, ts: now };
  } else {
    const a = rt.pick(cat.apps);
    dev.fg = { app: a.app, title: a.title };
  }
}

function advance(dev, now) {
  const st = dev.state;
  const dt = Math.max(1, Math.round((now - dev.lastTick) / 1000));
  dev.lastTick = now;
  dev.lastSeen = now;
  st.ts = now;

  const key = dateKey(now, tz());
  if (dev.usedDate && dev.usedDate !== key) for (const u of Object.keys(st.usedTodaySec)) st.usedTodaySec[u] = 0;
  dev.usedDate = key;

  if (st.screenOn && now - dev.screenUntil > 60_000) st.screenOn = false;
  if (!st.activeUser) return;

  if (dev.lockNow[st.activeUser]) {
    st.idleSec = rt.int(0, 3);
    return;
  }
  if (st.idleSec >= 120) st.idleSec = rt.chance(0.45) ? rt.int(0, 6) : st.idleSec + dt;
  else if (rt.chance(0.06)) st.idleSec = rt.int(125, 200);
  else st.idleSec = rt.chance(0.7) ? rt.int(0, 12) : rt.int(10, 45);

  if (st.idleSec < 120) {
    st.usedTodaySec[st.activeUser] = (st.usedTodaySec[st.activeUser] ?? 0) + dt;
    if (rt.chance(0.4)) {
      const a = dev.accounts.find((x) => x.user === st.activeUser);
      rotate(dev, catalogFor(a?.profileId ? profileById(a.profileId) : null), now);
    }
  }
}

function liveActivity(now) {
  const devs = S.devices.filter((d) => d.online && d.state.activeUser && !d.lockNow[d.state.activeUser]);
  if (devs.length === 0) return;
  const dev = rt.pick(devs);
  const user = dev.state.activeUser;
  const a = dev.accounts.find((x) => x.user === user);
  const cat = catalogFor(a?.profileId ? profileById(a.profileId) : null);
  const r = rt.next();
  if (r < 0.65) {
    const s = rt.pick(cat.sites);
    addEvent(dev.id, user, 'web', { host: s.host, url: `https://${s.host}${s.path}`, title: s.title, decrypted: true, browser: dev.os === 'windows' ? 'Chrome' : 'Safari' }, now);
  } else if (r < 0.85 && cat.apps.length) {
    const ap = rt.pick(cat.apps);
    addEvent(dev.id, user, 'app', { app: ap.app, title: ap.title, seconds: rt.int(120, 420) }, now);
  } else {
    const [engine, query] = rt.pick(cat.searches);
    addEvent(dev.id, user, 'search', { engine, query, url: SEARCH_URL[engine](query) }, now);
  }
}

let tickNo = 0;

export function tick() {
  const now = Date.now();
  const changed = new Set();
  for (const dev of S.devices) if (dev.online) advance(dev, now);
  for (const dev of S.devices) for (const id of syncDevice(dev, now)) changed.add(id);
  for (const dev of S.devices) if (dev.online) emitDevice(dev);
  for (const id of changed) broadcast('profile', { id });
  if (++tickNo % 2 === 0) liveActivity(now);
}

export function startLive() {
  setInterval(tick, 5000);
  setInterval(() => {
    for (const res of clients) res.write(': keep-alive\n\n');
  }, 20_000);
}
