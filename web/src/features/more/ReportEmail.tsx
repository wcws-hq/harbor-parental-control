import { Envelope } from "@phosphor-icons/react";
import { Banner, ErrorState, Group, PageHeader, SavedMark, Skeleton } from "../../ui/Layout";
import { ChipList, Field, Switch } from "../../ui/Controls";
import { weekdayName } from "../../lib/fmt";
import { Select } from "./Select";
import { Setting } from "./Setting";
import { useSettingsEditor } from "./useSettingsEditor";
import "./more.css";

const EMAIL_RE = /^[^\s@]+@[^\s@]+\.[^\s@]{2,}$/;

function normaliseEmail(raw: string): string | null {
  const clean = raw.trim().toLowerCase();
  return EMAIL_RE.test(clean) ? clean : null;
}

const DAYS = Array.from({ length: 7 }, (_, i) => ({ value: String(i), label: weekdayName(i) }));
const HOURS = Array.from({ length: 24 }, (_, i) => ({ value: String(i), label: `${String(i).padStart(2, "0")}:00` }));

export function ReportEmail() {
  const { query, edit, state } = useSettingsEditor();
  const settings = query.data;

  const header = <PageHeader title="Report email" backTo="/more" actions={<SavedMark state={state} />} />;

  if (!settings) {
    return (
      <div className="more-screen">
        {header}
        {query.error ? (
          <ErrorState error={query.error} onRetry={() => void query.reload()} />
        ) : (
          <div className="more-skeleton" role="status" aria-label="Loading">
            <Skeleton h={44} />
            <Skeleton h={44} />
            <Skeleton h={88} />
          </div>
        )}
      </div>
    );
  }

  const { report, email } = settings;

  return (
    <div className="more-screen">
      {header}
      <div className="section-stack">
        {!email.configured && (
          <Banner tone="warn" icon={<Envelope size={20} />} title="Email is not set up on this server">
            Email is not set up on this server yet. Add AWS SES credentials and the From address in the server environment.
          </Banner>
        )}
        <Group note="A summary of every child's activity for the past week: time online, top sites and apps, searches, blocked attempts and alerts.">
          <Setting
            title="Send a weekly report"
            description={report.enabled ? "Sent to the addresses below." : "Off. Nothing is emailed."}
            control={<Switch checked={report.enabled} label="Send a weekly report" onChange={(enabled) => edit((s) => ({ ...s, report: { ...s.report, enabled } }))} />}
          />
          <Setting title="When">
            <div className="more-pair">
              <Field label="Day">
                {(id) => (
                  <Select id={id} value={String(report.dayOfWeek)} options={DAYS} onChange={(v) => edit((s) => ({ ...s, report: { ...s.report, dayOfWeek: Number(v) } }))} />
                )}
              </Field>
              <Field label="Time">
                {(id) => <Select id={id} value={String(report.hour)} options={HOURS} onChange={(v) => edit((s) => ({ ...s, report: { ...s.report, hour: Number(v) } }))} />}
              </Field>
            </div>
            <p className="caption more-after">Uses the time zone from Settings: {settings.timezone}.</p>
          </Setting>
          <Setting
            title="Recipients"
            description={report.enabled && report.recipients.length === 0 ? "Add at least one address or nothing will be sent." : "Who receives the report."}
          >
            <ChipList
              label="Report recipients"
              items={report.recipients}
              placeholder="name@example.com"
              mono={false}
              normalise={normaliseEmail}
              invalidText="is not an email address."
              emptyText="No recipients yet."
              onChange={(recipients) => edit((s) => ({ ...s, report: { ...s.report, recipients } }))}
            />
          </Setting>
          <Setting title="Sent from" description="Set on the server. It cannot be changed here.">
            <p className="mono more-readonly">{email.from || "Not set"}</p>
          </Setting>
        </Group>
      </div>
    </div>
  );
}
