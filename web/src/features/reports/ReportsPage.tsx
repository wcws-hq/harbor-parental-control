import type { CSSProperties, ReactNode } from "react";
import { useMemo, useState } from "react";
import { ChartBar, EnvelopeSimple, Eye } from "@phosphor-icons/react";
import { api } from "../../api/client";
import type { Profile, Report } from "../../api/types";
import { useProfiles } from "../../lib/data";
import { dateShort, dayKey, plural } from "../../lib/fmt";
import { navigate, useLocation } from "../../lib/router";
import { useQuery } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import { Button } from "../../ui/Button";
import { TextField } from "../../ui/Controls";
import { EmptyState, ErrorState, PageHeader } from "../../ui/Layout";
import { addDays, customRange, type DateRange, MAX_RANGE_DAYS, presetRange, type RangeKind } from "./range";
import { hasData, ReportChild } from "./ReportChild";
import { ReportPreview } from "./ReportPreview";
import { ReportSkeleton } from "./ReportSkeleton";
import "./reports.css";

const RANGES: { value: RangeKind; label: string }[] = [
  { value: "week", label: "This week" },
  { value: "last-week", label: "Last week" },
  { value: "7d", label: "Last 7 days" },
  { value: "custom", label: "Custom" },
];

function ReportView({ range, profile, profiles, today }: { range: DateRange; profile: string; profiles: Profile[]; today: string }) {
  const { from, to } = range;
  const query = useQuery<Report>(`report:${profile}:${from}:${to}`, () => api.report({ profile: profile || undefined, from, to }));
  const [sending, setSending] = useState(false);
  const [preview, setPreview] = useState(false);
  const scope = { profile: profile || undefined, from, to };

  const email = async () => {
    setSending(true);
    try {
      const { sent } = await api.sendReport(scope);
      if (sent > 0) toast.show(`Sent to ${plural(sent, "recipient")}`);
      else toast.show("No recipients are set up for reports.", { label: "Set up", run: () => navigate("/more/report-email") });
    } catch (err) {
      toast.error(errorText(err));
    } finally {
      setSending(false);
    }
  };

  const children = query.data?.children.filter(hasData) ?? [];

  let content: ReactNode;
  if (query.error) {
    content = <ErrorState error={query.error} onRetry={query.reload} />;
  } else if (!query.data) {
    content = <ReportSkeleton />;
  } else if (children.length === 0) {
    content = (
      <EmptyState
        icon={<ChartBar size={24} />}
        title="No activity in this range"
        body="Nothing was recorded for these days. Pick a wider range or another child."
      />
    );
  } else {
    content = children.map((child, i) => (
      <div key={child.profileId} className="enter report-item" style={{ "--i": i } as CSSProperties}>
        <ReportChild child={child} profile={profiles.find((p) => p.id === child.profileId)} today={today} />
      </div>
    ));
  }

  return (
    <>
      <div className="report-actions">
        <Button icon={<EnvelopeSimple size={18} />} loading={sending} onClick={() => void email()}>
          Email me this report
        </Button>
        <Button icon={<Eye size={18} />} onClick={() => setPreview(true)}>
          Open email preview
        </Button>
      </div>
      {content}
      <ReportPreview open={preview} onClose={() => setPreview(false)} query={scope} />
    </>
  );
}

export default function ReportsPage() {
  const location = useLocation();
  const profiles = useProfiles();
  const [today] = useState(() => dayKey(Date.now()));
  const [kind, setKind] = useState<RangeKind>("week");
  const [customFrom, setCustomFrom] = useState(() => addDays(today, -6));
  const [customTo, setCustomTo] = useState(today);
  const [profile, setProfile] = useState(() => location.search.get("profile") ?? "");

  const resolved = useMemo(() => (kind === "custom" ? customRange(customFrom, customTo) : { range: presetRange(kind) }), [kind, customFrom, customTo]);
  const range = "range" in resolved ? resolved.range : null;
  const rangeError = "error" in resolved ? resolved.error : null;

  return (
    <>
      <PageHeader title="Reports" subtitle={range ? `${dateShort(range.from)} to ${dateShort(range.to)}` : undefined} />
      <div className="report-controls">
        <div className="filters" role="group" aria-label="Date range">
          {RANGES.map((r) => (
            <button key={r.value} type="button" className="filter" aria-pressed={kind === r.value} onClick={() => setKind(r.value)}>
              {r.label}
            </button>
          ))}
        </div>
        {kind === "custom" && (
          <div className="report-dates">
            <TextField label="From" type="date" value={customFrom} max={customTo || undefined} onChange={setCustomFrom} />
            <TextField label="To" type="date" value={customTo} min={customFrom || undefined} onChange={setCustomTo} />
            <p className={`caption report-dates-note ${rangeError ? "report-dates-error" : ""}`} role={rangeError ? "alert" : undefined}>
              {rangeError ?? `Both days are included. Up to ${MAX_RANGE_DAYS} days.`}
            </p>
          </div>
        )}
        <div className="filters" role="group" aria-label="Child">
          <button type="button" className="filter" aria-pressed={profile === ""} onClick={() => setProfile("")}>
            All children
          </button>
          {(profiles.data ?? []).map((p) => (
            <button key={p.id} type="button" className="filter" aria-pressed={profile === p.id} onClick={() => setProfile(p.id)}>
              {p.name}
            </button>
          ))}
        </div>
      </div>
      {range && <ReportView range={range} profile={profile} profiles={profiles.data ?? []} today={today} />}
    </>
  );
}
