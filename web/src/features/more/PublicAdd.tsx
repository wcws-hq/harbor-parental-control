import { useEffect, useState } from "react";
import { api } from "../../api/client";
import { useLocation } from "../../lib/router";
import { detectDevice } from "../../lib/platform";
import { Segmented } from "../../ui/Controls";
import { Skeleton } from "../../ui/Layout";
import { Mark } from "../../ui/Mark";
import type { ComputerOs } from "./InstallDownload";
import { InstallDownload } from "./InstallDownload";
import "./more.css";

const CODE_RE = /^[A-Z0-9]{4}-[A-Z0-9]{4}$/;

const OPTIONS: { value: ComputerOs; label: string }[] = [
  { value: "windows", label: "Windows" },
  { value: "mac", label: "Mac" },
];

type Outcome = "ready" | "gone" | "unavailable" | "offline";

function outcomeOf(status: number): Outcome {
  if (status === 200) return "ready";
  return status === 503 ? "unavailable" : "gone";
}

/**
 * The page a parent sends to the child's computer (`/add?code=...`). It needs no
 * sign-in: the code in the link is what allows the download.
 */
export function PublicAdd() {
  const { search } = useLocation();
  const code = search.get("code") ?? "";
  const [device] = useState(() => detectDevice());
  const [pick, setPick] = useState<ComputerOs>("windows");
  const [result, setResult] = useState<{ key: string; outcome: Outcome } | null>(null);

  const os: ComputerOs | null = device === "windows" || device === "mac" ? device : device === "other" ? pick : null;
  const codeOk = CODE_RE.test(code);
  const href = os ? `/api/install/${os}?code=${encodeURIComponent(code)}` : "";
  const key = os && codeOk ? href : "";

  useEffect(() => {
    if (!key) return;
    let live = true;
    api.installStatus(key).then(
      (status) => live && setResult({ key, outcome: outcomeOf(status) }),
      () => live && setResult({ key, outcome: "offline" }),
    );
    return () => {
      live = false;
    };
  }, [key]);

  const outcome = result?.key === key ? result.outcome : null;

  let body;
  if (!codeOk) {
    body = <p className="muted">This link is not complete. In the Harbor app, open Add a computer and send the link again.</p>;
  } else if (!os) {
    body = <p className="muted">Open this link on the computer you want to add. A phone or tablet cannot run the installer.</p>;
  } else if (outcome === null) {
    body = (
      <div className="more-skeleton" role="status" aria-label="Checking the link">
        <Skeleton h={52} />
        <Skeleton h={16} w="60%" />
      </div>
    );
  } else if (outcome === "ready") {
    body = <InstallDownload os={os} href={href} />;
  } else if (outcome === "unavailable") {
    body = <p className="muted">This Harbor server does not have the installer for {os === "windows" ? "Windows" : "a Mac"} yet. Ask whoever runs it to add the installer files.</p>;
  } else if (outcome === "offline") {
    body = <p className="muted">Could not reach the Harbor server. Check that this computer is online and reload the page.</p>;
  } else {
    body = <p className="muted">This link has expired or was already used. In the Harbor app, open Add a computer to get a new one.</p>;
  }

  return (
    <main className="auth">
      <div className="auth-form more-public enter">
        <Mark size={36} />
        <div className="auth-intro">
          <h1 className="page-title">Add this computer to Harbor</h1>
          {os && codeOk && (outcome === null || outcome === "ready") && <p className="muted">Download the installer, open it, and Harbor sets itself up and links this computer to your app.</p>}
        </div>
        {device === "other" && codeOk && <Segmented label="Computer type" value={pick} options={OPTIONS} onChange={setPick} />}
        {body}
      </div>
    </main>
  );
}
