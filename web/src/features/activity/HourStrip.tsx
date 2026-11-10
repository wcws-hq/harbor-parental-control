import type { CSSProperties } from "react";

export interface HourCell {
  hour: number;
  count: number;
  /** Events of this hour are not loaded yet; the count is unknown. */
  unloaded: boolean;
  /** The hour has not happened yet. */
  future: boolean;
}

interface Props {
  cells: HourCell[];
  currentHour: number | null;
  onJump: (hour: number) => void;
}

const LABELS = [0, 6, 12, 18];

function label(c: HourCell): string {
  const at = `${String(c.hour).padStart(2, "0")}:00`;
  if (c.future) return `${at}, not yet`;
  if (c.unloaded) return `${at}, load earlier events and jump here`;
  return `${at}, ${c.count} ${c.count === 1 ? "event" : "events"}`;
}

/** 24 hour strip of the selected day: bar height is the number of events, tap to jump to that hour. */
export function HourStrip({ cells, currentHour, onJump }: Props) {
  const max = Math.max(1, ...cells.map((c) => c.count));
  return (
    <div className="strip" role="group" aria-label="Jump to hour">
      <div className="strip-cells">
        {cells.map((c) => {
          const off = c.future || (!c.unloaded && c.count === 0);
          return (
            <button
              key={c.hour}
              type="button"
              className="strip-cell"
              aria-label={label(c)}
              title={label(c)}
              disabled={off}
              data-now={c.hour === currentHour || undefined}
              data-unloaded={c.unloaded || undefined}
              onClick={() => onJump(c.hour)}
            >
              <span className="strip-bar" style={{ "--h": c.unloaded ? 0.38 : c.count / max } as CSSProperties} />
            </button>
          );
        })}
      </div>
      <div className="strip-axis mono" aria-hidden>
        {LABELS.map((h) => (
          <span key={h} style={{ gridColumn: h + 1 }}>
            {String(h).padStart(2, "0")}
          </span>
        ))}
      </div>
    </div>
  );
}
