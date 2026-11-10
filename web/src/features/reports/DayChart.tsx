import type { CSSProperties } from "react";
import type { DayUsage } from "../../api/types";
import { duration, plural, weekdayName, weekdayShort } from "../../lib/fmt";
import { dayOfMonth, weekdayOfKey } from "./range";
import "./reports.css";

const MAX_AXIS_LABELS = 7;

function dayTitle(key: string): string {
  return `${weekdayName(weekdayOfKey(key))} ${dayOfMonth(key)}`;
}

export function DayChart({ days, today }: { days: DayUsage[]; today: string }) {
  const n = days.length;
  const max = days.reduce((m, d) => Math.max(m, d.activeSec), 0);
  const peak = max > 0 ? days.findIndex((d) => d.activeSec === max) : -1;
  const dense = n > MAX_AXIS_LABELS;
  const step = Math.ceil(n / MAX_AXIS_LABELS);
  const peakDay = days[peak];

  const summary = peakDay
    ? `Screen time per day over ${plural(n, "day")}. Most on ${dayTitle(peakDay.date)}, ${duration(max)}.`
    : `Screen time per day over ${plural(n, "day")}. None recorded.`;

  return (
    <figure className="report-chart" data-dense={dense || undefined}>
      <div className="report-bars" role="img" aria-label={summary}>
        {days.map((d, i) => {
          const isToday = d.date === today;
          const labelled = i % step === 0;
          const showValue = d.activeSec > 0 && (dense ? i === peak : true);
          const edge = i < 2 ? "start" : i > n - 3 ? "end" : undefined;
          return (
            <div
              key={d.date}
              className="report-col"
              data-today={isToday || undefined}
              data-peak={i === peak || undefined}
              data-future={d.date > today || undefined}
              data-edge={dense ? edge : undefined}
            >
              <div className="report-plot">
                <span
                  className="report-bar"
                  data-empty={d.activeSec === 0 || undefined}
                  style={{ "--h": max > 0 ? d.activeSec / max : 0, "--i": i } as CSSProperties}
                />
                {showValue && (
                  <span className="report-value mono" style={{ "--h": d.activeSec / max } as CSSProperties}>
                    {duration(d.activeSec)}
                  </span>
                )}
              </div>
              <span className="report-axis mono">{labelled ? (dense ? dayOfMonth(d.date) : weekdayShort(weekdayOfKey(d.date))) : ""}</span>
            </div>
          );
        })}
      </div>
      <table className="sr-only">
        <caption>Screen time per day</caption>
        <thead>
          <tr>
            <th scope="col">Day</th>
            <th scope="col">Screen time</th>
          </tr>
        </thead>
        <tbody>
          {days.map((d) => (
            <tr key={d.date}>
              <th scope="row">{dayTitle(d.date)}</th>
              <td>{duration(d.activeSec)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </figure>
  );
}
