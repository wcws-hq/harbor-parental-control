import { lazy, Suspense } from "react";
import { UserCircle } from "@phosphor-icons/react";
import type { ChildOverview, DeviceLive } from "../../api/types";
import { childComputerOnline, clock, osLabel } from "../../lib/fmt";
import { useOverview } from "../../lib/data";
import { navigate, useLocation } from "../../lib/router";
import { Avatar, StatusPill } from "../../ui/Avatar";
import {
  EmptyState,
  ErrorState,
  Group,
  PageHeader,
  Row,
  Skeleton,
  SkeletonRows,
  Tabs,
} from "../../ui/Layout";
import { GrantsList } from "../rules/GrantsList";
import { ChildActions } from "./ChildActions";
import { childSubline, ChildNow, TimeBar } from "./ChildNow";
import "./child.css";

const ActivityDay = lazy(() => import("../activity/ActivityDay").then((m) => ({ default: m.ActivityDay })));
const RulesEditor = lazy(() =>
  import("../rules/RulesEditor").then((m) => ({ default: m.RulesEditor })),
);

type Tab = "now" | "activity" | "rules";
const TABS: { value: Tab; label: string }[] = [
  { value: "now", label: "Now" },
  { value: "activity", label: "Activity" },
  { value: "rules", label: "Rules" },
];

export function ChildPage({ id }: { id: string }) {
  const { search } = useLocation();
  const overview = useOverview();
  const raw = search.get("tab");
  const tab: Tab = raw === "activity" || raw === "rules" ? raw : "now";
  const child = overview.data?.profiles.find((c) => c.profile.id === id);

  if (overview.error) {
    return (
      <>
        <PageHeader title="Child" backTo="/" />
        <ErrorState
          error={overview.error}
          onRetry={() => void overview.reload()}
        />
      </>
    );
  }
  if (!overview.data) {
    return (
      <>
        <PageHeader title="Loading" backTo="/" />
        <div className="child-hero">
          <Skeleton w={56} h={56} r={14} />
          <div className="skeleton-lines">
            <Skeleton w="45%" h={18} />
            <Skeleton w="30%" h={12} />
          </div>
        </div>
        <SkeletonRows count={3} />
      </>
    );
  }
  if (!child) {
    return (
      <>
        <PageHeader title="Child" backTo="/" />
        <EmptyState
          icon={<UserCircle size={24} />}
          title="Child not found"
          body="This child may have been removed."
        />
      </>
    );
  }

  const devices = overview.data.devices;
  const device = devices.find((d) => d.id === child.deviceId);

  return (
    <>
      <PageHeader title={child.profile.name} backTo="/" />
      <div className="child-col">
        <div className="child-top">
          <div className="child-hero enter">
            <Avatar
              name={child.profile.name}
              color={child.profile.color}
              size={64}
              status={child.status}
            />
            <div className="child-hero-text">
              <StatusPill
                status={child.status}
                signedOut={childComputerOnline(devices, id)}
              />
              <p className="caption truncate">
                {childSubline(child, device?.state?.idleSec)}
              </p>
            </div>
          </div>
          <div className="child-actions">
            <ChildActions child={child} />
          </div>
        </div>
        <Tabs
          value={tab}
          tabs={TABS}
          label={`${child.profile.name} sections`}
          onChange={(t) =>
            navigate(`/children/${id}${t === "now" ? "" : `?tab=${t}`}`, {
              replace: true,
            })
          }
        />
        <div
          className="child-tab"
          role="tabpanel"
          aria-labelledby={`tab-${tab}`}
        >
          {tab === "now" && <NowTab child={child} devices={devices} />}
          {tab === "activity" && (
            <Suspense fallback={<SkeletonRows count={5} />}>
              <ActivityDay profile={id} />
            </Suspense>
          )}
          {tab === "rules" && (
            <Suspense fallback={<SkeletonRows count={5} />}>
              <RulesEditor profileId={id} />
            </Suspense>
          )}
        </div>
      </div>
    </>
  );
}

function NowTab({
  child,
  devices,
}: {
  child: ChildOverview;
  devices: DeviceLive[];
}) {
  const id = child.profile.id;
  const mine = devices
    .map((d) => ({
      device: d,
      accounts: d.accounts.filter((a) => a.profileId === id),
    }))
    .filter((m) => m.accounts.length > 0);
  const sessions = mine.flatMap((m) =>
    (m.device.state?.sessions ?? [])
      .filter(
        (s) => s.profileId === id || m.accounts.some((a) => a.user === s.user),
      )
      .map((s) => ({ ...s, deviceName: m.device.name })),
  );

  return (
    <div className="section-stack now-tab">
      <div className="now-summary">
        <ChildNow child={child} />
        <TimeBar child={child} />
      </div>
      <Group title="Sessions">
        {sessions.length === 0 ? (
          <p className="caption group-empty">
            Not signed in on any computer right now.
          </p>
        ) : (
          sessions.map((s) => (
            <Row
              key={`${s.deviceName}:${s.user}`}
              title={<span className="mono">{s.user}</span>}
              detail={`${s.deviceName}, since ${clock(s.since)}`}
              trailing={
                <span className={`session-state session-${s.state}`}>
                  {s.state === "active"
                    ? "Active"
                    : s.state === "locked"
                      ? "Locked"
                      : "Signed out"}
                </span>
              }
            />
          ))
        )}
      </Group>
      <Group title="Computers">
        {mine.length === 0 ? (
          <p className="caption group-empty">
            No computer accounts are linked to {child.profile.name} yet. Link
            one from Home or under More, Computers.
          </p>
        ) : (
          mine.map(({ device, accounts }) => (
            <Row
              key={device.id}
              icon={
                <span
                  className={`dot ${device.online ? "dot-on" : ""}`}
                  aria-hidden
                />
              }
              title={device.name}
              detail={`${osLabel(device.os)}, ${accounts.map((a) => a.user).join(", ")}`}
              trailing={
                <span className="caption">
                  {device.online ? "Online" : "Offline"}
                </span>
              }
            />
          ))
        )}
      </Group>
      <Group
        title="Allowed for now"
        note="Sites you approved for a limited time. Revoke one to block it again."
      >
        <GrantsList profile={child.profile} />
      </Group>
    </div>
  );
}
