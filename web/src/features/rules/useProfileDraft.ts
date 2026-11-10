import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "../../api/client";
import type { Overview, Profile } from "../../api/types";
import { invalidate, setCache } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import { scheduleValid } from "./schedule";

export type SaveState = "idle" | "saving" | "saved" | "error";

const DEBOUNCE_MS = 700;

interface Draft {
  /** What the editor shows: unsaved edits when there are any, else the server copy. */
  profile: Profile;
  state: SaveState;
  update: (change: (p: Profile) => Profile) => void;
  /** Drops unsaved edits without sending them (used when the child is removed). */
  discard: () => void;
}

/**
 * Local edits on top of the server profile, saved after a short pause. Server
 * refetches are ignored while edits are unsaved because the view prefers them.
 */
export function useProfileDraft(server: Profile): Draft {
  const [pending, setPending] = useState<Profile | null>(null);
  const [state, setState] = useState<SaveState>("idle");
  const pendingRef = useRef<Profile | null>(null);
  const serverRef = useRef(server);
  const inflight = useRef(false);

  useEffect(() => {
    serverRef.current = server;
  }, [server]);

  const flush = useCallback(async () => {
    if (inflight.current) return;
    inflight.current = true;
    try {
      for (;;) {
        const sent = pendingRef.current;
        if (!sent || !scheduleValid(sent.schedule)) return;
        setState("saving");
        const saved = await api.updateProfile(sent);
        setCache<Profile>(`profile:${saved.id}`, () => saved);
        setCache<Profile[]>("profiles", (list) => list?.map((p) => (p.id === saved.id ? saved : p)));
        setCache<Overview>("overview", (o) =>
          o && { ...o, profiles: o.profiles.map((c) => (c.profile.id === saved.id ? { ...c, profile: saved } : c)) },
        );
        invalidate("overview");
        if (pendingRef.current === sent) {
          pendingRef.current = null;
          setPending(null);
          setState("saved");
          return;
        }
      }
    } catch (err) {
      pendingRef.current = null;
      setPending(null);
      setState("error");
      toast.error(errorText(err));
    } finally {
      inflight.current = false;
    }
  }, []);

  useEffect(() => {
    if (!pending || !scheduleValid(pending.schedule)) return;
    const timer = window.setTimeout(() => void flush(), DEBOUNCE_MS);
    return () => window.clearTimeout(timer);
  }, [pending, flush]);

  useEffect(() => {
    const onHide = () => {
      if (document.visibilityState === "hidden") void flush();
    };
    document.addEventListener("visibilitychange", onHide);
    return () => {
      document.removeEventListener("visibilitychange", onHide);
      void flush();
    };
  }, [flush]);

  const update = useCallback((change: (p: Profile) => Profile) => {
    const next = change(pendingRef.current ?? serverRef.current);
    pendingRef.current = next;
    setPending(next);
    setState(scheduleValid(next.schedule) ? "saving" : "error");
  }, []);

  const discard = useCallback(() => {
    pendingRef.current = null;
    setPending(null);
    setState("idle");
  }, []);

  return { profile: pending ?? server, state, update, discard };
}
