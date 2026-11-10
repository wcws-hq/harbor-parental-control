import { useState } from "react";
import { Globe, Timer } from "@phosphor-icons/react";
import { api, ApiError } from "../../api/client";
import type { Duration, Overview, RequestRow, SessionInfo } from "../../api/types";
import { ago, durationLabel, minutesLabel } from "../../lib/fmt";
import { useOverview } from "../../lib/data";
import { invalidate, peekCache, setCache } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { Stepper } from "../../ui/Controls";
import { Sheet } from "../../ui/Sheet";
import "./requests.css";

const CHOICES: { duration: Duration; label: string }[] = [
  { duration: "15m", label: "15 min" },
  { duration: "1h", label: "1 hour" },
  { duration: "today", label: "Today" },
  { duration: "always", label: "Always" },
];

const TIME_CHOICES = [15, 30, 60];

type Decision = { decision: "allow"; duration: Duration } | { decision: "allow"; minutes: number } | { decision: "deny" };

function applyDecision(row: RequestRow, d: Decision, by: string): RequestRow {
  const at = { decidedAt: Date.now(), decidedBy: by };
  if (d.decision === "deny") return { ...row, status: "denied", duration: "", ...at };
  if ("minutes" in d) return { ...row, status: "allowed", duration: "", minutes: d.minutes, ...at };
  return { ...row, status: "allowed", duration: d.duration, ...at };
}

function decisionToast(row: RequestRow, d: Decision): string {
  if (d.decision === "deny") return row.kind === "time" ? `Denied more time for ${row.profileName}` : `Denied ${row.host}`;
  if ("minutes" in d) return `Added ${d.minutes} minutes for ${row.profileName}`;
  return `Allowed ${row.host} for ${durationLabel(d.duration)}`;
}

/** Sends a decision, updating the caches right away and rolling back on failure. */
async function decideRequest(row: RequestRow, d: Decision): Promise<boolean> {
  const by = peekCache<SessionInfo>("session")?.user?.name ?? "";
  const before = {
    overview: peekCache<Overview>("overview"),
    all: peekCache<RequestRow[]>("requests:all"),
    pending: peekCache<RequestRow[]>("requests:pending"),
  };
  setCache<Overview>("overview", (o) => (o ? { ...o, pending: o.pending.filter((r) => r.id !== row.id) } : undefined));
  setCache<RequestRow[]>("requests:all", (rows) => rows?.map((r) => (r.id === row.id ? applyDecision(r, d, by) : r)));
  setCache<RequestRow[]>("requests:pending", (rows) => rows?.filter((r) => r.id !== row.id));
  try {
    await api.decide(row.id, d);
    toast.show(decisionToast(row, d));
    return true;
  } catch (err) {
    if (err instanceof ApiError && err.status === 409) {
      toast.show("Someone already answered this request.");
    } else {
      setCache<Overview>("overview", () => before.overview);
      setCache<RequestRow[]>("requests:all", () => before.all);
      setCache<RequestRow[]>("requests:pending", () => before.pending);
      toast.error(errorText(err));
    }
    return false;
  } finally {
    invalidate("overview");
    invalidate("requests");
    invalidate("profile:");
  }
}

