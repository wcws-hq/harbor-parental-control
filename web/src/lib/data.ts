// Shared data hooks. Cache keys are the public names used by stream-driven invalidation.
import { api } from "../api/client";
import type { AuditEntry, CategoryInfo, DeviceLive, KeywordPack, Overview, ParentSession, ParentUser, Passkey, Profile, RequestRow, Settings } from "../api/types";
import { useQuery } from "./store";

export const useOverview = () => useQuery<Overview>("overview", api.overview);
export const useDevices = () => useQuery<DeviceLive[]>("devices", api.devices);
export const useProfiles = () => useQuery<Profile[]>("profiles", api.profiles);
export const useProfile = (id: string | null) => useQuery<Profile>(id ? `profile:${id}` : null, () => api.profile(id ?? ""));
export const useSettings = () => useQuery<Settings>("settings", api.settings);
export const useUsers = () => useQuery<ParentUser[]>("users", api.users);
export const usePasskeys = () => useQuery<Passkey[]>("passkeys", api.passkeys);
export const useSessions = () => useQuery<ParentSession[]>("sessions", api.sessions);
export const useAudit = () => useQuery<AuditEntry[]>("audit", () => api.audit(30));
export const useCategories = () => useQuery<CategoryInfo[]>("categories", api.categories);
export const useKeywordPacks = () => useQuery<KeywordPack[]>("keywordPacks", () => api.keywordPacks());
/** The same packs with their words, for the sheet that lists them. */
export const useKeywordPackWords = (enabled: boolean) => useQuery<KeywordPack[]>(enabled ? "keywordPacks:words" : null, () => api.keywordPacks(true));
export const useRequests = (status: "pending" | "all") => useQuery<RequestRow[]>(`requests:${status}`, () => api.requests(status, 60));
