// What this browser does once the server has ended its session.
import type { SessionInfo } from "../api/types";
import { resetCache, setCache } from "./store";
import { stopStream } from "./stream";
import { clearOfflineData } from "./sw";

/** Drops everything cached for the signed-in parent and shows the sign-in screen. */
export function dropSession(): void {
  stopStream();
  resetCache();
  clearOfflineData();
  setCache<SessionInfo>("session", () => ({ user: null, needsSetup: false }));
}
