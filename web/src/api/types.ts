// Mirrors docs/api-reference.txt, docs/api-reference.txt and internal/proto/proto.go.

type ColorKey = "slate" | "teal" | "amber" | "rose" | "indigo" | "olive" | "clay" | "sky";
export const COLOR_KEYS: ColorKey[] = ["slate", "teal", "amber", "rose", "indigo", "olive", "clay", "sky"];

export type Duration = "15m" | "1h" | "today" | "always";
export type LockReason = "" | "parent" | "schedule" | "limit";

export interface Grant {
  host: string;
  until: number; // 0 = permanent
}
export interface DayRule {
  from: string;
  to: string;
  limitMin: number;
  off: boolean;
}
export type PackMode = "off" | "alert" | "block";

export interface Profile {
  id: string;
  name: string;
  color: string;
  mode: "open" | "approved";
  categories: string[];
  askCategories: string[];
  blocked: string[];
  allowed: string[];
  ask: string[];
  /** The parent's own words. The word packs are separate, see keywordPacks. */
  blockKeywords: string[];
  alertKeywords: string[];
  /** Every word pack id with its mode for this child. */
  keywordPacks: Record<string, PackMode>;
  safeSearch: boolean;
  schedule: DayRule[];
  locked: boolean;
  bonusDate: string;
  bonusMinutes: number;
  grants: Grant[];
}
export interface Health {
  proxyOk: boolean;
  dnsOk: boolean;
  caOk: boolean;
  quicBlocked: boolean;
  helperOk: boolean;
  screenOk: boolean;
  issues: string[];
}
export interface Session {
  user: string;
  state: "active" | "locked" | "disconnected";
  since: number;
  /** Administrator account on the computer, as the agent last reported it. */
  admin: boolean;
  profileId?: string;
}
export interface Foreground {
  app: string;
  title: string;
}
export interface SiteInfo {
  host: string;
  url: string;
  title: string;
  ts: number;
}
export interface DeviceState {
  ts: number;
  sessions: Session[];
  activeUser: string;
  locked: boolean;
  lockReason: LockReason;
  idleSec: number;
  foreground?: Foreground;
  site?: SiteInfo;
  usedTodaySec: Record<string, number>;
  screenOn: boolean;
  health: Health;
}
export interface DeviceAccount {
  user: string;
  profileId: string | null;
  /** Marked as a parent account: never monitored. */
  parent: boolean;
  /** Administrator account on the computer. Administrators are parents unless a parent decided otherwise. */
  admin: boolean;
  /** True while Harbor maps the account by its rule, false once a parent chose. */
  auto: boolean;
}
export interface DeviceLive {
  id: string;
  name: string;
  os: "windows" | "darwin";
  hostname: string;
  agentVersion: string;
  online: boolean;
  lastSeen: number;
  pairedAt: number;
  state: DeviceState | null;
  accounts: DeviceAccount[];
}
export type RequestStatus = "pending" | "allowed" | "denied" | "expired";
export interface RequestRow {
  id: string;
  profileId: string;
  profileName: string;
  deviceId: string;
  deviceName: string;
  host: string;
  url: string;
  title: string;
  note: string;
  /** "site" asks to open a blocked site, "time" asks for more computer time. */
  kind: "site" | "time";
  /** Minutes asked for (time requests) or granted once answered. 0 for site requests. */
  minutes: number;
  status: RequestStatus;
  duration: "" | Duration;
  createdAt: number;
  decidedAt: number;
  decidedBy: string;
}

export type ChildStatus = "active" | "idle" | "locked" | "offline";
export interface ChildOverview {
  profile: Profile;
  status: ChildStatus;
  lockReason: LockReason;
  usedTodaySec: number;
  limitSec: number | null;
  secondsLeft: number | null;
  deviceId: string | null;
  deviceName: string | null;
  foreground?: Foreground;
  site?: SiteInfo;
  lastActiveTs: number;
}
export interface UnassignedAccount {
  deviceId: string;
  deviceName: string;
  user: string;
}
export interface Overview {
  profiles: ChildOverview[];
  devices: DeviceLive[];
  pending: RequestRow[];
  unassigned: UnassignedAccount[];
}

