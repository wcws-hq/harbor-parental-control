import type { ReactNode } from "react";
import { useState } from "react";
import { ArrowsIn, ArrowsOut, Monitor, ShieldWarning, WifiSlash, X } from "@phosphor-icons/react";
import type { DeviceLive } from "../../api/types";
import { useDevices } from "../../lib/data";
import { IconButton } from "../../ui/Button";
import { Banner, Skeleton } from "../../ui/Layout";
import { Sheet } from "../../ui/Sheet";
import { useLiveSession } from "./useLiveSession";
import "./live.css";

const FRESH_SEC = 6;

interface LiveViewProps {
  open: boolean;
  deviceId: string;
  deviceName: string;
  childName?: string;
  onClose: () => void;
}

function frameAge(sec: number): string {
  return sec < 60 ? `${sec}s` : `${Math.floor(sec / 60)}m`;
}

function PermissionHelp({ os }: { os: DeviceLive["os"] | undefined }) {
  return (
    <div className="live-help">
      <Banner tone="warn" icon={<ShieldWarning size={20} />} title="Screen capture permission is missing on this computer">
        {os === "windows" ? (
          <p>The Harbor helper must be running in the signed-in Windows session. Sign in on this computer, then start the helper again if it is not running.</p>
        ) : (
          <ol className="live-steps">
            <li>Open System Settings, then Privacy and Security, then Screen Recording.</li>
            <li>Allow Harbor in the list.</li>
            <li>Restart the Harbor helper on this computer.</li>
          </ol>
        )}
      </Banner>
    </div>
  );
}

function Message({ icon, title, body, busy }: { icon: ReactNode; title: string; body: string; busy?: boolean }) {
  return (
    <div className="live-stage live-message" role="status">
      {busy && <Skeleton h="100%" r={0} className="live-bg" />}
      <div className="live-message-body">
        <span className="live-message-icon" aria-hidden>
          {icon}
        </span>
        <p className="live-message-title">{title}</p>
        <p className="caption">{body}</p>
      </div>
    </div>
  );
}

function LiveSession({ open, deviceId, deviceName, childName, onClose }: LiveViewProps) {
  const devices = useDevices();
  const device = devices.data?.find((d) => d.id === deviceId);
  const { frame, link, online, now } = useLiveSession(deviceId, open);
  const [immersive, setImmersive] = useState(false);

  const offline = online === null ? device?.online === false : !online;
  const noPermission = !offline && device?.state?.health.screenOk === false;
  const showFrame = frame !== null && !offline && !noPermission;
  const full = immersive && showFrame;
  const age = frame ? Math.max(0, Math.round((now - frame.ts) / 1000)) : null;
  const fresh = age !== null && age < FRESH_SEC && link === "live";

  let stage: ReactNode;
  if (noPermission) {
    stage = <PermissionHelp os={device?.os} />;
  } else if (offline) {
    stage = <Message icon={<WifiSlash size={24} />} title="This computer is offline" body="Live view starts again on its own when it comes back online." />;
  } else if (showFrame) {
    stage = (
      <div className="live-stage" data-dim={link === "reconnecting" || undefined}>
        <button type="button" className="live-frame" aria-pressed={full} aria-label={full ? "Exit full screen" : "Full screen view"} onClick={() => setImmersive(!full)}>
          <img className="live-img" src={frame.url} alt={`Screen of ${deviceName}`} draggable={false} />
          <span className="live-hint" aria-hidden>
            {full ? <ArrowsIn size={18} /> : <ArrowsOut size={18} />}
          </span>
        </button>
        {link === "reconnecting" && (
          <span className="live-pill" role="status">
            Reconnecting
          </span>
        )}
        {full && (
          <IconButton label="Close live view" className="live-close" onClick={onClose}>
            <X size={20} />
          </IconButton>
        )}
      </div>
    );
  } else if (link === "reconnecting") {
    stage = <Message icon={<Monitor size={24} />} title="Reconnecting" body="Trying to reach the server again." busy />;
  } else if (link === "waiting") {
    stage = <Message icon={<Monitor size={24} />} title="No picture yet" body={`Waiting for the first image from ${deviceName}. This usually takes a few seconds.`} busy />;
  } else {
    stage = (
      <div className="live-stage" role="status" aria-label="Connecting to the screen">
        <Skeleton h="100%" r={0} className="live-bg" />
      </div>
    );
  }

  return (
    <div className="live-root" data-immersive={full || undefined}>
      <div className="live-info">
        <p className="caption truncate">{childName ? `${childName} on ${deviceName}` : deviceName}</p>
        {showFrame && age !== null && (
          <span className="caption mono live-age">
            {fresh && <span className="live-pulse" aria-hidden />}
            Frame {frameAge(age)} old
          </span>
        )}
      </div>
      {stage}
    </div>
  );
}

export default function LiveView(props: LiveViewProps) {
  return (
    <Sheet open={props.open} onClose={props.onClose} title={`Live view, ${props.deviceName}`} size="full">
      <LiveSession {...props} />
    </Sheet>
  );
}
