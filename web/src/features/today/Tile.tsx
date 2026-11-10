import type { ReactNode } from "react";

interface Props {
  id: string;
  title: string;
  aside?: ReactNode;
  children: ReactNode;
}

/** The common frame of every chart tile: same padding, same header, body fills the height. */
export function Tile({ id, title, aside, children }: Props) {
  return (
    <section className="tile" aria-labelledby={id}>
      <header className="tile-head">
        <h3 className="tile-title" id={id}>
          {title}
        </h3>
        {aside}
      </header>
      <div className="tile-body">{children}</div>
    </section>
  );
}

export function TileEmpty({ children }: { children: ReactNode }) {
  return <p className="tile-empty caption">{children}</p>;
}
