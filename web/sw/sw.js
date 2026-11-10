// Harbor service worker. The build replaces the two placeholders below.
const VERSION = "__HARBOR_VERSION__";
const PRECACHE = "__HARBOR_PRECACHE__";
const SHELL_CACHE = `harbor-shell-${VERSION}`;
const API_CACHE = "harbor-api";
const API_FALLBACK = ["/api/overview", "/api/profiles", "/api/devices", "/api/requests", "/api/settings", "/api/users"];

self.addEventListener("install", (event) => {
  event.waitUntil(caches.open(SHELL_CACHE).then((cache) => cache.addAll(PRECACHE)));
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    (async () => {
      const names = await caches.keys();
      await Promise.all(names.filter((n) => n.startsWith("harbor-shell-") && n !== SHELL_CACHE).map((n) => caches.delete(n)));
      await self.clients.claim();
    })(),
  );
});

self.addEventListener("message", (event) => {
  const type = event.data && event.data.type;
  if (type === "skip-waiting") self.skipWaiting();
  if (type === "clear-api") event.waitUntil(caches.delete(API_CACHE));
});

function apiFallbackAllowed(url) {
  return API_FALLBACK.includes(url.pathname);
}

async function networkFirstApi(request, url) {
  try {
    const response = await fetch(request);
    if (response.ok && apiFallbackAllowed(url)) {
      const cache = await caches.open(API_CACHE);
      await cache.put(request, response.clone());
    }
    return response;
  } catch (err) {
    if (apiFallbackAllowed(url)) {
      const cached = await caches.match(request, { cacheName: API_CACHE });
      if (cached) return cached;
    }
    throw err;
  }
}

async function shellFirst(request) {
  const cached = await caches.match(request, { cacheName: SHELL_CACHE });
  if (cached) return cached;
  const response = await fetch(request);
  if (response.ok && new URL(request.url).pathname.startsWith("/assets/")) {
    const cache = await caches.open(SHELL_CACHE);
    await cache.put(request, response.clone());
  }
  return response;
}

async function navigation(request) {
  try {
    return await fetch(request);
  } catch (err) {
    const cached = await caches.match("/", { cacheName: SHELL_CACHE });
    if (cached) return cached;
    throw err;
  }
}

self.addEventListener("fetch", (event) => {
  const { request } = event;
  if (request.method !== "GET") return;
  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;

  if (url.pathname.startsWith("/api/")) {
    if (url.pathname === "/api/stream" || url.pathname.endsWith(".jpg") || url.pathname.endsWith(".html")) return;
    event.respondWith(networkFirstApi(request, url));
    return;
  }
  if (request.mode === "navigate") {
    event.respondWith(navigation(request));
    return;
  }
  if (url.pathname === "/sw.js" || url.pathname.startsWith("/downloads/")) return;
  event.respondWith(shellFirst(request));
});

self.addEventListener("push", (event) => {
  let payload;
  try {
    payload = event.data ? event.data.json() : null;
  } catch {
    payload = null;
  }
  if (!payload || typeof payload.title !== "string") return;
  const options = {
    body: payload.body || "",
    tag: payload.tag || undefined,
    icon: "/icons/icon-192.png",
    badge: "/icons/icon-192.png",
    data: { url: payload.url || "/", kind: payload.kind, id: payload.id },
    renotify: Boolean(payload.tag),
  };
  if (payload.kind === "request" && payload.id) {
    const time = payload.req === "time";
    options.actions = [
      { action: "allow", title: time ? "Allow +30 min" : "Allow 1 hour" },
      { action: "deny", title: "Deny" },
    ];
    options.data.req = time ? "time" : "site";
  }
  event.waitUntil(self.registration.showNotification(payload.title, options));
});

// The still-waiting request with this id, null when it was answered, expired or
// removed meanwhile. Throws when the server cannot be asked.
async function pendingRequest(id) {
  const res = await fetch("/api/requests?status=pending&limit=200", { credentials: "include", headers: { Accept: "application/json" } });
  if (!res.ok) throw new Error(`requests answered ${res.status}`);
  const rows = await res.json();
  return Array.isArray(rows) ? rows.find((r) => r && r.id === id) || null : null;
}

// Tells the parent what the notification action just did. An allowance stays
// on screen until it is dismissed, so a press that was not meant is noticed;
// the other answers clear themselves.
async function confirmation(id, title, body, keep) {
  await self.registration.showNotification(title, { body, tag: `decision-${id}`, icon: "/icons/icon-192.png" });
  if (keep) return;
  setTimeout(async () => {
    const list = await self.registration.getNotifications({ tag: `decision-${id}` });
    list.forEach((n) => n.close());
  }, 5000);
}

// A notification action runs with the session cookie and no unlock check, so
// it only answers a request that is still waiting.
async function decide(id, decision, req) {
  const row = await pendingRequest(id);
  if (!row) {
    await confirmation(id, "Already answered", "This request is no longer waiting. Open Harbor to see the answer.", false);
    return;
  }
  let body;
  if (decision === "deny") body = { decision };
  else if (req === "time") body = { decision, minutes: 30 };
  else body = { decision, duration: "1h" };
  const res = await fetch(`/api/requests/${encodeURIComponent(id)}/decide`, {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  if (res.ok && decision === "deny") {
    await confirmation(id, "Denied", row.kind === "time" ? `${row.profileName}: no extra time.` : `${row.profileName} cannot visit ${row.host}.`, false);
  } else if (res.ok) {
    const text = req === "time" ? `${row.profileName} got 30 more minutes.` : `${row.profileName} can visit ${row.host} for 1 hour.`;
    await confirmation(id, req === "time" ? "Added 30 minutes" : "Allowed for 1 hour", text, true);
  } else if (res.status === 409) {
    await confirmation(id, "Already decided", "Someone else answered this request.", false);
  } else {
    await confirmation(id, "Could not send your answer", "Open Harbor to answer this request.", false);
  }
}

// A path on this site from a notification or a message: one leading slash, never
// "//host" or "/\host", which a browser reads as another site. Anything else is null.
function localPath(value) {
  if (typeof value !== "string" || !value.startsWith("/") || value.startsWith("//") || value.startsWith("/\\")) return null;
  try {
    const url = new URL(value, self.location.origin);
    return url.origin === self.location.origin ? url.pathname + url.search + url.hash : null;
  } catch {
    return null;
  }
}

self.addEventListener("notificationclick", (event) => {
  const note = event.notification;
  const data = note.data || {};
  note.close();

  if ((event.action === "allow" || event.action === "deny") && data.id) {
    event.waitUntil(decide(data.id, event.action, data.req).catch(() => self.registration.showNotification("Could not send your answer", { body: "Open Harbor to answer this request.", tag: `decision-${data.id}`, icon: "/icons/icon-192.png" })));
    return;
  }

  const target = localPath(data.url) || "/";
  event.waitUntil(
    (async () => {
      const windows = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
      for (const client of windows) {
        if (new URL(client.url).origin === self.location.origin) {
          await client.focus();
          client.postMessage({ type: "navigate", url: target });
          return;
        }
      }
      await self.clients.openWindow(target);
    })(),
  );
});
