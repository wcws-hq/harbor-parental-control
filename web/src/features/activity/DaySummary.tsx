import type { StoredEvent } from "../../api/types";
import { plural } from "../../lib/fmt";

export interface Summary {
  events: number;
  sites: number;
  searches: number;
  blocks: number;
  alerts: number;
}

export function summarize(events: StoredEvent[]): Summary {
  const sites = new Set<string>();
  const out: Summary = { events: events.length, sites: 0, searches: 0, blocks: 0, alerts: 0 };
  for (const ev of events) {
    if (ev.kind === "web") sites.add(ev.data.host.toLowerCase());
    else if (ev.kind === "search") out.searches++;
    else if (ev.kind === "block") out.blocks++;
    else if (ev.kind === "alert") out.alerts++;
  }
  out.sites = sites.size;
  return out;
}

interface Props {
  title: string;
  summary: Summary;
  /** More events exist than are loaded, so the numbers are lower bounds. */
  partial: boolean;
}

/** One line of counts for the selected day, taken from the events loaded so far. */
export function DaySummary({ title, summary, partial }: Props) {
  const plus = partial ? "+" : "";
  const spoken = (n: number, one: string, many?: string) => (partial ? `${n} or more ${many ?? `${one}s`}` : plural(n, one, many));
  const cells = [
    { n: summary.events, one: "event" },
    { n: summary.sites, one: "site" },
    { n: summary.searches, one: "search", many: "searches" },
    { n: summary.blocks, one: "block" },
    { n: summary.alerts, one: "alert" },
  ];
  const text = cells.map((c) => spoken(c.n, c.one, c.many)).join(", ");
  return (
    <div className="summary" title={partial ? "Counts cover the events loaded so far. Load more to see the rest of the day." : undefined}>
      <h2 className="summary-title">{title}</h2>
      <p className="summary-counts" aria-label={`${title}: ${text}`}>
        {cells.map((c) => (
          <span key={c.one} className="summary-cell" data-zero={c.n === 0 || undefined} aria-hidden>
            <b className="mono">
              {c.n}
              {plus}
            </b>{" "}
            {c.n === 1 && !partial ? c.one : (c.many ?? `${c.one}s`)}
          </span>
        ))}
      </p>
    </div>
  );
}
