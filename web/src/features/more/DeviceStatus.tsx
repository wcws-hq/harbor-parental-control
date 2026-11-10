import type { DeviceLive } from "../../api/types";
import { ago } from "../../lib/fmt";
import "./more.css";

/** Problems the agent reported. Only meaningful while the computer is online. */
export function healthIssues(device: DeviceLive): string[] {
  return device.online && device.state ? device.state.health.issues : [];
}

export function OnlineStatus({ device }: { device: DeviceLive }) {
  return (
    <span className="more-online">
      <span className="more-dot" data-on={device.online} aria-hidden />
      {device.online ? "Online" : `Last seen ${ago(device.lastSeen)}`}
    </span>
  );
}

export function HealthSummary({ device }: { device: DeviceLive }) {
  if (!device.online) return null;
  const issues = healthIssues(device);
  if (issues.length === 0) return <span className="more-health">All good</span>;
  const extra = issues.length - 1;
  return (
    <span className="more-health more-health-warn">
      {issues[0]}
      {extra > 0 ? `, and ${extra} more` : ""}
    </span>
  );
}
