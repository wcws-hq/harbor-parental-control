import type { CSSProperties } from "react";
import { Tile, TileEmpty } from "./Tile";

export interface RankItem {
  key: string;
  name: string;
  value: number;
  label: string;
}

interface Props {
  id: string;
  title: string;
  items: RankItem[];
  mono?: boolean;
  /** What the value means, read out with each row, e.g. "visits". */
  unit: string;
}

/** A short ranked list with a thin proportional bar per row. */
export function RankTile({ id, title, items, mono, unit }: Props) {
  const top = Math.max(1, ...items.map((i) => i.value));
  return (
    <Tile id={id} title={title}>
      {items.length === 0 ? (
        <TileEmpty>No activity yet today</TileEmpty>
      ) : (
        <ol className="rank">
          {items.map((item, i) => (
            <li key={item.key} className="rank-item" aria-label={`${i + 1}. ${item.name}, ${item.label} ${unit}`}>
              <span className="rank-line" aria-hidden>
                <span className={`rank-name truncate ${mono ? "mono" : ""}`}>{item.name}</span>
                <span className="rank-value mono">{item.label}</span>
              </span>
              <span className="rank-track" aria-hidden>
                <span className="rank-fill" style={{ "--w": item.value / top, "--i": i } as CSSProperties} />
              </span>
            </li>
          ))}
        </ol>
      )}
    </Tile>
  );
}
