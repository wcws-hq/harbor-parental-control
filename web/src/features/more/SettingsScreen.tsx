import { useMemo, useState } from "react";
import { ConfirmSheet } from "../../ui/Sheet";
import { Stepper, Switch } from "../../ui/Controls";
import { ErrorState, Group, PageHeader, SavedMark, Skeleton } from "../../ui/Layout";
import { dateShort, setTimeZone } from "../../lib/fmt";
import { useProfiles } from "../../lib/data";
import { Select } from "./Select";
import { Setting } from "./Setting";
import { useSettingsEditor } from "./useSettingsEditor";
import "./more.css";

function zoneOptions(current: string): { value: string; label: string }[] {
  const names = new Set<string>(Intl.supportedValuesOf("timeZone"));
  names.add("UTC");
  if (current) names.add(current);
  return [...names].sort().map((value) => ({ value, label: value.replace(/_/g, " ") }));
}

const days = (n: number) => `${n} ${n === 1 ? "day" : "days"}`;
const AUTOMATIC = "automatic";

export function SettingsScreen() {
  const { query, edit, state } = useSettingsEditor((saved) => setTimeZone(saved.timezone));
  const settings = query.data;
  const [confirmInspect, setConfirmInspect] = useState(false);
  const zones = useMemo(() => zoneOptions(settings?.timezone ?? ""), [settings?.timezone]);
  const profiles = useProfiles().data;

  const header = <PageHeader title="Settings" backTo="/more" actions={<SavedMark state={state} />} />;

  if (!settings) {
    return (
      <div className="more-screen">
        {header}
        {query.error ? (
          <ErrorState error={query.error} onRetry={() => void query.reload()} />
        ) : (
          <div className="more-skeleton" role="status" aria-label="Loading">
            <Skeleton h={44} />
            <Skeleton h={96} />
            <Skeleton h={64} />
            <Skeleton h={64} />
          </div>
        )}
      </div>
    );
  }

  const setInspect = (inspectAllHttps: boolean) => edit((s) => ({ ...s, inspectAllHttps }));

  return (
    <div className="more-screen">
      {header}
      <div className="section-stack">
        <Group title="General">
          <Setting title="Time zone" description="Daily limits, schedules and reports follow this time zone.">
            <Select label="Time zone" value={settings.timezone} options={zones} onChange={(timezone) => edit((s) => ({ ...s, timezone }))} />
          </Setting>
        </Group>

        <Group title="Accounts">
          <Setting title="New standard accounts are monitored as" description="Administrator accounts are treated as parents. Automatic uses your only child.">
            <Select
              label="New standard accounts are monitored as"
              value={settings.defaultProfileId ?? AUTOMATIC}
              options={[{ value: AUTOMATIC, label: "Automatic" }, ...(profiles ?? []).map((p) => ({ value: p.id, label: p.name }))]}
              onChange={(next) => edit((s) => ({ ...s, defaultProfileId: next === AUTOMATIC ? null : next }))}
            />
          </Setting>
        </Group>

        <Group title="Privacy">
          <Setting
            title="Inspect all HTTPS traffic"
            description={
              settings.inspectAllHttps
                ? "On. Harbor decrypts all HTTPS, so page titles and full addresses are logged for every site. Apps that pin certificates are tunnelled automatically and not read."
                : "Off. Only blocked sites, search engines and profiles that use an approved list are decrypted. Other sites are logged by address only."
            }
            control={<Switch checked={settings.inspectAllHttps} label="Inspect all HTTPS traffic" onChange={(next) => (next ? setConfirmInspect(true) : setInspect(false))} />}
          />
        </Group>

        <Group title="History" note="Older entries are deleted automatically.">
          <Setting title="Keep activity" description="Sites visited, searches, blocks, apps and requests.">
            <Stepper
              label="activity retention"
              value={settings.retention.eventsDays}
              min={30}
              max={365}
              step={30}
              format={days}
              onChange={(eventsDays) => edit((s) => ({ ...s, retention: { ...s.retention, eventsDays } }))}
            />
          </Setting>
        </Group>

        <Group title="Server">
          <div className="more-kv">
            <span className="more-kv-label">Public address</span>
            <span className="more-kv-value mono">{settings.publicUrl || "Not set"}</span>
          </div>
          <div className="more-kv">
            <span className="more-kv-label">Notification devices</span>
            <span className="more-kv-value mono">{settings.push.subscriptions}</span>
          </div>
          <div className="more-kv">
            <span className="more-kv-label">Word lists</span>
            <span className="more-kv-value">
              Version <span className="mono">{settings.keywordPacks.version}</span>
              {settings.keywordPacks.updatedAt > 0 && `, updated ${dateShort(settings.keywordPacks.updatedAt)}`}
            </span>
          </div>
        </Group>
      </div>

      <ConfirmSheet
        open={confirmInspect}
        onClose={() => setConfirmInspect(false)}
        title="Inspect all HTTPS traffic?"
        confirmLabel="Turn on"
        body={
          <>
            <p>Harbor will decrypt all HTTPS on monitored computers, so the full address and page title of every site your children visit are logged.</p>
            <p className="more-after">This is a real privacy tradeoff. Apps that pin certificates are tunnelled automatically and are not read. You can turn it off at any time.</p>
          </>
        }
        onConfirm={() => {
          setInspect(true);
          setConfirmInspect(false);
        }}
      />
    </div>
  );
}
