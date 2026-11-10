import { memo } from "react";
import type { CSSProperties } from "react";
import type { StoredEvent } from "../../api/types";
import { clock } from "../../lib/fmt";
import { describe } from "./describe";

interface Props {
  event: StoredEvent;
  who?: string;
  flagged: boolean;
  fresh: boolean;
  selected: boolean;
  onSelect: (e: StoredEvent) => void;
  index: number;
}

export const EventRow = memo(function EventRow({ event, who, flagged, fresh, selected, onSelect, index }: Props) {
  const d = describe(event, flagged);
  const tone = d.tone ? `ev-${d.tone}` : "";
  return (
    <li className={`ev-item ${fresh ? "ev-fresh" : ""}`} style={{ "--i": Math.min(index, 8) } as CSSProperties}>
      <button type="button" className={`ev ev-${event.kind} ${tone}`} aria-pressed={selected} onClick={() => onSelect(event)}>
        <span className="ev-icon">{d.icon}</span>
        <span className="ev-text">
          <span className="ev-title">{d.title}</span>
          <span className="ev-meta caption">
            {who && <span className="truncate ev-who" data-sep={d.meta ? "" : undefined}>{who}</span>}
            {d.meta}
          </span>
        </span>
        <time className="ev-time mono" dateTime={new Date(event.ts).toISOString()}>
          {clock(event.ts)}
        </time>
      </button>
    </li>
  );
});
