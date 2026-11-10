import { useState } from "react";
import type { ReportQuery } from "../../api/types";
import { api } from "../../api/client";
import { Sheet } from "../../ui/Sheet";
import { Skeleton } from "../../ui/Layout";
import "./reports.css";

function Frame({ src }: { src: string }) {
  const [loaded, setLoaded] = useState(false);
  return (
    <div className="report-preview">
      <iframe
        className="report-frame"
        title="Email preview of the report"
        src={src}
        sandbox="allow-same-origin"
        data-loaded={loaded || undefined}
        onLoad={() => setLoaded(true)}
      />
      {!loaded && (
        <div className="report-preview-skel" role="status" aria-label="Loading preview">
          <Skeleton w="48%" h={20} />
          <Skeleton h={14} />
          <Skeleton w="82%" h={14} />
          <Skeleton h={160} r={10} />
          <Skeleton w="64%" h={14} />
          <Skeleton h={14} />
        </div>
      )}
    </div>
  );
}

export function ReportPreview({ open, onClose, query }: { open: boolean; onClose: () => void; query: ReportQuery }) {
  const src = api.reportHtmlUrl(query);
  return (
    <Sheet open={open} onClose={onClose} title="Email preview" size="full">
      <Frame key={src} src={src} />
    </Sheet>
  );
}
