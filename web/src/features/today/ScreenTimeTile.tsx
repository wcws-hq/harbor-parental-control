import type { ChildOverview } from "../../api/types";
import { duration } from "../../lib/fmt";
import { Link } from "../../lib/router";
import { Avatar } from "../../ui/Avatar";
import { Progress } from "../../ui/Layout";
import { Tile } from "./Tile";

function tone(child: ChildOverview): "accent" | "warn" | "danger" {
  if (child.limitSec === null) return "accent";
  const left = child.secondsLeft ?? Math.max(0, child.limitSec - child.usedTodaySec);
  return left <= 0 ? "danger" : left <= child.limitSec * 0.15 ? "warn" : "accent";
}

/** Screen time used today per child, as a thin bar against the daily limit. */
export function ScreenTimeTile({ profiles }: { profiles: ChildOverview[] }) {
  // Without a limit there is nothing to measure against, so the bar compares the children with each other.
  const longest = Math.max(1, ...profiles.map((c) => c.usedTodaySec));
  return (
    <Tile id="tile-screen" title="Screen time today">
      <ul className="screen-list">
        {profiles.map((c) => (
          <li key={c.profile.id}>
            <Link to={`/children/${c.profile.id}`} className="screen-row" aria-label={`${c.profile.name}, ${duration(c.usedTodaySec)}${c.limitSec !== null ? ` of ${duration(c.limitSec)}` : ", no limit"}`}>
              <Avatar name={c.profile.name} color={c.profile.color} size={28} />
              <span className="screen-main">
                <span className="screen-line">
                  <span className="screen-name truncate">{c.profile.name}</span>
                  <span className="mono screen-used" aria-hidden>
                    {duration(c.usedTodaySec)}
                    <span className="screen-limit">{c.limitSec !== null ? ` / ${duration(c.limitSec)}` : " no limit"}</span>
                  </span>
                </span>
                <span className="screen-bar" aria-hidden>
                  <Progress value={c.usedTodaySec} max={c.limitSec ?? longest} tone={tone(c)} />
                </span>
              </span>
            </Link>
          </li>
        ))}
      </ul>
    </Tile>
  );
}
