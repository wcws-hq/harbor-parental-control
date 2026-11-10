import { useEffect, useMemo, useRef, useState } from "react";
import { MagnifyingGlass, Pulse, X } from "@phosphor-icons/react";
import type { StoredEvent } from "../../api/types";
import { useOverview } from "../../lib/data";
import { onBus } from "../../lib/bus";
import { dayFull, hourOf, plural } from "../../lib/fmt";
import { useWide } from "../../lib/media";
import { Button } from "../../ui/Button";
import { EmptyState, ErrorState, Skeleton } from "../../ui/Layout";
import { Sheet } from "../../ui/Sheet";
import { addDays, startOfDay } from "../reports/range";
import { DaySummary, summarize } from "./DaySummary";
import { EventDetail } from "./EventDetail";
import { EventRow } from "./EventRow";
import { useClock } from "./DayBar";
import { HourStrip } from "./HourStrip";
import type { HourCell } from "./HourStrip";
import { matchesParams, useEvents } from "./useEvents";
import "./activity.css";

type FilterKey = "all" | "web" | "search" | "block" | "app" | "session" | "alert";

const FILTERS: { key: FilterKey; label: string; kinds: string[] }[] = [
  { key: "all", label: "All", kinds: ["web", "search", "block", "app", "session", "request", "alert", "tamper"] },
  { key: "web", label: "Web", kinds: ["web"] },
  { key: "search", label: "Searches", kinds: ["search"] },
  { key: "block", label: "Blocks", kinds: ["block"] },
  { key: "app", label: "Apps", kinds: ["app"] },
  { key: "session", label: "Sessions", kinds: ["session"] },
  { key: "alert", label: "Alerts", kinds: ["alert", "tamper"] },
];

const KNOWN = new Set(["web", "search", "block", "app", "session", "request", "alert", "tamper"]);

interface Slot {
  hour: number;
  events: StoredEvent[];
}

/** Events of one day, newest first, grouped by hour. */
function groupByHour(events: StoredEvent[]): Slot[] {
  const slots: Slot[] = [];
  for (const ev of events) {
    const hour = hourOf(ev.ts);
    let slot = slots[slots.length - 1];
    if (!slot || slot.hour !== hour) {
      slot = { hour, events: [] };
      slots.push(slot);
    }
    slot.events.push(ev);
  }
  return slots;
}

interface Props {
  profile?: string;
  showWho: boolean;
  /** Calendar day shown, 2026-11-09. */
  day: string;
  today: string;
}

