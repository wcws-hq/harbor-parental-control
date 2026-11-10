import type { ReactNode } from "react";
import type { ChildReport, Profile } from "../../api/types";
import { dateShort, duration, weekdayName } from "../../lib/fmt";
import { Avatar } from "../../ui/Avatar";
import { Group, Row } from "../../ui/Layout";
import { DayChart } from "./DayChart";
import { startOfDay, weekdayOfKey } from "./range";
import { ReportLists } from "./ReportLists";
import "./reports.css";

// The report keeps the top N of each list, so counts at the cap are lower bounds.
const CAP = { sites: 15, blocks: 20, searches: 100, alerts: 50 };

function atLeast(n: number, cap: number): string {
  return n >= cap ? `${n}+` : String(n);
}

function Stat({ label, value, detail }: { label: string; value: ReactNode; detail?: ReactNode }) {
  return <Row title={label} detail={detail} trailing={<span className="mono report-stat">{value}</span>} />;
}

export function hasData(c: ChildReport): boolean {
  return (
    c.activeSec > 0 ||
    c.topSites.length + c.topApps.length + c.searches.length + c.blocks.length + c.requests.length + c.alerts.length + c.logins.length > 0
  );
}

export function ReportChild({ child, profile, today }: { child: ChildReport; profile: Profile | undefined; today: string }) {
  const elapsed = child.days.filter((d) => d.date <= today).length || child.days.length || 1;
  const busiest = child.days.reduce<ChildReport["days"][number] | null>((best, d) => (d.activeSec > (best?.activeSec ?? 0) ? d : best), null);
  const blocked = child.blocks.reduce((sum, b) => sum + b.count, 0);
  const allowed = child.requests.filter((r) => r.status === "allowed").length;
  const denied = child.requests.filter((r) => r.status === "denied").length;
  const flagged = child.searches.filter((s) => s.flagged).length;

  return (
    <section className="report-child" aria-label={child.name}>
      <header className="report-child-head">
        {profile && <Avatar name={profile.name} color={profile.color} size={36} />}
        <div className="report-child-text">
          <h2 className="report-child-name truncate">{child.name}</h2>
          {child.devices.length > 0 && <p className="caption truncate">{child.devices.join(", ")}</p>}
        </div>
      </header>

      <div className="report-grid">
        <div className="report-main">
          <Group title="Summary">
            <Stat label="Screen time" value={duration(child.activeSec)} />
            <Stat label="Average per day" value={duration(child.activeSec / elapsed)} />
            <Stat
              label="Busiest day"
              value={busiest ? duration(busiest.activeSec) : "None"}
              detail={busiest ? `${weekdayName(weekdayOfKey(busiest.date))}, ${dateShort(startOfDay(busiest.date))}` : undefined}
            />
            <Stat label="Sites visited" value={atLeast(child.topSites.length, CAP.sites)} />
            <Stat label="Blocked attempts" value={atLeast(blocked, CAP.blocks)} />
            <Stat label="Requests" value={`${allowed} allowed, ${denied} denied`} />
            <Stat
              label="Searches"
              value={atLeast(child.searches.length, CAP.searches)}
              detail={flagged > 0 ? <span className="report-warn">{flagged} flagged</span> : undefined}
            />
            <Stat label="Alerts" value={atLeast(child.alerts.length, CAP.alerts)} />
          </Group>
          <Group title="Screen time per day">
            <DayChart days={child.days} today={today} />
          </Group>
        </div>
        <div className="report-lists">
          <ReportLists child={child} />
        </div>
      </div>
    </section>
  );
}
