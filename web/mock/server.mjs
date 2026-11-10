// Harbor dev-only mock server. Implements every non-agent endpoint of docs/api-reference.txt
// with believable in-memory data so the phone app can be built and checked
// without the Go server. Node core modules only.
//
// Run:        node web/mock/server.mjs          (or `npm run mock` inside web/)
// Listens on: 127.0.0.1:8787 (Vite proxies /api to it)
//
// Demo login: hana@example.org / harbor-demo-1   (parent "Hana Rahman")
//
// Env switches
//   PORT=8787        listen port
//   MOCK_FRESH=1     start with no parent account (GET /api/session -> needsSetup:true)
//   MOCK_LATENCY=0   disable the 60-180 ms artificial delay on every response
//   MOCK_PASSKEYS=1  demo parent starts with two passkeys, plus a second parent with a passkey
//                    and a third who joined without a password and has no passkey yet
//   MOCK_SETUP_TOKEN=secret   first-run setup asks for this token (like HARBOR_SETUP_TOKEN)
//   MOCK_REAUTH_SECONDS=600   how long a sign-in or confirmation counts as fresh for step-up actions
//
// Behaviour worth knowing
//   - State is in memory and relative to "now"; restart or reset to refresh it.
//   - Schedules are real: outside a child's window (see Profile.schedule) that child is
//     locked by schedule. Idris starts locked by limit; add a bonus to unlock him.
//   - SSE /api/stream ticks every 5 s (device events) and every ~10 s (activity event).
//   - 20 s after an SSE client first connects, Zaynab asks for scratch.mit.edu (a pending
//     request pushed over SSE). Re-armed after 90 s with no clients.
//   - Live view: POST /api/devices/{id}/screen {on:true}; frames only for ~60 s after that.
//     Frames are web/mock/frames/frame-*.jpg, made by `node web/mock/make-frames.mjs`.
//   - Sign-in is two steps: POST /api/login/identify answers with the methods an email can use
//     (the same shape for unknown emails). With MOCK_PASSKEYS=1: hana and omar get passkey and
//     password, dina (no passkey, no password) and unknown emails get password only.
//   - 5 failed password sign-ins per IP and email lock that pair for 1, 2, 5, 15, then 60 minutes.
//     identify allows 30 requests a minute per IP and 10 per email, then answers 429.
//   - Inviting or removing a parent, resetting a sign-in, removing a passkey, creating a parent, turning
//     password sign-in on and signing out everywhere answer 403 {code:"reauth_required"} once the
//     sign-in is older than the window; POST /api/reauth (password) or the passkey ceremony confirms.
//   - Every sign-in issues a new session; sessions end after 14 days idle or 30 days in all. The demo
//     parent starts with two other browsers signed in (More, Security) and, with MOCK_PASSKEYS=1,
//     a few failed sign-in rows in the audit log.
//
// Mock-only endpoint (not in docs/api-reference.txt, no auth)
//   POST /api/__mock/reset   reseeds all data (parent accounts, sessions and sign-in lockouts are kept) and
//                            re-arms the delayed scratch.mit.edu request.

import { createServer } from 'node:http';
import * as auth from './auth.mjs';
import { buildState } from './data.mjs';
import { openStream, startLive } from './live.mjs';
import { Resp, dispatch } from './routes.mjs';
import { setState } from './store.mjs';
import { HttpError, rt, sleep } from './util.mjs';

const PORT = Number(process.env.PORT) || 8787;
const LATENCY = process.env.MOCK_LATENCY !== '0';
const MAX_BODY = 1_000_000;

auth.seedUsers(process.env.MOCK_FRESH === '1', process.env.MOCK_PASSKEYS === '1');
setState(buildState());
startLive();

async function readBody(req) {
  const chunks = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > MAX_BODY) throw new HttpError(413, 'Request body is too large');
    chunks.push(chunk);
  }
  const text = Buffer.concat(chunks).toString('utf8');
  if (text.trim() === '') return {};
  let parsed;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new HttpError(400, 'Request body is not valid JSON');
  }
  if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new HttpError(400, 'Request body must be a JSON object');
  }
  return parsed;
}

function send(res, r) {
  const headers = { 'Cache-Control': 'no-store', ...r.headers };
  let body = r.body;
  if (!Buffer.isBuffer(body) && typeof body !== 'string') {
    body = JSON.stringify(body);
    headers['Content-Type'] ??= 'application/json; charset=utf-8';
  }
  headers['Content-Length'] = Buffer.byteLength(body);
  res.writeHead(r.status, headers);
  res.end(body);
}

const sendError = (res, status, message, headers, code = '') => send(res, new Resp(status, code ? { error: message, code } : { error: message }, headers));

async function handle(req, res) {
  const url = new URL(req.url, 'http://localhost');
  const path = url.pathname;
  const token = auth.parseCookies(req.headers.cookie)[auth.COOKIE];
  const user = auth.userFromToken(token);

  try {
    if (!path.startsWith('/api/')) throw new HttpError(404, 'Not found. This is the Harbor mock API; the app is served by Vite.');
    if (req.method === 'GET' && path === '/api/stream') {
      if (!user) throw new HttpError(401, 'unauthorized');
      openStream(req, res);
      return;
    }
    if (path.startsWith('/api/agent/')) throw new HttpError(404, 'Agent endpoints are not part of the mock');

    let parsed = {};
    let bodyError = null;
    if (['POST', 'PUT', 'PATCH', 'DELETE'].includes(req.method)) {
      try {
        parsed = await readBody(req);
      } catch (e) {
        if (!(e instanceof HttpError)) throw e;
        bodyError = e;
      }
    }
    if (LATENCY) await sleep(rt.int(60, 180));

    const ctx = {
      method: req.method,
      path,
      query: url.searchParams,
      user,
      token,
      ip: (req.socket.remoteAddress ?? '').replace(/^::ffff:/, ''),
      ua: req.headers['user-agent'] ?? '',
      host: req.headers.host ?? 'localhost',
      params: {},
      get body() {
        if (bodyError) throw bodyError;
        return parsed;
      },
    };
    send(res, dispatch(ctx));
  } catch (e) {
    if (e instanceof HttpError) return sendError(res, e.status, e.message, e.headers, e.code);
    console.error(e);
    sendError(res, 500, 'Internal mock error');
  }
}

createServer((req, res) => {
  handle(req, res).catch((e) => {
    console.error(e);
    if (!res.headersSent) sendError(res, 500, 'Internal mock error');
  });
}).listen(PORT, '127.0.0.1', () => {
  const fresh = process.env.MOCK_FRESH === '1';
  console.log(`Harbor mock listening on http://127.0.0.1:${PORT}`);
  console.log(fresh ? 'Fresh start: open the app to create the first parent account.' : `Demo login: ${auth.DEMO.email} / ${auth.DEMO.password}`);
});