export function ActivityFeed({ profile, showWho, day, today }: Props) {
  const [filter, setFilter] = useState<FilterKey>("all");
  const [text, setText] = useState("");
  const [q, setQ] = useState("");
  const [selected, setSelected] = useState<StoredEvent | null>(null);
  const [fresh, setFresh] = useState<Set<number>>(new Set());
  const scroller = useRef<HTMLDivElement>(null);
  const wide = useWide();
  const overview = useOverview();

  useEffect(() => {
    const t = window.setTimeout(() => setQ(text.trim()), 350);
    return () => window.clearTimeout(t);
  }, [text]);

  const kinds = useMemo(() => FILTERS.find((f) => f.key === filter)?.kinds ?? [], [filter]);
  const from = useMemo(() => startOfDay(day), [day]);
  const to = useMemo(() => startOfDay(addDays(day, 1)) - 1, [day]);

  const params = useMemo(() => ({ profile, kinds, q, from, to }), [profile, kinds, q, from, to]);
  const feed = useEvents(params);
  const paramsRef = useRef(params);
  useEffect(() => {
    paramsRef.current = params;
  });
  const { prepend } = feed;

  useEffect(
    () =>
      onBus("activity", (ev) => {
        if (!KNOWN.has(ev.kind) || !matchesParams(ev, paramsRef.current)) return;
        prepend(ev);
        setFresh((s) => new Set(s).add(ev.seq));
      }),
    [prepend],
  );

  const names = useMemo(() => new Map((overview.data?.profiles ?? []).map((c) => [c.profile.id, c.profile.name])), [overview.data]);
  const flaggedSet = useMemo(() => {
    const set = new Set<string>();
    for (const ev of feed.events) if (ev.kind === "alert" && ev.data.source === "search") set.add(`${ev.profileId}|${ev.data.detail.toLowerCase()}`);
    return set;
  }, [feed.events]);

  const events = useMemo(() => feed.events.filter((e) => KNOWN.has(e.kind)), [feed.events]);
  const slots = useMemo(() => groupByHour(events), [events]);
  const summary = useMemo(() => summarize(events), [events]);
  const partial = feed.next !== null;

  const isToday = day === today;
  const now = useClock();
  const currentHour = isToday ? hourOf(now) : null;
  const cells = useMemo<HourCell[]>(() => {
    const counts = new Array<number>(24).fill(0);
    for (const s of slots) counts[s.hour] = s.events.length;
    // While more events are waiting, hours older than the oldest loaded event are not known yet.
    const oldest = slots.length > 0 ? slots[slots.length - 1]?.hour ?? 0 : 24;
    return counts.map((count, hour) => ({
      hour,
      count,
      unloaded: partial && hour < oldest,
      future: currentHour !== null && hour > currentHour,
    }));
  }, [slots, partial, currentHour]);

  const scrollToHour = (hour: number) => {
    // The newest hours come first, so the first section at or before the hour is the closest one that has events.
    const nodes = Array.from(scroller.current?.querySelectorAll<HTMLElement>("[data-hour]") ?? []);
    const target = nodes.find((n) => Number(n.dataset.hour) <= hour) ?? nodes[nodes.length - 1];
    const calm = matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (!target) return;
    const behavior = calm ? "auto" : "smooth";
    const box = scroller.current;
    if (box && getComputedStyle(box).overflowY === "auto") {
      // Wide screens: the list scrolls inside the page, so move only the list and leave the page where it is.
      box.scrollTo({ top: box.scrollTop + target.getBoundingClientRect().top - box.getBoundingClientRect().top, behavior });
    } else {
      target.scrollIntoView({ block: "start", behavior });
    }
  };

  const onJump = async (hour: number) => {
    if (cells[hour]?.unloaded) {
      await feed.loadUntil(from + hour * 3_600_000);
      // Let React commit the newly loaded rows before measuring.
      await new Promise<void>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done())));
    }
    scrollToHour(hour);
  };

  const whoOf = (ev: StoredEvent) => names.get(ev.profileId) ?? (ev.user ? ev.user : "Unmonitored");
  // The selection only counts while its event is in the list, so changing day or filter clears the pane.
  const active = selected && events.some((e) => e.seq === selected.seq) ? selected : null;
  const detail = active ? <EventDetail event={active} childName={whoOf(active)} /> : null;
  const filtered = q !== "" || filter !== "all";
  const dayName = isToday ? "today" : dayFull(from);
  const title = isToday ? `Today, ${dayFull(from)}` : day === addDays(today, -1) ? `Yesterday, ${dayFull(from)}` : dayFull(from);

  return (
    <div className="feed-layout">
      <div className="feed-main">
        <div className="feed-controls">
          <label className="search">
            <MagnifyingGlass size={18} aria-hidden />
            <span className="sr-only">Search activity</span>
            <input type="search" placeholder="Search sites, searches, apps" value={text} onChange={(e) => setText(e.target.value)} enterKeyHint="search" />
            {text && (
              <button type="button" className="search-clear" aria-label="Clear search" onClick={() => setText("")}>
                <X size={16} />
              </button>
            )}
          </label>
          <div className="filters" role="group" aria-label="Filter by type">
            {FILTERS.map((f) => (
              <button key={f.key} type="button" className="filter" aria-pressed={filter === f.key} onClick={() => setFilter(f.key)}>
                {f.label}
              </button>
            ))}
          </div>
        </div>

        <DaySummary title={title} summary={summary} partial={partial} />
        <HourStrip cells={cells} currentHour={currentHour} onJump={(h) => void onJump(h)} />

        <div className="feed-scroll" ref={scroller}>
          {feed.status === "loading" && <FeedSkeleton />}
          {feed.status === "error" && feed.events.length === 0 && <ErrorState error={feed.error ?? new Error("Could not load activity")} onRetry={feed.reload} />}
          {feed.status !== "loading" && !(feed.status === "error" && feed.events.length === 0) && events.length === 0 && (
            <EmptyState
              icon={<Pulse size={24} />}
              title={filtered ? "Nothing matches" : isToday ? "No activity yet today" : `No activity on ${dayName}`}
              body={
                filtered
                  ? "Try a different filter, clear the search or pick another day."
                  : isToday
                    ? "Websites, searches, apps and sign-ins show up here a few seconds after they happen on the computer."
                    : "Nothing was recorded for this day. Try the previous day or pick a date."
              }
            />
          )}

          {slots.map((slot) => (
            <section key={slot.hour} className="hour" data-hour={slot.hour} aria-labelledby={`hour-${slot.hour}`}>
              <h3 className="hour-head" id={`hour-${slot.hour}`}>
                <span className="mono">{String(slot.hour).padStart(2, "0")}:00</span>
                <span className="caption mono">{plural(slot.events.length, "event")}</span>
              </h3>
              <ul>
                {slot.events.map((ev, i) => (
                  <EventRow
                    key={ev.seq}
                    event={ev}
                    index={i}
                    who={showWho ? whoOf(ev) : undefined}
                    flagged={ev.kind === "search" && flaggedSet.has(`${ev.profileId}|${ev.data.query.toLowerCase()}`)}
                    fresh={fresh.has(ev.seq)}
                    selected={active?.seq === ev.seq}
                    onSelect={setSelected}
                  />
                ))}
              </ul>
            </section>
          ))}

          {feed.status === "more" && <FeedSkeleton rows={2} />}
          {feed.status === "error" && feed.events.length > 0 && <ErrorState compact error={feed.error ?? new Error("Could not load more")} onRetry={feed.loadMore} />}
          {feed.next !== null && feed.status !== "more" && (
            <div className="feed-more">
              <Button onClick={feed.loadMore}>Load more</Button>
              <p className="caption">Showing the newest {events.length} events of {dayName}.</p>
            </div>
          )}
          {feed.next === null && events.length > 0 && feed.status === "ready" && <p className="caption feed-end">That is everything for {dayName}.</p>}
        </div>
      </div>

      {wide ? (
        <aside className="feed-detail" aria-label="Event details">
          {detail ?? <p className="caption detail-empty">Select an event to see everything recorded about it.</p>}
        </aside>
      ) : (
        <Sheet open={active !== null} onClose={() => setSelected(null)} title="Event details">
          {detail}
        </Sheet>
      )}
    </div>
  );
}

function FeedSkeleton({ rows = 6 }: { rows?: number }) {
  return (
    <div className="skeleton-rows" role="status" aria-label="Loading activity">
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="skeleton-row" style={{ minHeight: 56 }}>
          <Skeleton w={20} h={20} r={5} />
          <div className="skeleton-lines">
            <Skeleton w={`${50 + ((i * 19) % 40)}%`} />
            <Skeleton w={`${25 + ((i * 13) % 25)}%`} h={11} />
          </div>
          <Skeleton w={36} h={11} />
        </div>
      ))}
    </div>
  );
}
