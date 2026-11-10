import { DownloadSimple, ShareNetwork } from "@phosphor-icons/react";
import { Button } from "../../ui/Button";
import { copyText, CopyButton } from "../../ui/Layout";
import "./more.css";

export type ComputerOs = "windows" | "mac";

const NAMES: Record<ComputerOs, string> = { windows: "Windows", mac: "Mac" };
const FILES: Record<ComputerOs, string> = { windows: "harbor-install.cmd", mac: "harbor-install.command" };

/** The one-line way to run the Mac installer when macOS will not open the downloaded file. */
const MAC_RUN = `bash ~/Downloads/${FILES.mac}`;

export function CommandBlock({ text, label }: { text: string; label: string }) {
  return (
    <div className="more-code-wrap">
      <pre className="more-code mono" tabIndex={0} aria-label={label}>
        {text}
      </pre>
      <CopyButton text={text} label={`Copy ${label}`} />
    </div>
  );
}

/** The installer download for the computer this page is open on, with the three things to do next. */
export function InstallDownload({ os, href }: { os: ComputerOs; href: string }) {
  return (
    <div className="more-install">
      <a className="btn btn-primary btn-block more-install-btn" href={href} download>
        <DownloadSimple size={20} aria-hidden />
        <span className="btn-label">Download installer for {NAMES[os]}</span>
      </a>
      <ol className="more-steps">
        <li>
          <p>
            Open the file you just downloaded, <span className="mono">{FILES[os]}</span>.
          </p>
          {os === "windows" ? (
            <p className="caption">If Windows asks whether to run it, choose Run.</p>
          ) : (
            <>
              <p className="caption">If your Mac will not open it, open Terminal and run:</p>
              <CommandBlock text={MAC_RUN} label="Terminal command" />
            </>
          )}
        </li>
        <li>
          <p>{os === "windows" ? "Choose Yes when Windows asks for permission." : "Type your Mac password when it asks."}</p>
        </li>
        <li>
          <p>Wait until it says all done. The computer then appears in the Harbor app.</p>
        </li>
      </ol>
    </div>
  );
}

interface SendLinkProps {
  url: string;
  label: string;
  primary?: boolean;
  /** Title and message of the share sheet; they default to the computer installer wording. */
  shareTitle?: string;
  shareText?: string;
}

/** Shares a link through the system share sheet, or copies it where sharing is not available. */
export function SendLink({ url, label, primary, shareTitle = "Add a computer to Harbor", shareText = "Open this link on the computer you want to add to Harbor." }: SendLinkProps) {
  const send = async () => {
    if (typeof navigator.share === "function") {
      try {
        await navigator.share({ title: shareTitle, text: shareText, url });
        return;
      } catch (err) {
        if (err instanceof DOMException && err.name === "AbortError") return;
      }
    }
    await copyText(url);
  };

  return (
    <div className="more-send">
      <Button variant={primary ? "primary" : "secondary"} block className="more-install-btn" icon={<ShareNetwork size={20} aria-hidden />} onClick={() => void send()}>
        {label}
      </Button>
      <div className="more-send-url">
        <span className="more-send-link mono">{url}</span>
        <CopyButton text={url} label="Copy link" />
      </div>
    </div>
  );
}
