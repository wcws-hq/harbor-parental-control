import { useEffect, useMemo, useState } from "react";
import type { CSSProperties } from "react";
import type { MinutePoint } from "../../api/types";
import { clock, plural } from "../../lib/fmt";
import { useStreamConnected } from "../../lib/stream";
import { Tile } from "./Tile";

const MINUTE = 60_000;
const SLOTS = 60;
const SLOT_W = 4;
const BAR_W = 2.6;
const HEIGHT = 72;
/** Least height the busiest minute is drawn against, so one stray event does not fill the chart. */
const MIN_SCALE = 4;

/** The current minute number, advancing on the minute so the chart keeps scrolling when nothing happens. */
function useNowMinute(): number {
  const [minute, setMinute] = useState(() => Math.floor(Date.now() / MINUTE));
  useEffect(() => {
    let timer: number | undefined;
    const sync = () => setMinute(Math.floor(Date.now() / MINUTE));
    const arm = () => {
      timer = window.setTimeout(() => {
        sync();
        arm();
      }, MINUTE - (Date.now() % MINUTE) + 40);
    };
    arm();
    document.addEventListener("visibilitychange", sync);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", sync);
    };
  }, []);
  return minute;
}

/** Events per minute for the last hour, as bars that scroll left as the clock moves. */
export function PulseTile({ points }: { points: MinutePoint[] }) {
  const connected = useStreamConnected();
  const nowMinute = useNowMinute();
  // The bars rise one after another on first paint only; later ones appear without delay.
  const [intro, setIntro] = useState(true);
  useEffect(() => {
    const t = window.setTimeout(() => setIntro(false), 1200);
    return () => window.clearTimeout(t);
  }, []);

  const bars = useMemo(() => {
    const byMinute = new Map(points.map((p) => [p.t / MINUTE, p.count]));
    // One extra bar on the left sits outside the view, so the one that scrolls out is already drawn.
    return Array.from({ length: SLOTS + 1 }, (_, i) => {
      const minute = nowMinute - SLOTS + i;
      return { minute, count: byMinute.get(minute) ?? 0 };
    });
  }, [points, nowMinute]);

  const visible = bars.slice(1);
  const total = visible.reduce((sum, b) => sum + b.count, 0);
  const peak = visible.reduce((best, b) => (b.count > best.count ? b : best), visible[0]!);
  const scale = Math.max(MIN_SCALE, peak.count);

  const summary =
    total === 0
      ? "Events per minute over the last hour. No activity."
      : `Events per minute over the last hour. ${plural(total, "event")} in total. Busiest minute ${clock(peak.minute * MINUTE)} with ${plural(peak.count, "event")}.`;

  return (
    <Tile
      id="tile-pulse"
      title="Live activity"
      aside={
        <span className="pulse-live caption" data-on={connected || undefined}>
          <span className="pulse-dot" aria-hidden />
          {connected ? "Live" : "Reconnecting"}
        </span>
      }
    >
      <p className="pulse-total">
        <span className="mono pulse-number">{total}</span>
        <span className="caption">{total === 1 ? "event" : "events"} in the last hour</span>
      </p>
      <div className="pulse-chart">
        <svg className="pulse-svg" data-intro={intro || undefined} viewBox={`0 0 ${SLOTS * SLOT_W} ${HEIGHT}`} preserveAspectRatio="none" role="img" aria-label={summary}>
          <line className="pulse-grid" x1="0" x2={SLOTS * SLOT_W} y1={HEIGHT / 2} y2={HEIGHT / 2} vectorEffect="non-scaling-stroke" />
          {bars.map((b, i) => (
            <g key={b.minute} className="pulse-col" style={{ transform: `translateX(${(i - 1) * SLOT_W}px)` }}>
              <rect
                className="pulse-bar"
                data-empty={b.count === 0 || undefined}
                x={(SLOT_W - BAR_W) / 2}
                y={0}
                width={BAR_W}
                height={HEIGHT}
                style={{ "--s": b.count === 0 ? 0.03 : Math.max(0.1, b.count / scale), "--i": i } as CSSProperties}
              />
            </g>
          ))}
        </svg>
        {total === 0 && <p className="pulse-quiet caption">Quiet for the last hour</p>}
      </div>
      <div className="pulse-axis caption" aria-hidden>
        <span>60 min ago</span>
        <span>30</span>
        <span>Now</span>
      </div>
    </Tile>
  );
}
