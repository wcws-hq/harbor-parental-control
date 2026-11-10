import type { ReactNode } from "react";
import { lazy, Suspense, useEffect } from "react";
import { api, onUnauthorized } from "./api/client";
import type { SessionInfo } from "./api/types";
import { AuthScreen } from "./features/auth/AuthScreen";
import { Join } from "./features/auth/Join";
import { PasskeyPrompt } from "./features/auth/PasskeyPrompt";
import { ReauthSheet } from "./features/auth/Reauth";
import { ChildPage } from "./features/child/ChildPage";
import { Home } from "./features/home/Home";
import { PublicAdd } from "./features/more/PublicAdd";
import { RequestsPage } from "./features/requests/RequestsPage";
import { onBus } from "./lib/bus";
import { useSettings } from "./lib/data";
import { setTimeZone } from "./lib/fmt";
import { match, navigate, useLocation } from "./lib/router";
import { setCache, useQuery } from "./lib/store";
import { startStream, stopStream } from "./lib/stream";
import { toast } from "./lib/toast";
import { Shell } from "./shell/Shell";
import { SkeletonRows } from "./ui/Layout";
import { Mark } from "./ui/Mark";
import { Toaster } from "./ui/Toaster";

const ActivityPage = lazy(() => import("./features/activity/ActivityPage").then((m) => ({ default: m.ActivityPage })));
const RulesPage = lazy(() => import("./features/rules/RulesPage").then((m) => ({ default: m.RulesPage })));
const MorePage = lazy(() => import("./features/more/MorePage").then((m) => ({ default: m.MorePage })));
const ReportsPage = lazy(() => import("./features/reports/ReportsPage"));

export function App() {
  const { path } = useLocation();
  // The download page for a computer being added and the invitation page for a new
  // parent need no sign-in: the code or token in the link is what allows them.
  if (path === "/add" || path === "/join") {
    return (
      <>
        {path === "/add" ? <PublicAdd /> : <Join />}
        <Toaster />
      </>
    );
  }
  return <SignedInApp />;
}

function SignedInApp() {
  const session = useQuery<SessionInfo>("session", api.session);

  useEffect(() => {
    onUnauthorized(() => setCache<SessionInfo>("session", () => ({ user: null, needsSetup: false })));
    return () => onUnauthorized(null);
  }, []);

  let body: ReactNode;
  if (session.data?.user) body = <Authed name={session.data.user.name} />;
  else if (session.data) body = <AuthScreen mode={session.data.needsSetup ? "setup" : "login"} tokenRequired={session.data.setupTokenRequired === true} />;
  else if (session.error) {
    body = (
      <main className="auth">
        <div className="auth-form">
          <Mark size={36} />
          <p className="muted">{session.error.message}</p>
          <button type="button" className="btn btn-secondary" onClick={() => void session.reload()}>
            Try again
          </button>
        </div>
      </main>
    );
  } else {
    body = (
      <div className="splash">
        <Mark size={40} />
      </div>
    );
  }
  return (
    <>
      {body}
      <Toaster />
    </>
  );
}

function Authed({ name }: { name: string }) {
  const settings = useSettings();
  const tz = settings.data?.timezone;

  useEffect(() => {
    setTimeZone(tz);
  }, [tz]);

  useEffect(() => {
    startStream();
    const off = onBus("request", (row) => {
      if (row.status !== "pending") return;
      toast.show(row.kind === "time" ? `${row.profileName} asks for ${row.minutes} more minutes` : `${row.profileName} is asking for ${row.host}`, { label: "Review", run: () => navigate(`/requests/${row.id}`) });
    });
    return () => {
      off();
      stopStream();
    };
  }, []);

  return (
    <Shell userName={name}>
      <Routes />
      <PasskeyPrompt />
      <ReauthSheet />
    </Shell>
  );
}

function Routes() {
  const { path } = useLocation();
  let params: Record<string, string> | null;

  if (path === "/") return <Home />;
  if ((params = match("/children/:id", path))) return <ChildPage key={params.id} id={params.id ?? ""} />;
  if (path === "/activity") return <Lazy><ActivityPage /></Lazy>;
  if (path === "/requests") return <RequestsPage />;
  if ((params = match("/requests/:id", path))) return <RequestsPage focusId={params.id} />;
  if (path === "/rules") return <Lazy><RulesPage /></Lazy>;
  if (path === "/reports") return <Lazy><ReportsPage /></Lazy>;
  if (path === "/more") return <Lazy><MorePage section={undefined} /></Lazy>;
  if ((params = match("/more/:section", path))) return <Lazy><MorePage section={params.section} /></Lazy>;
  return <Home />;
}

function Lazy({ children }: { children: ReactNode }) {
  return <Suspense fallback={<div className="lazy-fallback"><SkeletonRows count={5} /></div>}>{children}</Suspense>;
}
