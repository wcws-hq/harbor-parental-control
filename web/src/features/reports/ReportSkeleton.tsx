import { Skeleton } from "../../ui/Layout";
import "./reports.css";

const BAR_HEIGHTS = [46, 78, 62, 100, 54, 88, 34];

function RowsSkeleton({ count, offset = 0 }: { count: number; offset?: number }) {
  return (
    <div className="report-skel-rows">
      {Array.from({ length: count }, (_, i) => (
        <div key={i} className="report-skel-row">
          <Skeleton w={`${34 + ((i + offset) * 13) % 30}%`} />
          <Skeleton w={44} />
        </div>
      ))}
    </div>
  );
}

export function ReportSkeleton() {
  return (
    <div className="report-child" role="status" aria-label="Loading report">
      <div className="report-child-head">
        <Skeleton w={36} h={36} r={10} />
        <Skeleton w={140} h={18} />
      </div>
      <div className="report-grid">
        <div className="report-main">
          <div className="group">
            <Skeleton w={96} h={12} />
            <RowsSkeleton count={7} />
          </div>
          <div className="group">
            <Skeleton w={132} h={12} />
            <div className="report-skel-chart">
              {BAR_HEIGHTS.map((h, i) => (
                <Skeleton key={i} h={`${h}%`} r={4} />
              ))}
            </div>
          </div>
        </div>
        <div className="report-lists">
          <div className="group">
            <Skeleton w={72} h={12} />
            <RowsSkeleton count={5} offset={2} />
          </div>
          <div className="group">
            <Skeleton w={88} h={12} />
            <RowsSkeleton count={4} offset={5} />
          </div>
        </div>
      </div>
    </div>
  );
}
