import { AppWindow, Desktop, Globe } from "@phosphor-icons/react";
import type { ChildOverview, LockReason } from "../../api/types";
import { ago, duration } from "../../lib/fmt";
import { Progress } from "../../ui/Layout";

function lockText(reason: LockReason): string {
  switch (reason) {
    case "parent":
      return "Locked by you";
    case "schedule":
      return "Locked by schedule";
    case "limit":
      return "Daily limit reached";
    default:
      return "Locked";
  }
}

export function childSubline(child: ChildOverview, idleSec: number | undefined): string {
  switch (child.status) {
    case "locked":
      return `${lockText(child.lockReason)}${child.deviceName ? `, ${child.deviceName}` : ""}`;
    case "active":
      return child.deviceName ? `On ${child.deviceName}` : "Using a computer";
    case "idle":
      return `${idleSec ? `Idle for ${duration(idleSec)}` : "Idle"}${child.deviceName ? ` on ${child.deviceName}` : ""}`;
    default:
      return child.lastActiveTs ? `Last active ${ago(child.lastActiveTs)}` : "No activity yet";
  }
}

/** What the child is doing right now: app, site, computer. */
export function ChildNow({ child }: { child: ChildOverview }) {
  if (child.status === "offline" || child.status === "locked") {
    return null;
  }
  const { foreground, site, deviceName } = child;
  if (!foreground && !site) {
    return <p className="caption now-empty">Nothing in the foreground yet.</p>;
  }
  return (
    <dl className="now">
      {foreground && (
        <div className="now-row">
          <dt className="sr-only">App</dt>
          <span className="now-ico"><AppWindow size={16} aria-hidden /></span>
          <dd className="now-text">
            <span className="now-main truncate">{foreground.app}</span>
            {foreground.title && <span className="caption truncate">{foreground.title}</span>}
          </dd>
        </div>
      )}
      {site && (
        <div className="now-row">
          <dt className="sr-only">Website</dt>
          <span className="now-ico"><Globe size={16} aria-hidden /></span>
          <dd className="now-text">
            <span className="now-main mono truncate">{site.host}</span>
            {site.title && <span className="caption truncate">{site.title}</span>}
          </dd>
        </div>
      )}
      {deviceName && (
        <div className="now-row">
          <dt className="sr-only">Computer</dt>
          <span className="now-ico"><Desktop size={16} aria-hidden /></span>
          <dd className="now-text">
            <span className="now-main truncate">{deviceName}</span>
          </dd>
        </div>
      )}
    </dl>
  );
}

export function TimeBar({ child }: { child: ChildOverview }) {
  const { usedTodaySec, limitSec, secondsLeft } = child;
  if (limitSec === null) {
    return (
      <div className="timebar">
        <div className="timebar-line">
          <span className="caption">Screen time today</span>
          <span className="mono timebar-used">{duration(usedTodaySec)}</span>
        </div>
        <p className="caption">No limit today.</p>
      </div>
    );
  }
  const left = secondsLeft ?? Math.max(0, limitSec - usedTodaySec);
  const tone = left <= 0 ? "danger" : left <= limitSec * 0.15 ? "warn" : "accent";
  return (
    <div className="timebar">
      <div className="timebar-line">
        <span className="caption">Screen time today</span>
        <span className="mono timebar-used">
          {duration(usedTodaySec)} <span className="timebar-of">of {duration(limitSec)}</span>
        </span>
      </div>
      <Progress value={usedTodaySec} max={limitSec} tone={tone} />
      <p className="caption mono timebar-left">{left <= 0 ? "No time left" : `${duration(left)} left`}</p>
    </div>
  );
}

const RING = 56;
const STROKE = 5;
const RADIUS = (RING - STROKE) / 2;
const CIRC = 2 * Math.PI * RADIUS;

/** Time left today as a ring with the remaining time in the middle. */
export function TimeRow({ child }: { child: ChildOverview }) {
  const { usedTodaySec, limitSec, secondsLeft } = child;
  if (limitSec === null) {
    return (
      <div className="timerow">
        <div className="timerow-text">
          <span className="caption">Screen time today</span>
          <span className="mono timerow-used">{duration(usedTodaySec)}</span>
          <span className="caption">No daily limit</span>
        </div>
      </div>
    );
  }
  const left = Math.max(0, secondsLeft ?? limitSec - usedTodaySec);
  const used = limitSec > 0 ? Math.min(1, usedTodaySec / limitSec) : 1;
  const tone = left <= 0 ? "danger" : left <= limitSec * 0.15 ? "warn" : "accent";
  return (
    <div className="timerow">
      <div className={`ring ring-${tone}`} role="img" aria-label={left <= 0 ? "No time left" : `${duration(left)} left`}>
        <svg width={RING} height={RING} viewBox={`0 0 ${RING} ${RING}`} aria-hidden>
          <circle className="ring-track" cx={RING / 2} cy={RING / 2} r={RADIUS} fill="none" strokeWidth={STROKE} />
          <circle
            className="ring-arc"
            cx={RING / 2}
            cy={RING / 2}
            r={RADIUS}
            fill="none"
            strokeWidth={STROKE}
            strokeLinecap="round"
            strokeDasharray={CIRC}
            strokeDashoffset={CIRC * (1 - used)}
            transform={`rotate(-90 ${RING / 2} ${RING / 2})`}
          />
        </svg>
        <span className="ring-label mono">{left <= 0 ? "0m" : duration(left)}</span>
      </div>
      <div className="timerow-text">
        <span className="caption">Screen time today</span>
        <span className="mono timerow-used">
          {duration(usedTodaySec)} <span className="timebar-of">of {duration(limitSec)}</span>
        </span>
        <span className={`caption timerow-left timerow-${tone}`}>{left <= 0 ? "No time left" : `${duration(left)} left`}</span>
      </div>
    </div>
  );
}
