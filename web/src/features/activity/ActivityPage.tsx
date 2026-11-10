import { useLocation, navigate } from "../../lib/router";
import { useOverview } from "../../lib/data";
import { Avatar } from "../../ui/Avatar";
import { PageHeader } from "../../ui/Layout";
import { ActivityFeed } from "./ActivityFeed";
import { DayBar, parseDay, useToday } from "./DayBar";

export function ActivityPage() {
  const { search } = useLocation();
  const overview = useOverview();
  const today = useToday();
  const child = search.get("child") ?? "";
  const day = parseDay(search.get("day"), today);
  const children = overview.data?.profiles ?? [];

  const go = (nextChild: string, nextDay: string) => {
    const q = new URLSearchParams();
    if (nextChild) q.set("child", nextChild);
    if (nextDay !== today) q.set("day", nextDay);
    const s = q.toString();
    navigate(s ? `/activity?${s}` : "/activity", { replace: true });
  };

  return (
    <>
      <PageHeader title="Activity" />
      <div className="activity">
        <div className="activity-bar">
          {children.length > 1 && (
            <div className="filters child-filters" role="group" aria-label="Child">
              <button type="button" className="filter" aria-pressed={child === ""} onClick={() => go("", day)}>
                Everyone
              </button>
              {children.map((c) => (
                <button key={c.profile.id} type="button" className="filter filter-child" aria-pressed={child === c.profile.id} onClick={() => go(c.profile.id, day)}>
                  <Avatar name={c.profile.name} color={c.profile.color} size={20} />
                  {c.profile.name}
                </button>
              ))}
            </div>
          )}
          <DayBar day={day} today={today} onChange={(d) => go(child, d)} />
        </div>
        <ActivityFeed key={child} profile={child || undefined} showWho={child === ""} day={day} today={today} />
      </div>
    </>
  );
}