export function RequestCard({ row, focused }: { row: RequestRow; focused?: boolean }) {
  const overview = useOverview();
  const [busy, setBusy] = useState<string | null>(null);
  const [custom, setCustom] = useState(false);
  const color = overview.data?.profiles.find((c) => c.profile.id === row.profileId)?.profile.color ?? "slate";
  const time = row.kind === "time";

  const send = async (key: string, d: Decision) => {
    setBusy(key);
    await decideRequest(row, d);
    setBusy(null);
  };

  return (
    <article className={`req ${focused ? "req-focus" : ""}`} aria-label={time ? `${row.profileName} asks for ${row.minutes} more minutes` : `Request from ${row.profileName} for ${row.host}`}>
      <div className="req-top">
        <Avatar name={row.profileName} color={color} size={40} />
        <div className="req-who">
          {time ? (
            <p className="req-host truncate">
              {row.profileName} asks for <span className="mono">{row.minutes}</span> more minutes
            </p>
          ) : (
            <p className="req-host mono truncate">{row.host}</p>
          )}
          <p className="caption truncate">
            {time ? `On ${row.deviceName}` : `${row.profileName} on ${row.deviceName}`}, {ago(row.createdAt)}
          </p>
        </div>
        {time && (
          <span className="req-kind" aria-hidden>
            <Timer size={18} />
          </span>
        )}
      </div>
      {(row.title || row.note) && (
        <div className="req-detail">
          {row.title && (
            <p className="req-page truncate">
              <Globe size={14} aria-hidden /> {row.title}
            </p>
          )}
          {row.note && <p className="req-note">&ldquo;{row.note}&rdquo;</p>}
        </div>
      )}
      {time ? (
        <div className="req-allow" role="group" aria-label="Add time">
          <span className="caption req-allow-label">Add time</span>
          <div className="req-grid">
            {TIME_CHOICES.map((m) => (
              <Button key={m} size="sm" variant={m === 30 ? "primary" : "secondary"} loading={busy === `m${m}`} disabled={busy !== null} onClick={() => void send(`m${m}`, { decision: "allow", minutes: m })}>
                <span className="mono">+{m}</span>
              </Button>
            ))}
            <Button size="sm" disabled={busy !== null} onClick={() => setCustom(true)}>
              Custom
            </Button>
          </div>
        </div>
      ) : (
        <div className="req-allow" role="group" aria-label="Allow for">
          <span className="caption req-allow-label">Allow for</span>
          <div className="req-grid">
            {CHOICES.map((c) => (
              <Button key={c.duration} size="sm" variant={c.duration === "1h" ? "primary" : "secondary"} loading={busy === c.duration} disabled={busy !== null} onClick={() => void send(c.duration, { decision: "allow", duration: c.duration })}>
                {c.label}
              </Button>
            ))}
          </div>
        </div>
      )}
      <Button variant="danger" size="sm" block loading={busy === "deny"} disabled={busy !== null} onClick={() => void send("deny", { decision: "deny" })}>
        Deny
      </Button>
      {time && (
        <CustomTimeSheet
          open={custom}
          initial={row.minutes}
          name={row.profileName}
          onClose={() => setCustom(false)}
          onConfirm={(minutes) => {
            setCustom(false);
            void send("custom", { decision: "allow", minutes });
          }}
        />
      )}
    </article>
  );
}

function CustomTimeSheet({ open, initial, name, onClose, onConfirm }: { open: boolean; initial: number; name: string; onClose: () => void; onConfirm: (minutes: number) => void }) {
  const [minutes, setMinutes] = useState(Math.min(480, Math.max(5, Math.round(initial / 5) * 5 || 30)));
  return (
    <Sheet
      open={open}
      onClose={onClose}
      title={`Add time for ${name}`}
      footer={
        <div className="sheet-actions">
          <Button variant="ghost" onClick={onClose}>
            Cancel
          </Button>
          <Button variant="primary" onClick={() => onConfirm(minutes)}>
            Add time
          </Button>
        </div>
      }
    >
      <p className="caption">Extra time counts for today only and ends at midnight.</p>
      <div className="field">
        <span className="field-label">Amount</span>
        <Stepper label="minutes" value={minutes} onChange={setMinutes} min={5} max={480} step={5} format={(v) => `${v} min`} />
      </div>
    </Sheet>
  );
}

const OUTCOME: Record<RequestRow["status"], string> = { pending: "Waiting", allowed: "Allowed", denied: "Denied", expired: "Expired" };

export function RequestHistoryRow({ row }: { row: RequestRow }) {
  const by = row.decidedBy ? ` by ${row.decidedBy}` : "";
  const time = row.kind === "time";
  const detail =
    row.status === "allowed"
      ? time
        ? `Added ${minutesLabel(row.minutes)}${by}`
        : `Allowed for ${durationLabel(row.duration)}${by}`
      : row.status === "denied"
        ? `Denied${by}`
        : "No answer, expired";
  return (
    <li className="hist">
      <div className="hist-main">
        {time ? <p className="truncate hist-host">More time, {row.minutes} min</p> : <p className="mono truncate hist-host">{row.host}</p>}
        <p className="caption truncate">
          {row.profileName} on {row.deviceName}, {ago(row.decidedAt || row.createdAt)}
        </p>
        <p className="caption truncate">{detail}</p>
      </div>
      <span className={`outcome outcome-${row.status}`}>{OUTCOME[row.status]}</span>
    </li>
  );
}
