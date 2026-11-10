import { useEffect } from "react";
import { Tray } from "@phosphor-icons/react";
import { useRequests } from "../../lib/data";
import { EmptyState, ErrorState, PageHeader, SkeletonRows } from "../../ui/Layout";
import { RequestCard, RequestHistoryRow } from "./RequestCard";
import "./requests.css";

export function RequestsPage({ focusId }: { focusId?: string }) {
  const all = useRequests("all");
  const rows = all.data ?? [];
  const pending = rows.filter((r) => r.status === "pending").sort((a, b) => b.createdAt - a.createdAt);
  const history = rows.filter((r) => r.status !== "pending").sort((a, b) => (b.decidedAt || b.createdAt) - (a.decidedAt || a.createdAt));
  const found = focusId ? rows.some((r) => r.id === focusId) : true;

  useEffect(() => {
    if (!focusId || !all.data) return;
    document.getElementById(`req-${focusId}`)?.scrollIntoView({ block: "center", behavior: "smooth" });
  }, [focusId, all.data]);

  return (
    <>
      <PageHeader title="Requests" subtitle={pending.length > 0 ? `${pending.length} waiting` : undefined} />
      {all.error && <ErrorState error={all.error} onRetry={() => void all.reload()} />}
      {all.loading && <SkeletonRows count={4} avatar />}
      {all.data && (
        <div className="section-stack">
          {focusId && !found && <p className="caption">That request is no longer in the recent list. Older requests are in Activity.</p>}
          <section aria-labelledby="req-pending">
            <h2 className="group-title" id="req-pending">
              Waiting for you
            </h2>
            {pending.length === 0 ? (
              <EmptyState icon={<Tray size={24} />} title="Nothing waiting" body="When a child asks to open a blocked site, the request shows up here and as a notification on this phone." />
            ) : (
              <div className="req-list">
                {pending.map((r) => (
                  <div key={r.id} id={`req-${r.id}`}>
                    <RequestCard row={r} focused={r.id === focusId} />
                  </div>
                ))}
              </div>
            )}
          </section>
          {history.length > 0 && (
            <section aria-labelledby="req-history">
              <h2 className="group-title" id="req-history">
                Earlier
              </h2>
              <ul className="req-history">
                {history.map((r) => (
                  <RequestHistoryRow key={r.id} row={r} />
                ))}
              </ul>
            </section>
          )}
        </div>
      )}
    </>
  );
}
