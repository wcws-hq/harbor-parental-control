import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "../../api/client";
import type { Settings } from "../../api/types";
import { useSettings } from "../../lib/data";
import type { Query } from "../../lib/store";
import { peekCache, setCache } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";

export type SaveState = "idle" | "saving" | "saved" | "error";

const DEBOUNCE_MS = 700;
const SAVED_VISIBLE_MS = 2200;

interface Editor {
  query: Query<Settings>;
  /** Applies a change to the cached settings at once and saves the whole object shortly after. */
  edit: (change: (current: Settings) => Settings) => void;
  state: SaveState;
}

/**
 * Auto-saving editor for the shared Settings object: optimistic edits, one
 * debounced PUT for a burst of changes, rollback with a toast on failure.
 */
export function useSettingsEditor(onSaved?: (saved: Settings) => void): Editor {
  const query = useSettings();
  const [state, setState] = useState<SaveState>("idle");
  const lastSaved = useRef<Settings | undefined>(undefined);
  const timer = useRef(0);
  const fade = useRef(0);
  const revision = useRef(0);
  const pending = useRef(false);
  const onSavedRef = useRef(onSaved);

  useEffect(() => {
    onSavedRef.current = onSaved;
  }, [onSaved]);

  useEffect(() => {
    if (query.data && !pending.current) lastSaved.current = query.data;
  }, [query.data]);

  const flush = useCallback(async () => {
    window.clearTimeout(timer.current);
    pending.current = false;
    const next = peekCache<Settings>("settings");
    if (!next) return;
    const started = revision.current;
    setState("saving");
    try {
      const saved = await api.saveSettings(next);
      lastSaved.current = saved;
      if (revision.current !== started) return;
      setCache<Settings>("settings", () => saved);
      onSavedRef.current?.(saved);
      setState("saved");
      window.clearTimeout(fade.current);
      fade.current = window.setTimeout(() => setState("idle"), SAVED_VISIBLE_MS);
    } catch (err) {
      if (revision.current !== started) return;
      const before = lastSaved.current;
      if (before) setCache<Settings>("settings", () => before);
      setState("error");
      toast.error(errorText(err));
    }
  }, []);

  const edit = useCallback(
    (change: (current: Settings) => Settings) => {
      if (!peekCache<Settings>("settings")) return;
      revision.current++;
      pending.current = true;
      setCache<Settings>("settings", (prev) => (prev ? change(prev) : undefined));
      window.clearTimeout(timer.current);
      timer.current = window.setTimeout(() => void flush(), DEBOUNCE_MS);
    },
    [flush],
  );

  useEffect(
    () => () => {
      window.clearTimeout(fade.current);
      if (pending.current) void flush();
    },
    [flush],
  );

  return { query, edit, state };
}
