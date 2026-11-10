import { useCallback, useEffect, useRef, useState } from "react";
import { ArrowClockwise, CaretRight, DownloadSimple } from "@phosphor-icons/react";
import { api } from "../../api/client";
import type { DeviceLive, Pairing } from "../../api/types";
import { Button } from "../../ui/Button";
import { Segmented } from "../../ui/Controls";
import { Banner, CopyButton, ErrorState, Skeleton } from "../../ui/Layout";
import { Sheet } from "../../ui/Sheet";
import { useDevices } from "../../lib/data";
import { countdown } from "../../lib/fmt";
import type { DeviceKind } from "../../lib/platform";
import { detectDevice } from "../../lib/platform";
import { invalidate, peekCache } from "../../lib/store";
import { errorText, toast } from "../../lib/toast";
import type { ComputerOs } from "./InstallDownload";
import { CommandBlock, InstallDownload, SendLink } from "./InstallDownload";
import type { InstallOs } from "./installCommand";
import { installCommand, MAC_UNQUARANTINE } from "./installCommand";
import "./more.css";

const POLL_MS = 4000;

const OS_OPTIONS: { value: InstallOs; label: string }[] = [
  { value: "windows", label: "Windows" },
  { value: "darwin", label: "macOS" },
];

function absolute(path: string, serverUrl: string): string {
  try {
    return new URL(path, serverUrl).toString();
  } catch {
    return path;
  }
}

function DownloadLink({ href, label, serverUrl }: { href: string; label: string; serverUrl: string }) {
  const url = absolute(href, serverUrl);
  return (
    <li className="more-download">
      <a className="more-download-link" href={url} download>
        <DownloadSimple size={18} aria-hidden />
        <span>{label}</span>
      </a>
      <CopyButton text={url} label={`Copy ${label} link`} />
    </li>
  );
}

function Steps({ os, pairing }: { os: InstallOs; pairing: Pairing }) {
  const { downloads, serverUrl, code } = pairing;
  const files =
    os === "windows"
      ? [
          { href: downloads.windows, label: "Windows, Intel or AMD" },
          { href: downloads.windowsArm64, label: "Windows, ARM" },
        ]
      : [
          { href: downloads.darwinArm64, label: "Mac with Apple silicon" },
          { href: downloads.darwinAmd64, label: "Mac with Intel" },
        ];
  const available = files.filter((f): f is { href: string; label: string } => Boolean(f.href));
  const command = installCommand(os, serverUrl, code);

  return (
    <ol className="more-steps">
      <li>
        <p>Download the installer on the computer you want to add. Open this page there, or copy a link and send it to that computer.</p>
        {available.length > 0 ? (
          <ul className="more-downloads">
            {available.map((f) => (
              <DownloadLink key={f.label} href={f.href} label={f.label} serverUrl={serverUrl} />
            ))}
          </ul>
        ) : (
          <Banner tone="neutral" icon={<DownloadSimple size={18} />} title="No installer files on the server">
            The installer files have not been placed on the server yet. Copy them into the folder set by <span className="mono">HARBOR_DOWNLOADS</span>, then open this sheet again.
          </Banner>
        )}
        {os === "darwin" && available.length > 1 && <p className="caption">Not sure which Mac you have? Apple menu, About This Mac. A chip name means Apple silicon.</p>}
      </li>
      <li>
        <p>{os === "windows" ? "Extract the zip file, then open PowerShell as administrator in that folder." : "Extract the archive, then open Terminal in that folder."}</p>
        {os === "windows" ? (
          <p className="caption">In the extracted folder, hold Shift, right-click empty space, and choose Open PowerShell window here. Or search for PowerShell, choose Run as administrator, and use cd to reach the folder.</p>
        ) : (
          <p className="caption">If you downloaded it in a browser, run this first so macOS lets it start.</p>
        )}
        {os === "darwin" && <CommandBlock text={MAC_UNQUARANTINE} label="quarantine command" />}
      </li>
      <li>
        <p>Run this command.{os === "darwin" ? " It asks for your Mac password." : ""}</p>
        <CommandBlock text={command} label="install command" />
      </li>
    </ol>
  );
}

const COMPUTER_OPTIONS: { value: ComputerOs; label: string }[] = [
  { value: "windows", label: "Windows" },
  { value: "mac", label: "Mac" },
];

function hasInstaller(os: ComputerOs, { downloads }: Pairing): boolean {
  return os === "windows" ? Boolean(downloads.windows || downloads.windowsArm64) : Boolean(downloads.darwinArm64 || downloads.darwinAmd64);
}

