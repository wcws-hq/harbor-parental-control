import { ArrowDown, ArrowUp } from "@phosphor-icons/react";
import type { DayCounters } from "../../api/types";
import { Tile } from "./Tile";

const ITEMS: { key: keyof DayCounters; label: string; unit: string }[] = [
  { key: "blocks", label: "Blocked", unit: "blocked attempts" },
  { key: "searches", label: "Searches", unit: "searches" },
  { key: "alerts", label: "Alerts", unit: "alerts" },
  { key: "requests", label: "Requests", unit: "requests" },
];

function Delta({ now, before, unit, warn }: { now: number; before: number; unit: string; warn: boolean }) {
  const d = now - before;
  if (d === 0) {
    return (
      <span className="counter-delta" data-dir="same">
        <span aria-hidden>Same</span>
        <span className="sr-only">Same {unit} as at this time yesterday</span>
      </span>
    );
  }
  const n = Math.abs(d);
  return (
    <span className="counter-delta" data-dir={d > 0 ? "up" : "down"} data-warn={(warn && d > 0) || undefined}>
      <span aria-hidden>
        {d > 0 ? <ArrowUp size={11} weight="bold" /> : <ArrowDown size={11} weight="bold" />}
        <span className="mono">{n}</span>
      </span>
      <span className="sr-only">
        {n} {d > 0 ? "more" : "fewer"} {unit} than at this time yesterday
      </span>
    </span>
  );
}

/** Blocked attempts, searches, alerts and requests today, each against the same time yesterday. */
export function CounterTile({ today, yesterday }: { today: DayCounters; yesterday: DayCounters }) {
  return (
    <Tile id="tile-counters" title="Today so far">
      <dl className="counters">
        {ITEMS.map((it) => (
          <div key={it.key} className="counter">
            <dt className="caption">{it.label}</dt>
            <dd>
              <span className="mono counter-value">{today[it.key]}</span>
              <Delta now={today[it.key]} before={yesterday[it.key]} unit={it.unit} warn={it.key === "alerts"} />
            </dd>
          </div>
        ))}
      </dl>
      <p className="caption counters-note">Arrows compare with the same time yesterday.</p>
    </Tile>
  );
}
