import type { ReactNode } from "react";
import { Fragment, useState } from "react";
import { Flag } from "@phosphor-icons/react";
import type { ChildReport, Duration } from "../../api/types";
import { dateTime, duration, durationLabel } from "../../lib/fmt";
import { Group, Row } from "../../ui/Layout";
import "./reports.css";

const LIMIT = 5;

function Section<T>({ title, items, render }: { title: string; items: T[]; render: (item: T) => ReactNode }) {
  const [all, setAll] = useState(false);
  if (items.length === 0) return null;
  const shown = all ? items : items.slice(0, LIMIT);
  return (
    <Group title={title} action={<span className="caption mono">{items.length}</span>}>
      {shown.map((item, i) => (
        <Fragment key={i}>{render(item)}</Fragment>
      ))}
      {items.length > LIMIT && (
        <button type="button" className="report-more" aria-expanded={all} onClick={() => setAll(!all)}>
          {all ? "Show fewer" : `Show all ${items.length}`}
        </button>
      )}
    </Group>
  );
}

function blockReason(reason: string, detail: string): string {
  switch (reason) {
    case "blacklist":
      return "On the blocked list";
    case "category":
      return detail ? `Category: ${detail}` : "Blocked category";
    case "ask-list":
      return "Needs permission";
    case "not-approved":
      return "Not on the approved list";
    case "keyword":
      return detail ? `Blocked search: ${detail}` : "Blocked search";
    default:
      return detail || reason;
  }
}

function requestOutcome(status: string, length: string): string {
  const label = status.charAt(0).toUpperCase() + status.slice(1);
  const span = durationLabel(length as Duration | "");
  return status === "allowed" && span ? `${label}, ${span}` : label;
}

function loginState(state: string): string {
  switch (state) {
    case "login":
      return "Signed in";
    case "logout":
      return "Signed out";
    case "lock":
      return "Locked";
    case "unlock":
      return "Unlocked";
    case "forced-lock":
      return "Locked by Harbor";
    default:
      return state;
  }
}

function alertSource(source: string): string {
  return source === "search" ? "Search" : source;
}

export function ReportLists({ child }: { child: ChildReport }) {
  const topApp = child.topApps.reduce((m, a) => Math.max(m, a.seconds), 0);
  return (
    <>
      <Section
        title="Top sites"
        items={child.topSites}
        render={(s) => (
          <Row title={<span className="mono">{s.host}</span>} detail={s.lastTitle || undefined} trailing={<span className="mono">{s.visits}</span>} />
        )}
      />
      <Section
        title="Top apps"
        items={child.topApps}
        render={(a) => (
          <Row
            title={a.app}
            detail={
              <span className="report-meter" aria-hidden>
                <span className="report-meter-fill" style={{ transform: `scaleX(${topApp > 0 ? a.seconds / topApp : 0})` }} />
              </span>
            }
            trailing={<span className="mono">{duration(a.seconds)}</span>}
          />
        )}
      />
      <Section
        title="Blocked"
        items={child.blocks}
        render={(b) => (
          <Row title={<span className="mono">{b.host}</span>} detail={blockReason(b.reason, b.detail)} trailing={<span className="mono">{b.count}</span>} />
        )}
      />
      <Section
        title="Permission requests"
        items={child.requests}
        render={(r) => <Row title={<span className="mono">{r.host}</span>} detail={dateTime(r.ts)} trailing={requestOutcome(r.status, r.duration)} />}
      />
      <Section
        title="Searches"
        items={child.searches}
        render={(s) => {
          const row = (
            <Row
              icon={s.flagged ? <Flag size={18} aria-hidden /> : undefined}
              title={`\u201C${s.query}\u201D`}
              detail={`${s.engine} \u00B7 ${dateTime(s.ts)}`}
              trailing={s.flagged ? <span className="report-warn">Flagged</span> : undefined}
            />
          );
          return s.flagged ? <div className="report-flagged">{row}</div> : row;
        }}
      />
      <Section
        title="Alerts"
        items={child.alerts}
        render={(a) => (
          <Row
            title={a.term}
            detail={a.detail ? `${dateTime(a.ts)} \u00B7 ${a.detail}` : dateTime(a.ts)}
            trailing={a.pack ? `${alertSource(a.source)}, ${a.pack}` : alertSource(a.source)}
          />
        )}
      />
      <Section
        title="Logins"
        items={child.logins}
        render={(l) => <Row title={l.user} detail={`${l.device} \u00B7 ${dateTime(l.ts)}`} trailing={loginState(l.state)} />}
      />
    </>
  );
}