// Event payloads (internal/proto/proto.go).
export interface SessionData {
  state: "login" | "logout" | "lock" | "unlock" | "forced-lock";
  why?: "parent" | "schedule" | "limit";
}
export interface WebData {
  host: string;
  url: string;
  title: string;
  decrypted: boolean;
  browser?: string;
}
export interface SearchData {
  engine: string;
  query: string;
  url: string;
}
export interface BlockData {
  host: string;
  url: string;
  reason: "blacklist" | "category" | "ask-list" | "not-approved" | "keyword";
  detail: string;
  /** "dns" when blocked at name lookup (an app other than the browser). */
  source?: "dns";
  askable: boolean;
}
export interface AppData {
  app: string;
  title: string;
  seconds: number;
}
export interface AlertData {
  reason: string;
  term: string;
  source: "search";
  detail: string;
  /** Label of the word pack the term belongs to; absent for the parent's own words. */
  pack?: string;
}
export interface TamperData {
  detail: string;
}
export interface RequestData {
  requestId: string;
  host: string;
  status: "pending" | "allowed" | "denied";
  duration: "" | Duration;
  decidedBy: string;
}

interface EventBase {
  seq: number;
  deviceId: string;
  deviceName: string;
  profileId: string;
  user: string;
  ts: number;
}
export type StoredEvent = EventBase &
  (
    | { kind: "session"; data: SessionData }
    | { kind: "web"; data: WebData }
    | { kind: "search"; data: SearchData }
    | { kind: "block"; data: BlockData }
    | { kind: "app"; data: AppData }
    | { kind: "alert"; data: AlertData }
    | { kind: "tamper"; data: TamperData }
    | { kind: "request"; data: RequestData }
  );

export interface EventQuery {
  profile?: string;
  device?: string;
  kinds?: string[];
  q?: string;
  from?: number;
  to?: number;
  limit?: number;
  before?: number | null;
}
export interface EventPage {
  events: StoredEvent[];
  next: number | null;
}

// Stats behind the Home charts (docs/api-reference.txt, GET /api/stats).
export interface MinutePoint {
  /** Start of the minute, unix ms. */
  t: number;
  count: number;
}
export interface StatsDay {
  date: string;
  profiles: { profileId: string; activeSec: number }[];
}
export interface DayCounters {
  blocks: number;
  searches: number;
  alerts: number;
  requests: number;
}
export interface Stats {
  tz: string;
  generated: number;
  perMinute: MinutePoint[];
  days: StatsDay[];
  today: DayCounters & { topSites: { host: string; visits: number }[]; topApps: { app: string; seconds: number }[] };
  yesterday: DayCounters;
}

// Reports (docs/api-reference.txt).
export interface DayUsage {
  date: string;
  activeSec: number;
}
export interface ChildReport {
  profileId: string;
  name: string;
  activeSec: number;
  days: DayUsage[];
  topSites: { host: string; visits: number; lastTitle: string }[];
  topApps: { app: string; seconds: number }[];
  searches: { ts: number; engine: string; query: string; flagged: boolean }[];
  blocks: { host: string; reason: string; detail: string; count: number; lastTs: number }[];
  requests: { ts: number; host: string; status: string; duration: string }[];
  alerts: { ts: number; term: string; source: string; detail: string; pack: string }[];
  logins: { ts: number; user: string; device: string; state: string }[];
  devices: string[];
}
export interface Report {
  from: number;
  to: number;
  tz: string;
  generated: number;
  children: ChildReport[];
}
export interface ReportQuery {
  profile?: string;
  from: number;
  to: number;
}

