import { useState } from "react";
import type { CSSProperties } from "react";
import type { ChildOverview, StatsDay } from "../../api/types";
import { duration, weekdayName, weekdayShort } from "../../lib/fmt";
import { Avatar } from "../../ui/Avatar";
import { weekdayOfKey } from "../reports/range";
import { Tile, TileEmpty } from "./Tile";

interface Props {
  days: StatsDay[];
  profiles: ChildOverview[];
}

/** Screen time for the last seven days of one child; tabs switch child. Today is the bright column. */
export function WeekTile({ days, profiles }: Props) {
  const [picked, setPicked] = useState(profiles[0]?.profile.id ?? "");
  const child = profiles.find((c) => c.profile.id === picked) ?? profiles[0];
  if (!child) return null;
  const id = child.profile.id;
  const today = days[days.length - 1]?.date;

  const cols = days.map((d) => {
    const dow = weekdayOfKey(d.date);
    const sec = d.profiles.find((p) => p.profileId === id)?.activeSec ?? 0;
    const rule = child.profile.schedule[dow];
    const limit = rule && !rule.off && rule.limitMin > 0 ? rule.limitMin * 60 : 0;
    return { date: d.date, dow, sec, limit, today: d.date === today };
  });
  const max = Math.max(1, ...cols.map((c) => Math.max(c.sec, c.limit)));
  const total = cols.reduce((sum, c) => sum + c.sec, 0);
  const peak = cols.reduce((best, c) => (c.sec > best.sec ? c : best), cols[0]!);
  const summary =
    total === 0
      ? `Screen time for ${child.profile.name} over the last 7 days. None recorded.`
      : `Screen time for ${child.profile.name} over the last 7 days. Today ${duration(cols[cols.length - 1]?.sec ?? 0)}. Most on ${weekdayName(peak.dow)}, ${duration(peak.sec)}.`;

  return (
    <Tile
      id="tile-week"
      title="Last 7 days"
      aside={
        profiles.length > 1 ? (
          <div className="week-tabs" role="group" aria-label="Child">
            {profiles.map((c) => (
              <button key={c.profile.id} type="button" className="week-tab" aria-pressed={c.profile.id === id} onClick={() => setPicked(c.profile.id)} aria-label={c.profile.name} title={c.profile.name}>
                <Avatar name={c.profile.name} color={c.profile.color} size={26} />
              </button>
            ))}
          </div>
        ) : undefined
      }
    >
      {profiles.length > 1 && <p className="week-who caption">{child.profile.name}</p>}
      {total === 0 ? (
        <TileEmpty>No screen time recorded in the last 7 days.</TileEmpty>
      ) : (
        <>
          <div className="week-chart" role="img" aria-label={summary}>
            {cols.map((c, i) => (
              <div key={c.date} className="week-col" data-today={c.today || undefined} title={`${weekdayName(c.dow)}: ${duration(c.sec)}`}>
                <div className="week-plot">
                  <span className="week-bar" data-empty={c.sec === 0 || undefined} style={{ "--h": c.sec / max, "--i": i } as CSSProperties} />
                  {c.limit > 0 && <span className="week-limit" style={{ "--l": c.limit / max } as CSSProperties} />}
                  {c.today && c.sec > 0 && (
                    <span className="week-value mono" style={{ "--h": c.sec / max } as CSSProperties}>
                      {duration(c.sec)}
                    </span>
                  )}
                </div>
                <span className="week-axis mono">{weekdayShort(c.dow)}</span>
              </div>
            ))}
          </div>
          <p className="caption week-key" aria-hidden>
            <span className="week-key-limit" /> Daily limit
          </p>
          <table className="sr-only">
            <caption>Screen time for {child.profile.name}, last 7 days</caption>
            <thead>
              <tr>
                <th scope="col">Day</th>
                <th scope="col">Screen time</th>
              </tr>
            </thead>
            <tbody>
              {cols.map((c) => (
                <tr key={c.date}>
                  <th scope="row">{weekdayName(c.dow)}</th>
                  <td>{duration(c.sec)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}
    </Tile>
  );
}
