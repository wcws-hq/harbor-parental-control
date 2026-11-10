import type { CSSProperties, ReactNode } from "react";
import { Skeleton } from "../../ui/Layout";

export type TileState = "none" | "imported" | "live" | "error";

interface TileProps {
  index: number;
  /** Tile heading: plain text or a button. */
  title: ReactNode;
  /** Small control pinned to the top right, such as a refresh button. */
  action?: ReactNode;
  /** One short meta line next to a status dot. Truncates, never wraps. */
  meta: ReactNode;
  state?: TileState;
  metaTitle?: string;
  /** Free text between the meta line and the control row. */
  body?: ReactNode;
  /** Control row, always pinned to the tile bottom. */
  control: ReactNode;
  tone?: "alert" | "block";
  dim?: boolean;
  tooltip?: string;
}

/** One equal-height tile: heading and meta on top, control row on the bottom edge. */
export function Tile({ index, title, action, meta, state = "none", metaTitle, body, control, tone, dim, tooltip }: TileProps) {
  return (
    <li className="tile enter" data-tone={tone} data-dim={dim || undefined} style={{ "--i": index } as CSSProperties} title={tooltip}>
      <div className="tile-head">
        <div className="tile-title">{title}</div>
        {action}
      </div>
      <p className="tile-meta caption" title={metaTitle}>
        <span className="tile-dot" data-state={state} aria-hidden />
        <span className="tile-meta-text">{meta}</span>
      </p>
      {body ? <div className="tile-body">{body}</div> : <div className="tile-body" />}
      <div className="tile-control">{control}</div>
    </li>
  );
}

export function TileSkeleton({ label, count, withBody }: { label: string; count: number; withBody?: boolean }) {
  return (
    <ul className={`tile-grid${withBody ? " tile-grid-wide" : ""}`} role="status" aria-label={label}>
      {Array.from({ length: count }, (_, i) => (
        <li key={i} className="tile">
          <Skeleton w={`${50 + ((i * 13) % 30)}%`} h={16} />
          <Skeleton w="40%" h={12} />
          <div className="tile-body">{withBody && <Skeleton w="90%" h={12} />}</div>
          <Skeleton h={36} r={10} />
        </li>
      ))}
    </ul>
  );
}
