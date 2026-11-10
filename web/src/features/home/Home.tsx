import type { CSSProperties, ReactNode } from "react";
import { lazy, Suspense, useState } from "react";
import { Desktop, Plus, WarningCircle, WifiSlash } from "@phosphor-icons/react";
import type { Overview } from "../../api/types";
import { ago, childComputerOnline } from "../../lib/fmt";
import { useOverview } from "../../lib/data";
import { dnsDown, healthProblems } from "../../lib/health";
import { Link, navigate } from "../../lib/router";
import { Avatar, StatusPill } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { Banner, EmptyState, ErrorState, PageHeader, Skeleton } from "../../ui/Layout";
import { ChildActions } from "../child/ChildActions";
import { childSubline, ChildNow, TimeRow } from "../child/ChildNow";
import { NewChildSheet } from "../child/NewChildSheet";
import { RequestCard } from "../requests/RequestCard";
import { TodaySkeleton } from "../today/TodaySkeleton";
import { UnassignedCard } from "./UnassignedCard";
import "./home.css";

// The charts load after the first paint, so they stay out of the initial bundle.
const TodayAtAGlance = lazy(() => import("../today/TodayAtAGlance"));

function todayLabel(): string {
  return new Intl.DateTimeFormat(undefined, { weekday: "long", day: "numeric", month: "long" }).format(new Date());
}

export function Home() {
  const overview = useOverview();
  const [adding, setAdding] = useState(false);
  const data = overview.data;

  return (
    <>
      <PageHeader title="Home" subtitle={todayLabel()} />
      {overview.error && <ErrorState error={overview.error} onRetry={() => void overview.reload()} />}
      {overview.loading && <HomeSkeleton />}
      {data && (
        <div className="home">
          {data.profiles.length > 0 && <Glance data={data} />}
          <Attention data={data} />
          {data.pending.length > 0 && (
            <section className="home-block" aria-labelledby="home-pending">
              <h2 className="group-title group-title-live" id="home-pending">
                <span className="live-pulse" aria-hidden />
                Waiting for you
                <span className="mono home-count">{data.pending.length}</span>
              </h2>
              <div className="home-requests">
                {data.pending.map((r) => (
                  <RequestCard key={r.id} row={r} />
                ))}
              </div>
            </section>
          )}
          {data.profiles.length > 0 && data.unassigned.length > 0 && <UnassignedCard data={data} />}
          {data.profiles.length > 0 && (
            <Suspense
              fallback={
                <section className="today" aria-label="Today at a glance">
                  <h2 className="group-title">Today at a glance</h2>
                  <TodaySkeleton />
                </section>
              }
            >
              <TodayAtAGlance data={data} />
            </Suspense>
          )}
          {data.profiles.length === 0 ? (
            <EmptyState
              icon={<Plus size={24} />}
              title="Add your first child"
              body="Each child gets their own rules, schedule and activity. Then link their computer accounts to them."
              action={
                <Button variant="primary" icon={<Plus size={18} />} onClick={() => setAdding(true)}>
                  Add a child
                </Button>
              }
            />
          ) : (
            <section className="children" aria-label="Children">
              {data.profiles.map((child, i) => {
                const device = data.devices.find((d) => d.id === child.deviceId);
                return (
                  <article key={child.profile.id} className="child enter" style={{ "--i": i } as CSSProperties}>
                    <Link to={`/children/${child.profile.id}`} className="child-head" aria-label={`Open ${child.profile.name}`}>
                      <Avatar name={child.profile.name} color={child.profile.color} size={52} status={child.status} />
                      <span className="child-id">
                        <span className="child-name truncate">{child.profile.name}</span>
                        <span className="caption truncate">{childSubline(child, device?.state?.idleSec)}</span>
                      </span>
                      <StatusPill status={child.status} signedOut={childComputerOnline(data.devices, child.profile.id)} />
                    </Link>
                    <ChildNow child={child} />
                    <TimeRow child={child} />
                    <ChildActions child={child} />
                  </article>
                );
              })}
            </section>
          )}
          {data.devices.length === 0 && data.profiles.length > 0 && (
            <EmptyState
              icon={<Desktop size={24} />}
              title="No computers yet"
              body="Install Harbor on a Windows or Mac computer your child uses. It takes about two minutes."
              action={
                <Button variant="primary" onClick={() => navigate("/more/computers")}>
                  Add a computer
                </Button>
              }
            />
          )}
        </div>
      )}
      <NewChildSheet open={adding} onClose={() => setAdding(false)} onCreated={(p) => navigate(`/children/${p.id}?tab=rules`)} />
    </>
  );
}

function Glance({ data }: { data: Overview }) {
  const active = data.profiles.filter((c) => c.status === "active").length;
  const locked = data.profiles.filter((c) => c.status === "locked").length;
  const online = data.devices.filter((d) => d.online).length;
  const cells = [
    { label: "Active now", value: active, tone: active > 0 ? "accent" : "" },
    { label: "Locked", value: locked, tone: "" },
    { label: "Online", value: online, tone: "" },
  ];
  return (
    <dl className="glance" aria-label="Right now">
      {cells.map((c) => (
        <div key={c.label} className="glance-cell">
          <dd className={`mono glance-value ${c.tone ? `glance-${c.tone}` : ""}`}>{c.value}</dd>
          <dt className="caption">{c.label}</dt>
        </div>
      ))}
    </dl>
  );
}

function Attention({ data }: { data: Overview }) {
  const banners = data.devices.flatMap((device) => {
    const out: ReactNode[] = [];
    const health = device.online ? device.state?.health : undefined;
    const problems = healthProblems(health);
    if (dnsDown(health)) {
      out.push(
        <Banner
          key={`${device.id}-dns`}
          tone="warn"
          icon={<WarningCircle size={20} />}
          title={`App and game blocking is not active on ${device.name}`}
          action={
            <Link to="/more/computers" className="banner-link">
              Open
            </Link>
          }
        >
          {health?.issues[0]}
        </Banner>,
      );
    }
    if (problems.length > 0) {
      out.push(
        <Banner
          key={`${device.id}-health`}
          tone="warn"
          icon={<WarningCircle size={20} />}
          title={`${device.name} needs attention`}
          action={
            <Link to="/more/computers" className="banner-link">
              Open
            </Link>
          }
        >
          <ul className="banner-list">
            {problems.map((p) => (
              <li key={p}>{p}</li>
            ))}
          </ul>
        </Banner>,
      );
    } else if (!device.online) {
      out.push(
        <Banner key={`${device.id}-offline`} tone="neutral" icon={<WifiSlash size={20} />} title={`${device.name} is offline`}>
          Last seen {ago(device.lastSeen)}. Rules already on the computer keep working.
        </Banner>,
      );
    }
    return out;
  });
  if (banners.length === 0) return null;
  return <div className="home-banners">{banners}</div>;
}

function HomeSkeleton() {
  return (
    <div className="children" role="status" aria-label="Loading">
      {[0, 1].map((i) => (
        <div key={i} className="child">
          <div className="child-head">
            <Skeleton w={44} h={44} r={10} />
            <div className="skeleton-lines">
              <Skeleton w="40%" h={16} />
              <Skeleton w="60%" h={11} />
            </div>
          </div>
          <Skeleton w="70%" />
          <Skeleton w="100%" h={4} />
          <Skeleton w="100%" h={56} r={10} />
        </div>
      ))}
    </div>
  );
}
