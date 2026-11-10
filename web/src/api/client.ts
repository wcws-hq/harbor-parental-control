import type { CreationOptionsJSON, RequestOptionsJSON } from "../lib/webauthn";
import type {
  AuditEntry,
  CategoryInfo,
  CategoryPreset,
  DeviceLive,
  Duration,
  EventPage,
  EventQuery,
  InviteInfo,
  InviteLink,
  KeywordPack,
  LoginMethod,
  Overview,
  Pairing,
  ParentSession,
  ParentUser,
  Passkey,
  Profile,
  Report,
  ReportQuery,
  RequestRow,
  SessionInfo,
  Settings,
  Stats,
} from "./types";

/** Code of the 403 the server sends when an action needs the parent to confirm it is them. */
export const REAUTH_REQUIRED = "reauth_required";

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  constructor(status: number, message: string, code = "") {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

let unauthorizedHandler: (() => void) | null = null;
export function onUnauthorized(handler: (() => void) | null): void {
  unauthorizedHandler = handler;
}

let reauthHandler: (() => Promise<boolean>) | null = null;
/**
 * Registers what happens when an action needs a fresh confirmation: it asks the
 * parent and resolves true once they confirmed. The request is then repeated once.
 */
export function onReauthRequired(handler: (() => Promise<boolean>) | null): void {
  reauthHandler = handler;
}

type Method = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

async function call<T>(method: Method, path: string, body?: unknown, confirmed = false): Promise<T> {
  let res: Response;
  try {
    res = await fetch(path, {
      method,
      credentials: "same-origin",
      headers: body === undefined ? { Accept: "application/json" } : { Accept: "application/json", "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError(0, "Cannot reach the Harbor server. Check your connection and try again.");
  }
  const text = await res.text();
  let parsed: unknown = null;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = null;
    }
  }
  if (!res.ok) {
    const info: { error?: unknown; code?: unknown } = parsed && typeof parsed === "object" ? parsed : {};
    const message = typeof info.error === "string" && info.error ? info.error : `Request failed (${res.status}).`;
    const code = typeof info.code === "string" ? info.code : "";
    if (res.status === 403 && code === REAUTH_REQUIRED && !confirmed && reauthHandler && (await reauthHandler())) {
      return call<T>(method, path, body, true);
    }
    if (res.status === 401 && !path.startsWith("/api/login") && !path.startsWith("/api/setup")) unauthorizedHandler?.();
    throw new ApiError(res.status, message, code);
  }
  return parsed as T;
}

const enc = encodeURIComponent;

function query(params: Record<string, string | number | undefined | null>): string {
  const parts: string[] = [];
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === null || v === "") continue;
    parts.push(`${k}=${enc(String(v))}`);
  }
  return parts.length ? `?${parts.join("&")}` : "";
}

interface UserInfo {
  id: string;
  name: string;
  email: string;
}