/** The download for this computer, or a link to send to the computer being added. */
function OneClick({ pairing, device }: { pairing: Pairing; device: DeviceKind }) {
  const [pick, setPick] = useState<ComputerOs>("windows");
  const pageUrl = absolute(`/add?code=${encodeURIComponent(pairing.code)}`, pairing.serverUrl);

  if (device === "phone") {
    return (
      <div className="more-install">
        <SendLink primary url={pageUrl} label="Send this link to the computer" />
        <p className="caption">Open the link on the computer you want to add. It shows a download button for that computer and stops working when the code expires.</p>
      </div>
    );
  }

  const target: ComputerOs = device === "windows" || device === "mac" ? device : pick;
  return (
    <div className="more-install">
      {device === "other" && <Segmented label="Computer type" value={pick} options={COMPUTER_OPTIONS} onChange={setPick} />}
      {hasInstaller(target, pairing) ? (
        <InstallDownload os={target} href={pairing.install[target]} />
      ) : (
        <Banner tone="neutral" icon={<DownloadSimple size={18} />} title="No installer files on the server">
          The installer files have not been placed on the server yet. Copy them into the folder set by <span className="mono">HARBOR_DOWNLOADS</span>, then open this sheet again.
        </Banner>
      )}
      <SendLink url={pageUrl} label="Send link to another computer" />
    </div>
  );
}

function ManualInstall({ pairing, device }: { pairing: Pairing; device: DeviceKind }) {
  const [os, setOs] = useState<InstallOs>(device === "mac" ? "darwin" : "windows");
  return (
    <details className="more-manual">
      <summary>
        <span>Install by command instead</span>
        <CaretRight size={16} aria-hidden />
      </summary>
      <div className="more-manual-body">
        <Segmented label="Operating system" value={os} options={OS_OPTIONS} onChange={setOs} />
        <Steps os={os} pairing={pairing} />
      </div>
    </details>
  );
}

export function AddComputer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const devices = useDevices();
  const [pairing, setPairing] = useState<Pairing | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const [loading, setLoading] = useState(false);
  const [device] = useState(() => detectDevice());
  const [now, setNow] = useState(() => Date.now());
  const baseline = useRef<number | null>(null);
  const reloadDevices = devices.reload;

  const accept = useCallback((next: Pairing) => {
    setPairing(next);
    setNow(Date.now());
    setError(null);
  }, []);

  const fail = useCallback((err: unknown) => setError(err instanceof Error ? err : new Error(errorText(err))), []);

  const renew = async () => {
    setLoading(true);
    try {
      accept(await api.pairing());
    } catch (err) {
      fail(err);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (!open) return;
    let live = true;
    baseline.current = null;
    api.pairing().then(
      (next) => live && accept(next),
      (err: unknown) => live && fail(err),
    );
    void reloadDevices().then(() => {
      if (live) baseline.current = peekCache<DeviceLive[]>("devices")?.length ?? null;
    });
    return () => {
      live = false;
      setPairing(null);
      setError(null);
    };
  }, [open, accept, fail, reloadDevices]);

  useEffect(() => {
    if (!open) return;
    const tick = window.setInterval(() => setNow(Date.now()), 1000);
    const poll = window.setInterval(() => void reloadDevices(), POLL_MS);
    return () => {
      window.clearInterval(tick);
      window.clearInterval(poll);
    };
  }, [open, reloadDevices]);

  const count = devices.data?.length;
  useEffect(() => {
    if (!open || count === undefined || baseline.current === null) return;
    if (count > baseline.current) {
      baseline.current = count;
      invalidate("overview");
      toast.show("Computer added");
      onClose();
    }
  }, [open, count, onClose]);

  const remaining = pairing ? pairing.expiresAt - now : 0;
  const expired = pairing !== null && remaining <= 0;

  return (
    <Sheet open={open} onClose={onClose} title="Add a computer">
      <div className="more-add">
        {error && !pairing && <ErrorState error={error} onRetry={() => void renew()} />}
        {!pairing && !error && (
          <div className="more-skeleton" role="status" aria-label="Getting a code">
            <Skeleton h={44} w="70%" />
            <Skeleton h={16} w="40%" />
          </div>
        )}
        {pairing && (
          <>
            <div className="more-code-block" data-expired={expired}>
              <p className="more-code-label">Pairing code</p>
              <p className="more-pair-code mono" aria-label={`Pairing code ${pairing.code.split("").join(" ")}`}>
                {pairing.code}
              </p>
              <div className="more-code-meta">
                {expired ? (
                  <>
                    <span className="more-expired" role="status">
                      Code expired
                    </span>
                    <Button size="sm" variant="primary" icon={<ArrowClockwise size={16} />} loading={loading} onClick={() => void renew()}>
                      New code
                    </Button>
                  </>
                ) : (
                  <>
                    <span className="caption">
                      Expires in <span className="mono">{countdown(remaining)}</span>
                    </span>
                    <CopyButton text={pairing.code} label="Copy pairing code" />
                  </>
                )}
              </div>
            </div>

            {!expired && <OneClick pairing={pairing} device={device} />}
            <ManualInstall pairing={pairing} device={device} />

            <p className="more-note">
              The installer needs administrator rights. It installs a hidden background service and links the computer to Harbor with this code. The computer shows up in this list within a minute, and this sheet closes by itself when it does.
            </p>
          </>
        )}
      </div>
    </Sheet>
  );
}
