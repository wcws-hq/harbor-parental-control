import { useState } from "react";
import { ActivityFeed } from "./ActivityFeed";
import { DayBar, parseDay, useToday } from "./DayBar";

/** One child's activity with its own day selector, for embedding in a page that is not the Activity page. */
export function ActivityDay({ profile }: { profile: string }) {
  const today = useToday();
  const [picked, setPicked] = useState<string | null>(null);
  const day = parseDay(picked, today);
  return (
    <div className="activity-embed">
      <DayBar day={day} today={today} onChange={(d) => setPicked(d === today ? null : d)} />
      <ActivityFeed profile={profile} showWho={false} day={day} today={today} />
    </div>
  );
}