export interface SessionInfo {
  user: { id: string; name: string; email: string } | null;
  needsSetup: boolean;
  /** Set while no parent exists and the server wants its HARBOR_SETUP_TOKEN before it creates one. */
  setupTokenRequired?: boolean;
  /** Passkeys of the signed-in parent; absent when nobody is signed in. */
  passkeys?: number;
  /** False once password sign-in is turned off for the signed-in parent. */
  passwordLogin?: boolean;
}
export interface ParentUser {
  id: string;
  name: string;
  email: string;
  createdAt: number;
  passkeys: number;
  passwordLogin: boolean;
}
export interface Passkey {
  id: string;
  label: string;
  createdAt: number;
  /** 0 = never used. */
  lastUsedAt: number;
  /** The platform keeps a backup (iCloud Keychain, Google Password Manager). */
  synced: boolean;
}
export interface InviteLink {
  url: string;
  expiresAt: number;
}
export interface InviteInfo {
  valid: boolean;
  name: string;
  email: string;
  /** A sign-in reset for an existing parent rather than a new parent. */
  reset: boolean;
}
/** A way to prove who is signing in, as offered by POST /api/login/identify. */
export type LoginMethod = "passkey" | "password";
/** One signed-in browser of the current parent (GET /api/sessions). */
export interface ParentSession {
  id: string;
  /** A readable label such as "Safari on iPhone". */
  device: string;
  /** May be empty. */
  ip: string;
  createdAt: number;
  lastUsedAt: number;
  /** This browser. */
  current: boolean;
}
export type AuditKind =
  | "login"
  | "login_failed"
  | "login_alert"
  | "reauth"
  | "passkey_added"
  | "passkey_removed"
  | "password_login"
  | "session_revoked"
  | "signed_out_everywhere"
  | "invite_created"
  | "invite_used"
  | "login_reset"
  | "parent_removed";
export interface AuditEntry {
  id: number;
  ts: number;
  actor: string;
  kind: AuditKind;
  detail: string;
  /** Where the action came from; may be empty. */
  ip: string;
  /** The browser's User-Agent; may be empty. */
  ua: string;
  /** How many events the entry stands for: failed sign-ins for unknown emails from one address are folded together. */
  attempts: number;
}

export interface Pairing {
  code: string;
  expiresAt: number;
  serverUrl: string;
  downloads: { windows?: string; windowsArm64?: string; darwinArm64?: string; darwinAmd64?: string };
  /** One-click install scripts for this code, relative to the server. */
  install: { windows: string; mac: string };
}

export interface CategoryInfo {
  name: string;
  label: string;
  description: string;
  count: number;
  source: "builtin" | "imported";
  updatedAt: number;
  /** True while the server downloads the public lists for this category. */
  importing: boolean;
  /** Readable reason the last automatic download failed; empty otherwise. */
  lastError: string;
}
/** A curated set of search words. Counts and edits are for the whole household. */
export interface KeywordPack {
  id: string;
  label: string;
  description: string;
  defaultMode: PackMode;
  /** The pack never blocks: only off or alert can be chosen. */
  alertOnly: boolean;
  /** Words in effect: the built-in ones without the removed ones, plus the added ones. */
  count: number;
  added: string[];
  removed: string[];
  /** Effective words, sorted. Only sent with ?words=1 and after an edit. */
  words?: string[];
}
export interface CategoryPreset {
  category: string;
  label: string;
  description: string;
  url: string;
}

export interface Settings {
  timezone: string;
  inspectAllHttps: boolean;
  retention: { eventsDays: number };
  report: { enabled: boolean; dayOfWeek: number; hour: number; recipients: string[] };
  email: { configured: boolean; from: string };
  push: { configured: boolean; subscriptions: number };
  publicUrl: string;
  /** Child that new standard accounts are monitored as; null is automatic (the only child, if there is exactly one). */
  defaultProfileId: string | null;
  /** The built-in word lists: their version and when they last changed (unix ms). Read-only. */
  keywordPacks: { version: number; updatedAt: number };
}
