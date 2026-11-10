import type { Overview } from "../../api/types";
import { duration } from "../../lib/fmt";
import { ErrorState } from "../../ui/Layout";
import { CounterTile } from "./CounterTile";
import { PulseTile } from "./PulseTile";
import { RankTile } from "./RankTile";
import { ScreenTimeTile } from "./ScreenTimeTile";
import { TodaySkeleton } from "./TodaySkeleton";
import { useStats } from "./useStats";
import { WeekTile } from "./WeekTile";
import "./today.css";

/** Home section: live pulse, screen time, the week, top sites and apps, and the day's counters. */
export default function TodayAtAGlance({ data }: { data: Overview }) {
  const stats = useStats();
  const s = stats.data;
  return (
    <section className="today" aria-labelledby="today-title">
      <h2 className="group-title" id="today-title">
        Today at a glance
      </h2>
      {stats.error && <ErrorState compact error={stats.error} onRetry={() => void stats.reload()} />}
      {!s && !stats.error && <TodaySkeleton />}
      {s && (
        <div className="today-grid">
          <PulseTile points={s.perMinute} />
          <CounterTile today={s.today} yesterday={s.yesterday} />
          <ScreenTimeTile profiles={data.profiles} />
          <WeekTile days={s.days} profiles={data.profiles} />
          <RankTile id="tile-sites" title="Top sites" unit="visits" mono items={s.today.topSites.map((x) => ({ key: x.host, name: x.host, value: x.visits, label: String(x.visits) }))} />
          <RankTile id="tile-apps" title="Top apps" unit="" items={s.today.topApps.map((x) => ({ key: x.app, name: x.app, value: x.seconds, label: duration(x.seconds) }))} />
        </div>
      )}
    </section>
  );
}