export const api = {
  session: () => call<SessionInfo>("GET", "/api/session"),
  setup: (b: { name: string; email: string; password: string; setupToken?: string }) => call<{ user: UserInfo }>("POST", "/api/setup", b),
  identify: (email: string) => call<{ methods: LoginMethod[] }>("POST", "/api/login/identify", { email }),
  login: (b: { email: string; password: string }) => call<{ user: UserInfo }>("POST", "/api/login", b),
  logout: () => call<{ ok: true }>("POST", "/api/logout"),
  sessions: () => call<ParentSession[]>("GET", "/api/sessions"),
  revokeSession: (id: string) => call<{ ok: true }>("DELETE", `/api/sessions/${enc(id)}`),
  signOutEverywhere: () => call<{ ok: true }>("POST", "/api/sessions/sign-out-everywhere"),
  users: () => call<ParentUser[]>("GET", "/api/users"),
  deleteUser: (id: string) => call<{ ok: true }>("DELETE", `/api/users/${enc(id)}`),
  changePassword: (b: { current: string; next: string }) => call<{ ok: true }>("POST", "/api/password", b),
  setPasswordLogin: (b: { enabled: boolean; password?: string }) =>
    call<{ ok: true; passwordLogin: boolean }>("PUT", "/api/account/password-login", b),

  passkeys: () => call<Passkey[]>("GET", "/api/passkeys"),
  passkeyRegisterBegin: (label: string) =>
    call<{ ceremony: string; options: CreationOptionsJSON }>("POST", "/api/passkeys/register/begin", { label }),
  passkeyRegisterFinish: (ceremony: string, credential: unknown) =>
    call<{ passkey: Passkey; passkeys: number; passwordLogin: boolean }>("POST", "/api/passkeys/register/finish", { ceremony, credential }),
  deletePasskey: (id: string) => call<{ ok: true }>("DELETE", `/api/passkeys/${enc(id)}`),
  passkeyLoginBegin: (email?: string) =>
    call<{ ceremony: string; options: RequestOptionsJSON }>("POST", "/api/login/passkey/begin", email ? { email } : undefined),
  passkeyLoginFinish: (ceremony: string, credential: unknown) =>
    call<{ user: UserInfo }>("POST", "/api/login/passkey/finish", { ceremony, credential }),
  reauth: (password: string) => call<{ ok: true }>("POST", "/api/reauth", { password }),
  reauthPasskeyBegin: () => call<{ ceremony: string; options: RequestOptionsJSON }>("POST", "/api/reauth/passkey/begin"),
  reauthPasskeyFinish: (ceremony: string, credential: unknown) =>
    call<{ ok: true }>("POST", "/api/reauth/passkey/finish", { ceremony, credential }),

  createInvite: (b: { name: string; email?: string }) => call<InviteLink>("POST", "/api/invites", b),
  resetLogin: (id: string) => call<InviteLink>("POST", `/api/users/${enc(id)}/reset-login`),
  invite: (token: string) => call<InviteInfo>("GET", `/api/invites/${enc(token)}`),
  acceptInvite: (token: string, b: { name: string; email: string; password?: string }) =>
    call<{ user: UserInfo; passkeys: number; passwordLogin: boolean }>("POST", `/api/invites/${enc(token)}/accept`, b),
  audit: (limit = 30) => call<AuditEntry[]>("GET", `/api/audit${query({ limit })}`),

  overview: () => call<Overview>("GET", "/api/overview"),

  profiles: () => call<Profile[]>("GET", "/api/profiles"),
  profile: (id: string) => call<Profile>("GET", `/api/profiles/${enc(id)}`),
  createProfile: (b: { name: string; color?: string }) => call<Profile>("POST", "/api/profiles", b),
  updateProfile: (p: Profile) => call<Profile>("PUT", `/api/profiles/${enc(p.id)}`, p),
  deleteProfile: (id: string) => call<{ ok: true }>("DELETE", `/api/profiles/${enc(id)}`),
  lockProfile: (id: string, locked: boolean) => call<Profile>("POST", `/api/profiles/${enc(id)}/lock`, { locked }),
  bonus: (id: string, minutes: number) => call<Profile>("POST", `/api/profiles/${enc(id)}/bonus`, { minutes }),
  message: (id: string, text: string) => call<{ delivered: number }>("POST", `/api/profiles/${enc(id)}/message`, { text }),
  addGrant: (id: string, host: string, duration: Duration) =>
    call<Profile>("POST", `/api/profiles/${enc(id)}/grants`, { host, duration }),
  revokeGrant: (id: string, host: string) => call<Profile>("DELETE", `/api/profiles/${enc(id)}/grants/${enc(host)}`),

  devices: () => call<DeviceLive[]>("GET", "/api/devices"),
  renameDevice: (id: string, name: string) => call<DeviceLive>("PATCH", `/api/devices/${enc(id)}`, { name }),
  deleteDevice: (id: string) => call<{ ok: true }>("DELETE", `/api/devices/${enc(id)}`),
  assignAccount: (id: string, user: string, b: { profileId: string | null; parent?: boolean }) =>
    call<DeviceLive>("PUT", `/api/devices/${enc(id)}/accounts/${enc(user)}`, b),
  pairing: () => call<Pairing>("POST", "/api/pairing"),
  /** HTTP status of an install link, checked without downloading the script. */
  installStatus: async (url: string): Promise<number> => (await fetch(url, { method: "HEAD", credentials: "omit" })).status,
  screen: (id: string, on: boolean) => call<{ ok: true; online: boolean }>("POST", `/api/devices/${enc(id)}/screen`, { on }),
  screenUrl: (id: string, bust: number) => `/api/devices/${enc(id)}/screen.jpg?t=${bust}`,

  requests: (status: "pending" | "all", limit = 50) =>
    call<RequestRow[]>("GET", `/api/requests${query({ status, limit })}`),
  decide: (id: string, b: { decision: "allow"; duration: Duration } | { decision: "allow"; minutes: number } | { decision: "deny" }) =>
    call<RequestRow>("POST", `/api/requests/${enc(id)}/decide`, b),

  events: (q: EventQuery) =>
    call<EventPage>(
      "GET",
      `/api/events${query({
        profile: q.profile,
        device: q.device,
        kinds: q.kinds?.join(","),
        q: q.q,
        from: q.from,
        to: q.to,
        limit: q.limit,
        before: q.before ?? undefined,
      })}`,
    ),
  stats: (days = 7, profile?: string) => call<Stats>("GET", `/api/stats${query({ days, profile })}`),
  report: (q: ReportQuery) => call<Report>("GET", `/api/report${query({ ...q })}`),
  reportHtmlUrl: (q: ReportQuery) => `/api/report.html${query({ ...q })}`,
  sendReport: (b: { from: number; to: number; profile?: string }) => call<{ sent: number }>("POST", "/api/report/send", b),

  categories: () => call<CategoryInfo[]>("GET", "/api/categories"),
  categoryPresets: () => call<CategoryPreset[]>("GET", "/api/categories/presets"),
  importCategory: (name: string, url: string) => call<CategoryInfo>("POST", `/api/categories/${enc(name)}/import`, { url }),
  resetCategory: (name: string) => call<CategoryInfo>("POST", `/api/categories/${enc(name)}/reset`),

  keywordPacks: (words = false) => call<KeywordPack[]>("GET", `/api/keyword-packs${query({ words: words ? 1 : undefined })}`),
  saveKeywordPack: (id: string, b: { added: string[]; removed: string[] }) => call<KeywordPack>("PUT", `/api/keyword-packs/${enc(id)}`, b),
  resetKeywordPack: (id: string) => call<KeywordPack>("POST", `/api/keyword-packs/${enc(id)}/reset`),

  settings: () => call<Settings>("GET", "/api/settings"),
  saveSettings: (s: Settings) => call<Settings>("PUT", "/api/settings", s),
  pushKey: () => call<{ publicKey: string }>("GET", "/api/push/key"),
  pushSubscribe: (subscription: PushSubscriptionJSON, label?: string) =>
    call<{ ok: true }>("POST", "/api/push/subscribe", { subscription, label }),
  pushUnsubscribe: (endpoint: string) => call<{ ok: true }>("DELETE", "/api/push/subscribe", { endpoint }),
  pushTest: () => call<{ sent: number }>("POST", "/api/push/test"),
};
