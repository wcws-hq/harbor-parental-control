import { Skeleton } from "../../ui/Layout";
import "./today.css";

const TILES = ["Live activity", "Today so far", "Screen time today", "Last 7 days", "Top sites", "Top apps"];

/** Placeholder tiles with the same frame as the real ones, so nothing jumps when data arrives. */
export function TodaySkeleton() {
  return (
    <div className="today-grid" role="status" aria-label="Loading today's charts">
      {TILES.map((title, i) => (
        <div key={title} className="tile">
          <div className="tile-head">
            <Skeleton w={96} h={14} />
          </div>
          <div className="tile-body tile-skel">
            <Skeleton w="38%" h={26} />
            <Skeleton w="100%" h={i === 0 || i === 3 ? 72 : 44} r={8} />
            <Skeleton w="70%" h={12} />
          </div>
        </div>
      ))}
    </div>
  );
}
